package core_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/evaluator"
)

// fake is an evaluator whose behaviour a test sets while it runs.
type fake struct {
	typ   string
	calls atomic.Int64
	do    atomic.Value // func(context.Context) (evaluator.Result, error)
}

func (f *fake) Capabilities() evaluator.Capabilities {
	return evaluator.Capabilities{InterfaceVersion: evaluator.InterfaceVersion, Name: "risk-engine", Type: f.typ}
}

func (f *fake) Evaluate(ctx context.Context, _ evaluator.Request) (evaluator.Result, error) {
	f.calls.Add(1)
	return f.do.Load().(func(context.Context) (evaluator.Result, error))(ctx)
}

func (f *fake) set(do func(context.Context) (evaluator.Result, error)) { f.do.Store(do) }

func deny(context.Context) (evaluator.Result, error) {
	return evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "Too risky"}, nil
}

func broken(context.Context) (evaluator.Result, error) {
	return evaluator.Result{}, errors.New("connection refused")
}

// leafPolicy is a policy with one leaf, whose fields the test sets.
func leafPolicy(leaf, mode string) map[string]any {
	doc, err := core.ParseDocument("leaf.yaml", []byte(`
id: leaf-test
scope: {kind: agent-action}
inputSchema: {type: object}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - kind: evaluator
      id: risk-check
`+leaf+`
default: {outcome: ALLOW}
onIndeterminate: fail-closed
mode: `+mode+"\n"))
	if err != nil {
		panic(err)
	}
	return doc
}

const engineLeaf = `      evaluator: risk-engine
      type: engine
      timeout: 50ms
      breaker: {failures: 2, cooldown: 100ms}`

func compileLeaf(t *testing.T, leaf, mode string, reg evaluator.Resolver) (*core.Policy, core.Issues) {
	t.Helper()
	return core.Compile(leafPolicy(leaf, mode), cel, core.Options{Evaluators: reg})
}

func cause(out core.Output) string {
	if out.Trace.Indeterminate == nil {
		return ""
	}
	return out.Trace.Indeterminate.Cause
}

func TestLeafIsAskedAndNamedInTheTrace(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	f.set(deny)
	p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(f))
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(map[string]any{})
	if out.Outcome != "DENY" || out.Reason != "Too risky" {
		t.Fatalf("got %+v", out)
	}
	n := out.Trace.Evaluated[0]
	if n.Rule != "risk-check" || n.Evaluator != "risk-engine" || n.EvaluatorType != "engine" {
		t.Errorf("trace node %+v", n)
	}
	if leaves := p.Leaves(); len(leaves) != 1 || leaves[0].Evaluator != "risk-engine" {
		t.Errorf("leaves %+v", leaves)
	}
}

// After the stated number of failures the leaf is not called until the
// cooldown is over; then one call is tried, and a success closes the circuit.
func TestCircuitBreaker(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	f.set(broken)
	p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(f))
	if p == nil {
		t.Fatal(issues)
	}
	for i := 0; i < 2; i++ {
		out := p.Evaluate(map[string]any{})
		if cause(out) != core.CauseEvaluatorError || out.Outcome != "DENY" {
			t.Fatalf("call %d: %+v", i, out)
		}
	}
	for i := 0; i < 3; i++ {
		if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorUnavailable {
			t.Fatalf("open circuit: %+v", out)
		}
	}
	if n := f.calls.Load(); n != 2 {
		t.Fatalf("the evaluator was called %d times with an open circuit, want 2", n)
	}

	time.Sleep(120 * time.Millisecond)
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorError { // the trial fails
		t.Fatalf("trial: %+v", out)
	}
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorUnavailable {
		t.Fatalf("after a failed trial: %+v", out)
	}
	if n := f.calls.Load(); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}

	time.Sleep(120 * time.Millisecond)
	f.set(deny)
	for i := 0; i < 3; i++ {
		if out := p.Evaluate(map[string]any{}); out.Status != "FIRED" || out.Reason != "Too risky" {
			t.Fatalf("closed again: %+v", out)
		}
	}
}

