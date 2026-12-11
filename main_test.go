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

func TestRemoteAddress(t *testing.T) {
	for in, want := range map[string]string{
		"ap.example.org":             "ap.example.org:9618",
		"ap.example.org:9620":        "ap.example.org:9620",
		" 10.0.0.1 ":                 "10.0.0.1:9618",
		"[::1]:9618":                 "[::1]:9618",
		"::1":                        "[::1]:9618",
		"<ap:9618?sock=schedd>":      "<ap:9618?sock=schedd>",
		"<10.0.0.1:9618?sock=credd>": "<10.0.0.1:9618?sock=credd>",
	} {
		got, err := remoteAddress(in)
		if err != nil || got != want {
			t.Errorf("remoteAddress(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "<ap:9618", ":9618", "ap:", "schedd@ap", "http://ap"} {
		if got, err := remoteAddress(in); err == nil {
			t.Errorf("remoteAddress(%q) = %q; want an error", in, got)
		}
	}
}

func TestSubmitFileSpool(t *testing.T) {
	p := submitParams{Src: "osdf:///a/b", Dst: "osdf:///c/d", SrcService: "pelicanaaa", DstService: "pelicanaaa", DiskMB: 10, Spool: true}
	s := buildSubmitFile(p)
	for _, want := range []string{"executable = process.sh\n", "output = copy-$(ClusterId).$(ProcId).out\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "out/") || strings.Contains(s, "log =") {
		t.Errorf("spooled submit file refers to local paths:\n%s", s)
	}
	if _, err := htcondor.ParseSubmitFile(strings.NewReader(s)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s, "organized_output") {
		t.Errorf("spooled submit file uses organized output:\n%s", s)
	}
}

// Without spooling, each job's stdout, stderr and log go in out/<cluster>/<job id>/.
func TestSubmitFileOrganizedOutput(t *testing.T) {
	s := buildSubmitFile(submitParams{Src: "osdf:///a/b", Dst: "osdf:///c/d", SrcService: "pelicanaaa", DstService: "pelicanaaa", DiskMB: 10, Checksum: true})
	if !strings.Contains(s, "executable = out/process.sh\n") {
		t.Errorf("executable is not out/process.sh:\n%s", s)
	}
	sf, err := htcondor.ParseSubmitFile(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	res, err := sf.Submit(7)
	if err != nil {
		t.Fatal(err)
	}
	ad := res.ProcAds[0]
	str := func(attr string) string {
		v, _ := ad.EvaluateAttrString(attr)
		return v
	}
	iwd := str("Iwd")
	for attr, want := range map[string]string{
		"OutputDirectory":      iwd + "/out/7/7.0",
		"UserLog":              iwd + "/out/7/7.0/copy.log",
		"Out":                  "copy.out", // relative: written under OutputDirectory
		"Err":                  "copy.err",
		"TransferOutputRemaps": "transfer.dat = osdf:///c/d; transfer.dat.sha256sum = osdf:///c/d.sha256sum",
	} {
		if got := str(attr); got != want {
			t.Errorf("%s = %q; want %q", attr, got, want)
		}
	}
}

// A public source has no credential, so only the destination's is used.
func TestSubmitFilePublicSource(t *testing.T) {
	s := buildSubmitFile(submitParams{Src: "osdf:///pub/b", Dst: "osdf:///c/d", DstService: "pelicanbbb", DiskMB: 10})
	if !strings.Contains(s, "use_oauth_services = pelicanbbb\n") {
		t.Errorf("want only the destination service in:\n%s", s)
	}
	sf, err := htcondor.ParseSubmitFile(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sf.OAuthServicesNeeded(), ","); got != "pelicanbbb" {
		t.Errorf("services = %q", got)
	}
}
