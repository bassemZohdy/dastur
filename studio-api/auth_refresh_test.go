package studio

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core/authn/authntest"
	"github.com/bassemZohdy/dastur/spec"
)

// newRefreshStudio runs a Studio in mode oidc with a client id, so that
// the UI can sign in and renew its session.
func newRefreshStudio(t *testing.T, env ...string) (*authntest.Issuer, client) {
	t.Helper()
	return newOIDCStudio(t, append([]string{"DASTUR_STUDIO_AUTH_OIDC_CLIENT_ID=" + oidcAudience}, env...)...)
}

// refreshWith asks Studio to renew a session. bearer, when not empty, is
// the token the UI still holds.
func refreshWith(c client, refresh, bearer string) (int, map[string]any, []byte) {
	c.token = bearer
	s, m, _, raw := c.do("POST", "/v1/auth/refresh", map[string]any{"refreshToken": refresh})
	return s, m, raw
}

// The sign-in answers the refresh token the provider issued, so that the
// browser can keep the session.
func TestSignInReturnsTheRefreshToken(t *testing.T) {
	iss, c := newRefreshStudio(t)
	const verifier, redirect = "a-verifier-of-at-least-forty-three-characters-0123", "http://studio.test/"
	challenge := challengeOf(verifier)
	iss.Grant("code-r", challenge, redirect, iss.Token("dana", map[string]any{"roles": []any{"author"}, "nonce": "n-r"}))
	iss.WithRefreshToken("code-r", "refresh-first")
	s, m, _, raw := c.do("POST", "/v1/auth/token", map[string]any{"code": "code-r", "codeVerifier": verifier, "redirectUri": redirect, "nonce": "n-r"})
	if s != 200 || m["refreshToken"] != "refresh-first" {
		t.Fatalf("redeem answers the refresh token: %d %v", s, m)
	}
	conforms(t, "session", api+"Session", raw)
}

// A refresh answers a session like a sign-in does: the new ID token, its
// expiry, who the user is, and the refresh token that was sent.
func TestRefreshRenewsTheSession(t *testing.T) {
	iss, c := newRefreshStudio(t)
	iss.AllowRefresh("refresh-1", iss.Token("dana", map[string]any{"roles": []any{"author"}}), "")
	s, m, raw := refreshWith(c, "refresh-1", "")
	if s != 200 || m["token"] == nil || m["expiresAt"] == nil || m["actor"] != "dana" || fmt.Sprint(m["permissions"]) != "[read write]" || m["refreshToken"] != "refresh-1" {
		t.Fatalf("refresh: %d %v", s, m)
	}
	conforms(t, "session", api+"Session", raw)
	c.token = m["token"].(string)
	if s, _, _, _ := c.do("GET", "/v1/policies", nil); s != 200 {
		t.Errorf("the renewed token opens the API: %d", s)
	}
}

// A provider that rotates refresh tokens: the new one comes back, and the
// old one is refused from then on.
func TestRefreshRotatesTheRefreshToken(t *testing.T) {
	iss, c := newRefreshStudio(t)
	iss.AllowRefresh("refresh-2", iss.Token("dana", map[string]any{"roles": []any{"author"}}), "refresh-3")
	if s, m, _ := refreshWith(c, "refresh-2", ""); s != 200 || m["refreshToken"] != "refresh-3" {
		t.Fatalf("rotated refresh token comes back: %d %v", s, m)
	}
	if s, m, _ := refreshWith(c, "refresh-2", ""); s != 401 || code(m) != "UNAUTHENTICATED" {
		t.Errorf("the rotated-away refresh token is refused: %d %v", s, m)
	}
	if s, m, _ := refreshWith(c, "refresh-3", ""); s != 200 {
		t.Errorf("the new refresh token renews: %d %v", s, m)
	}
}

// A refused refresh token is a 401 with a plain message. The provider's
// own words do not reach the client.
func TestRefreshRefusedIsUnauthenticated(t *testing.T) {
	_, c := newRefreshStudio(t)
	s, m, raw := refreshWith(c, "never-issued", "")
	msg, _ := m["error"].(map[string]any)["message"].(string)
	if s != 401 || code(m) != "UNAUTHENTICATED" || msg != "the session could not be renewed; sign in again" {
		t.Errorf("refused refresh token: %d %v", s, m)
	}
	if strings.Contains(string(raw), "invalid_grant") {
		t.Errorf("the provider's error reached the client: %s", raw)
	}
	conforms(t, "401", spec.ErrorSchema, raw)
}