func TestLeafTimeoutPanicAndCancel(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	p, issues := compileLeaf(t, strings.Replace(engineLeaf, "failures: 2", "failures: 100", 1), "enforce", evaluator.NewRegistry(f))
	if p == nil {
		t.Fatal(issues)
	}

	f.set(func(ctx context.Context) (evaluator.Result, error) {
		<-ctx.Done()
		return evaluator.Result{}, ctx.Err()
	})
	start := time.Now()
	out := p.Evaluate(map[string]any{})
	if cause(out) != core.CauseEvaluatorTimeout {
		t.Fatalf("timeout: %+v", out)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("a 50ms timeout took %s", took)
	}

	// An evaluator that ignores its context does not hold the decision.
	release := make(chan struct{})
	defer close(release)
	f.set(func(context.Context) (evaluator.Result, error) {
		<-release
		return evaluator.Result{}, nil
	})
	start = time.Now()
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorTimeout {
		t.Fatalf("stuck evaluator: %+v", out)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("a stuck evaluator held the decision for %s", took)
	}

	f.set(func(context.Context) (evaluator.Result, error) { panic("boom") })
	out = p.Evaluate(map[string]any{})
	if cause(out) != core.CauseEvaluatorError {
		t.Fatalf("panic: %+v", out)
	}
	if strings.Contains(out.Reason, "boom") {
		t.Errorf("the reason leaks the evaluator's error: %q", out.Reason)
	}

	f.set(func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{Status: evaluator.Fired, Outcome: "MAYBE"}, nil
	})
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseInvalidOutcome {
		t.Fatalf("outcome not of the type: %+v", out)
	}

	f.set(func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{Status: evaluator.NotApplicable}, nil
	})
	if out := p.Evaluate(map[string]any{}); out.Outcome != "ALLOW" || !out.Trace.DefaultApplied {
		t.Fatalf("not applicable: %+v", out)
	}
}

func TestLeafCompileChecks(t *testing.T) {
	engine := &fake{typ: evaluator.TypeEngine}
	reg := evaluator.NewRegistry(engine)
	agentLeaf := strings.Replace(engineLeaf, "type: engine", "type: agent", 1)
	cases := []struct {
		name, leaf, mode string
		reg              evaluator.Resolver
		code             string
	}{
		{"unknown evaluator", strings.Replace(engineLeaf, "risk-engine", "other", 1), "enforce", reg, "EVALUATOR_NOT_FOUND"},
		{"wrong type", strings.Replace(engineLeaf, "type: engine", "type: classifier", 1), "enforce", reg, "EVALUATOR_TYPE"},
		{"agent enforcing", agentLeaf, "enforce", nil, "AGENT_MODE"},
		{"timeout too long", strings.Replace(engineLeaf, "50ms", "31s", 1), "enforce", reg, "EVALUATOR_TIMEOUT"},
		{"cooldown not a duration", strings.Replace(engineLeaf, "100ms", "soon", 1), "enforce", reg, ""},
	}
	for _, c := range cases {
		p, issues := compileLeaf(t, c.leaf, c.mode, c.reg)
		if p != nil || !issues.HasErrors() {
			t.Errorf("%s: must be rejected", c.name)
			continue
		}
		found := c.code == ""
		for _, i := range issues {
			found = found || i.Code == c.code
		}
		if !found {
			t.Errorf("%s: want %s, got %v", c.name, c.code, issues)
		}
	}

	// An agent leaf is allowed where it cannot enforce.
	for _, mode := range []string{"shadow", "advisory"} {
		if p, issues := compileLeaf(t, agentLeaf, mode, nil); p == nil {
			t.Errorf("agent leaf in mode %s: %v", mode, issues)
		}
	}

	// Without a resolver the leaf is checked for form only, and is not
	// available when the policy is evaluated.
	p, issues := compileLeaf(t, strings.Replace(engineLeaf, "risk-engine", "other", 1), "enforce", nil)
	if p == nil {
		t.Fatal(issues)
	}
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorUnavailable || out.Outcome != "DENY" {
		t.Fatalf("unbound leaf: %+v", out)
	}
}

