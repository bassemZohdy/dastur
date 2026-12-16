package evaluators

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// TestSystemOneLive asks the real Jev API (TypeSafe AI) through the adapter.
// It runs only when DASTUR_TEST_LIVE_JEV=1 and TYPESAFE_API_KEY is set, so
// the ordinary test run never sends anything out. The text is the sample
// of TypeSafe's quick start, nothing private.
func TestSystemOneLive(t *testing.T) {
	if os.Getenv("DASTUR_TEST_LIVE_JEV") != "1" || os.Getenv("TYPESAFE_API_KEY") == "" {
		t.Skip("set DASTUR_TEST_LIVE_JEV=1 and TYPESAFE_API_KEY to call the real Jev API")
	}
	const pinned = "jev-1.14.0"
	reg, err := Build([]Definition{{Name: "jev", Type: "classifier", Protocol: "systemone",
		URL: "https://api.typesafe.ai", BearerTokenEnv: "TYPESAFE_API_KEY", Model: pinned}}, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := reg.Evaluator("jev")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if p, ok := ev.(interface{ Probe(context.Context) error }); ok {
		if err := p.Probe(ctx); err != nil {
			t.Fatalf("probe: %v", err)
		}
	} else {
		t.Fatal("the evaluator has no Probe")
	}

	res, err := ev.Evaluate(ctx, evaluator.Request{
		Input:  map[string]any{"message": "Our API integration started returning 500 errors on every request about 20 minutes ago, and we can't process any customer orders until this is fixed."},
		Params: map[string]any{"state": []any{"message"}},
		Labels: []string{"is-urgent", "department:billing", "department:technical", "department:sales", "frustration:0", "frustration:1", "frustration:2"},
		Declaration: map[string]any{
			"pinnedModel": pinned,
			"questions": []any{
				map[string]any{"id": "is-urgent", "type": "yes-no", "instructions": "The message conveys urgency or time-sensitivity"},
				map[string]any{"id": "department", "type": "choice", "instructions": "Which team should handle this", "options": []any{"billing", "technical", "sales"}},
				map[string]any{"id": "frustration", "type": "scale", "instructions": "How frustrated the customer appears", "levels": []any{"Calm, just stating facts", "Frustrated but civil", "Very angry, strong language"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	t.Logf("scores: %v model: %q", res.Scores, res.Model)
	if res.Scores["is-urgent"] < 0.5 {
		t.Errorf("a total outage should read as urgent: %v", res.Scores["is-urgent"])
	}
	if res.Scores["department:technical"] < res.Scores["department:billing"] {
		t.Errorf("an API outage belongs to the technical team: %v", res.Scores)
	}
	if res.Model != pinned {
		t.Errorf("the answering model is %q, not %q", res.Model, pinned)
	}
}
