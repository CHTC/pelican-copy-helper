// pelican-cred-fetcher obtains Pelican credentials for two object URLs, stores
// them with an HTCondor credd, and submits a job that copies the object from
// the first URL to the second. By default it uses the local credd and schedd;
// -credd and -schedd name remote ones. -spool submits with spooling, which is
// the default when either daemon is remote.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing/fstest"
	"time"

	htcondor "github.com/htcondor/golang-htcondor"
	"github.com/htcondor/golang-htcondor/config"
)

func main() {
	// Quiet the htcondor library: slog.SetDefault also routes the std `log`
	// package through this handler (at Info level), so both are filtered.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func isPelicanURL(s string) bool {
	return strings.HasPrefix(s, "osdf://") || strings.HasPrefix(s, "pelican://")
}

func readCredFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// resolveToken returns the JWT for a URL, from the given file if any, else from pelican.
func resolveToken(url, file string, write bool) (string, error) {
	if file != "" {
		return readCredFile(file)
	}
	return fetchToken(url, write)
}

func run() error {
	var inCred, outCred, sizeStr, creddFlag, scheddFlag string
	var checksum, prepareCreds, spool, subscribe bool
	var depth int
	flag.StringVar(&sizeStr, "size", "", "size of the object to transfer, e.g. 25M or 2G (optional; looked up via Pelican if omitted)")
	flag.StringVar(&inCred, "input-cred", "", "path to a JWT read credential for the input (skips Pelican token acquisition)")
	flag.StringVar(&outCred, "output-cred", "", "path to a JWT write credential for the output (skips Pelican token acquisition)")
	flag.BoolVar(&checksum, "checksum", false, "also write a SHA-256 checksum of the object next to the output as <output>.sha256sum")
	flag.StringVar(&creddFlag, "credd", "", "address of a remote credd to store credentials with: host[:port] or a sinful string such as <host:9618?sock=credd> (default: the local credd)")
	flag.StringVar(&scheddFlag, "schedd", "", "address of a remote schedd to submit to: host[:port] or a sinful string (default: the local schedd)")
	flag.BoolVar(&spool, "spool", false, "spool the job's files to the schedd, like condor_submit -spool, instead of using local paths (default: true if -schedd or -credd is given)")
	flag.BoolVar(&prepareCreds, "prepare-creds", false, "only run the Pelican token fetches (to cache credentials) and exit; does not stat the source or touch the credd")
	flag.BoolVar(&subscribe, "subscribe", false, "treat <input-url> and <output-url> as directories: listen for objects created or modified under <input-url> (via the source origin's notifications) and copy each to the same relative path under <output-url>, until interrupted")
	flag.IntVar(&depth, "subscribe-depth", 1, "with -subscribe, how many levels below <input-url> to copy objects from; objects directly in it are one level down")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [flags] <input-url> <output-url>\n\nURLs must be osdf:// or pelican://<director>/...\n\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	spoolSet := false
	flag.Visit(func(f *flag.Flag) { spoolSet = spoolSet || f.Name == "spool" })
	if !spoolSet {
		spool = scheddFlag != "" || creddFlag != ""
	}
	src, dst := flag.Arg(0), flag.Arg(1)
	for _, u := range []string{src, dst} {
		if !isPelicanURL(u) {
			return fmt.Errorf("%q is not a pelican path (expected osdf:// or pelican://...)", u)
		}
	}
	var size uint64
	if sizeStr != "" {
		var err error
		if size, err = parseSize(sizeStr); err != nil {
			return err
		}
	}
	if subscribe {
		if depth < 1 {
			return fmt.Errorf("-subscribe-depth must be at least 1, got %d", depth)
		}
		if err := checkNoOverlap(src, dst); err != nil {
			return err
		}
	}

	// srcTok is "" when the source is in a public namespace.
	srcTok, err := resolveToken(src, inCred, false)
	if err != nil {
		return fmt.Errorf("input credential: %w", err)
	}
	if sizeStr == "" && !prepareCreds && !subscribe {
		var err error
		if size, err = statSize(src, "", true); err != nil {
			return fmt.Errorf("determining source size (pass -size to override): %w", err)
		}
		fmt.Fprintf(os.Stderr, "Source object size: %d bytes\n", size)
	}
	dstTok, err := resolveToken(dst, outCred, true)
	if err != nil {
		return fmt.Errorf("output credential: %w", err)
	}
	if prepareCreds {
		return nil
	}

	if scheddFlag != "" && creddFlag == "" {
		fmt.Fprintln(os.Stderr, "warning: -schedd given without -credd; storing credentials with the local credd, which a remote schedd's jobs may not be able to use")
	}
	c, err := newCopier(creddFlag, scheddFlag, spool, checksum)
	if err != nil {
		return err
	}

	if subscribe {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		s := &subscriber{
			copier: c, src: src, dst: dst, depth: depth,
			size: size, sizeSet: sizeStr != "",
			refresh: func() (string, string, error) {
				return refreshTokens(ctx, src, dst, inCred, outCred, tokenRefreshTimeout)
			},
		}
		return s.run(ctx, srcTok)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cluster, err := c.copy(ctx, src, dst, srcTok, dstTok, size)
	if err != nil {
		return err
	}
	fmt.Printf("1 job(s) submitted to cluster %s.\n", cluster)
	return nil
}

// copier submits copy jobs: it holds what every job shares, the credd and
// schedd to use and how to submit.
type copier struct {
	credd    *htcondor.CedarCredd
	schedd   *htcondor.Schedd
	spool    bool // submit with spooling (see submitSpooled)
	checksum bool // also write <dst>.sha256sum
}

// newCopier finds the credd and schedd (local, or as given by -credd and
// -schedd) and, without spooling, writes the job's script to scriptPath.
func newCopier(creddFlag, scheddFlag string, spool, checksum bool) (*copier, error) {
	cfg, err := config.New()
	if err != nil {
		return nil, fmt.Errorf("loading HTCondor configuration: %w", err)
	}
	creddAddr, err := daemonAddress(cfg, "CREDD", creddFlag)
	if err != nil {
		return nil, err
	}
	scheddAddr, err := daemonAddress(cfg, "SCHEDD", scheddFlag)
	if err != nil {
		return nil, err
	}
	if !spool {
		if err := os.MkdirAll("out", 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(scriptPath, processScript, 0o755); err != nil {
			return nil, err
		}
	}
	return &copier{
		credd:    htcondor.NewCedarCredd(creddAddr).WithConfig(cfg),
		schedd:   htcondor.NewSchedd("", scheddAddr).WithConfig(cfg),
		spool:    spool,
		checksum: checksum,
	}, nil
}

// copy stores the tokens with the credd, replacing any earlier ones of the same
// name, and submits a job copying src to dst. srcTok is "" for a public source.
// It returns the job's cluster ID.
func (c *copier) copy(ctx context.Context, src, dst, srcTok, dstTok string, size uint64) (string, error) {
	// The credentials to store, keyed by service name: one per token, or
	// one for both if their claims match. A public source has none.
	creds := map[string]string{}
	names := make([]string, 2) // input and output service names
	for i, tok := range []string{srcTok, dstTok} {
		if tok == "" {
			continue
		}
		claims, err := parseJWT(tok)
		if err != nil {
			return "", fmt.Errorf("%s credential: %w", [...]string{"input", "output"}[i], err)
		}
		names[i] = serviceName(claims)
		creds[names[i]] = tok
	}

	refresh := false
	for name, tok := range creds {
		body, err := credentialJSON(tok)
		if err != nil {
			return "", err
		}
		if err := htcondor.ValidateOAuthCredential(name, body); err != nil {
			return "", err
		}
		if err := c.credd.PutServiceCred(ctx, htcondor.CredTypeOAuth, body, name, "", "", &refresh); err != nil {
			return "", fmt.Errorf("storing credential %s: %w", name, err)
		}
	}

	// Like condor_submit, ask the credd to prepare credentials before submitting;
	// nil requests lets the credd add the local credmon providers itself. This
	// can block ~20s while a local credmon writes a token, covered by ctx.
	authURL, err := c.credd.CheckCreds(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("checking credentials: %w", err)
	}
	if authURL != "" {
		return "", fmt.Errorf("a credential must be granted before submitting; visit: %s", authURL)
	}
	sub := buildSubmitFile(submitParams{
		Src: src, Dst: dst,
		SrcService: names[0], DstService: names[1],
		DiskMB:   requestDiskMB(size),
		Checksum: c.checksum,
		Spool:    c.spool,
	})
	var cluster string
	if c.spool {
		cluster, err = submitSpooled(ctx, c.schedd, sub)
	} else {
		cluster, err = c.schedd.Submit(ctx, sub)
	}
	if err != nil {
		return "", fmt.Errorf("submitting job: %w", err)
	}
	return cluster, nil
}

// submitSpooled submits the way condor_submit -spool does: the job is queued
// held, then the executable is spooled to the schedd (from memory; nothing is
// written locally), which releases it. The object itself is moved by the
// execute node's Pelican plugin, so nothing else is spooled.
func submitSpooled(ctx context.Context, schedd *htcondor.Schedd, sub string) (string, error) {
	cluster, procAds, err := schedd.SubmitRemote(ctx, sub)
	if err != nil {
		return "", err
	}
	files := fstest.MapFS{spoolScriptName: {Data: processScript, Mode: 0o755}}
	if err := schedd.SpoolJobFilesFromFS(ctx, procAds, files); err != nil {
		return "", fmt.Errorf("spooling job files for cluster %d: %w", cluster, err)
	}
	return fmt.Sprint(cluster), nil
}

// daemonAddress returns the address to reach subsys at: flagValue, when
// given, made dialable, otherwise the local daemon's address.
func daemonAddress(cfg *config.Config, subsys, flagValue string) (string, error) {
	if flagValue == "" {
		return localAddress(cfg, subsys)
	}
	return remoteAddress(flagValue)
}

// remoteAddress validates a -credd or -schedd value: a sinful string
// (<host:port?params>, needed to name a daemon behind a shared port), a
// host:port pair, or a bare host, which gets HTCondor's default port 9618.
func remoteAddress(v string) (string, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return "", fmt.Errorf("empty daemon address")
	case strings.HasPrefix(v, "<"):
		if !strings.HasSuffix(v, ">") {
			return "", fmt.Errorf("malformed sinful string %q: missing closing '>'", v)
		}
		return v, nil
	}
	if host, port, err := net.SplitHostPort(v); err == nil {
		if n, perr := strconv.ParseUint(port, 10, 16); host == "" || perr != nil || n == 0 {
			return "", fmt.Errorf("malformed daemon address %q: want host[:port]", v)
		}
		return v, nil
	}
	if strings.ContainsAny(v, "/?@ ") {
		return "", fmt.Errorf("malformed daemon address %q: want host[:port] or <sinful>", v)
	}
	return net.JoinHostPort(strings.Trim(v, "[]"), "9618"), nil
}

func localAddress(cfg *config.Config, subsys string) (string, error) {
	resolve, _, err := htcondor.LocalDaemonAddress(cfg, subsys)
	if err != nil {
		return "", fmt.Errorf("finding local %s: %w", strings.ToLower(subsys), err)
	}
	addr, err := resolve()
	if err != nil {
		return "", fmt.Errorf("finding local %s: %w", strings.ToLower(subsys), err)
	}
	return addr, nil
}