// FR-6.4: an agent leaf comes after everything deterministic, and enforces
// only with the record of a review.
func TestAgentLeafRules(t *testing.T) {
	agent := &fake{typ: evaluator.TypeAgent}
	agent.set(deny)
	reg := evaluator.NewRegistry(agent)
	doc := func(mode string, change func(doc map[string]any)) map[string]any {
		d := leafPolicy(strings.Replace(engineLeaf, "type: engine", "type: agent", 1), mode)
		if change != nil {
			change(d)
		}
		return d
	}
	codes := func(issues core.Issues) string {
		var out []string
		for _, i := range issues {
			out = append(out, i.Severity+":"+i.Code)
		}
		return strings.Join(out, ",")
	}
	rules := func(d map[string]any) []any { return d["body"].(map[string]any)["rules"].([]any) }
	rule := map[string]any{"id": "r1", "when": "true", "then": map[string]any{"outcome": "ALLOW"}}
	record := map[string]any{"requestedBy": "dana", "approvedBy": "rae"}

	cases := []struct {
		name    string
		doc     map[string]any
		pending bool
		want    string // the issue codes; "" for none
	}{
		{"advisory", doc("advisory", nil), false, ""},
		{"shadow", doc("shadow", nil), false, ""},
		{"enforce without a record", doc("enforce", nil), false, "error:AGENT_MODE"},
		{"enforce without a record, where it is written", doc("enforce", nil), true, "warning:AGENT_NEEDS_REVIEW"},
		{"enforce with the record", doc("enforce", func(d map[string]any) { d["agentEnforcement"] = record }), false, ""},
		{"approved by the requester", doc("enforce", func(d map[string]any) {
			d["agentEnforcement"] = map[string]any{"requestedBy": "dana", "approvedBy": "dana"}
		}), false, "error:AGENT_APPROVAL"},
		{"a record on an advisory policy", doc("advisory", func(d map[string]any) { d["agentEnforcement"] = record }), false, "error:AGENT_APPROVAL"},
		{"a rule after the agent", doc("advisory", func(d map[string]any) { d["body"].(map[string]any)["rules"] = append(rules(d), rule) }), false, "error:AGENT_ORDER"},
		{"a rule before the agent", doc("advisory", func(d map[string]any) { d["body"].(map[string]any)["rules"] = append([]any{rule}, rules(d)...) }), false, ""},
		{"not first-match", doc("advisory", func(d map[string]any) { d["body"].(map[string]any)["combinator"] = "deny-overrides" }), false, "error:AGENT_ORDER"},
	}
	for _, c := range cases {
		p, issues := core.Compile(c.doc, cel, core.Options{Evaluators: reg, AgentReviewPending: c.pending})
		if got := codes(issues); got != c.want {
			t.Errorf("%s: issues %q, want %q", c.name, got, c.want)
		}
		if (p != nil) != !strings.Contains(c.want, "error:") {
			t.Errorf("%s: compiled=%v", c.name, p != nil)
		}
		if p != nil && p.NeedsAgentReview() != c.pending {
			t.Errorf("%s: NeedsAgentReview=%v", c.name, p.NeedsAgentReview())
		}
	}
}

