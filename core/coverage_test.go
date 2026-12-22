package core_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core"
)

// coverageRun compiles a policy document and runs the saved cases, both
// written as YAML. Compile failures fail the test: these policies are valid.
func coverageRun(t *testing.T, doc, cases string) core.TestReport {
	t.Helper()
	d, err := core.ParseDocument("policy.yaml", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, issues := core.Compile(d, cel, core.Options{})
	if p == nil {
		t.Fatalf("compile: %v", issues)
	}
	return runCases(t, p, cases)
}

func runCases(t *testing.T, p *core.Policy, cases string) core.TestReport {
	t.Helper()
	list, err := core.ParseTestCases("tests.yaml", []byte(cases))
	if err != nil {
		t.Fatal(err)
	}
	return p.RunTests(list)
}

// Three rules in a first-match rule set. A case that fires r1 never reaches
// r2 or r3, so they are the rules the cases do not reach.
const coverageSet = `
id: coverage-set
scope: { kind: deployment }
inputSchema: { type: object, properties: { a: { type: integer } } }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  rules:
  - { id: r1, when: input.a == 1, then: { outcome: DENY } }
  - { id: r2, when: input.a == 2, then: { outcome: DENY } }
  - { id: r3, when: input.a == 3, then: { outcome: ALLOW } }
default: { outcome: ALLOW }
onIndeterminate: fail-closed
mode: enforce
`

func TestCoverageAllRulesReached(t *testing.T) {
	rep := coverageRun(t, coverageSet, `
tests:
- {name: one, input: {a: 1}, expect: {outcome: DENY}}
- {name: two, input: {a: 2}, expect: {outcome: DENY}}
- {name: three, input: {a: 3}, expect: {outcome: ALLOW}}
`)
	want := core.Coverage{Rules: 3, Covered: 3, Uncovered: []string{}}
	if !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("coverage %+v, want %+v", rep.Coverage, want)
	}
	// Without references the count is the count of Rules().
	d, err := core.ParseDocument("policy.yaml", []byte(coverageSet))
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := core.Compile(d, cel, core.Options{}); p == nil || p.Rules() != rep.Coverage.Rules {
		t.Errorf("Rules() is %d, coverage counts %d", p.Rules(), rep.Coverage.Rules)
	}
}

func TestCoverageSomeRulesNeverFire(t *testing.T) {
	// r1 fires first, so r2 and r3 are never reached. A failing case still
	// counts: the rule fired, whether or not the case passed.
	rep := coverageRun(t, coverageSet, `
tests:
- {name: one, input: {a: 1}, expect: {outcome: ALLOW}}
`)
	if rep.Passed {
		t.Fatal("the case is meant to fail")
	}
	want := core.Coverage{Rules: 3, Covered: 1, Uncovered: []string{"r2", "r3"}}
	if !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("coverage %+v, want %+v", rep.Coverage, want)
	}
}

