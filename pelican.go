package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// fetchToken obtains a JWT for url from the system pelican binary. The first
// invocation streams to the terminal so the user can complete any device login;
// the second captures the cached token from stdout (kept in memory only).
func fetchToken(url string, write bool) (string, error) {
	mode := "--read"
	if write {
		mode = "--write"
	}
	fmt.Fprintf(os.Stderr, "Obtaining %s credential for %s (follow any login instructions below)\n", strings.TrimPrefix(mode, "--"), url)

	first := exec.Command("pelican", "token", "fetch", mode, url)
	first.Stdin = nil // /dev/null, as in the scratch script
	first.Stdout = os.Stdout
	first.Stderr = os.Stderr
	if err := first.Run(); err != nil {
		return "", fmt.Errorf("pelican token fetch %s %s: %w", mode, url, err)
	}

	var out, errBuf bytes.Buffer
	second := exec.Command("pelican", "token", "fetch", mode, url)
	second.Stdout = &out
	second.Stderr = &errBuf
	if err := second.Run(); err != nil {
		return "", fmt.Errorf("pelican token fetch %s %s: %w: %s", mode, url, err, strings.TrimSpace(errBuf.String()))
	}
	tok := strings.TrimSpace(out.String())
	if tok == "" {
		return "", fmt.Errorf("pelican returned no token for %s", url)
	}
	return tok, nil
}
