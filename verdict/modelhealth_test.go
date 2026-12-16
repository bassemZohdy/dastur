package verdict

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/core/service"
)

func TestModelStateRules(t *testing.T) {
	ok, fail := &probeResult{OK: true}, &probeResult{OK: false}
	// recent has one bit per call, 1 for a failure.
	cases := []struct {
		name string
		m    modelState
		want string
	}{
		{"not bound", modelState{Bound: false, Calls: 10}, stateUnbound},
		{"not bound beats drift", modelState{Bound: false, Calls: 3, Identity: "a", Pinned: "b"}, stateUnbound},
		{"no calls and no probe", modelState{Bound: true}, stateUnknown},
		{"identity differs from the pin", modelState{Bound: true, Calls: 5, window: 5, Identity: "m-2", Pinned: "m-1"}, stateDrifted},
		{"drift beats an open breaker", modelState{Bound: true, Calls: 5, window: 5, Identity: "m-2", Pinned: "m-1", Breaker: "open"}, stateDrifted},
		{"identity equals the pin", modelState{Bound: true, Calls: 5, window: 5, Identity: "m-1", Pinned: "m-1"}, stateHealthy},
		{"no pin, any identity", modelState{Bound: true, Calls: 5, window: 5, Identity: "m-2"}, stateHealthy},
		{"breaker open", modelState{Bound: true, Calls: 5, window: 5, Breaker: "open"}, stateUnreachable},
		{"last probe failed", modelState{Bound: true, Probe: fail}, stateUnreachable},
		{"probe ok, no calls", modelState{Bound: true, Probe: ok}, stateHealthy},
		{"20 percent of 20 is not above", modelState{Bound: true, Calls: 20, window: 20, recent: 0b1111}, stateHealthy},
		{"above 20 percent of 20", modelState{Bound: true, Calls: 20, window: 20, recent: 0b11111}, stateDegraded},
		{"healthy", modelState{Bound: true, Calls: 100, window: 20, Breaker: "closed"}, stateHealthy},
	}
	for _, c := range cases {
		if got := c.m.state(); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestModelObserveKeepsALastTwentyWindow(t *testing.T) {
	h := newModelHealth(0)
	for i := 0; i < 30; i++ {
		h.observe("m", evaluator.Outcome{Cause: "error"})
	}
	for i := 0; i < 20; i++ {
		h.observe("m", evaluator.Outcome{OK: true, Model: "m-1"})
	}
	m := h.snapshot("m")
	m.Bound = true
	if m.Calls != 50 || m.Failures != 30 || m.state() != stateHealthy {
		t.Errorf("old failures must leave the window: %+v %s", m, m.state())
	}
}

// bareRuntime is a runtime that only has a registry of evaluators, as many
// as asked for, and a health record.
func bareRuntime(n int) *Runtime {
	reg := evaluator.NewRegistry()
	for i := 0; i < n; i++ {
		reg.Register(evaluator.Scripted{Name: fmt.Sprintf("model-%03d", i), Type: evaluator.TypeClassifier})
	}
	r := &Runtime{svc: service.New(), health: newModelHealth(0)}
	r.loadOptions.Compile.Evaluators = reg
	reg.OnCall(r.health.observe)
	return r
}

func TestModelReportIsBounded(t *testing.T) {
	r := bareRuntime(200)
	// Ten models are sick, and they are not the first ten by name.
	for i := 150; i < 160; i++ {
		name := fmt.Sprintf("model-%03d", i)
		for j := 0; j < 5; j++ {
			r.health.observe(name, evaluator.Outcome{Cause: "timeout", Open: j == 4})
		}
	}
	out := r.modelReport()
	if len(out) > 2048 {
		t.Fatalf("%d bytes", len(out))
	}
	var rep struct {
		M    []reportEntry `json:"m"`
		More int           `json:"more"`
	}
	if err := json.Unmarshal(out, &rep); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(rep.M) > 20 || len(rep.M) == 0 || len(rep.M)+rep.More != 200 {
		t.Errorf("%d entries and more=%d", len(rep.M), rep.More)
	}
	for i := 0; i < 10; i++ {
		if rep.M[i].S != stateUnreachable {
			t.Errorf("entry %d is %s: unhealthy ones come first", i, rep.M[i].S)
		}
	}
	for _, e := range rep.M[10:] {
		if e.S == stateUnreachable {
			t.Errorf("an unhealthy model after healthy ones: %v", e)
		}
	}

	// Long names cut the report by size and not by count, and "more" is right.
	big := bareRuntime(0)
	reg := big.loadOptions.Compile.Evaluators.(*evaluator.Registry)
	for i := 0; i < 20; i++ {
		reg.Register(evaluator.Scripted{Name: fmt.Sprintf("%02d-%s", i, strings.Repeat("x", 200)), Type: evaluator.TypeClassifier})
	}
	for name := range reg.Names() {
		big.health.observe(name, evaluator.Outcome{OK: true, Model: strings.Repeat("i", 500)})
	}
	out = big.modelReport()
	if err := json.Unmarshal(out, &rep); err != nil || len(out) > 2048 || len(rep.M)+rep.More != 20 {
		t.Errorf("%v %d %d+%d", err, len(out), len(rep.M), rep.More)
	}
	if r := bareRuntime(0); r.modelReport() != nil {
		t.Errorf("a node with no evaluator reports nothing")
	}
}

func TestModelReportIsOneLineOfVisibleASCII(t *testing.T) {
	r := bareRuntime(1)
	reg := r.loadOptions.Compile.Evaluators.(*evaluator.Registry)
	reg.Register(evaluator.Scripted{Name: "bad\r\nname é\"", Type: evaluator.TypeClassifier})
	r.health.observe("bad\r\nname é\"", evaluator.Outcome{OK: true, Model: "id\x00\n"})
	for _, c := range r.modelReport() {
		if c < 0x20 || c > 0x7e {
			t.Fatalf("byte %#x in %q", c, r.modelReport())
		}
	}
}

// A failing model's address, token and error text do not leave the node.
func TestModelReportHasNoSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom password=hunter2 input=PRIVATE-INPUT", http.StatusInternalServerError)
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "evaluators.yaml")
	writeEvaluators(t, file, "evaluators:\n  - {name: risk-engine, type: engine, protocol: http, url: \""+srv.URL+"\"}\n")
	rt, src := startWithEvaluators(t, file)
	src.Set(buildBundle(t, leafPolicy(t, "with-leaf", riskLeaf)))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
		t.Fatalf("sync: %s %v", r, err)
	}
	for i := 0; i < 6; i++ {
		decideOn(t, rt, "with-leaf")
	}
	out := string(rt.modelReport())
	if !strings.Contains(out, `"n":"risk-engine"`) || !strings.Contains(out, `"s":"unreachable"`) {
		t.Fatalf("the failing model must be reported: %s", out)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	for _, secret := range []string{host, "127.0.0.1", "s3cret-token", "token", "hunter2", "PRIVATE-INPUT", "boom", "http", "tool", "search"} {
		if strings.Contains(out, secret) {
			t.Errorf("%q is in the report: %s", secret, out)
		}
	}
	h := rt.describe()
	if h[headerModels] != out {
		t.Errorf("the poll header is the report: %q", h[headerModels])
	}
}