func TestCoverageNoCasesReachesNothing(t *testing.T) {
	rep := coverageRun(t, coverageSet, `tests: []`)
	want := core.Coverage{Rules: 3, Covered: 0, Uncovered: []string{"r1", "r2", "r3"}}
	if !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("coverage %+v, want %+v", rep.Coverage, want)
	}
	raw, err := json.Marshal(core.TestReport{Coverage: core.Coverage{Uncovered: []string{}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); !strings.Contains(got, `"coverage":{"rules":0,"covered":0,"uncovered":[]}`) {
		t.Errorf("uncovered is an array, never null: %s", got)
	}
}

// A rule set is not counted; the rules in it are. The leaf is a rule of the
// set too, so an evaluator leaf answered by its stand-in counts as reached.
func TestCoverageRuleSetCountsItsChildren(t *testing.T) {
	doc := `
id: coverage-set-children
scope: { kind: deployment }
inputSchema: { type: object, properties: { a: { type: integer } } }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  rules:
  - { id: local, when: input.a == 1, then: { outcome: ALLOW } }
  - kind: evaluator
    id: risk-check
    evaluator: risk-engine
    type: engine
    timeout: 50ms
    breaker: {failures: 2, cooldown: 100ms}
default: { outcome: DENY }
onIndeterminate: fail-closed
mode: enforce
`
	d, err := core.ParseDocument("set.yaml", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, issues := core.Compile(d, cel, core.Options{})
	if p == nil {
		t.Fatalf("compile: %v", issues)
	}
	rep := runCases(t, p, `
tests:
- {name: local, input: {a: 1}, expect: {outcome: ALLOW}}
`)
	want := core.Coverage{Rules: 2, Covered: 1, Uncovered: []string{"risk-check"}}
	if !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("coverage %+v, want %+v", rep.Coverage, want)
	}
}

// Decision tables: first stops at the first matching row; collect looks at
// every row, so each matching row is reached.
func TestCoverageDecisionTableHitPolicies(t *testing.T) {
	first := `
id: coverage-first
scope: { kind: deployment }
inputSchema: { type: object, properties: { tier: { type: string } } }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: table
  hitPolicy: first
  columns:
  - { id: tier, label: Tier }
  rows:
  - { id: gold, when: { tier: input.tier == "gold" }, then: { outcome: ALLOW } }
  - { id: any, when: { tier: "true" }, then: { outcome: DENY } }
default: { outcome: DENY }
onIndeterminate: fail-closed
mode: enforce
`
	rep := coverageRun(t, first, `
tests:
- {name: gold, input: {tier: gold}, expect: {outcome: ALLOW}}
`)
	if want := (core.Coverage{Rules: 2, Covered: 1, Uncovered: []string{"any"}}); !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("first: coverage %+v, want %+v", rep.Coverage, want)
	}
	rep = coverageRun(t, first, `
tests:
- {name: gold, input: {tier: gold}, expect: {outcome: ALLOW}}
- {name: silver, input: {tier: silver}, expect: {outcome: DENY}}
`)
	if want := (core.Coverage{Rules: 2, Covered: 2, Uncovered: []string{}}); !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("first, both rows: coverage %+v, want %+v", rep.Coverage, want)
	}

	collect := `
id: coverage-collect
scope: { kind: deployment }
inputSchema: { type: object, properties: { tier: { type: string } } }
language: cel@1
outcomeType: { kind: value, schema: { type: array, items: { type: string } } }
body:
  kind: table
  hitPolicy: collect
  columns:
  - { id: tier, label: Tier }
  rows:
  - { id: gold, when: { tier: input.tier == "gold" }, then: { outcome: gold } }
  - { id: vip, when: { tier: input.tier == "gold" }, then: { outcome: vip } }
  - { id: silver, when: { tier: input.tier == "silver" }, then: { outcome: silver } }
default: none
onIndeterminate: error
mode: enforce
`
	rep = coverageRun(t, collect, `
tests:
- {name: gold, input: {tier: gold}, expect: {outcome: [gold, vip]}}
`)
	if want := (core.Coverage{Rules: 3, Covered: 2, Uncovered: []string{"silver"}}); !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("collect: coverage %+v, want %+v", rep.Coverage, want)
	}
}

