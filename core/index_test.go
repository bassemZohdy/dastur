package core_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
)

// countingEngine counts the condition evaluations of the engine it wraps.
type countingEngine struct {
	engine.Engine
	n *atomic.Int64
}

func (c countingEngine) Compile(src string, k engine.ResultKind, schema map[string]any) (engine.Compiled, []engine.CompileError) {
	cc, errs := c.Engine.Compile(src, k, schema)
	if cc == nil {
		return nil, errs
	}
	return countingCompiled{cc, c.n}, errs
}

func (c countingEngine) Describe(src string) (engine.Simple, bool) {
	return c.Engine.(engine.Describer).Describe(src)
}

type countingCompiled struct {
	engine.Compiled
	n *atomic.Int64
}

func (c countingCompiled) Evaluate(in engine.Input) (any, error) {
	c.n.Add(1)
	return c.Compiled.Evaluate(in)
}

// indexedPolicy has n rules, each with an equality on input.tier and one
// of the other shapes: a second term, an in-list, an or (not indexable), an
// equality on a number or a boolean.
func indexedPolicy(n int, combinator string, skip bool) map[string]any {
	rules := make([]any, n)
	for i := range rules {
		var when string
		switch i % 6 {
		case 0:
			when = fmt.Sprintf(`input.tier == "t%d"`, i%50)
		case 1:
			when = fmt.Sprintf(`input.tier == "t%d" && input.amount >= %d.0`, i%50, (i%7)*100)
		case 2:
			when = fmt.Sprintf(`input.region in ["r%d", "r%d"] && input.tier == "t%d"`, i%5, i%3, i%50)
		case 3:
			when = fmt.Sprintf(`input.tier == "t%d" || input.region == "r%d"`, i%50, i%5)
		case 4:
			when = fmt.Sprintf(`input.level == %d && input.vip`, i%4)
		case 5:
			when = fmt.Sprintf(`input.opt == "o%d" && input.tier != "t%d"`, i%3, i%50)
		}
		outcome := "DENY"
		if i%3 == 0 {
			outcome = "ALLOW"
		}
		rule := map[string]any{"id": fmt.Sprintf("r%04d", i), "when": when, "then": map[string]any{"outcome": outcome, "reason": "rule " + fmt.Sprint(i)}}
		if combinator == "priority" {
			rule["priority"] = (i * 7) % 11
		}
		rules[i] = rule
	}
	body := map[string]any{"kind": "ruleSet", "combinator": combinator, "rules": rules}
	if skip {
		body["onChildIndeterminate"] = "skip"
	}
	return map[string]any{
		"id": "idx", "version": 1, "description": "indexing test", "scope": map[string]any{"kind": "test"},
		"inputSchema": map[string]any{"type": "object", "required": []any{"tier"}, "properties": map[string]any{
			"tier": map[string]any{"type": "string"}, "region": map[string]any{"type": "string"}, "opt": map[string]any{"type": "string"},
			"amount": map[string]any{"type": "number"}, "level": map[string]any{"type": "integer"}, "vip": map[string]any{"type": "boolean"},
		}},
		"language":    "cel@1",
		"outcomeType": map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY"}, "closed": "DENY", "open": "ALLOW"},
		"body":        body, "default": map[string]any{"outcome": "ALLOW"}, "onIndeterminate": "fail-closed", "mode": "enforce",
	}
}

func compileIndexed(t *testing.T, doc map[string]any, counter *atomic.Int64, noIndex bool) *core.Policy {
	t.Helper()
	eng := engine.Engine(celgo.MustNew())
	if counter != nil {
		eng = countingEngine{eng, counter}
	}
	p, issues := core.Compile(doc, engine.Single{Engine: eng}, core.Options{NoRuleIndex: noIndex})
	if p == nil {
		t.Fatalf("compile: %+v", issues)
	}
	return p
}

