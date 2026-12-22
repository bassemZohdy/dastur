package core_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/evaluator"
)

// inputSpy is an evaluator that remembers the input of every call. It fails
// when fail is set, so that an onUnavailable fallback is asked.
type inputSpy struct {
	name, typ string
	fail      bool
	mu        sync.Mutex
	inputs    []map[string]any
}

func (s *inputSpy) Capabilities() evaluator.Capabilities {
	return evaluator.Capabilities{InterfaceVersion: evaluator.InterfaceVersion, Name: s.name, Type: s.typ}
}

func (s *inputSpy) Evaluate(_ context.Context, r evaluator.Request) (evaluator.Result, error) {
	s.mu.Lock()
	s.inputs = append(s.inputs, r.Input)
	s.mu.Unlock()
	if s.fail {
		return evaluator.Result{}, errors.New("down")
	}
	return evaluator.Result{Status: evaluator.NotApplicable}, nil
}

func (s *inputSpy) got() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inputs
}

// sendInput is a decision input with a secret field next to the fields a
// leaf may name.
func sendInput() map[string]any {
	return map[string]any{
		"message": map[string]any{"text": "hi", "secret": "s3cret"},
		"risk":    map[string]any{"score": "0.4", "note": "n"},
		"token":   "T0KEN",
	}
}

func agentLeaf(name, extra string) string {
	return modelLeaf(name, "agent", extra)
}

func TestSendGivesOnlyTheNamedFields(t *testing.T) {
	cases := []struct {
		name string
		send string
		want map[string]any
	}{
		{"nested and top level", "[message.text, risk.score]",
			map[string]any{"message": map[string]any{"text": "hi"}, "risk": map[string]any{"score": "0.4"}}},
		{"a whole object", "[risk]",
			map[string]any{"risk": map[string]any{"score": "0.4", "note": "n"}}},
		{"an absent path is left out", "[message.text, missing.field, nothing]",
			map[string]any{"message": map[string]any{"text": "hi"}}},
		{"no field of the input", "[nothing.here]", map[string]any{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &inputSpy{name: "risk-agent", typ: evaluator.TypeAgent}
			leaf := agentLeaf("risk-agent", "\n      send: "+c.send)
			p, issues := compileLeaf(t, leaf, "advisory", evaluator.NewRegistry(s))
			if p == nil {
				t.Fatal(issues)
			}
			p.Evaluate(sendInput())
			got := s.got()
			if len(got) != 1 || !reflect.DeepEqual(got[0], c.want) {
				t.Fatalf("sent %#v, want %#v", got, c.want)
			}
		})
	}
}

// The input the policy holds is not changed by a leaf that names fields.
func TestSendDoesNotChangeTheInput(t *testing.T) {
	s := &inputSpy{name: "risk-agent", typ: evaluator.TypeAgent}
	p, issues := compileLeaf(t, agentLeaf("risk-agent", "\n      send: [message.text, message.secret]"), "advisory", evaluator.NewRegistry(s))
	if p == nil {
		t.Fatal(issues)
	}
	in := sendInput()
	p.Evaluate(in)
	if !reflect.DeepEqual(in, sendInput()) {
		t.Fatalf("the input changed: %#v", in)
	}
}

// A field the policy redacts, by its own path, by a parent or by a child, is
// not sent, and the leaf cannot be decided (ADR-032).
func TestSendHonoursRedaction(t *testing.T) {
	cases := []struct {
		name   string
		redact string
		send   string
		sent   bool
	}{
		{"the field itself", "/input/message/text", "[message.text]", false},
		{"its parent", "/input/message", "[message.text]", false},
		{"a child of it", "/input/message/text", "[message]", false},
		{"a field not named", "/input/token", "[message.text]", true},
		{"a wildcard over it", "/input/*/text", "[message.text]", false},
		{"an output path", "/output/reason", "[message.text]", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &inputSpy{name: "risk-agent", typ: evaluator.TypeAgent}
			doc := leafPolicy(agentLeaf("risk-agent", "\n      send: "+c.send), "advisory")
			doc["log"] = map[string]any{"redact": []any{c.redact}}
			p, issues := core.Compile(doc, cel, core.Options{Evaluators: evaluator.NewRegistry(s)})
			if p == nil {
				t.Fatal(issues)
			}
			out := p.Evaluate(sendInput())
			if c.sent {
				if len(s.got()) != 1 {
					t.Fatalf("not sent: trace %+v", out.Trace)
				}
				return
			}
			if len(s.got()) != 0 {
				t.Fatalf("the evaluator was asked: %#v", s.got())
			}
			if got := cause(out); got != core.CauseInvalidInput {
				t.Errorf("cause %q, trace %+v", got, out.Trace)
			}
		})
	}
}