// A stand-in answers a leaf in place of its evaluator, so a policy with a
// leaf is testable where the evaluator is not (ADR-030, TASK-016).
func TestStandInAnswersALeaf(t *testing.T) {
	p, issues := compileLeaf(t, engineLeaf, "enforce", nil)
	if p == nil {
		t.Fatal(issues)
	}
	if out := p.Evaluate(map[string]any{}); cause(out) != "EVALUATOR_UNAVAILABLE" {
		t.Fatalf("no stand-in: %+v", out)
	}
	ctx := evaluator.WithStandIns(context.Background(), evaluator.StandIns{
		"risk-check": {"status": "FIRED", "outcome": "DENY", "reason": "Stand-in says no"},
	})
	out := p.EvaluateContext(ctx, map[string]any{})
	if out.Outcome != "DENY" || out.Reason != "Stand-in says no" || out.Trace.Evaluated[0].Evaluator != "risk-engine" {
		t.Errorf("fired: %+v", out)
	}
	ctx = evaluator.WithStandIns(context.Background(), evaluator.StandIns{"risk-check": {"status": "NOT_APPLICABLE"}})
	if out := p.EvaluateContext(ctx, map[string]any{}); out.Outcome != "ALLOW" || !out.Trace.DefaultApplied {
		t.Errorf("not applicable: %+v", out)
	}
	ctx = evaluator.WithStandIns(context.Background(), evaluator.StandIns{"risk-check": {"error": "down"}})
	if out := p.EvaluateContext(ctx, map[string]any{}); cause(out) != "EVALUATOR_ERROR" {
		t.Errorf("error: %+v", out)
	}
	ctx = evaluator.WithStandIns(context.Background(), evaluator.StandIns{"risk-check": {"status": "FIRED", "outcome": "MAYBE"}})
	if out := p.EvaluateContext(ctx, map[string]any{}); cause(out) != "INVALID_OUTCOME" {
		t.Errorf("an outcome that does not fit is still checked: %+v", out)
	}
}

func TestStandInDoesNotTouchTheRealEvaluatorOrItsBreaker(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	f.set(broken)
	p, _ := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(f))
	ctx := evaluator.WithStandIns(context.Background(), evaluator.StandIns{"risk-check": {"error": "x"}})
	for i := 0; i < 5; i++ {
		p.EvaluateContext(ctx, map[string]any{})
	}
	if f.calls.Load() != 0 {
		t.Errorf("the evaluator was called %d times", f.calls.Load())
	}
	if out := p.Evaluate(map[string]any{}); cause(out) != "EVALUATOR_ERROR" {
		t.Errorf("the circuit must still be closed: %+v", out)
	}
}

func TestTestCaseWithStandIns(t *testing.T) {
	p, _ := compileLeaf(t, engineLeaf, "enforce", nil)
	cases, err := core.ParseTestCases("t.yaml", []byte(`
tests:
  - name: leaf denies
    input: {}
    standIns: {risk-check: {status: FIRED, outcome: DENY, reason: no}}
    expect: {outcome: DENY}
  - name: leaf does not apply
    input: {}
    standIns: {risk-check: {status: NOT_APPLICABLE}}
    expect: {outcome: ALLOW}
  - name: unknown leaf
    input: {}
    standIns: {nope: {status: NOT_APPLICABLE}}
    expect: {outcome: ALLOW}
`))
	if err != nil {
		t.Fatal(err)
	}
	rep := p.RunTests(cases)
	if !rep.Results[0].Passed || !rep.Results[1].Passed {
		t.Errorf("%+v", rep.Results)
	}
	if rep.Results[2].Passed || !strings.Contains(rep.Summary(), "nope") {
		t.Errorf("a stand-in for a node that is no leaf fails the case: %s", rep.Summary())
	}
	if _, err := core.ParseTestCases("t.yaml", []byte(`tests: [{name: a, input: {}, standIns: {x: {status: MAYBE}}, expect: {status: FIRED}}]`)); err == nil {
		t.Error("a bad stand-in status is refused")
	}
}

