package core_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core"
)

// validatorDouble stands in for the JSON Schema input validator (FR-6.13,
// ADR-015). It refuses an input whose tier is "refused", with one violation,
// and it refuses to compile a schema whose title is "refuse".
type validatorDouble struct{ compiles int }

func (d *validatorDouble) Compile(schema map[string]any) (core.InputSchema, error) {
	d.compiles++
	if schema["title"] == "refuse" {
		return nil, errors.New("the double refuses this schema")
	}
	return doubleSchema{}, nil
}

type doubleSchema struct{}

func (doubleSchema) Violations(input map[string]any) []core.Violation {
	if input["tier"] == "refused" {
		return []core.Violation{{Path: "/tier", Message: "the double refuses this tier"}}
	}
	return nil
}

// compileWithDouble compiles a policy whose inputSchema has the given title,
// through the validator double.
func compileWithDouble(t *testing.T, title string, d *validatorDouble) (*core.Policy, core.Issues) {
	t.Helper()
	doc, err := core.ParseDocument("p.yaml", []byte(`
id: p
version: 1
scope: { kind: test }
inputSchema: { title: `+title+`, type: object, properties: { tier: { type: string } } }
language: cel@1
mode: enforce
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - { id: gold, when: 'input.tier == "gold"', then: { outcome: ALLOW } }
default: { outcome: DENY }
onIndeterminate: fail-closed
`))
	if err != nil {
		t.Fatal(err)
	}
	return core.Compile(doc, cel, core.Options{InputValidator: d})
}

// A policy decided through the validator double: an accepted input is
// decided by its rule, a refused input is INDETERMINATE with cause
// INVALID_INPUT and the first violation as its message.
func TestPolicyDecidesThroughAnInputValidatorDouble(t *testing.T) {
	d := &validatorDouble{}
	p, issues := compileWithDouble(t, "accept", d)
	if p == nil {
		t.Fatal(issues)
	}
	if d.compiles != 1 {
		t.Fatalf("the double compiled the schema %d times, want 1", d.compiles)
	}

	accepted := p.Evaluate(map[string]any{"tier": "gold"})
	if accepted.Status != core.Fired || accepted.Outcome != "ALLOW" {
		t.Fatalf("accepted input: got status %v outcome %v, want Fired ALLOW", accepted.Status, accepted.Outcome)
	}

	refused := p.Evaluate(map[string]any{"tier": "refused"})
	ind := refused.Trace.Indeterminate
	if ind == nil || ind.Cause != core.CauseInvalidInput {
		t.Fatalf("refused input: got trace %+v, want INDETERMINATE with cause INVALID_INPUT", refused.Trace.Indeterminate)
	}
	if want := "/tier: the double refuses this tier"; ind.Message != want {
		t.Fatalf("refused input: message %q, want %q", ind.Message, want)
	}
	if err := p.ConvertInput(map[string]any{"tier": "refused"}); err == nil || !strings.Contains(err.Error(), "the double refuses this tier") {
		t.Fatalf("ConvertInput: got %v, want the double's violation", err)
	}
}

// A schema the validator cannot compile is INVALID_INPUT_SCHEMA at compile
// time, and no policy is returned.
func TestSchemaTheValidatorCannotCompileIsInvalidInputSchema(t *testing.T) {
	d := &validatorDouble{}
	p, issues := compileWithDouble(t, "refuse", d)
	if p != nil {
		t.Fatal("a policy with a refused schema was compiled")
	}
	found := false
	for _, is := range issues {
		if is.Code == "INVALID_INPUT_SCHEMA" && is.Path == "/inputSchema" && strings.Contains(is.Message, "the double refuses this schema") {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues %+v do not contain INVALID_INPUT_SCHEMA at /inputSchema", issues)
	}
}
