package core_test

import (
	"fmt"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
)

// BenchmarkDecide1000 decides a policy of 1,000 rules of the form
// input.tier == "tN" && input.amount >= 10.0, where the input matches the
// last rule: the worst case for a scan. Compare the Indexed and Scanned
// results (bench/BASELINE.md).
func BenchmarkDecide1000(b *testing.B) {
	const n = 1000
	rules := make([]any, n)
	for i := range rules {
		rules[i] = map[string]any{"id": fmt.Sprintf("r%04d", i), "when": fmt.Sprintf(`input.tier == "t%d" && input.amount >= 10.0`, i),
			"then": map[string]any{"outcome": "DENY"}}
	}
	doc := indexedPolicy(1, "first-match", false)
	doc["body"].(map[string]any)["rules"] = rules
	in := map[string]any{"tier": fmt.Sprintf("t%d", n-1), "amount": 50}
	for _, noIndex := range []bool{false, true} {
		name := map[bool]string{false: "Indexed", true: "Scanned"}[noIndex]
		b.Run(name, func(b *testing.B) {
			eng := engine.Single{Engine: celgo.MustNew()}
			p, issues := core.Compile(doc, eng, core.Options{NoRuleIndex: noIndex})
			if p == nil {
				b.Fatal(issues)
			}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if out := p.Evaluate(in); out.Outcome != "DENY" {
					b.Fatal(out)
				}
			}
		})
	}
}
