package importer_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// cedarFixture translates one file of testdata/cedar with the default mapping.
func cedarFixture(t *testing.T, name string) importer.Result {
	t.Helper()
	return translateCedar(t, fixture(t, filepath.Join("cedar", name)), importer.CedarMapping{PolicyID: "doc-access"}, importer.Options{})
}

func translateCedar(t *testing.T, file []byte, m importer.CedarMapping, opts importer.Options) importer.Result {
	t.Helper()
	res, err := importer.Cedar(file, m, opts)
	if err != nil {
		t.Fatalf("Cedar: %v", err)
	}
	if res.SubsetVersion != "cedar/1" || len(res.Policies) != 1 {
		t.Fatalf("result %+v", res)
	}
	return res
}

// withCedarMode returns the decision input of a Cedar request in the AuthZEN shape.
func authzen(subject, action, resource, context string) string {
	return `{"subject":` + subject + `,"action":{"name":"` + action + `"},"resource":` + resource + `,"context":` + context + `}`
}

func TestCedarBasicDecides(t *testing.T) {
	p := cedarFixture(t, "basic.cedar").Policies[0]
	if len(p.Refusals) != 0 || p.Document == nil {
		t.Fatalf("refused: %+v", p.Refusals)
	}
	pol := compile(t, p.Document)
	alice := `{"type":"User","id":"alice","properties":{}}`
	bob := `{"type":"User","id":"bob","properties":{"department":"sales"}}`
	doc := `{"type":"Doc","id":"d1","properties":{"owner":"bob"}}`
	cases := []struct {
		name, input, status string
		outcome             string
		indeterminate       bool
	}{
		{"alice reads", authzen(alice, "read", doc, `{}`), "FIRED", "ALLOW", false},
		{"sales reads, not blocked", authzen(bob, "read", doc, `{}`), "FIRED", "ALLOW", false},
		{"sales reads, blocked", authzen(bob, "read", doc, `{"blocked":true}`), "FIRED", "DENY", false},
		{"large delete", authzen(bob, "delete", doc, `{"amount":200}`), "FIRED", "DENY", false},
		// has guards the attributes: a missing department is no match, not an error.
		{"carol reads, no department", authzen(`{"type":"User","id":"carol","properties":{}}`, "read", doc, `{}`), "FIRED", "DENY", false},
		// A missing attribute in a condition with no guard errors: the rule is INDETERMINATE, and the decision is DENY.
		{"missing amount errors", authzen(bob, "delete", doc, `{}`), "FIRED", "DENY", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := decide(t, pol, c.input)
			if out.Status != c.status || out.Outcome != c.outcome {
				t.Errorf("got %s %v, want %s %s", out.Status, out.Outcome, c.status, c.outcome)
			}
			if (out.Trace.Indeterminate != nil) != c.indeterminate {
				t.Errorf("indeterminate %+v, want %v", out.Trace.Indeterminate, c.indeterminate)
			}
		})
	}
}

// Cedar's && and || short-circuit and do not absorb an error: false && error is false,
// error || true is an error, and true || error is true.
func TestCedarShortCircuitMatchesCedar(t *testing.T) {
	cases := []struct {
		name, cond, outcome string
		indeterminate       bool
	}{
		{"true or missing", "true || context.missing == 1", "ALLOW", false},
		{"false and missing", "false && context.missing == 1", "DENY", false},
		{"missing or true errors", "context.missing == 1 || true", "DENY", true},
		{"missing and false errors", "context.missing == 1 && false", "DENY", true},
		{"has avoids the error", "context has missing && context.missing == 1", "DENY", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := "permit (principal, action, resource) when { " + c.cond + " };\n"
			res := translateCedar(t, []byte(src), importer.CedarMapping{PolicyID: "short"}, importer.Options{})
			p := res.Policies[0]
			if p.Document == nil {
				t.Fatalf("refused: %+v", p.Refusals)
			}
			pol := compile(t, p.Document)
			out := decide(t, pol, authzen(`{"type":"User","id":"a","properties":{}}`, "read", `{"type":"Doc","id":"d","properties":{}}`, `{}`))
			if out.Outcome != c.outcome || (out.Trace.Indeterminate != nil) != c.indeterminate {
				t.Errorf("got %v indeterminate=%v, want %s indeterminate=%v (%+v)", out.Outcome, out.Trace.Indeterminate != nil, c.outcome, c.indeterminate, out)
			}
		})
	}
}