// A removed binding makes the leaf unavailable, answered by the policy's
// own rule for what cannot be evaluated; it never panics (FEAT-021.6).
func TestReloadRemovedBindingMakesLeafUnavailable(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	f.set(deny)
	reg := evaluator.NewRegistry(f)
	p, issues := compileLeaf(t, engineLeaf, "enforce", reg)
	if p == nil {
		t.Fatal(issues)
	}
	if out := p.Evaluate(map[string]any{}); out.Outcome != "DENY" || out.Reason != "Too risky" {
		t.Fatalf("bound: %+v", out)
	}
	reg.Replace(evaluator.NewRegistry())
	out := p.Evaluate(map[string]any{})
	if cause(out) != "EVALUATOR_UNAVAILABLE" || out.Outcome != "DENY" || out.Trace.OnIndeterminateApplied != true {
		t.Errorf("unbound: %+v", out)
	}
	calls := f.calls.Load()
	// Bound again, to a different type: the policy states the type.
	g := &fake{typ: evaluator.TypeClassifier}
	g.set(deny)
	reg.Replace(evaluator.NewRegistry(g))
	if out := p.Evaluate(map[string]any{}); cause(out) != "EVALUATOR_UNAVAILABLE" || g.calls.Load() != 0 {
		t.Errorf("wrong type: %+v", out)
	}
	h := &fake{typ: evaluator.TypeEngine}
	h.set(deny)
	reg.Replace(evaluator.NewRegistry(h))
	if out := p.Evaluate(map[string]any{}); out.Outcome != "DENY" || out.Reason != "Too risky" || h.calls.Load() != 1 || f.calls.Load() != calls {
		t.Errorf("rebound: %+v", out)
	}
}

// A call in flight finishes against the evaluator it started with, and
// the next call goes to the new one.
func TestReplaceLeavesACallInFlightOnTheOldBinding(t *testing.T) {
	old := &fake{typ: evaluator.TypeEngine}
	started, release := make(chan struct{}), make(chan struct{})
	old.set(func(context.Context) (evaluator.Result, error) {
		close(started)
		<-release
		return evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "old"}, nil
	})
	reg := evaluator.NewRegistry(old)
	p, issues := compileLeaf(t, `      evaluator: risk-engine
      type: engine
      timeout: 5s
      breaker: {failures: 2, cooldown: 100ms}`, "enforce", reg)
	if p == nil {
		t.Fatal(issues)
	}
	done := make(chan core.Output, 1)
	go func() { done <- p.Evaluate(map[string]any{}) }()
	<-started
	next := &fake{typ: evaluator.TypeEngine}
	next.set(func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "new"}, nil
	})
	reg.Replace(evaluator.NewRegistry(next))
	if out := p.Evaluate(map[string]any{}); out.Reason != "new" {
		t.Errorf("the next call: %+v", out)
	}
	close(release)
	if out := <-done; out.Reason != "old" {
		t.Errorf("the call in flight: %+v", out)
	}
}

func TestRegistryReplaceIsSafeForConcurrentLookups(t *testing.T) {
	a, b := &fake{typ: evaluator.TypeEngine}, &fake{typ: evaluator.TypeEngine}
	reg := evaluator.NewRegistry(a)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				reg.Evaluator("risk-engine")
				reg.Names()
			}
		}
	}()
	for i := 0; i < 1000; i++ {
		if i%2 == 0 {
			reg.Replace(evaluator.NewRegistry(b))
		} else {
			reg.Replace(evaluator.NewRegistry())
		}
	}
	close(stop)
	<-done
}

// named is a fake that answers to another name.
type named struct {
	*fake
	name string
}

func (n named) Capabilities() evaluator.Capabilities {
	c := n.fake.Capabilities()
	c.Name = n.name
	return c
}

func hang(ctx context.Context) (evaluator.Result, error) {
	<-ctx.Done()
	return evaluator.Result{}, ctx.Err()
}

func badOutcome(context.Context) (evaluator.Result, error) {
	return evaluator.Result{Status: evaluator.Fired, Outcome: "MAYBE"}, nil
}

