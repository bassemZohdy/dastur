package core_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/core/model"
	"github.com/bassemZohdy/dastur/evaluators"
)

// jevStandIn is an httptest stand-in for a System One model that records
// what it is sent.
type jevStandIn struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

func newJevStandIn(t *testing.T) *jevStandIn {
	j := &jevStandIn{}
	j.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		json.Unmarshal(raw, &b)
		j.mu.Lock()
		j.bodies = append(j.bodies, b)
		j.mu.Unlock()
		io.WriteString(w, `{"model":"triage-2026-01","answers":{"is-urgent":{"type":"noul","noul":0.95}}}`)
	}))
	t.Cleanup(j.Close)
	return j
}

func (j *jevStandIn) realRegistry(t *testing.T, name string) *evaluator.Registry {
	reg, err := evaluators.Build([]evaluators.Definition{{Name: name, Type: "classifier", Protocol: "systemone", URL: j.URL}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func systemOneLeaf(name, state string) string {
	return modelLeaf(name, "classifier", "\n      params: {state: ["+state+"]}\n      classify:\n        text: message.text\n        labels:\n          - {label: is-urgent, atLeast: 0.8, then: {outcome: DENY, reason: Urgent}}")
}

func urgentDecl(name string) *model.Declaration {
	return &model.Declaration{Name: name, Version: 3, Kind: "system-one", Locality: "internal", PinnedModel: "triage-2026-01",
		Questions: []model.Question{{ID: "is-urgent", Type: "yes-no", Instructions: "Is it urgent?"}}}
}

func traceLeaf(t *testing.T, out core.Output) core.TraceNode {
	t.Helper()
	for _, n := range out.Trace.Evaluated {
		if n.Rule == "risk-check" {
			return n
		}
	}
	t.Fatalf("no leaf in %+v", out.Trace)
	return core.TraceNode{}
}

// The declaration and the named input fields reach the real systemone
// evaluator, which answers the scores, and the trace names the model.
func TestSystemOneLeafEndToEnd(t *testing.T) {
	j := newJevStandIn(t)
	p, issues := core.Compile(leafPolicy(systemOneLeaf("triage", `"ticket", "n"`), "enforce"), cel,
		core.Options{Models: decls(urgentDecl("triage")), Evaluators: j.realRegistry(t, "triage")})
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(map[string]any{"message": map[string]any{"text": "help"}, "ticket": "T-1", "n": 3, "secret": "no"})
	n := traceLeaf(t, out)
	if n.Scores["is-urgent"] != 0.95 || n.Status != "FIRED" {
		t.Fatalf("%+v", n)
	}
	if n.ModelName != "triage" || n.ModelVersion != 3 || n.ModelID != "triage-2026-01" {
		t.Errorf("the trace does not name the model: %+v", n)
	}
	if len(j.bodies) != 1 {
		t.Fatalf("%d calls", len(j.bodies))
	}
	state, _ := j.bodies[0]["state"].(map[string]any)
	if len(state) != 2 || state["ticket"] != "T-1" || state["n"] != float64(3) {
		t.Errorf("state %v", state)
	}
	if j.bodies[0]["model"] != "triage-2026-01" {
		t.Errorf("body %v", j.bodies[0])
	}
}

// A field of params.state that the policy redacts is refused as the text is
// (ADR-032): the leaf is INVALID_INPUT and nothing is sent.
func TestSystemOneStateFieldHonoursRedaction(t *testing.T) {
	for _, redact := range [][]any{{"/input/ticket"}, {"/input/*"}, {"/input/ticket/id"}} {
		j := newJevStandIn(t)
		doc := leafPolicy(systemOneLeaf("triage", `"ticket"`), "enforce")
		doc["log"] = map[string]any{"redact": redact}
		p, issues := core.Compile(doc, cel, core.Options{Models: decls(urgentDecl("triage")), Evaluators: j.realRegistry(t, "triage")})
		if p == nil {
			t.Fatal(issues)
		}
		out := p.Evaluate(map[string]any{"message": map[string]any{"text": "help"}, "ticket": map[string]any{"id": "T-1"}})
		if len(j.bodies) != 0 {
			t.Errorf("%v: sent %v", redact, j.bodies)
		}
		if c := cause(out); c != core.CauseInvalidInput {
			t.Errorf("%v: cause %q", redact, c)
		}
	}
	// a field that is not redacted is sent
	j := newJevStandIn(t)
	doc := leafPolicy(systemOneLeaf("triage", `"ticket"`), "enforce")
	doc["log"] = map[string]any{"redact": []any{"/input/other"}}
	p, _ := core.Compile(doc, cel, core.Options{Models: decls(urgentDecl("triage")), Evaluators: j.realRegistry(t, "triage")})
	p.Evaluate(map[string]any{"message": map[string]any{"text": "help"}, "ticket": "T-1", "other": 1})
	if len(j.bodies) != 1 {
		t.Fatalf("bodies %v", j.bodies)
	}
}

// A classifier that is not a system-one model gets no input, as before,
// and no declaration unless it has one.
func TestOtherClassifierStillGetsNoInput(t *testing.T) {
	s := &spy{}
	p, issues := core.Compile(leafPolicy(classifyLeaf, "enforce"), cel, core.Options{Evaluators: evaluator.NewRegistry(s)})
	if p == nil {
		t.Fatal(issues)
	}
	p.Evaluate(map[string]any{"message": map[string]any{"text": "x"}, "other": 1})
	if len(s.reqs) != 1 || s.reqs[0].Input != nil || s.reqs[0].Declaration != nil {
		t.Fatalf("%+v", s.reqs)
	}
}

// A model that does not declare itself leaves no model in the trace.
func TestTraceWithoutDeclarationHasNoModel(t *testing.T) {
	s := &spy{}
	p, _ := core.Compile(leafPolicy(classifyLeaf, "enforce"), cel, core.Options{Evaluators: evaluator.NewRegistry(s)})
	n := traceLeaf(t, p.Evaluate(map[string]any{"message": map[string]any{"text": "x"}}))
	if n.ModelName != "" || n.ModelVersion != 0 || n.ModelID != "" {
		t.Fatalf("%+v", n)
	}
}

// failing is an evaluator that always fails.
type failing struct{ name string }

func (f failing) Capabilities() evaluator.Capabilities {
	return evaluator.Capabilities{InterfaceVersion: evaluator.InterfaceVersion, Name: f.name, Type: evaluator.TypeClassifier}
}
func (f failing) Evaluate(context.Context, evaluator.Request) (evaluator.Result, error) {
	return evaluator.Result{}, context.DeadlineExceeded
}

// A fallback is checked for the labels of the leaf (MODEL_QUESTION), and a
// fallback that was tried and failed is in the trace.
func TestFallbackLabelCheckAndTried(t *testing.T) {
	leaf := func(label string) string {
		return modelLeaf("triage", "classifier", "\n      onUnavailable: {mode: fallback, fallback: backup}\n      classify:\n        text: message.text\n        labels:\n          - {label: "+label+", atLeast: 0.8, then: {outcome: DENY, reason: Why}}")
	}
	ms := decls(urgentDecl("triage"), urgentDecl("backup"))
	_, issues := compileModel(t, leaf("is-urgent"), "enforce", ms, failing{"triage"}, failing{"backup"})
	if hasCode(issues, "MODEL_QUESTION") {
		t.Fatal(issues)
	}
	// the fallback declares another question
	ms2 := decls(urgentDecl("triage"), &model.Declaration{Name: "backup", Version: 1, Kind: "system-one", Locality: "internal", PinnedModel: "x-1",
		Questions: []model.Question{{ID: "other", Type: "yes-no"}}})
	if _, issues := compileModel(t, leaf("is-urgent"), "enforce", ms2, failing{"triage"}, failing{"backup"}); !hasCode(issues, "MODEL_QUESTION") {
		t.Errorf("the fallback's labels are not checked: %v", issues)
	}
	p, issues := compileModel(t, leaf("is-urgent"), "enforce", ms, failing{"triage"}, failing{"backup"})
	if p == nil {
		t.Fatal(issues)
	}
	n := traceLeaf(t, p.Evaluate(map[string]any{"message": map[string]any{"text": "x"}}))
	if !n.FallbackTried || n.Unavailable {
		t.Errorf("%+v", n)
	}
}

// A call cancelled by its caller does not count against the breaker.
func TestCallerCancelDoesNotOpenTheBreaker(t *testing.T) {
	s := &spy{}
	p, issues := core.Compile(leafPolicy(`      evaluator: risk-engine
      type: classifier
      timeout: 50ms
      breaker: {failures: 1, cooldown: 3600s}
      classify:
        text: message.text
        labels:
          - {label: toxicity, atLeast: 0.8, then: {outcome: DENY, reason: Toxic}}`, "enforce"), cel, core.Options{Evaluators: evaluator.NewRegistry(&blocker{spy: s})})
	if p == nil {
		t.Fatal(issues)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.EvaluateContext(ctx, map[string]any{"message": map[string]any{"text": "x"}})
	out := p.Evaluate(map[string]any{"message": map[string]any{"text": "x"}})
	if c := cause(out); c == core.CauseEvaluatorUnavailable {
		t.Fatalf("the breaker opened on a cancelled call: %+v", out.Trace)
	}
}

type blocker struct{ *spy }

func (b *blocker) Evaluate(ctx context.Context, r evaluator.Request) (evaluator.Result, error) {
	if err := ctx.Err(); err != nil {
		return evaluator.Result{}, err
	}
	return b.spy.Evaluate(ctx, r)
}
