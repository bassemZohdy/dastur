package celgo

import (
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core/engine"
)

func tracked(t *testing.T, src string) bool {
	t.Helper()
	c, errs := MustNew().Compile(src, engine.Condition, nil)
	if errs != nil {
		t.Fatalf("compile %q: %v", src, errs)
	}
	return c.(*compiled).tracked
}

// An expression whose worst-case cost is known to be under CostLimit needs no
// runtime accounting; one whose cost depends on input sizes keeps it.
func TestCostTrackingOnlyWhenWorstCaseUnbounded(t *testing.T) {
	for _, src := range []string{
		`input.tier == "gold" && input.amount >= 1000.0`,
		`input.region in ["eu", "uk"]`,
		`true`,
	} {
		if tracked(t, src) {
			t.Errorf("%q: runtime cost tracking should be skipped", src)
		}
	}
	for _, src := range []string{
		`input.items.all(i, i.size() > 0)`,
		`input.items.exists(i, i == "x")`,
		`input.name.contains("a")`,
	} {
		if !tracked(t, src) {
			t.Errorf("%q: runtime cost tracking must stay on", src)
		}
	}
}

// Skipping accounting must not let a runaway expression escape the limit.
func TestCostLimitStillEnforced(t *testing.T) {
	src := `input.n.map(a, input.n.map(b, input.n.map(c, input.n.map(d, a+b+c+d)))).size() > 0`
	e := MustNew()
	c, errs := e.Compile(src, engine.Condition, nil)
	if errs != nil {
		t.Fatal(errs)
	}
	if !c.(*compiled).tracked {
		t.Fatal("unbounded expression must be tracked")
	}
	n := make([]any, 60)
	for i := range n {
		n[i] = int64(i)
	}
	in, _ := e.Prepare(map[string]any{"n": n})
	if _, err := c.Evaluate(in); err == nil || !strings.Contains(err.Error(), "cost") {
		t.Fatalf("want cost limit error, got %v", err)
	}
}