func TestOnUnavailable(t *testing.T) {
	failures := []struct {
		name  string
		do    func(context.Context) (evaluator.Result, error)
		unbnd bool
		warm  int // calls that fail before the one that is checked
		cause string
	}{
		{"timeout", hang, false, 0, core.CauseEvaluatorTimeout},
		{"error", broken, false, 0, core.CauseEvaluatorError},
		{"bad outcome", badOutcome, false, 0, core.CauseInvalidOutcome},
		{"open breaker", broken, false, 2, core.CauseEvaluatorUnavailable},
		{"unbound", nil, true, 0, core.CauseEvaluatorUnavailable},
	}
	modes := []struct {
		name, yaml string
		status     string
		unavail    bool
		reason     string
	}{
		{"absent", "", "INDETERMINATE", false, ""},
		{"indeterminate", "onUnavailable: {mode: indeterminate}", "INDETERMINATE", false, ""},
		{"skip", "onUnavailable: {mode: skip}", "NOT_APPLICABLE", true, ""},
		{"fixed", "onUnavailable: {mode: fixed, outcome: ALLOW, reason: Model is down}", "FIRED", true, "Model is down"},
		{"fallback fails too", "onUnavailable: {mode: fallback, fallback: backup-engine}", "INDETERMINATE", false, ""},
	}
	for _, f := range failures {
		for _, m := range modes {
			t.Run(f.name+"/"+m.name, func(t *testing.T) {
				primary := &fake{typ: evaluator.TypeEngine}
				backup := &fake{typ: evaluator.TypeEngine}
				backup.set(broken)
				var reg evaluator.Resolver
				if f.unbnd {
					reg = nil // checked for form only: no evaluator is bound
				} else {
					primary.set(f.do)
					reg = evaluator.NewRegistry(primary, named{backup, "backup-engine"})
				}
				leaf := engineLeaf
				if m.yaml != "" {
					leaf += "\n      " + m.yaml
				}
				p, issues := compileLeaf(t, leaf, "enforce", reg)
				if p == nil {
					t.Fatal(issues)
				}
				var out core.Output
				for i := 0; i <= f.warm; i++ {
					out = p.Evaluate(map[string]any{})
				}
				n := out.Trace.Evaluated[0]
				if string(n.Status) != m.status {
					t.Fatalf("node status %s, want %s: %+v", n.Status, m.status, n)
				}
				if n.Unavailable != m.unavail {
					t.Errorf("trace unavailable %v, want %v", n.Unavailable, m.unavail)
				}
				if m.unavail && n.UnavailableCause != f.cause {
					t.Errorf("trace unavailableCause %q, want %q", n.UnavailableCause, f.cause)
				}
				switch m.status {
				case "INDETERMINATE":
					if got := cause(out); got != f.cause && !(m.name == "fallback fails too") {
						t.Errorf("cause %q, want %q", got, f.cause)
					}
					if out.Outcome != "DENY" {
						t.Errorf("fail closed expected, got %+v", out)
					}
				case "FIRED":
					if out.Outcome != "ALLOW" || out.Reason != m.reason {
						t.Errorf("got %+v", out)
					}
				}
			})
		}
	}
}

func TestOnUnavailableFallbackAnswers(t *testing.T) {
	primary := &fake{typ: evaluator.TypeEngine}
	primary.set(broken)
	backup := &fake{typ: evaluator.TypeEngine}
	backup.set(deny)
	reg := evaluator.NewRegistry(primary, named{backup, "backup-engine"})
	p, issues := compileLeaf(t, engineLeaf+"\n      onUnavailable: {mode: fallback, fallback: backup-engine}", "enforce", reg)
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(map[string]any{})
	n := out.Trace.Evaluated[0]
	if out.Outcome != "DENY" || out.Reason != "Too risky" || !n.Unavailable || n.UnavailableCause != core.CauseEvaluatorError || n.Evaluator != "backup-engine" {
		t.Fatalf("got %+v, node %+v", out, n)
	}
	// The healthy primary is asked first and the backup is not.
	primary.set(deny)
	backup.calls.Store(0)
	if out := p.Evaluate(map[string]any{}); out.Trace.Evaluated[0].Unavailable || backup.calls.Load() != 0 {
		t.Fatalf("backup asked while the primary answers: %+v", out.Trace.Evaluated[0])
	}
}

