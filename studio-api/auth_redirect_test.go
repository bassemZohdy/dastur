package studio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// The token endpoint does not redirect a refresh: a redirect would make the
// client send the refresh token and the client secret to another host
// (FEAT-029.8). The redirect target is a server that counts what reaches it.
func TestTokenRequestDoesNotFollowRedirects(t *testing.T) {
	var reached atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
	}))
	defer target.Close()
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": provider.URL, "authorization_endpoint": provider.URL + "/authorize", "token_endpoint": provider.URL + "/token"})
		case "/token":
			http.Redirect(w, r, target.URL+"/collect", http.StatusTemporaryRedirect)
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	o := &OIDC{Issuer: provider.URL, ClientID: "studio", ClientSecret: "secret"}
	if _, _, err := o.renewAtProvider(context.Background(), "refresh-token"); err == nil {
		t.Fatalf("a redirected token request is not an answer")
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("the redirect was followed %d time(s): the refresh token and the client secret reached another host", n)
	}
}
