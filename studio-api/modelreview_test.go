package studio

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// guardStore fails the test when the fleet is read or written while an
// Update or View callback is running: a second connection of a pool of one
// would wait for the first for ever, and a dry run must not write.
type guardStore struct {
	Store
	t      *testing.T
	active atomic.Int32
}

func (g *guardStore) enter(fn func(Tx) error) func(Tx) error {
	return func(tx Tx) error {
		g.active.Add(1)
		defer g.active.Add(-1)
		return fn(tx)
	}
}

func (g *guardStore) Update(ctx context.Context, fn func(Tx) error) error {
	return g.Store.Update(ctx, g.enter(fn))
}

func (g *guardStore) View(ctx context.Context, fn func(Tx) error) error {
	return g.Store.View(ctx, g.enter(fn))
}

func (g *guardStore) Runtimes(ctx context.Context) ([]RuntimeStatus, error) {
	if g.active.Load() > 0 {
		g.t.Error("Runtimes was called inside a transaction")
	}
	return g.Store.Runtimes(ctx)
}

func (g *guardStore) ForgetRuntimes(ctx context.Context, before time.Time) error {
	if g.active.Load() > 0 {
		g.t.Error("ForgetRuntimes was called inside a transaction")
	}
	return g.Store.ForgetRuntimes(ctx, before)
}

func TestModelCheckNeverTouchesTheFleetInsideATransaction(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, checkEnvs)
		g := &guardStore{Store: rt.svc.Store, t: t}
		rt.svc.Store = g
		modelOf(t, c)
		nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelUnbound))
		nodeSays(t, rt, "node-3", "staging", rep("scripted-classifier", ModelHealthy))
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 || len(modelWarningsOf(m)) != 1 {
			t.Fatalf("publish: %d %v", s, m)
		}
		if s, _, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"}); s != 200 {
			t.Fatalf("promote: %d %s", s, raw)
		}
		if s, _, _, raw := c.do("GET", "/v1/environments/dev/models", nil); s != 200 {
			t.Fatalf("models: %d %s", s, raw)
		}
	})
}

func TestModelHealthResponsesAreBounded(t *testing.T) {
	rt, c := newStudio(t, NewMemoryStore(), checkEnvs)
	for n := 0; n < 50; n++ {
		var ms []ModelReport
		for i := 0; i < 20; i++ {
			state := ModelHealthy
			if n == 49 && i < 3 {
				state = ModelUnreachable // sorts last by name, listed first when sick
			}
			ms = append(ms, rep(fmt.Sprintf("m-%02d-%02d", n, i), state))
		}
		nodeSays(t, rt, fmt.Sprintf("node-%d", n), "dev", ms...)
	}
	s, m, _, raw := c.do("GET", "/v1/environments/dev/models", nil)
	list, _ := m["models"].([]any)
	if s != 200 || len(list) != 500 || m["truncated"] != float64(500) {
		t.Fatalf("a thousand names: %d, %d entries, truncated %v (%.200s)", s, len(list), m["truncated"], raw)
	}
	for i := 0; i < 3; i++ {
		if list[i].(map[string]any)["state"] != "unreachable" {
			t.Errorf("unhealthy first: entry %d is %v", i, list[i])
		}
	}
	if s, m, _, _ := c.do("GET", "/v1/environments/staging/models", nil); s != 200 || m["truncated"] != float64(0) {
		t.Errorf("an empty environment: %d %v", s, m)
	}
}

func TestCheckNowIsAudited(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), checkEnvs)
	s, m, _, _ := c.do("POST", "/v1/environments/dev/models/check", nil)
	if s != 202 {
		t.Fatalf("check: %d", s)
	}
	tok := fmt.Sprint(m["token"])
	_, a, _, raw := c.do("GET", "/v1/audit", nil)
	if !strings.Contains(string(raw), `"model.check"`) || !strings.Contains(string(raw), tok[:8]) || strings.Contains(string(raw), tok) {
		t.Fatalf("an audit entry with the environment and the first 8 characters only: %v %s", a, raw)
	}
	for _, e := range a["entries"].([]any) {
		e := e.(map[string]any)
		if e["action"] == "model.check" {
			d := e["details"].(map[string]any)
			if d["environment"] != "dev" || d["token"] != tok[:8] || e["actor"] == "" {
				t.Errorf("entry: %v", e)
			}
			return
		}
	}
	t.Error("no model.check entry")
}