func TestModelHeaderOnlyWhenAnEvaluatorIsDeclared(t *testing.T) {
	if bareRuntime(0).modelReport() != nil {
		t.Errorf("no evaluator, no header")
	}
	file := filepath.Join(t.TempDir(), "evaluators.yaml")
	writeEvaluators(t, file, "evaluators:\n  - {name: risk-engine, type: engine, protocol: http, url: \"http://127.0.0.1:1\"}\n")
	rt2, _ := startWithEvaluators(t, file)
	if rt2.describe()[headerModels] == "" {
		t.Errorf("a declared evaluator is reported")
	}
}

// Health is recorded and reported, and never read by a decision: the same
// bundle and inputs give the same answers with the record on or off.
func TestModelHealthDoesNotChangeDecisions(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The first calls answer, then a run of failures, then answers again.
		n := calls.Add(1)
		if n%7 > 2 {
			http.Error(w, "down", 500)
			return
		}
		fmt.Fprint(w, `{"status":"FIRED","outcome":"DENY","reason":"risky"}`)
	}))
	defer srv.Close()
	run := func(record bool) []string {
		calls.Store(0)
		file := filepath.Join(t.TempDir(), "evaluators.yaml")
		writeEvaluators(t, file, "evaluators:\n  - {name: risk-engine, type: engine, protocol: http, url: \""+srv.URL+"\"}\n")
		rt, src := startWithEvaluators(t, file)
		if !record {
			rt.evalReload.reg.OnCall(nil)
			rt.health = nil
		}
		src.Set(buildBundle(t, leafPolicy(t, "with-leaf", `{kind: evaluator, id: risk, evaluator: risk-engine, type: engine, timeout: 2s, breaker: {failures: 3, cooldown: 3600s}}`)))
		if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
			t.Fatalf("sync: %s %v", r, err)
		}
		var got []string
		for i := 0; i < 12; i++ {
			out := decideOn(t, rt, "with-leaf")
			why, _ := out["trace"].(map[string]any)["indeterminate"].(map[string]any)
			got = append(got, fmt.Sprint(out["outcome"], "|", out["reason"], "|", why["cause"]))
			if record {
				rt.modelReport() // reading it between decisions changes nothing either
			}
		}
		if record && rt.health.snapshot("risk-engine").Calls == 0 {
			t.Errorf("nothing was recorded")
		}
		return got
	}
	on, off := run(true), run(false)
	if strings.Join(on, "\n") != strings.Join(off, "\n") {
		t.Errorf("health changed a decision:\non  %v\noff %v", on, off)
	}
	if !strings.Contains(strings.Join(on, ""), "EVALUATOR") {
		t.Errorf("the scenario must include failures: %v", on)
	}
}

func TestProbeIntervalSetting(t *testing.T) {
	rt, _, _ := start(t)
	if rt.health.probeEvery != 0 {
		t.Errorf("default is on request only: %s", rt.health.probeEvery)
	}
	rt2, _, _ := start(t, "DASTUR_VERDICT_EVALUATORS_PROBE_INTERVAL=45s")
	if rt2.health.probeEvery != 45*time.Second {
		t.Errorf("%s", rt2.health.probeEvery)
	}
}
