package studio

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func pollWith(t *testing.T, c client, env string, headers ...string) (int, string, string) {
	t.Helper()
	s, _, h, _ := c.do("GET", "/v1/bundles/latest?environment="+env, nil, headers...)
	return s, h.Get(HeaderProbe), h.Get("ETag")
}

// FEAT-022.5: the token of a check rides on the answer of the environment
// it was asked for, and on no other.
func TestCheckNowAnswersCarryTheToken(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_ENVIRONMENTS=dev,prod", "DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
	node := client{t: t, h: c.h, token: bundleKey}
	publishExample(t, c, "guardrail-agent-tool.yaml")
	if _, tok, _ := pollWith(t, node, "dev"); tok != "" {
		t.Fatalf("no check yet, and a token came: %q", tok)
	}
	s, m, _, _ := c.do("POST", "/v1/environments/dev/models/check", nil)
	if s != 202 || !validCheckToken(fmt.Sprint(m["token"])) {
		t.Fatalf("check now: %d %v", s, m)
	}
	token := m["token"].(string)
	s, got, etag := pollWith(t, node, "dev")
	if s != 200 || got != token {
		t.Errorf("the bundle answer: %d %q, want %q", s, got, token)
	}
	// Also when the node's bundle is current (304), the common case.
	if s, got, _ := pollWith(t, node, "dev", "If-None-Match", etag); s != 304 || got != token {
		t.Errorf("the 304: %d %q", s, got)
	}
	if _, got, _ := pollWith(t, node, "prod"); got != "" {
		t.Errorf("another environment got the token: %q", got)
	}
	if s, _, _, _ := c.do("POST", "/v1/environments/qa/models/check", nil); s != 404 {
		t.Errorf("an unknown environment: %d", s)
	}
}

func TestCheckNowIsRateLimited(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
		s := &Service{Store: store, Now: func() time.Time { return now }}
		ctx := context.Background()
		first, e := s.CheckModels(ctx, "default")
		if e != nil {
			t.Fatal(e)
		}
		now = now.Add(9 * time.Second)
		if _, e := s.CheckModels(ctx, "default"); e == nil || e.Code != "RATE_LIMITED" || httpStatus[e.Code] != 429 {
			t.Fatalf("a second check within 10 seconds: %v", e)
		}
		if got := s.probeToken(ctx, "default"); got != first.Token {
			t.Errorf("a refused request must not change the token: %q", got)
		}
		now = now.Add(2 * time.Second)
		second, e := s.CheckModels(ctx, "default")
		if e != nil || second.Token == first.Token {
			t.Fatalf("after 10 seconds: %v %+v", e, second)
		}
		now = now.Add(2 * time.Hour)
		if got := s.probeToken(ctx, "default"); got != "" {
			t.Errorf("a token older than an hour is not sent: %q", got)
		}
	})
	// Over HTTP, as a caller sees it.
	_, c := newStudio(t, NewMemoryStore())
	if s, _, _, _ := c.do("POST", "/v1/environments/default/models/check", nil); s != 202 {
		t.Fatal(s)
	}
	s, m, _, _ := c.do("POST", "/v1/environments/default/models/check", nil)
	if s != 429 || code(m) != "RATE_LIMITED" {
		t.Errorf("the second request: %d %v", s, m)
	}
}

func TestCheckNowNeedsPermission(t *testing.T) {
	iss, c := newOIDCStudio(t)
	for role, want := range map[string]int{"viewer": 403, "reviewer": 403, "publisher": 403, "author": 202, "admin": 202} {
		// Each in a fresh Studio: the rate limit is per environment.
		iss2, c2 := newOIDCStudio(t)
		_ = iss
		if s, m, _, _ := c2.as(iss2, "u-"+role, role).do("POST", "/v1/environments/default/models/check", nil); s != want {
			t.Errorf("%s: %d %v, want %d", role, s, m, want)
		}
	}
	if s, _, _, _ := c.do("POST", "/v1/environments/default/models/check", nil); s != 401 {
		t.Errorf("no credentials: %d", s)
	}
}

// A node that never echoes the token (an old Verdict) is no error: the
// models stay unchecked, and a bad echo is dropped.
func TestOldVerdictIgnoresTheHeader(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
	node := client{t: t, h: c.h, token: bundleKey}
	report := func(instance, models string) {
		if s, _, _, _ := node.do("GET", "/v1/bundles/latest", nil, "X-Verdict-Instance", instance, "X-Verdict-Models", models); s != 404 && s != 200 {
			t.Fatalf("the poll: %d", s)
		}
	}
	report("old-1", `{"m":[{"n":"jev","s":"healthy","c":1}]}`)
	_, m, _, _ := c.do("POST", "/v1/environments/default/models/check", nil)
	token := m["token"].(string)
	report("old-1", `{"m":[{"n":"jev","s":"healthy","c":2}]}`)
	report("bad-1", `{"m":[{"n":"jev","s":"healthy"}],"t":"not-a-token"}`)
	report("bad-2", `{"m":[{"n":"jev","s":"healthy"}],"t":"`+strings.Repeat("a", 32)+`"}`) // well formed, but not this check
	list := func() map[string]any {
		s, m, _, _ := c.do("GET", "/v1/environments/default/models", nil)
		if s != 200 {
			t.Fatalf("list: %d %v", s, m)
		}
		return m["models"].([]any)[0].(map[string]any)
	}
	if h := list(); h["checked"] != false || h["checkedAt"] != nil {
		t.Errorf("nobody echoed the token: %v", h)
	}
	report("new-1", `{"m":[{"n":"jev","s":"healthy","p":"ok"}],"t":"`+token+`","more":0}`)
	h := list()
	if h["checked"] != true || h["checkedAt"] == nil || h["checkedNodes"] != float64(1) {
		t.Errorf("a node echoed the token: %v", h)
	}
}