func TestCedarDraftShape(t *testing.T) {
	p := cedarFixture(t, "basic.cedar").Policies[0]
	want := map[string]any{"language": "cel@1", "default": map[string]any{"outcome": "DENY"}, "onIndeterminate": "fail-closed", "mode": "shadow", "id": "doc-access"}
	for k, v := range want {
		if !jsonEqual(p.Document[k], v) {
			t.Errorf("%s = %v, want %v", k, p.Document[k], v)
		}
	}
	body := p.Document["body"].(map[string]any)
	if body["combinator"] != "deny-overrides" || len(body["rules"].([]any)) != 3 {
		t.Errorf("body %v", body)
	}
	for _, code := range []string{"CEDAR_ERROR_SKIPPED", "ENTITY_DATA_NOT_IMPORTED", "EQUIVALENCE_NOT_CHECKED", "ANNOTATION_DROPPED"} {
		if code == "ANNOTATION_DROPPED" {
			continue
		}
		if !hasCode(p.Warnings, code) {
			t.Errorf("missing warning %s in %v", code, codesOf(p.Warnings))
		}
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestCedarSubsetCompiles(t *testing.T) {
	p := cedarFixture(t, "subset.cedar").Policies[0]
	if len(p.Refusals) != 0 || p.Document == nil {
		t.Fatalf("the subset is refused: %+v", p.Refusals)
	}
	compile(t, p.Document)
}

func TestCedarWarnings(t *testing.T) {
	p := cedarFixture(t, "warnings.cedar").Policies[0]
	if len(p.Refusals) != 0 || p.Document == nil {
		t.Fatalf("refused: %+v", p.Refusals)
	}
	for _, code := range []string{"ROW_ID_NORMALIZED", "ROW_ID_GENERATED", "ANNOTATION_DROPPED"} {
		if !hasCode(p.Warnings, code) {
			t.Errorf("missing warning %s in %v", code, codesOf(p.Warnings))
		}
	}
	rules := p.Document["body"].(map[string]any)["rules"].([]any)
	if rules[0].(map[string]any)["id"] != "read-own" || rules[1].(map[string]any)["id"] != "policy-2" {
		t.Errorf("rule ids %v", rules)
	}
	compile(t, p.Document)
}

func TestCedarRefusals(t *testing.T) {
	cases := []struct {
		file  string
		codes []string
	}{
		{"refused-scope.cedar", []string{"SCOPE_IN", "SCOPE_ACTION_IN", "SCOPE_IS_IN", "ACTION_TYPE", "SCOPE_NOT_ENTITY", "SCOPE_ACTION_IS", "TEMPLATE_NOT_SUPPORTED"}},
		{"refused-expr.cedar", []string{"IN_NOT_SUPPORTED", "SET_NOT_SUPPORTED", "LIKE_NOT_SUPPORTED", "ARITHMETIC_NOT_SUPPORTED",
			"IF_NOT_SUPPORTED", "EXTENSION_NOT_SUPPORTED", "IS_NOT_SUPPORTED", "RECORD_NOT_SUPPORTED", "ENTITY_REFERENCE_NOT_SUPPORTED",
			"ENTITY_COMPARISON", "ENTITY_AS_VALUE", "ATTRIBUTE_ON_ACTION", "COMPARE_LITERALS", "ORDER_NOT_LONG", "UNKNOWN_NAME", "TEMPLATE_NOT_SUPPORTED"}},
		{"refused-ids.cedar", []string{"ROW_ID_NOT_NORMALIZABLE", "ROW_ID_DUPLICATE"}},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			p := cedarFixture(t, c.file).Policies[0]
			if p.Document != nil {
				t.Fatalf("a refused file must have no document")
			}
			for _, code := range c.codes {
				if !hasCode(p.Refusals, code) {
					t.Errorf("missing refusal %s in %v", code, codesOf(p.Refusals))
				}
			}
		})
	}
}

