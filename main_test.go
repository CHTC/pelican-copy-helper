package main

import (
	"encoding/base64"
	"regexp"
	"strings"
	"testing"

	htcondor "github.com/htcondor/golang-htcondor"
)

func jwt(payload string) string {
	e := base64.RawURLEncoding.EncodeToString
	return e([]byte(`{"alg":"none"}`)) + "." + e([]byte(payload)) + ".sig"
}

func TestServiceName(t *testing.T) {
	a, _ := parseJWT(jwt(`{"iss":"https://i","scope":"storage.read:/a storage.read:/b","aud":["x","y"]}`))
	b, _ := parseJWT(jwt(`{"iss":"https://i","scope":"storage.read:/b storage.read:/a","aud":["y","x"]}`))
	c, _ := parseJWT(jwt(`{"iss":"https://i","scope":"storage.modify:/a","aud":"x"}`))
	na, nb, nc := serviceName(a), serviceName(b), serviceName(c)
	if na != nb {
		t.Errorf("normalization: %s != %s", na, nb)
	}
	if na == nc {
		t.Error("different claims collided")
	}
	if !regexp.MustCompile(`^pelican[0-9a-f]{12}$`).MatchString(na) {
		t.Errorf("bad format %q", na)
	}
}

func TestParseJWTErrors(t *testing.T) {
	for _, s := range []string{"", "a.b", "a.!!.c", "a." + base64.RawURLEncoding.EncodeToString([]byte("x")) + ".c"} {
		if _, err := parseJWT(s); err == nil {
			t.Errorf("expected error for %q", s)
		}
	}
}

func TestSize(t *testing.T) {
	n, err := parseSize("2G")
	if err != nil || n != 2<<30 {
		t.Fatal(n, err)
	}
	if n, _ := parseSize("25MB"); n != 25<<20 {
		t.Fatal(n)
	}
	if _, err := parseSize("abc"); err == nil {
		t.Fatal("expected error")
	}
	if got := requestDiskMB(100 << 20); got != 125 {
		t.Fatal(got)
	}
	if got := requestDiskMB(1); got != 1 {
		t.Fatal(got)
	}
}

func TestSubmitFile(t *testing.T) {
	s := buildSubmitFile(submitParams{Src: "osdf:///a/b", Dst: "osdf:///c/d", SrcService: "pelicanaaa", DstService: "pelicanaaa", DiskMB: 10, Checksum: false})
	if !strings.Contains(s, "use_oauth_services = pelicanaaa\n") || strings.Count(s, "queue") != 1 {
		t.Error(s)
	}
	s = buildSubmitFile(submitParams{Src: "osdf:///a/b", Dst: "osdf:///c/d", SrcService: "pelicanaaa", DstService: "pelicanbbb", DiskMB: 10, Checksum: false})
	if !strings.Contains(s, "pelicanaaa, pelicanbbb") || !strings.Contains(s, "request_disk = 10MB") {
		t.Error(s)
	}
}

func TestSubmitFileParses(t *testing.T) {
	s := buildSubmitFile(submitParams{Src: "osdf:///a/b", Dst: "osdf:///c/d", SrcService: "pelicanaaa", DstService: "pelicanbbb", DiskMB: 10, Checksum: false})
	sf, err := htcondor.ParseSubmitFile(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sf.OAuthServicesNeeded(), ","); got != "pelicanaaa,pelicanbbb" {
		t.Errorf("services = %q", got)
	}
}

func TestSubmitFileChecksum(t *testing.T) {
	s := buildSubmitFile(submitParams{Src: "osdf:///a/b", Dst: "osdf:///c/d", SrcService: "pelicanaaa", DstService: "pelicanaaa", DiskMB: 10, Checksum: true})
	for _, want := range []string{
		`arguments = "--checksum"`,
		"transfer_output_files = transfer.dat, transfer.dat.sha256sum\n",
		"transfer.dat.sha256sum = $(dst).sha256sum",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if _, err := htcondor.ParseSubmitFile(strings.NewReader(s)); err != nil {
		t.Fatal(err)
	}
	s = buildSubmitFile(submitParams{Src: "osdf:///a/b", Dst: "osdf:///c/d", SrcService: "pelicanaaa", DstService: "pelicanaaa", DiskMB: 10, Checksum: false})
	if strings.Contains(s, "checksum") || strings.Contains(s, "arguments") {
		t.Error(s)
	}
}
