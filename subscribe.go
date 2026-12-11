package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/pelicanplatform/pelican/client"
)

const (
	// tokenRefreshTimeout bounds the token fetches made before each notification
	// is handled. A fetch that has a usable token, or can refresh one, finishes
	// well within it; one that has to ask the user to log in (or for a
	// password) does not, and stops the subscription.
	tokenRefreshTimeout = 20 * time.Second

	// reconnectAfter is how long a subscription must have run for the helper to
	// reconnect when the origin ends it. The origin ends a subscription when the
	// token it was made with expires; one that ends sooner than this is failing
	// for some other reason, and is reported instead of retried.
	reconnectAfter = time.Minute
)

// subscriber copies each object the source origin announces under src to the
// same relative path under dst.
type subscriber struct {
	copier   *copier
	src, dst string // the directories copied from and to
	depth    int    // how many levels below src to hear about
	size     uint64 // the size of every object, if sizeSet; otherwise each is looked up
	sizeSet  bool

	// refresh fetches fresh source and destination tokens (the source's is ""
	// for a public namespace), or fails if that cannot be done unattended.
	refresh func() (srcTok, dstTok string, err error)
}

// notificationFailure is a notification that could not be handled. It is
// raised as a panic from inside client.SubscribeResult.Listen so that Listen
// does not acknowledge the notification: see subscriber.listen.
type notificationFailure struct {
	path string
	err  error
}

func (f notificationFailure) Error() string {
	return fmt.Sprintf("%s was not copied: %v", f.path, f.err)
}

func (f notificationFailure) Unwrap() error { return f.err }

// run subscribes to the source origin's notifications, with srcTok as the
// source credential, and copies each announced object until ctx is done or a
// notification cannot be handled.
func (s *subscriber) run(ctx context.Context, srcTok string) error {
	if err := initPelican(); err != nil {
		return err
	}
	for {
		// The token, if any, names the subscription: its subject is the client id
		// under which the origin keeps undelivered notifications, so resubscribing
		// with a token for the same subject resumes where the last one stopped.
		res, err := client.DoSubscribe(ctx, s.src, s.depth, client.WithToken(srcTok), client.WithAcquireToken(false))
		if err != nil {
			return fmt.Errorf("subscribing to %s: %w", s.src, err)
		}
		fmt.Fprintf(os.Stderr, "Listening for new objects under %s at %s; press Ctrl-C to stop\n", s.src, res.NotifyUrl)
		started := time.Now()
		err = s.listen(ctx, res)
		var failure notificationFailure
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.As(err, &failure):
			// Only a subscription made with a token has a client id (the
			// token's subject) that the next one will share.
			if srcTok != "" {
				return fmt.Errorf("%w (the origin will announce it again when you resubscribe)", failure)
			}
			return fmt.Errorf("%w (the subscription was anonymous, so the origin will not announce it again)", failure)
		case time.Since(started) < reconnectAfter:
			return fmt.Errorf("listening for new objects under %s: %w", s.src, err)
		}
		fmt.Fprintf(os.Stderr, "The subscription ended (%v); refreshing credentials and resubscribing\n", err)
		if srcTok, _, err = s.refresh(); err != nil {
			return err
		}
	}
}

// listen copies each object announced on res until ctx is done or the
// subscription ends. It returns a notificationFailure for a notification it
// could not handle.
func (s *subscriber) listen(ctx context.Context, res client.SubscribeResult) (err error) {
	defer func() {
		if r := recover(); r != nil {
			f, ok := r.(notificationFailure)
			if !ok {
				panic(r)
			}
			err = f
		}
	}()
	return res.Listen(ctx, func(n client.Notification) {
		if err := s.handle(ctx, n); err != nil {
			// Listen acknowledges a notification once this callback returns, and
			// an acknowledged one is never sent again. Panicking instead leaves
			// it unacknowledged, so the origin keeps it for the next subscription
			// with the same client id (Listen documents a panicking callback as
			// not losing events). The panic is recovered above.
			panic(notificationFailure{path: n.Path, err: err})
		}
	})
}