// An evaluator leaf is covered when its stand-in answers FIRED. A stand-in
// that does not apply, or that is an error (INDETERMINATE), does not count.
func TestCoverageEvaluatorLeafWithStandIn(t *testing.T) {
	p, issues := compileLeaf(t, engineLeaf, "enforce", nil)
	if p == nil {
		t.Fatal(issues)
	}
	fired := runCases(t, p, `
tests:
- name: denies
  input: {}
  standIns: {risk-check: {status: FIRED, outcome: DENY, reason: no}}
  expect: {outcome: DENY}
`)
	if !reflect.DeepEqual(fired.Coverage, core.Coverage{Rules: 1, Covered: 1, Uncovered: []string{}}) {
		t.Errorf("fired stand-in: %+v", fired.Coverage)
	}
	notApplicable := runCases(t, p, `
tests:
- name: not applicable
  input: {}
  standIns: {risk-check: {status: NOT_APPLICABLE}}
  expect: {outcome: ALLOW}
`)
	if !reflect.DeepEqual(notApplicable.Coverage, core.Coverage{Rules: 1, Covered: 0, Uncovered: []string{"risk-check"}}) {
		t.Errorf("not applicable stand-in: %+v", notApplicable.Coverage)
	}
	failed := runCases(t, p, `
tests:
- name: error
  input: {}
  standIns: {risk-check: {error: down}}
  expect: {status: INDETERMINATE}
`)
	if !reflect.DeepEqual(failed.Coverage, core.Coverage{Rules: 1, Covered: 0, Uncovered: []string{"risk-check"}}) {
		t.Errorf("error stand-in is INDETERMINATE, not covered: %+v", failed.Coverage)
	}
}

// A reference is one rule of this policy and counts when it fired. The
// rules of the referenced policy are not counted, so the count differs from
// Rules(), which adds them.
func TestCoverageReferenceCountsOnlyTheReference(t *testing.T) {
	inner := `
id: inner
scope: { kind: deployment }
inputSchema: { type: object, properties: { a: { type: integer } } }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: rule
  id: inner-rule
  when: input.a == 2
  then: { outcome: DENY }
default: none
onIndeterminate: fail-closed
mode: enforce
`
	outer := `
id: outer
scope: { kind: deployment }
inputSchema: { type: object, properties: { a: { type: integer } } }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  rules:
  - { id: local, when: input.a == 1, then: { outcome: ALLOW } }
  - { kind: policy, id: call-inner, policy: inner, use: rules }
default: { outcome: ALLOW }
onIndeterminate: fail-closed
mode: enforce
`
	lookup := func(string) (map[string]any, error) {
		return core.ParseDocument("inner.yaml", []byte(inner))
	}
	d, err := core.ParseDocument("outer.yaml", []byte(outer))
	if err != nil {
		t.Fatal(err)
	}
	p, issues := (&core.Linker{Engines: cel, Lookup: lookup}).Compile(d)
	if p == nil {
		t.Fatal(issues)
	}
	rep := runCases(t, p, `
tests:
- {name: inner denies, input: {a: 2}, expect: {outcome: DENY}}
`)
	want := core.Coverage{Rules: 2, Covered: 1, Uncovered: []string{"local"}}
	if !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("coverage %+v, want %+v", rep.Coverage, want)
	}
	if p.Rules() != 3 {
		t.Errorf("Rules() counts the referenced rule too: %d", p.Rules())
	}
}

// INDETERMINATE does not cover a rule, also when onChildIndeterminate used
// an outcome in its place. The rules after it are never reached.
func TestCoverageIndeterminateIsNotCovered(t *testing.T) {
	doc := `
id: coverage-indeterminate
scope: { kind: deployment }
inputSchema: { type: object, properties: { a: { type: integer } } }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  onChildIndeterminate: { outcome: DENY }
  rules:
  - { id: r1, when: input.a == 1, then: { outcome: ALLOW } }
  - { id: r2, when: input.a == 2, then: { outcome: ALLOW } }
default: { outcome: ALLOW }
onIndeterminate: fail-closed
mode: enforce
`
	// Without a: the expression fails, so r1 is INDETERMINATE.
	rep := coverageRun(t, doc, `
tests:
- {name: missing, input: {}, expect: {outcome: DENY}}
`)
	if want := (core.Coverage{Rules: 2, Covered: 0, Uncovered: []string{"r1", "r2"}}); !reflect.DeepEqual(rep.Coverage, want) {
		t.Errorf("coverage %+v, want %+v", rep.Coverage, want)
	}
}
