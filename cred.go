package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// jwtClaims holds the claims used to name a credential.
type jwtClaims struct {
	Issuer   string
	Scope    string
	Audience []string
}

// parseJWT decodes the payload of a JWT. It performs no signature or expiry validation.
func parseJWT(tok string) (*jwtClaims, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("not a JWT: expected 3 dot-separated parts, got %d", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil, fmt.Errorf("not a JWT: payload is not base64url: %w", err)
	}
	var raw struct {
		Iss   string          `json:"iss"`
		Scope json.RawMessage `json:"scope"`
		Aud   json.RawMessage `json:"aud"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, fmt.Errorf("not a JWT: payload is not JSON: %w", err)
	}
	c := &jwtClaims{Issuer: raw.Iss}
	if len(raw.Scope) > 0 {
		var s string
		var l []string
		switch {
		case json.Unmarshal(raw.Scope, &s) == nil:
			c.Scope = s
		case json.Unmarshal(raw.Scope, &l) == nil:
			c.Scope = strings.Join(l, " ")
		}
	}
	if len(raw.Aud) > 0 {
		var s string
		var l []string
		switch {
		case json.Unmarshal(raw.Aud, &s) == nil:
			c.Audience = []string{s}
		case json.Unmarshal(raw.Aud, &l) == nil:
			c.Audience = l
		}
	}
	return c, nil
}

// serviceName derives the credential name: "pelican" + 12 hex chars of a
// SHA-256 over the normalized issuer, scope and audience. No underscores.
func serviceName(c *jwtClaims) string {
	scopes := strings.Fields(c.Scope)
	sort.Strings(scopes)
	aud := append([]string(nil), c.Audience...)
	sort.Strings(aud)
	h := sha256.New()
	for _, field := range []string{c.Issuer, strings.Join(scopes, " "), strings.Join(aud, " ")} {
		_, _ = fmt.Fprintf(h, "%d:%s;", len(field), field) // hash writes never fail
	}
	return "pelican" + hex.EncodeToString(h.Sum(nil))[:12]
}

// credentialJSON wraps a JWT in the JSON document the credd requires.
func credentialJSON(tok string) ([]byte, error) {
	return json.Marshal(map[string]string{"access_token": tok, "token_type": "bearer"})
}
