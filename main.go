// pelican-cred-fetcher obtains Pelican credentials for two object URLs, stores
// them with the local HTCondor credd, and submits a job that copies the
// object from the first URL to the second.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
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
	var inCred, outCred, sizeStr string
	var checksum, prepareCreds bool
	flag.StringVar(&sizeStr, "size", "", "size of the object to transfer, e.g. 25M or 2G (optional; looked up via Pelican if omitted)")
	flag.StringVar(&inCred, "input-cred", "", "path to a JWT read credential for the input (skips Pelican token acquisition)")
	flag.StringVar(&outCred, "output-cred", "", "path to a JWT write credential for the output (skips Pelican token acquisition)")
	flag.BoolVar(&checksum, "checksum", false, "also write a SHA-256 checksum of the object next to the output as <output>.sha256sum")
	flag.BoolVar(&prepareCreds, "prepare-creds", false, "only run the Pelican token fetches (to cache credentials) and exit; does not stat the source or touch the credd")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [flags] <input-url> <output-url>\n\nURLs must be osdf:// or pelican://<director>/...\n\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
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

	srcTok, err := resolveToken(src, inCred, false)
	if err != nil {
		return fmt.Errorf("input credential: %w", err)
	}
	if sizeStr == "" && !prepareCreds {
		var err error
		if size, err = statSize(src); err != nil {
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

	names := make([]string, 2)
	for i, tok := range []string{srcTok, dstTok} {
		claims, err := parseJWT(tok)
		if err != nil {
			return fmt.Errorf("%s credential: %w", [...]string{"input", "output"}[i], err)
		}
		names[i] = serviceName(claims)
	}

	cfg, err := config.New()
	if err != nil {
		return fmt.Errorf("loading HTCondor configuration: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	creddAddr, err := localAddress(cfg, "CREDD")
	if err != nil {
		return err
	}
	credd := htcondor.NewCedarCredd(creddAddr).WithConfig(cfg)
	refresh := false
	for i, tok := range []string{srcTok, dstTok} {
		if i == 1 && names[1] == names[0] {
			break
		}
		body, err := credentialJSON(tok)
		if err != nil {
			return err
		}
		if err := htcondor.ValidateOAuthCredential(names[i], body); err != nil {
			return err
		}
		if err := credd.PutServiceCred(ctx, htcondor.CredTypeOAuth, body, names[i], "", "", &refresh); err != nil {
			return fmt.Errorf("storing credential %s: %w", names[i], err)
		}
	}

	scheddAddr, err := localAddress(cfg, "SCHEDD")
	if err != nil {
		return err
	}
	if err := os.MkdirAll("out", 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(scriptPath, processScript, 0o755); err != nil {
		return err
	}
	// Like condor_submit, ask the credd to prepare credentials before submitting;
	// nil requests lets the credd add the local credmon providers itself. This
	// can block ~20s while a local credmon writes a token, covered by ctx.
	authURL, err := credd.CheckCreds(ctx, nil)
	if err != nil {
		return fmt.Errorf("checking credentials: %w", err)
	}
	if authURL != "" {
		return fmt.Errorf("a credential must be granted before submitting; visit: %s", authURL)
	}
	sub := buildSubmitFile(submitParams{
		Src: src, Dst: dst,
		SrcService: names[0], DstService: names[1],
		DiskMB:   requestDiskMB(size),
		Checksum: checksum,
	})
	cluster, err := htcondor.NewSchedd("", scheddAddr).WithConfig(cfg).Submit(ctx, sub)
	if err != nil {
		return fmt.Errorf("submitting job: %w", err)
	}
	fmt.Printf("1 job(s) submitted to cluster %s.\n", cluster)
	return nil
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
