package main

import (
	"encoding/base64"
	htcondor "github.com/htcondor/golang-htcondor"
	"regexp"
	"strings"
	"testing"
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
	s := buildSubmitFile("osdf:///a/b", "osdf:///c/d", "pelicanaaa", "pelicanaaa", 10)
	if !strings.Contains(s, "use_oauth_services = pelicanaaa\n") || strings.Count(s, "queue") != 1 {
		t.Error(s)
	}
	s = buildSubmitFile("osdf:///a/b", "osdf:///c/d", "pelicanaaa", "pelicanbbb", 10)
	if !strings.Contains(s, "pelicanaaa, pelicanbbb") || !strings.Contains(s, "request_disk = 10MB") {
		t.Error(s)
	}
}

func TestSubmitFileParses(t *testing.T) {
	s := buildSubmitFile("osdf:///a/b", "osdf:///c/d", "pelicanaaa", "pelicanbbb", 10)
	sf, err := htcondor.ParseSubmitFile(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sf.OAuthServicesNeeded(), ","); got != "pelicanaaa,pelicanbbb" {
		t.Errorf("services = %q", got)
	}
}