// handle copies the object a notification announces. It fails, stopping the
// subscription, if fresh credentials cannot be had unattended or the job cannot
// be submitted. An object whose size cannot be found, as when it was removed
// again before it could be copied, is skipped.
func (s *subscriber) handle(ctx context.Context, n client.Notification) error {
	objSrc, objDst, ok := mapObject(s.src, s.dst, n.Path)
	if !ok {
		fmt.Fprintf(os.Stderr, "warning: ignoring a notification for %s, which is not under %s\n", n.Path, s.src)
		return nil
	}
	fmt.Fprintf(os.Stderr, "New object %s\n", objSrc)

	srcTok, dstTok, err := s.refresh()
	if err != nil {
		return err
	}
	size := s.size
	if !s.sizeSet {
		if size, err = statSize(objSrc, srcTok, false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: skipping %s: determining its size: %v\n", objSrc, err)
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cluster, err := s.copier.copy(ctx, objSrc, objDst, srcTok, dstTok, size)
	if err != nil {
		return err
	}
	fmt.Printf("%s -> %s: 1 job(s) submitted to cluster %s.\n", objSrc, objDst, cluster)
	return nil
}

// refreshTokens fetches new source and destination tokens as at startup:
// from the credential files if given, and otherwise from Pelican, which uses
// its cached tokens or refreshes them where it can. It fails if that takes
// longer than timeout, which is what happens when Pelican is waiting for the
// user to log in or to enter a password.
func refreshTokens(ctx context.Context, src, dst, inCred, outCred string, timeout time.Duration) (string, string, error) {
	return withTimeout(ctx, timeout, func() (string, string, error) {
		srcTok, err := resolveToken(src, inCred, false)
		if err != nil {
			return "", "", fmt.Errorf("refreshing the input credential: %w", err)
		}
		dstTok, err := resolveToken(dst, outCred, true)
		if err != nil {
			return "", "", fmt.Errorf("refreshing the output credential: %w", err)
		}
		return srcTok, dstTok, nil
	})
}

// withTimeout runs f and returns its results, or an error if it has not
// finished within timeout or before ctx is done. f is left running in that
// case: Pelican's token fetch cannot be interrupted, and the caller is about to
// exit.
func withTimeout(ctx context.Context, timeout time.Duration, f func() (string, string, error)) (string, string, error) {
	type result struct {
		a, b string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		a, b, err := f()
		done <- result{a, b, err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.a, r.b, r.err
	case <-timer.C:
		return "", "", fmt.Errorf("refreshing the Pelican credentials did not finish within %s; Pelican may be waiting for you to log in or enter a password. "+
			"Refresh them interactively (e.g. run the helper with -prepare-creds) and subscribe again", timeout)
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

// mapObject returns the URLs to copy an announced object from and to: objPath,
// a federation path under the path of srcBase, at srcBase's scheme and host,
// and the same path relative to dstBase. ok is false if objPath is not below
// srcBase.
func mapObject(srcBase, dstBase, objPath string) (src, dst string, ok bool) {
	su, err := url.Parse(srcBase)
	if err != nil {
		return "", "", false
	}
	du, err := url.Parse(dstBase)
	if err != nil {
		return "", "", false
	}
	p := path.Clean("/" + objPath)
	rel, ok := strings.CutPrefix(p, strings.TrimSuffix(path.Clean("/"+su.Path), "/")+"/")
	if !ok || rel == "" {
		return "", "", false
	}
	su.Path, su.RawPath = p, ""
	du.Path, du.RawPath = path.Join("/", du.Path, rel), ""
	return su.String(), du.String(), true
}

// checkNoOverlap refuses to subscribe when the output directory is the input
// directory or below it: each copy would be announced as a new object in turn,
// and copied again, without end.
func checkNoOverlap(src, dst string) error {
	su, err := url.Parse(src)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", src, err)
	}
	du, err := url.Parse(dst)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", dst, err)
	}
	sp := strings.TrimSuffix(path.Clean("/"+su.Path), "/") + "/"
	dp := strings.TrimSuffix(path.Clean("/"+du.Path), "/") + "/"
	if su.Scheme == du.Scheme && su.Host == du.Host && strings.HasPrefix(dp, sp) {
		return fmt.Errorf("the output directory %s is within the input directory %s, so every copy would be announced and copied again", dst, src)
	}
	return nil
}
