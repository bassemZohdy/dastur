package embedded_test

import (
	"context"
	"sync"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/embedded"
)

// inProcess is an evaluator of the host program. It reports the version it
// is given with each answer (empty: none) and is configured with version.
type inProcess struct{ reported, configured string }

func (e inProcess) Capabilities() evaluator.Capabilities {
	return evaluator.Capabilities{InterfaceVersion: evaluator.InterfaceVersion, Name: "risk-engine", Type: evaluator.TypeEngine, Version: e.configured}
}

func (e inProcess) Evaluate(context.Context, evaluator.Request) (evaluator.Result, error) {
	return evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "Too risky", Version: e.reported}, nil
}

// leafDocument is a policy whose only rule that decides is an evaluator leaf.
func leafDocument(t *testing.T, mode string) map[string]any {
	t.Helper()
	doc, err := core.ParseDocument("leaf.yaml", []byte(`
id: leaf-embedded
version: 1
scope: {kind: agent-action}
inputSchema: {type: object}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - {kind: evaluator, id: risk-check, evaluator: risk-engine, type: engine, timeout: 2s}
default: {outcome: ALLOW}
onIndeterminate: fail-closed
mode: `+mode+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// The embedded library answers with the version of the evaluator that
// answered and records it in the decision record, as the runtimes do.
func TestEmbeddedRecordCarriesTheEvaluatorVersion(t *testing.T) {
	cases := []struct {
		name string
		ev   inProcess
		want string
	}{
		{"reported", inProcess{reported: "emb-2", configured: "rev-emb"}, "emb-2"},
		{"configured", inProcess{configured: "rev-emb"}, "rev-emb"},
		{"neither", inProcess{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			var got []embedded.Record
			pm, err := embedded.New(embedded.Options{
				Evaluators: evaluator.NewRegistry(c.ev),
				Decisions: func(r embedded.Record) {
					mu.Lock()
					defer mu.Unlock()
					got = append(got, r)
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := pm.Load(build(t, "test", 0, leafDocument(t, "enforce")), ""); err != nil {
				t.Fatal(err)
			}
			d, err := pm.Decide(embedded.Request{Policy: "leaf-embedded", Input: map[string]any{}})
			if err != nil || d.Outcome != "DENY" {
				t.Fatalf("decision: %+v %v", d.Output, err)
			}
			if v := d.Trace.Evaluated[len(d.Trace.Evaluated)-1].EvaluatorVersion; v != c.want {
				t.Errorf("the decision: evaluatorVersion %q, want %q", v, c.want)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(got) != 1 {
				t.Fatalf("records: %d", len(got))
			}
			if v := got[0].Output.Trace.Evaluated[len(got[0].Output.Trace.Evaluated)-1].EvaluatorVersion; v != c.want {
				t.Errorf("the record: evaluatorVersion %q, want %q", v, c.want)
			}
		})
	}
}