// A fallback is given the same limited input as the leaf's evaluator.
func TestSendFallbackGetsTheSameFields(t *testing.T) {
	primary := &inputSpy{name: "jev", typ: evaluator.TypeAgent, fail: true}
	backup := &inputSpy{name: "backup", typ: evaluator.TypeAgent}
	leaf := agentLeaf("jev", "\n      send: [message.text]\n      onUnavailable: {mode: fallback, fallback: backup}")
	p, issues := compileLeaf(t, leaf, "advisory", evaluator.NewRegistry(primary, backup))
	if p == nil {
		t.Fatal(issues)
	}
	p.Evaluate(sendInput())
	want := map[string]any{"message": map[string]any{"text": "hi"}}
	for _, s := range []*inputSpy{primary, backup} {
		if got := s.got(); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("%s sent %#v, want %#v", s.name, got, want)
		}
	}
}

func TestDeclaredLLMNeedsSend(t *testing.T) {
	ms := decls(llmDecl("jev"))
	p, issues := compileModel(t, agentLeaf("jev", ""), "advisory", ms, named{&fake{typ: evaluator.TypeAgent}, "jev"})
	if p != nil || !hasCode(issues, "MODEL_SEND_REQUIRED") {
		t.Fatalf("want MODEL_SEND_REQUIRED, got %v", issues)
	}
	p, issues = compileModel(t, agentLeaf("jev", "\n      send: [message.text]"), "advisory", ms, named{&fake{typ: evaluator.TypeAgent}, "jev"})
	if p == nil {
		t.Fatalf("with send: %v", issues)
	}
}

// The rule is for every declared model: a system-one leaf without classify
// would otherwise be sent the whole input too.
func TestDeclaredClassifierWithoutClassifyNeedsSend(t *testing.T) {
	d := llmDecl("jev")
	d.Kind = "system-one"
	leaf := strings.Replace(agentLeaf("jev", ""), "type: agent", "type: classifier", 1)
	p, issues := compileModel(t, leaf, "advisory", decls(d), named{&fake{typ: evaluator.TypeClassifier}, "jev"})
	if p != nil || !hasCode(issues, "MODEL_SEND_REQUIRED") {
		t.Fatalf("want MODEL_SEND_REQUIRED, got %v", issues)
	}
}

// An undeclared evaluator without send keeps today's behaviour: no issue.
func TestUndeclaredEvaluatorWithoutSendIsUnchanged(t *testing.T) {
	s := &inputSpy{name: "risk-agent", typ: evaluator.TypeAgent}
	p, issues := compileLeaf(t, agentLeaf("risk-agent", ""), "advisory", evaluator.NewRegistry(s))
	if p == nil {
		t.Fatal(issues)
	}
	p.Evaluate(sendInput())
	if got := s.got(); len(got) != 1 || !reflect.DeepEqual(got[0], sendInput()) {
		t.Fatalf("sent %#v, want the whole input", got)
	}
}

func TestSendValidation(t *testing.T) {
	long := make([]string, 51)
	for i := range long {
		long[i] = fmt.Sprintf("f%d", i)
	}
	cases := []struct {
		name string
		leaf string
	}{
		{"classify with send", classifyLabels("risk-engine", "toxicity") + "\n      send: [message.text]"},
		{"empty", agentLeaf("risk-agent", "\n      send: []")},
		{"a path that is not a name", agentLeaf("risk-agent", "\n      send: [\"a-b\"]")},
		{"a leading digit", agentLeaf("risk-agent", "\n      send: [\"1a\"]")},
		{"a duplicate", agentLeaf("risk-agent", "\n      send: [message.text, message.text]")},
		{"too many", agentLeaf("risk-agent", "\n      send: ["+strings.Join(quoteAll(long), ", ")+"]")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &inputSpy{name: "risk-agent", typ: evaluator.TypeAgent}
			s2 := &inputSpy{name: "risk-engine", typ: evaluator.TypeClassifier}
			// The schema refuses these before the policy is compiled.
			p, issues := compileLeaf(t, c.leaf, "advisory", evaluator.NewRegistry(s, s2))
			if p != nil || len(issues) == 0 {
				t.Fatalf("want the policy refused, got %v", issues)
			}
		})
	}
}

func quoteAll(xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = `"` + x + `"`
	}
	return out
}
