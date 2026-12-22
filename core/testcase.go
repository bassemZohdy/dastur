package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/spec"
)

// TestCase is one saved test case of a policy (FR-2.7): an input and the
// parts of the output the author expects. spec/test-cases.schema.json is the
// shape.
type TestCase struct {
	Name   string
	Input  map[string]any
	Expect map[string]any
	// StandIns say what each evaluator leaf, by its id, answers in this
	// case, so the case does not need the evaluator (ADR-030).
	StandIns evaluator.StandIns
}

// TestResult is the result of one test case.
type TestResult struct {
	Name     string   `json:"name"`
	Passed   bool     `json:"passed"`
	Failures []string `json:"failures,omitempty"` // one line per part that differs
	Output   Output   `json:"output"`
}

// TestReport is the result of running every test case of a policy.
type TestReport struct {
	Passed   bool         `json:"passed"`
	Total    int          `json:"total"`
	Failed   int          `json:"failed"`
	Results  []TestResult `json:"results"`
	Coverage Coverage     `json:"coverage"`
}

// Coverage says which rules of a policy the test cases reach. It changes no
// decision and fails no run. Rules counts the rules, table rows, evaluator
// leaves and references of the policy's own document; a rule set is not
// counted, and neither are the rules of a policy it refers to. A rule is
// covered when it was FIRED in the trace of at least one case.
type Coverage struct {
	Rules   int `json:"rules"`
	Covered int `json:"covered"`
	// Uncovered are the ids of the rules no case reaches, in document order.
	Uncovered []string `json:"uncovered"`
}

// ParseTestCases decodes and checks a test-cases document, JSON or YAML by
// the extension of name. Names must be unique, so a failure names one case.
func ParseTestCases(name string, raw []byte) ([]TestCase, error) {
	doc, err := spec.Decode(name, raw)
	if err != nil {
		return nil, err
	}
	schema, err := spec.Schema(spec.TestCasesSchema)
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(doc); err != nil {
		return nil, fmt.Errorf("%s: %s", name, firstLine(lastLeaf(err)))
	}
	var cases []TestCase
	seen := map[string]bool{}
	for _, t := range doc.(map[string]any)["tests"].([]any) {
		m := t.(map[string]any)
		c := TestCase{Name: m["name"].(string), Input: m["input"].(map[string]any), Expect: m["expect"].(map[string]any)}
		if seen[c.Name] {
			return nil, fmt.Errorf("%s: two test cases are named %q", name, c.Name)
		}
		seen[c.Name] = true
		if si, ok := m["standIns"].(map[string]any); ok && len(si) > 0 {
			c.StandIns = evaluator.StandIns{}
			for node, a := range si {
				c.StandIns[node] = a.(map[string]any)
			}
		}
		cases = append(cases, c)
	}
	return cases, nil
}

// RunTests evaluates every case and compares the output with what the case
// expects. Only the parts a case names are compared.
func (p *Policy) RunTests(cases []TestCase) TestReport {
	rep := TestReport{Passed: true, Total: len(cases), Results: []TestResult{}}
	fired := map[string]bool{}
	for _, c := range cases {
		out := p.EvaluateContext(evaluator.WithStandIns(context.Background(), c.StandIns), c.Input)
		markFired(fired, out.Trace.Evaluated)
		res := TestResult{Name: c.Name, Output: out}
		if err := p.CheckStandIns(c.StandIns); err != nil {
			res.Failures = append(res.Failures, "standIns: "+err.Error())
		}
		keys := make([]string, 0, len(c.Expect))
		for k := range c.Expect {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			want := c.Expect[k]
			var got any
			switch k {
			case "status":
				got = out.Status
			case "outcome":
				got = out.Outcome
			case "reason":
				got = out.Reason
			case "obligations":
				got = out.Obligations
			case "defaultApplied":
				got = out.Trace.DefaultApplied
			case "onIndeterminateApplied":
				got = out.Trace.OnIndeterminateApplied
			case "rule":
				fired := false
				for _, n := range out.Trace.Evaluated {
					fired = fired || (n.Rule == want && n.Status == Fired)
				}
				if !fired {
					res.Failures = append(res.Failures, fmt.Sprintf("rule: %v did not fire", want))
				}
				continue
			}
			if !jsonEqual(want, got) {
				res.Failures = append(res.Failures, fmt.Sprintf("%s: expected %s, got %s", k, compact(want), compact(got)))
			}
		}
		res.Passed = len(res.Failures) == 0
		if !res.Passed {
			rep.Passed = false
			rep.Failed++
		}
		rep.Results = append(rep.Results, res)
	}
	rep.Coverage = p.coverage(fired)
	return rep
}

