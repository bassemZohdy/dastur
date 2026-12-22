package studio

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

// A sign-in whose ID token the provider's keys cannot check answers a fixed
// text: the verifier's words, the keys' address and any dial error stay in
// the log (FEAT-029.7).
func TestSignInDoesNotEchoTheVerifierError(t *testing.T) {
	iss, c := newOIDCStudio(t, "DASTUR_STUDIO_AUTH_OIDC_CLIENT_ID="+oidcAudience)
	const verifier, redirect = "a-verifier-of-at-least-forty-three-characters-0123", "http://studio.test/"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	// A first sign-in makes the provider's endpoints known to Studio.
	iss.Grant("warm-up", challenge, redirect, iss.Token("dana", map[string]any{"roles": []any{"author"}, "nonce": "n0"}))
	if s, m, _, raw := c.do("POST", "/v1/auth/token", map[string]any{"code": "warm-up", "codeVerifier": verifier, "redirectUri": redirect, "nonce": "n0"}); s != 200 {
		t.Fatalf("warm-up sign-in: %d %v %s", s, m, raw)
	}
	// The next token is signed with a key the keys document does not have yet,
	// and the keys document is down: Studio cannot check the token.
	iss.Rotate("key-2")
	iss.Grant("code-2", challenge, redirect, iss.Token("dana", map[string]any{"roles": []any{"author"}, "nonce": "n2"}))
	iss.SetDown(true)
	s, m, _, raw := c.do("POST", "/v1/auth/token", map[string]any{"code": "code-2", "codeVerifier": verifier, "redirectUri": redirect, "nonce": "n2"})
	if s != 401 {
		t.Fatalf("sign-in with the keys down: %d %v", s, m)
	}
	if strings.Contains(string(raw), iss.URL) || strings.Contains(string(raw), "status") || strings.Contains(string(raw), "dial") {
		t.Errorf("the answer names the provider's address or the failure: %s", raw)
	}
	if got := m["error"].(map[string]any)["message"]; got != "the identity provider's token was not accepted; start again" {
		t.Errorf("message: %v", got)
	}
}
