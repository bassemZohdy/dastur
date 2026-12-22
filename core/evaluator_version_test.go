package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/spec"
)

// versioned is an evaluator with a configured version (its capabilities)
// and an answer that may carry a reported version of its own.
type versioned struct {
	name       string
	capVersion string
	answer     func(context.Context) (evaluator.Result, error)
}

func (v *versioned) Capabilities() evaluator.Capabilities {
	return evaluator.Capabilities{InterfaceVersion: evaluator.InterfaceVersion, Name: v.name, Type: evaluator.TypeEngine, Version: v.capVersion}
}

func (v *versioned) Evaluate(ctx context.Context, _ evaluator.Request) (evaluator.Result, error) {
	return v.answer(ctx)
}

// firedWith answers DENY and reports the version given (empty: none).
func firedWith(reported string) func(context.Context) (evaluator.Result, error) {
	return func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "Too risky", Version: reported}, nil
	}
}

func versionOf(t *testing.T, out core.Output) string {
	t.Helper()
	if len(out.Trace.Evaluated) != 1 {
		t.Fatalf("want one trace node, got %+v", out.Trace.Evaluated)
	}
	return out.Trace.Evaluated[0].EvaluatorVersion
}

// The version of the evaluator that answered: the one it reports with the
// answer, else the one configured for it. A value that is too long or has
// characters outside the token pattern is refused, and the decision goes on.
func TestEvaluatorVersionIsTheOneThatAnswered(t *testing.T) {
	limit := strings.Repeat("v", evaluator.MaxVersionLength)
	cases := []struct {
		name, reported, configured, want string
	}{
		{"reported with the answer", "2026.12.1", "", "2026.12.1"},
		{"configured for the evaluator", "", "rev-7", "rev-7"},
		{"reported wins over configured", "r2", "c1", "r2"},
		{"neither", "", "", ""},
		{"the limit is 128 characters", limit, "", limit},
		{"a model id with one slash", "meta-llama/Llama-3.1-8B-Instruct", "", "meta-llama/Llama-3.1-8B-Instruct"},
		{"a sha256 revision", "sha256:" + strings.Repeat("ab", 32), "", "sha256:" + strings.Repeat("ab", 32)},
		{"a double slash is refused", "a//b", "", ""},
		{"a leading slash is refused", "/a", "", ""},
		{"a trailing slash is refused", "a/", "", ""},
		{"a scheme and a host are refused", "https://host", "", ""},
		{"129 characters are refused", strings.Repeat("v", 129), "", ""},
		{"too long is refused and configured stands", limit + "v", "rev-7", "rev-7"},
		{"too long and nothing configured", limit + "v", "", ""},
		{"a line break is refused", "1.0\n2", "", ""},
		{"a control character is refused", "1.0\x1b[31m", "", ""},
		{"a space and an address are refused", "1.0 http://user@host", "", ""},
		{"a configured value outside the pattern is refused", "", "rev 7", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev := &versioned{name: "risk-engine", capVersion: c.configured, answer: firedWith(c.reported)}
			p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(ev))
			if p == nil {
				t.Fatal(issues)
			}
			out := p.Evaluate(map[string]any{})
			if out.Status != core.Fired || out.Outcome != "DENY" || out.Reason != "Too risky" {
				t.Fatalf("a version must not change the decision: %+v", out)
			}
			if got := versionOf(t, out); got != c.want {
				t.Errorf("evaluatorVersion = %q, want %q", got, c.want)
			}
		})
	}
}

// The member is in the trace JSON only when there is a version.
func TestEvaluatorVersionIsOmittedFromTheJSONWhenAbsent(t *testing.T) {
	with := &versioned{name: "risk-engine", capVersion: "rev-7", answer: firedWith("")}
	without := &versioned{name: "risk-engine", answer: firedWith("")}
	for ev, wantKey := range map[*versioned]bool{with: true, without: false} {
		p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(ev))
		if p == nil {
			t.Fatal(issues)
		}
		raw, err := json.Marshal(p.Evaluate(map[string]any{}).Trace.Evaluated[0])
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(raw), `"evaluatorVersion"`); got != wantKey {
			t.Errorf("evaluatorVersion in %s: %v, want %v", raw, got, wantKey)
		}
	}
}

// Nothing answered: no version, even when one is configured.
func TestEvaluatorVersionIsAbsentWhenNothingAnswered(t *testing.T) {
	ev := &versioned{name: "risk-engine", capVersion: "rev-7", answer: func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{}, errors.New("connection refused")
	}}
	p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(ev))
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(map[string]any{})
	if cause(out) != "EVALUATOR_ERROR" || versionOf(t, out) != "" {
		t.Fatalf("got %+v", out)
	}
}

