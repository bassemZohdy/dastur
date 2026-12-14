package celgo

import (
	"fmt"
	"testing"

	"github.com/bassemZohdy/policy-manager/core/engine"
)

// BenchmarkRulesScan evaluates n distinct compiled conditions in turn, as a
// rule policy does, and reports the time per condition. It separates the
// cost of a condition from the cost of walking many programs (TASK-026).
func BenchmarkRulesScan(b *testing.B) {
	for _, n := range []int{10, 100, 1000, 10000} {
		b.Run(fmt.Sprintf("distinct-%d", n), func(b *testing.B) {
			e := MustNew()
			progs := make([]engine.Compiled, n)
			for i := range progs {
				c, errs := e.Compile(fmt.Sprintf(`input.tier == "gold" && input.amount >= %d.0 && input.region in ["eu", "uk"]`, i+1000000), engine.Condition, nil)
				if errs != nil {
					b.Fatal(errs)
				}
				progs[i] = c
			}
			in, _ := e.Prepare(map[string]any{"tier": "gold", "amount": 5.0, "region": "us"})
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				for _, p := range progs {
					if _, err := p.Evaluate(in); err != nil {
						b.Fatal(err)
					}
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n), "ns/rule")
		})
	}
}