// A classifier's answer with a score outside 0 to 1 is a failure too.
func TestOnUnavailableBadScore(t *testing.T) {
	bad := &fake{typ: evaluator.TypeClassifier}
	bad.set(func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{Scores: map[string]float64{"toxicity": 7}}, nil
	})
	leaf := classifyLeaf + "\n      onUnavailable: {mode: skip}"
	p, issues := core.Compile(leafPolicy(leaf, "enforce"), cel, core.Options{Evaluators: evaluator.NewRegistry(bad)})
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(map[string]any{"message": map[string]any{"text": "hi"}})
	if n := out.Trace.Evaluated[0]; n.Status != core.NotApplicable || !n.Unavailable || n.UnavailableCause != core.CauseEvaluatorError {
		t.Fatalf("%+v", n)
	}
}

// A leaf that does not apply (no text to classify) is not unavailable.
func TestOnUnavailableLeavesApplicabilityAlone(t *testing.T) {
	ok := &fake{typ: evaluator.TypeClassifier}
	ok.set(func(context.Context) (evaluator.Result, error) { return evaluator.Result{}, nil })
	leaf := classifyLeaf + "\n      onUnavailable: {mode: fixed, outcome: DENY}"
	p, issues := core.Compile(leafPolicy(leaf, "enforce"), cel, core.Options{Evaluators: evaluator.NewRegistry(ok)})
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(map[string]any{})
	if n := out.Trace.Evaluated[0]; n.Status != core.NotApplicable || n.Unavailable {
		t.Fatalf("%+v", n)
	}
}

func TestOnUnavailableCompileChecks(t *testing.T) {
	reg := evaluator.NewRegistry(&fake{typ: evaluator.TypeEngine}, named{&fake{typ: evaluator.TypeClassifier}, "classy"}, named{&fake{typ: evaluator.TypeEngine}, "backup-engine"})
	cases := []struct{ name, yaml, code string }{
		{"fixed without outcome", "onUnavailable: {mode: fixed}", "UNAVAILABLE_FIXED_OUTCOME"},
		{"fixed outcome of another type", "onUnavailable: {mode: fixed, outcome: MAYBE}", "UNAVAILABLE_FIXED_OUTCOME"},
		{"fallback to itself", "onUnavailable: {mode: fallback, fallback: risk-engine}", "UNAVAILABLE_FALLBACK_SELF"},
		{"fallback of another type", "onUnavailable: {mode: fallback, fallback: classy}", "UNAVAILABLE_FALLBACK_TYPE"},
		{"fallback unknown", "onUnavailable: {mode: fallback, fallback: nobody}", "EVALUATOR_NOT_FOUND"},
		{"fallback without a name", "onUnavailable: {mode: fallback}", "UNAVAILABLE_FALLBACK_TYPE"},
	}
	for _, c := range cases {
		p, issues := compileLeaf(t, engineLeaf+"\n      "+c.yaml, "enforce", reg)
		found := false
		for _, i := range issues {
			found = found || i.Code == c.code
		}
		if p != nil || !found {
			t.Errorf("%s: want %s, got %v", c.name, c.code, issues)
		}
	}
	if p, issues := compileLeaf(t, engineLeaf+"\n      onUnavailable: {mode: fallback, fallback: backup-engine}", "enforce", reg); p == nil {
		t.Errorf("a valid fallback: %v", issues)
	}
}