// onUnavailable's fixed or skip value is not an answer of the evaluator.
func TestEvaluatorVersionIsAbsentWhenUnavailableAnswers(t *testing.T) {
	for _, mode := range []string{"onUnavailable: {mode: skip}", "onUnavailable: {mode: fixed, outcome: ALLOW}"} {
		ev := &versioned{name: "risk-engine", capVersion: "rev-7", answer: func(context.Context) (evaluator.Result, error) {
			return evaluator.Result{}, errors.New("down")
		}}
		p, issues := compileLeaf(t, engineLeaf+"\n      "+mode, "enforce", evaluator.NewRegistry(ev))
		if p == nil {
			t.Fatal(issues)
		}
		out := p.Evaluate(map[string]any{})
		if n := out.Trace.Evaluated[0]; !n.Unavailable || n.EvaluatorVersion != "" {
			t.Errorf("%s: node %+v", mode, n)
		}
	}
}

// After a fallback, the version is the fallback's, because it answered.
func TestEvaluatorVersionOfTheFallbackThatAnswered(t *testing.T) {
	primary := &versioned{name: "risk-engine", capVersion: "p1", answer: func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{}, errors.New("down")
	}}
	backup := &versioned{name: "backup-engine", capVersion: "b1", answer: firedWith("b9")}
	p, issues := compileLeaf(t, engineLeaf+"\n      onUnavailable: {mode: fallback, fallback: backup-engine}", "enforce", evaluator.NewRegistry(primary, backup))
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(map[string]any{})
	if n := out.Trace.Evaluated[0]; n.Evaluator != "backup-engine" || n.EvaluatorVersion != "b9" {
		t.Errorf("node %+v", n)
	}
	backup.answer = firedWith("")
	if out := p.Evaluate(map[string]any{}); versionOf(t, out) != "b1" {
		t.Errorf("configured version of the fallback: %+v", out.Trace.Evaluated[0])
	}
}

// A stand-in of a Studio test run does not report the real evaluator's
// version, neither its configured one nor one it would report.
func TestEvaluatorVersionIsAbsentForAStandIn(t *testing.T) {
	ev := &versioned{name: "risk-engine", capVersion: "rev-7", answer: firedWith("r1")}
	p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(ev))
	if p == nil {
		t.Fatal(issues)
	}
	ctx := evaluator.WithStandIns(context.Background(), evaluator.StandIns{
		"risk-check": {"status": "FIRED", "outcome": "DENY", "reason": "Stand-in says no"},
	})
	if out := p.EvaluateContext(ctx, map[string]any{}); versionOf(t, out) != "" || out.Outcome != "DENY" {
		t.Errorf("stand-in: %+v", out)
	}
}

// A reload that replaces the evaluator changes the version of the next
// decision, and a call in flight keeps the version it started with.
func TestEvaluatorVersionFollowsTheReload(t *testing.T) {
	reg := evaluator.NewRegistry(&versioned{name: "risk-engine", capVersion: "rev-1", answer: firedWith("")})
	p, issues := compileLeaf(t, engineLeaf, "enforce", reg)
	if p == nil {
		t.Fatal(issues)
	}
	if got := versionOf(t, p.Evaluate(map[string]any{})); got != "rev-1" {
		t.Fatalf("before the reload: %q", got)
	}
	reg.Replace(evaluator.NewRegistry(&versioned{name: "risk-engine", capVersion: "rev-2", answer: firedWith("")}))
	if got := versionOf(t, p.Evaluate(map[string]any{})); got != "rev-2" {
		t.Errorf("after the reload: %q", got)
	}
}

// The output of a decision whose leaf carries a version is what the output
// contract says.
func TestOutputWithEvaluatorVersionMatchesTheContract(t *testing.T) {
	schema, err := spec.Schema(spec.OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	ev := &versioned{name: "risk-engine", capVersion: "rev-7", answer: firedWith("r1")}
	p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(ev))
	if p == nil {
		t.Fatal(issues)
	}
	b, _ := json.Marshal(p.Evaluate(map[string]any{}))
	v, _ := spec.Decode("out.json", b)
	if err := schema.Validate(v); err != nil {
		t.Errorf("output violates the contract: %v\n%s", err, b)
	}
	if !strings.Contains(string(b), `"evaluatorVersion":"r1"`) {
		t.Errorf("the version is not in the output: %s", b)
	}
}
