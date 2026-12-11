package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pelicanplatform/pelican/client"
	"github.com/pelicanplatform/pelican/config"
)

var clientInitialized bool

func initPelican() error {
	if clientInitialized {
		return nil
	}
	if err := config.InitClient(); err != nil {
		return fmt.Errorf("initializing pelican client: %w", err)
	}
	clientInitialized = true
	return nil
}

// fetchToken obtains a JWT for url using the Pelican client library. The token
// is kept in memory only; any login instructions are shown on the terminal.
//
// A read from a namespace the director reports as public (one that does not
// require a token) needs no credential: fetchToken then returns "" without
// trying to obtain one, since a public namespace may have no issuer to ask.
// Writes always get a token.
func fetchToken(rawURL string, write bool) (string, error) {
	mode, oper, method := "read", config.TokenRead, http.MethodGet
	if write {
		// The output token also needs read access: before uploading, the
		// Pelican transfer plugin checks whether the object exists, and if
		// that check is refused it discards the token and fails the upload.
		mode, oper, method = "write", config.TokenWrite|config.TokenRead, http.MethodPut
	}

	if err := initPelican(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pUrl, err := client.ParseRemoteAsPUrl(ctx, rawURL)
	if err != nil {
		return "", fmt.Errorf("parsing pelican URL %s: %w", rawURL, err)
	}
	dirResp, err := client.GetDirectorInfoForPath(ctx, pUrl, method, "")
	if err != nil {
		return "", fmt.Errorf("getting director info for %s: %w", rawURL, err)
	}
	if !write && !dirResp.XPelNsHdr.RequireToken {
		fmt.Fprintf(os.Stderr, "%s is in a public namespace; no read credential needed\n", rawURL)
		return "", nil
	}
	fmt.Fprintf(os.Stderr, "Obtaining %s credential for %s (follow any login instructions below)\n", mode, rawURL)
	// The generator checks the on-disk token cache first, then runs an OAuth2
	// flow against the issuer (acquisition enabled) if needed. This is not bound
	// by ctx, so the short timeout above doesn't cut off interactive login.
	tok, err := client.NewTokenGenerator(pUrl, &dirResp, oper, true).Get()
	if err != nil {
		return "", fmt.Errorf("fetching %s token for %s: %w", mode, rawURL, err)
	}
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", fmt.Errorf("pelican returned no token for %s", rawURL)
	}
	return tok, nil
}

// statSize returns the size in bytes of a pelican object. It authenticates
// with tok if given, and otherwise with Pelican's own credential management,
// which may start a login only if interactive is set.
func statSize(rawURL, tok string, interactive bool) (uint64, error) {
	if err := initPelican(); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var opts []client.TransferOption
	if tok != "" {
		opts = append(opts, client.WithToken(tok))
	}
	if !interactive {
		opts = append(opts, client.WithAcquireToken(false))
	}
	info, err := client.DoStat(ctx, rawURL, opts...)
	if err != nil {
		return 0, fmt.Errorf("stat %s: %w", rawURL, err)
	}
	if info.IsCollection {
		return 0, fmt.Errorf("%s is a collection, not an object", rawURL)
	}
	if info.Size < 0 {
		return 0, fmt.Errorf("pelican reported no size for %s", rawURL)
	}
	return uint64(info.Size), nil
}
