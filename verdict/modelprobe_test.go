package verdict

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// probed is a classifier with a Probe.
type probed struct {
	evaluator.Scripted
	n     *atomic.Int32
	probe func(ctx context.Context) error
}

func (p probed) Probe(ctx context.Context) error {
	p.n.Add(1)
	return p.probe(ctx)
}

func probeRuntime(probe func(context.Context) error) (*Runtime, *atomic.Int32) {
	r := bareRuntime(0)
	n := &atomic.Int32{}
	reg := r.loadOptions.Compile.Evaluators.(*evaluator.Registry)
	reg.Register(probed{Scripted: evaluator.Scripted{Name: "jev", Type: evaluator.TypeClassifier}, n: n, probe: probe})
	reg.Register(evaluator.Scripted{Name: "plain", Type: evaluator.TypeClassifier}) // no Probe
	r.now = time.Now
	return r, n
}

func idle(t *testing.T, r *Runtime) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		r.health.mu.Lock()
		busy := r.health.probing
		r.health.mu.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the probe round does not end")
		}
		time.Sleep(time.Millisecond)
	}
}

func reportOf(t *testing.T, r *Runtime) (tok string, p map[string]string) {
	t.Helper()
	var rep struct {
		M []struct{ N, P string }
		T string
	}
	if err := json.Unmarshal(r.modelReport(), &rep); err != nil {
		t.Fatal(err)
	}
	p = map[string]string{}
	for _, m := range rep.M {
		p[m.N] = m.P
	}
	return rep.T, p
}

const tokA, tokB = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"

func TestProbeRunsOncePerToken(t *testing.T) {
	r, n := probeRuntime(func(context.Context) error { return nil })
	r.noteProbe(tokA)
	idle(t, r)
	r.noteProbe(tokA)
	r.noteProbe("")
	idle(t, r)
	if n.Load() != 1 {
		t.Fatalf("the same token probed %d times", n.Load())
	}
	tok, p := reportOf(t, r)
	if tok != tokA || p["jev"] != "ok" || p["plain"] != "none" {
		t.Errorf("echo %q, probes %v", tok, p)
	}
	r.noteProbe(tokB)
	idle(t, r)
	if n.Load() != 2 {
		t.Errorf("a new token probes again: %d", n.Load())
	}
	r.noteProbe("not hex!") // hostile or malformed: ignored
	idle(t, r)
	if n.Load() != 2 {
		t.Errorf("a malformed token probed: %d", n.Load())
	}
}

func TestProbeTimeoutIsUnreachable(t *testing.T) {
	old := probeTimeout
	probeTimeout = 50 * time.Millisecond
	defer func() { probeTimeout = old }()
	r, _ := probeRuntime(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	r.noteProbe(tokA)
	idle(t, r)
	tok, p := reportOf(t, r)
	if tok != tokA || p["jev"] != "fail" {
		t.Errorf("echo %q, probes %v", tok, p)
	}
	m := r.health.snapshot("jev")
	m.Bound = true
	if m.state() != stateUnreachable {
		t.Errorf("a probe that timed out: %s", m.state())
	}
}

func TestProbeNeverBlocksThePoll(t *testing.T) {
	release := make(chan struct{})
	r, n := probeRuntime(func(ctx context.Context) error { <-release; return nil })
	start := time.Now()
	r.noteProbe(tokA)
	r.noteProbe(tokB) // a round is running: picked up by a later poll
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("noteProbe waited for the round")
	}
	// Reporting and deciding go on while the probe hangs.
	if r.modelReport() == nil {
		t.Error("no report while probing")
	}
	close(release)
	idle(t, r)
	if n.Load() != 1 {
		t.Errorf("one round at a time: %d probes", n.Load())
	}
	r.noteProbe(tokB) // the next poll carries it again
	idle(t, r)
	if tok, _ := reportOf(t, r); tok != tokB || n.Load() != 2 {
		t.Errorf("echo %q after %d probes", tok, n.Load())
	}
}

func TestProbeInterval(t *testing.T) {
	r, n := probeRuntime(func(context.Context) error { return nil })
	r.health.probeEvery = time.Hour
	now := time.Now()
	r.now = func() time.Time { return now }
	r.noteProbe("")
	idle(t, r)
	r.noteProbe("")
	idle(t, r)
	if n.Load() != 1 {
		t.Fatalf("within the interval: %d", n.Load())
	}
	now = now.Add(2 * time.Hour)
	r.noteProbe("")
	idle(t, r)
	if n.Load() != 2 {
		t.Errorf("after the interval: %d", n.Load())
	}
	if tok, _ := reportOf(t, r); tok != "" {
		t.Errorf("a periodic probe echoes no token: %q", tok)
	}
}