func randomInput(r *rand.Rand) map[string]any {
	in := map[string]any{}
	if r.Intn(40) != 0 { // sometimes tier is missing: invalid input
		switch r.Intn(12) {
		case 0:
			in["tier"] = 7 // wrong type
		case 1:
			in["tier"] = "t-unknown"
		default:
			in["tier"] = fmt.Sprintf("t%d", r.Intn(55))
		}
	}
	if r.Intn(3) != 0 {
		in["region"] = fmt.Sprintf("r%d", r.Intn(7))
	}
	if r.Intn(3) != 0 {
		in["opt"] = fmt.Sprintf("o%d", r.Intn(4))
	}
	if r.Intn(3) != 0 {
		in["amount"] = float64(r.Intn(800))
	}
	if r.Intn(3) != 0 {
		if r.Intn(2) == 0 {
			in["level"] = r.Intn(5)
		} else {
			in["level"] = float64(r.Intn(5)) // 2.0 equals 2
		}
	}
	if r.Intn(3) != 0 {
		in["vip"] = r.Intn(2) == 0
	}
	return in
}

// The indexed and the scanned evaluation agree on every output and trace,
// for every combinator, over many random inputs.
func TestRuleIndexAgreesWithScan(t *testing.T) {
	for _, comb := range []string{"first-match", "priority", "deny-overrides", "permit-overrides"} {
		for _, skip := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/skip=%v", comb, skip), func(t *testing.T) {
				doc := indexedPolicy(120, comb, skip)
				indexed, scanned := compileIndexed(t, doc, nil, false), compileIndexed(t, doc, nil, true)
				r := rand.New(rand.NewSource(15))
				for i := 0; i < 3000; i++ {
					in := randomInput(r)
					a, b := indexed.Evaluate(in), scanned.Evaluate(in)
					if !reflect.DeepEqual(a, b) {
						ja, _ := json.Marshal(a)
						jb, _ := json.Marshal(b)
						t.Fatalf("input %v\nindexed: %s\nscanned: %s", in, ja, jb)
					}
				}
			})
		}
	}
}

func TestRuleIndexAgreesWithScanSum(t *testing.T) {
	doc := indexedPolicy(60, "sum", true)
	doc["outcomeType"] = map[string]any{"kind": "value", "schema": map[string]any{"type": "integer"}}
	for _, r := range doc["body"].(map[string]any)["rules"].([]any) {
		r.(map[string]any)["then"] = map[string]any{"outcome": 2}
	}
	doc["default"] = map[string]any{"outcome": 0}
	doc["onIndeterminate"] = "error"
	indexed, scanned := compileIndexed(t, doc, nil, false), compileIndexed(t, doc, nil, true)
	r := rand.New(rand.NewSource(16))
	for i := 0; i < 1500; i++ {
		in := randomInput(r)
		if a, b := indexed.Evaluate(in), scanned.Evaluate(in); !reflect.DeepEqual(a, b) {
			t.Fatalf("input %v\nindexed: %+v\nscanned: %+v", in, a, b)
		}
	}
}

// A policy of 1,000 rules whose conditions compare input fields with
// constants is decided without evaluating every rule.
func TestRuleIndexSkipsRules(t *testing.T) {
	const n = 1000
	rules := make([]any, n)
	for i := range rules {
		rules[i] = map[string]any{"id": fmt.Sprintf("r%04d", i), "when": fmt.Sprintf(`input.tier == "t%d" && input.amount >= 10.0`, i),
			"then": map[string]any{"outcome": "DENY"}}
	}
	doc := indexedPolicy(1, "first-match", false)
	doc["body"].(map[string]any)["rules"] = rules

	var evals atomic.Int64
	indexed := compileIndexed(t, doc, &evals, false)
	scanned := compileIndexed(t, doc, nil, true)
	in := map[string]any{"tier": "t700", "amount": 50}
	evals.Store(0)
	a := indexed.Evaluate(in)
	if got := evals.Load(); got > 5 {
		t.Errorf("the indexed decision evaluated %d conditions of %d, want a handful", got, n)
	}
	if a.Outcome != "DENY" || len(a.Trace.Evaluated) != 701 {
		t.Errorf("outcome %v, trace of %d entries, want 701", a.Outcome, len(a.Trace.Evaluated))
	}
	if b := scanned.Evaluate(in); !reflect.DeepEqual(a, b) {
		t.Errorf("indexed and scanned outputs differ")
	}
	// A value no rule names evaluates nothing.
	evals.Store(0)
	indexed.Evaluate(map[string]any{"tier": "nobody", "amount": 50})
	if got := evals.Load(); got != 0 {
		t.Errorf("a tier no rule names evaluated %d conditions", got)
	}
}
