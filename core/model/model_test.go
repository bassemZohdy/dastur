package model

import (
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/spec"
)

func mustParse(t *testing.T, name string) *Declaration {
	t.Helper()
	raw, err := spec.Files.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(raw)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d
}

func hasCode(issues []Issue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

func TestDeclarationValid(t *testing.T) {
	d := mustParse(t, "examples/models/valid/fraud-signal.yaml")
	if issues := d.Validate(); len(issues) != 0 {
		t.Fatalf("valid declaration has issues: %+v", issues)
	}
	if d.Name != "fraud-signal" || d.Version != 3 || d.Kind != "system-one" || d.Locality != "external" {
		t.Errorf("identity fields: %+v", d)
	}
	if d.PinnedModel != "jev-1.14.0" {
		t.Errorf("PinnedModel = %q", d.PinnedModel)
	}
	if len(d.Questions) != 2 || d.Questions[1].ID != "channel" || len(d.Questions[1].Options) != 3 {
		t.Errorf("questions: %+v", d.Questions)
	}
	if d.Defaults.Timeout != "800ms" || d.Defaults.Breaker == nil || d.Defaults.Breaker.Failures != 5 ||
		d.Defaults.Breaker.Cooldown != "30s" || d.Defaults.OnUnavailable != "indeterminate" {
		t.Errorf("defaults: %+v", d.Defaults)
	}
	if d.ExternalApproval == nil || d.ExternalApproval.RequestedBy != "alice" || d.ExternalApproval.ApprovedBy != "bob" {
		t.Errorf("approval: %+v", d.ExternalApproval)
	}
}

func TestDeclarationValidOthers(t *testing.T) {
	for _, name := range []string{
		"examples/models/valid/tone-scorer.yaml",
		"examples/models/valid/support-llm.yaml",
	} {
		d := mustParse(t, name)
		if issues := d.Validate(); len(issues) != 0 {
			t.Errorf("%s has issues: %+v", name, issues)
		}
	}
	if d := mustParse(t, "examples/models/valid/tone-scorer.yaml"); !d.Disabled {
		t.Error("tone-scorer must parse as disabled")
	}
}

// The invalid examples are checked here too: a semantic-layer example must
// produce a Validate issue, a schema-layer one must not be accepted by Parse
// plus Validate without the schema catching it first (spec/model_test.go).
func TestDeclarationInvalidExamplesSemantic(t *testing.T) {
	manifest, err := spec.ReadDoc("examples/models/invalid/expect.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range manifest.(map[string]any)["cases"].([]any) {
		m := c.(map[string]any)
		if m["layer"] != "semantic" {
			continue
		}
		name := "examples/models/invalid/" + m["file"].(string)
		d := mustParse(t, name)
		if issues := d.Validate(); len(issues) == 0 {
			t.Errorf("%s is a semantic case and Validate accepted it", name)
		}
	}
}

func TestDeclarationInvalid(t *testing.T) {
	const base = `name: fraud-signal
version: 3
kind: system-one
locality: internal
pinnedModel: jev-1.14.0
questions:
  - id: is-fraud
    type: yes-no
`
	cases := []struct {
		name string
		doc  string
		code string
	}{
		{"unknown kind", strings.Replace(base, "kind: system-one", "kind: classifier", 1), "MODEL_KIND"},
		{"unknown locality", strings.Replace(base, "locality: internal", "locality: cloud", 1), "MODEL_LOCALITY"},
		{"bad name", strings.Replace(base, "name: fraud-signal", "name: Fraud Signal", 1), "MODEL_NAME"},
		{"zero version", strings.Replace(base, "version: 3", "version: 0", 1), "MODEL_VERSION"},
		{"empty pin", strings.Replace(base, "pinnedModel: jev-1.14.0", "pinnedModel: \"\"", 1), "MODEL_PIN"},
		{"duplicate question id", base + "  - id: is-fraud\n    type: yes-no\n", "MODEL_QUESTION_DUPLICATE"},
		{"bad question id", strings.Replace(base, "id: is-fraud", "id: Is_Fraud", 1), "MODEL_QUESTION_ID"},
		{"unknown question type", strings.Replace(base, "type: yes-no", "type: box", 1), "MODEL_QUESTION_TYPE"},
		{"choice with one option", strings.Replace(base, "type: yes-no", "type: choice\n    options: [web]", 1), "MODEL_OPTIONS"},
		{"choice with levels", strings.Replace(base, "type: yes-no", "type: choice\n    options: [web, app]\n    levels: [a, b]", 1), "MODEL_QUESTION_SHAPE"},
		{"scale with one level", strings.Replace(base, "type: yes-no", "type: scale\n    levels: [calm]", 1), "MODEL_LEVELS"},
		{"yes-no with options", strings.Replace(base, "type: yes-no", "type: yes-no\n    options: [a, b]", 1), "MODEL_QUESTION_SHAPE"},
		{"system-one with no questions", strings.Replace(base, "questions:\n  - id: is-fraud\n    type: yes-no\n", "questions: []\n", 1), "MODEL_NO_QUESTIONS"},
		{"alias pin for system-one", strings.Replace(base, "pinnedModel: jev-1.14.0", "pinnedModel: jev-latest", 1), "MODEL_ALIAS_PIN"},
		{"preview alias pin", strings.Replace(base, "pinnedModel: jev-1.14.0", "pinnedModel: jev-preview", 1), "MODEL_ALIAS_PIN"},
		{"approval by the same person", strings.Replace(base, "locality: internal", "locality: external", 1) + "externalApproval:\n  requestedBy: alice\n  approvedBy: alice\n", "MODEL_APPROVAL"},
		{"approval without approver", base + "externalApproval:\n  requestedBy: alice\n", "MODEL_APPROVAL"},
		{"onUnavailable outside the four", base + "defaults:\n  onUnavailable: retry\n", "MODEL_ON_UNAVAILABLE"},
		{"timeout not a duration", base + "defaults:\n  timeout: fast\n", "MODEL_TIMEOUT"},
		{"timeout zero", base + "defaults:\n  timeout: 0ms\n", "MODEL_TIMEOUT"},
		{"breaker without failures", base + "defaults:\n  breaker:\n    cooldown: 5s\n", "MODEL_BREAKER"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := Parse([]byte(c.doc))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			issues := d.Validate()
			if !hasCode(issues, c.code) {
				t.Errorf("want code %s, got %+v", c.code, issues)
			}
		})
	}
}

func TestLLMDeclarationNeedsNoQuestions(t *testing.T) {
	d, err := Parse([]byte("name: support-llm\nversion: 1\nkind: llm\nlocality: internal\npinnedModel: m-2026-06\n"))
	if err != nil {
		t.Fatal(err)
	}
	if issues := d.Validate(); len(issues) != 0 {
		t.Errorf("an llm without questions must be valid: %+v", issues)
	}
}

func TestParseRejectsUnknownFieldsAndNonMappings(t *testing.T) {
	if _, err := Parse([]byte("- just\n- a list\n")); err == nil {
		t.Error("a list is not a declaration")
	}
	if _, err := Parse([]byte("name: x\nversion: 1\nkind: llm\nlocality: internal\npinnedModel: m\nendpoint: http://x\n")); err == nil {
		t.Error("an unknown field must be refused by Parse")
	}
	if _, err := Parse([]byte("{not yaml")); err == nil {
		t.Error("broken input must be refused")
	}
}