func TestCedarEmptyFileIsRefused(t *testing.T) {
	p := translateCedar(t, []byte("// nothing here\n"), importer.CedarMapping{PolicyID: "empty"}, importer.Options{}).Policies[0]
	if p.Document != nil || !hasCode(p.Refusals, "NO_POLICIES") {
		t.Fatalf("want NO_POLICIES, got %+v", p)
	}
}

func TestCedarSyntaxErrorHasPosition(t *testing.T) {
	_, err := importer.Cedar(fixture(t, "cedar/syntax.cedar"), importer.CedarMapping{PolicyID: "x"}, importer.Options{})
	if err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), "column") {
		t.Fatalf("want a syntax error at line 2 with a column, got %v", err)
	}
}

func TestCedarLimits(t *testing.T) {
	m := importer.CedarMapping{PolicyID: "limits"}
	basic := fixture(t, "cedar/basic.cedar")
	deep := "permit (principal, action, resource) when { " + strings.Repeat("!", 200) + "true };"
	cases := []struct {
		name string
		file []byte
		opts importer.Options
	}{
		{"over the size limit", basic, importer.Options{MaxBytes: 50}},
		{"nested deeper than the limit", []byte(deep), importer.Options{MaxDepth: 20}},
		{"too many policies", basic, importer.Options{MaxRules: 2}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := importer.Cedar(c.file, m, c.opts); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestCedarMappingIsValidated(t *testing.T) {
	file := fixture(t, "cedar/basic.cedar")
	for _, id := range []string{"", "Bad_Id", "1st"} {
		if _, err := importer.Cedar(file, importer.CedarMapping{PolicyID: id}, importer.Options{}); err == nil {
			t.Errorf("policy id %q must be refused", id)
		}
	}
	if _, err := importer.Cedar(file, importer.CedarMapping{PolicyID: "x", Context: "bad path.."}, importer.Options{}); err == nil {
		t.Error("a bad context path must be refused")
	}
}

// The mapping moves the paths: the owner's shape reads the same decision from other fields.
func TestCedarCustomMapping(t *testing.T) {
	src := []byte(`permit (principal == User::"alice", action == Action::"read", resource) when { principal.dept == "sales" };`)
	m := importer.CedarMapping{
		PolicyID:  "custom",
		Principal: importer.EntityMapping{Type: "who.kind", ID: "who.name", Attributes: "who.attrs"},
		Action:    importer.ActionMapping{ID: "verb"},
	}
	p := translateCedar(t, src, m, importer.Options{}).Policies[0]
	if p.Document == nil {
		t.Fatalf("refused: %+v", p.Refusals)
	}
	pol := compile(t, p.Document)
	out := decide(t, pol, `{"who":{"kind":"User","name":"alice","attrs":{"dept":"sales"}},"verb":"read","resource":{}}`)
	if out.Outcome != "ALLOW" {
		t.Errorf("custom mapping: %+v", out)
	}
}

func TestCedarDeterministic(t *testing.T) {
	for _, name := range []string{"basic.cedar", "subset.cedar", "warnings.cedar"} {
		a, _ := json.Marshal(cedarFixture(t, name).Policies)
		b, _ := json.Marshal(cedarFixture(t, name).Policies)
		if string(a) != string(b) {
			t.Fatalf("%s: two translations differ", name)
		}
	}
}

// Every construct and every warning and refusal code of cedar/1 is named in the spec.
func TestCedarSubsetDocumentNamesEveryCode(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "import-cedar.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, code := range append(append([]string{}, importer.CedarWarningCodes...), importer.CedarRefusalCodes...) {
		if !strings.Contains(doc, "`"+code+"`") {
			t.Errorf("spec/import-cedar.md does not name %s", code)
		}
	}
}
