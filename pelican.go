package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// fetchToken obtains a JWT for url from the system pelican binary in a single
// invocation. Stdout (the token, kept in memory only) is captured; stderr and
// stdin stay on the terminal so the user can complete any login or password prompt.
func fetchToken(url string, write bool) (string, error) {
	mode := "--read"
	if write {
		mode = "--write"
	}
	fmt.Fprintf(os.Stderr, "Obtaining %s credential for %s (follow any login instructions below)\n", strings.TrimPrefix(mode, "--"), url)

	var out bytes.Buffer
	cmd := exec.Command("pelican", "token", "fetch", mode, url)
	cmd.Stdin = os.Stdin // pelican may prompt (e.g. to decrypt its password file)
	// Pelican refuses to run with a non-terminal stdout unless told otherwise.
	cmd.Env = append(os.Environ(), "PELICAN_SKIP_TERMINAL_CHECK=1")
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("pelican token fetch %s %s: %w", mode, url, err)
	}
	tok := strings.TrimSpace(out.String())
	if tok == "" {
		return "", fmt.Errorf("pelican returned no token for %s", url)
	}
	return tok, nil
}

// statSize returns the size in bytes of a pelican object via `pelican object stat`,
// relying on pelican's own credential management for authentication.
func statSize(url string) (uint64, error) {
	var out, errBuf bytes.Buffer
	cmd := exec.Command("pelican", "object", "stat", "-j", url)
	cmd.Stdin = os.Stdin // may need the terminal to unlock the credential store
	cmd.Stdout = &out
	cmd.Stderr = io.MultiWriter(os.Stderr, &errBuf)
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("pelican object stat %s: %w: %s", url, err, strings.TrimSpace(errBuf.String()))
	}
	var res struct {
		Size         *uint64
		IsCollection bool
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		return 0, fmt.Errorf("parsing pelican object stat output: %w", err)
	}
	if res.IsCollection {
		return 0, fmt.Errorf("%s is a collection, not an object", url)
	}
	if res.Size == nil {
		return 0, fmt.Errorf("pelican object stat reported no size for %s", url)
	}
	return *res.Size, nil
}