// A provider that answers a refresh without an ID token leaves the user
// signed out, with the same plain message.
func TestRefreshWithoutIDTokenIsUnauthenticated(t *testing.T) {
	iss, c := newRefreshStudio(t)
	iss.AllowRefresh("refresh-4", "", "")
	if s, m, _ := refreshWith(c, "refresh-4", ""); s != 401 || code(m) != "UNAUTHENTICATED" {
		t.Errorf("no ID token in the answer: %d %v", s, m)
	}
}

// The renewed ID token is verified as at sign-in: a token of another
// audience or an expired one is refused.
func TestRefreshVerifiesTheNewIDToken(t *testing.T) {
	iss, c := newRefreshStudio(t)
	iss.AllowRefresh("refresh-5", iss.Token("dana", map[string]any{"aud": "another-app"}), "")
	iss.AllowRefresh("refresh-6", iss.Token("dana", map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}), "")
	for _, refresh := range []string{"refresh-5", "refresh-6"} {
		if s, m, _ := refreshWith(c, refresh, ""); s != 401 || code(m) != "UNAUTHENTICATED" {
			t.Errorf("%s: a renewed token that does not verify is refused: %d %v", refresh, s, m)
		}
	}
}

// OIDC Core 12.2: a renewed token names the same subject as the session
// it renews. Another subject is refused while the bearer is valid.
func TestRefreshOfAnotherSubjectIsRefused(t *testing.T) {
	iss, c := newRefreshStudio(t)
	iss.AllowRefresh("refresh-7", iss.Token("sam", map[string]any{"roles": []any{"publisher"}}), "")
	bearer := iss.Token("dana", map[string]any{"roles": []any{"author"}})
	if s, m, _ := refreshWith(c, "refresh-7", bearer); s != 401 || code(m) != "UNAUTHENTICATED" {
		t.Errorf("another subject with a valid bearer: %d %v", s, m)
	}
}

// The same subject passes, and so does a refresh whose bearer has
// expired: there is no session left to compare with.
func TestRefreshKeepsTheSubject(t *testing.T) {
	iss, c := newRefreshStudio(t)
	iss.AllowRefresh("refresh-8", iss.Token("dana", map[string]any{"roles": []any{"author"}}), "")
	bearer := iss.Token("dana", map[string]any{"roles": []any{"author"}})
	if s, m, _ := refreshWith(c, "refresh-8", bearer); s != 200 {
		t.Errorf("the same subject: %d %v", s, m)
	}
	iss.AllowRefresh("refresh-9", iss.Token("sam", map[string]any{"roles": []any{"publisher"}}), "")
	expired := iss.Token("dana", map[string]any{"exp": time.Now().Add(-time.Hour).Unix()})
	if s, m, _ := refreshWith(c, "refresh-9", expired); s != 200 {
		t.Errorf("an expired bearer does not block the renewal: %d %v", s, m)
	}
}

// Without a client id, or outside mode oidc, the endpoint is disabled as
// the code exchange is.
func TestRefreshIsDisabledWithoutOIDCClient(t *testing.T) {
	_, c := newOIDCStudio(t)
	if s, m, _ := refreshWith(c, "refresh-x", ""); s != 404 || code(m) != "ENDPOINT_DISABLED" {
		t.Errorf("oidc without a client id: %d %v", s, m)
	}
	_, token := newStudio(t, NewMemoryStore())
	if s, m, _ := refreshWith(token, "refresh-x", ""); s != 404 || code(m) != "ENDPOINT_DISABLED" {
		t.Errorf("mode token: %d %v", s, m)
	}
}

// Without a refresh token there is nothing to renew.
func TestRefreshNeedsARefreshToken(t *testing.T) {
	_, c := newRefreshStudio(t)
	c.token = ""
	if s, m, _, _ := c.do("POST", "/v1/auth/refresh", map[string]any{}); s != 400 || code(m) != "MALFORMED_REQUEST" {
		t.Errorf("no refresh token: %d %v", s, m)
	}
}

// challengeOf is the S256 PKCE challenge of a verifier.
func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