// markFired records the rules that were FIRED in a trace. Only this policy's
// own trace is read: the trace of a reference is not descended into, so a
// rule of the other policy with the same id is not counted here.
func markFired(fired map[string]bool, trace []TraceNode) {
	for _, n := range trace {
		if n.Status == Fired {
			fired[n.Rule] = true
		}
	}
}

// coverage counts the rules of this policy against the rules that fired.
func (p *Policy) coverage(fired map[string]bool) Coverage {
	ids := p.ruleIDs()
	c := Coverage{Rules: len(ids), Uncovered: []string{}}
	for _, id := range ids {
		if fired[id] {
			c.Covered++
		} else {
			c.Uncovered = append(c.Uncovered, id)
		}
	}
	return c
}

// ruleIDs are the ids of the leaf rules of this policy's own document, in
// document order: rules, table rows, evaluator leaves and references. Rule
// sets and tables are containers and are not listed. Ids are unique within a
// policy (DUPLICATE_RULE_ID), so an id names one rule.
func (p *Policy) ruleIDs() []string {
	ids := []string{}
	var walk func(n *node)
	walk = func(n *node) {
		if n == nil {
			return
		}
		if n.set {
			for _, child := range n.children {
				walk(child)
			}
			return
		}
		ids = append(ids, n.id)
	}
	walk(p.root)
	return ids
}

// Summary is the failed cases as text, one line per difference.
func (r TestReport) Summary() string {
	var b strings.Builder
	for _, res := range r.Results {
		for _, f := range res.Failures {
			fmt.Fprintf(&b, "%s: %s\n", res.Name, f)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func compact(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}

// normalize turns any JSON-like value into the values encoding/json decodes
// with UseNumber, so values from different decoders compare.
func normalize(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out any
	if dec.Decode(&out) != nil {
		return v
	}
	return out
}

// jsonEqual compares two JSON values. Numbers compare by value, so 1 and
// 1.0 are equal.
func jsonEqual(a, b any) bool { return plainEqual(normalize(a), normalize(b)) }

func plainEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		if x.String() == y.String() {
			return true
		}
		fx, ex := x.Float64()
		fy, ey := y.Float64()
		return ex == nil && ey == nil && fx == fy
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, has := y[k]
			if !has || !plainEqual(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !plainEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	}
	return a == b
}

// CheckStandIns reports a stand-in answer for a node that is not an
// evaluator leaf of the policy, which would otherwise be ignored silently.
func (p *Policy) CheckStandIns(s evaluator.StandIns) error {
	known := map[string]bool{}
	for _, l := range p.leaves {
		known[l.Node] = true
	}
	var bad []string
	for node := range s {
		if !known[node] {
			bad = append(bad, node)
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		return fmt.Errorf("%s is not an evaluator leaf of this policy", strings.Join(bad, ", "))
	}
	return nil
}

// ParseStandIns checks stand-in answers given outside a test-cases
// document, in a test run or a replay, against the same schema.
func ParseStandIns(v map[string]any) (evaluator.StandIns, error) {
	if len(v) == 0 {
		return nil, nil
	}
	cases, err := ParseTestCases("standIns.json", mustJSON(map[string]any{"tests": []any{map[string]any{
		"name": "standIns", "input": map[string]any{}, "standIns": v, "expect": map[string]any{"status": Fired}}}}))
	if err != nil {
		return nil, fmt.Errorf("standIns: %s", strings.TrimPrefix(err.Error(), "standIns.json: "))
	}
	return cases[0].StandIns, nil
}

func mustJSON(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}
