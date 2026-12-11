package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestMapObject(t *testing.T) {
	for _, tc := range []struct {
		srcBase, dstBase, obj string
		wantSrc, wantDst      string
	}{
		{"pelican://fed:8444/ns/in", "pelican://other:8444/out/dir", "/ns/in/a.dat",
			"pelican://fed:8444/ns/in/a.dat", "pelican://other:8444/out/dir/a.dat"},
		// Trailing slashes and deeper objects.
		{"osdf:///ns/in/", "osdf:///out/", "/ns/in/sub/b.dat",
			"osdf:///ns/in/sub/b.dat", "osdf:///out/sub/b.dat"},
		// Names that need escaping in a URL.
		{"osdf:///ns/in", "osdf:///out", "/ns/in/a b%c",
			"osdf:///ns/in/a%20b%25c", "osdf:///out/a%20b%25c"},
		// A whole namespace.
		{"osdf:///", "pelican://other/out", "/ns/x",
			"osdf:///ns/x", "pelican://other/out/ns/x"},
	} {
		src, dst, ok := mapObject(tc.srcBase, tc.dstBase, tc.obj)
		if !ok || src != tc.wantSrc || dst != tc.wantDst {
			t.Errorf("mapObject(%q, %q, %q) = %q, %q, %v; want %q, %q", tc.srcBase, tc.dstBase, tc.obj, src, dst, ok, tc.wantSrc, tc.wantDst)
		}
	}
	for _, obj := range []string{"/ns/in", "/ns/input/a", "/ns/a", "/ns/in/../a"} {
		if src, dst, ok := mapObject("osdf:///ns/in", "osdf:///out", obj); ok {
			t.Errorf("mapObject for %q = %q, %q; want it rejected as not under /ns/in", obj, src, dst)
		}
	}
}

func TestCheckNoOverlap(t *testing.T) {
	for _, dst := range []string{"osdf:///ns/in", "osdf:///ns/in/", "osdf:///ns/in/out"} {
		if err := checkNoOverlap("osdf:///ns/in", dst); err == nil {
			t.Errorf("checkNoOverlap(osdf:///ns/in, %s) = nil; want an error", dst)
		}
	}
	for _, dst := range []string{"osdf:///ns/input", "osdf:///ns", "osdf:///other/in", "pelican://fed/ns/in/out"} {
		if err := checkNoOverlap("osdf:///ns/in", dst); err != nil {
			t.Errorf("checkNoOverlap(osdf:///ns/in, %s) = %v; want nil", dst, err)
		}
	}
}

func TestWithTimeout(t *testing.T) {
	a, b, err := withTimeout(context.Background(), time.Second, func() (string, string, error) { return "src", "dst", nil })
	if a != "src" || b != "dst" || err != nil {
		t.Errorf("finished fetch = %q, %q, %v", a, b, err)
	}

	// A fetch waiting for a login never returns.
	block := make(chan struct{})
	defer close(block)
	hang := func() (string, string, error) { <-block; return "", "", nil }
	start := time.Now()
	_, _, err = withTimeout(context.Background(), 50*time.Millisecond, hang)
	if err == nil || !strings.Contains(err.Error(), "did not finish within 50ms") {
		t.Errorf("hung fetch: err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("withTimeout did not return at its timeout")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err = withTimeout(ctx, time.Minute, hang); err != context.Canceled {
		t.Errorf("cancelled: err = %v; want context.Canceled", err)
	}
}
