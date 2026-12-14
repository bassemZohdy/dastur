package core_test

import (
	"context"
	"sync"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/evaluator"
)

// spy is a classifier that remembers every request it is sent.
type spy struct {
	mu   sync.Mutex
	reqs []evaluator.Request
}

func (s *spy) Capabilities() evaluator.Capabilities {
	return evaluator.Capabilities{InterfaceVersion: evaluator.InterfaceVersion, Name: "risk-engine", Type: evaluator.TypeClassifier}
}

func (s *spy) Evaluate(_ context.Context, r evaluator.Request) (evaluator.Result, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, r)
	s.mu.Unlock()
	return evaluator.Result{Scores: map[string]float64{"toxicity": 0.1}}, nil
}

const classifyLeaf = `      evaluator: risk-engine
      type: classifier
      timeout: 50ms
      classify:
        text: message.text
        labels:
          - {label: toxicity, atLeast: 0.8, then: {outcome: DENY, reason: Toxic}}`

// A value under a redaction path of the policy reaches no classifier
// (ADR-032): the text is not sent, and the leaf is I, not N, so that a
// guardrail is not passed for want of a text.
func TestClassifierTextHonoursRedaction(t *testing.T) {
	in := map[string]any{"message": map[string]any{"text": "secret words"}}
	for _, tc := range []struct {
		name   string
		redact []any
		sent   bool
	}{
		{"the text itself", []any{"/input/message/text"}, false},
		{"its parent", []any{"/input/message"}, false},
		{"a wildcard over it", []any{"/input/*/text"}, false},
		{"another field", []any{"/input/other"}, true},
		{"the output", []any{"/output/reason"}, true},
		{"nothing", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &spy{}
			doc := leafPolicy(classifyLeaf, "enforce")
			if tc.redact != nil {
				doc["log"] = map[string]any{"redact": tc.redact}
			}
			p, issues := core.Compile(doc, cel, core.Options{Evaluators: evaluator.NewRegistry(s)})
			if p == nil {
				t.Fatal(issues)
			}
			out := p.Evaluate(in)
			if tc.sent {
				if len(s.reqs) != 1 || s.reqs[0].Text != "secret words" {
					t.Fatalf("requests %+v", s.reqs)
				}
				return
			}
			if len(s.reqs) != 0 {
				t.Fatalf("the classifier was sent %+v", s.reqs)
			}
			if c := cause(out); c != core.CauseInvalidInput {
				t.Errorf("cause %q, trace %+v", c, out.Trace)
			}
		})
	}
}
