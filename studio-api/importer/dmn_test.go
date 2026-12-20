package importer_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/engine"
	"github.com/bassemZohdy/dastur/core/engine/celgo"
	"github.com/bassemZohdy/dastur/studio-api/importer"
)

var cel = engine.Single{Engine: celgo.MustNew()}

// corpus reads one of the DMN files that run on Camunda 7 in CI (ADR-044 first slice).
func corpus(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "evaluators", "testdata", "dmn", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// fixture reads a small DMN file of this package's testdata.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func translate(t *testing.T, file []byte, opts importer.Options) importer.Result {
	t.Helper()
	res, err := importer.DMN(file, opts)
	if err != nil {
		t.Fatalf("DMN: %v", err)
	}
	if res.SubsetVersion != "dmn/1" {
		t.Fatalf("subset version %q, want dmn/1", res.SubsetVersion)
	}
	return res
}

func only(t *testing.T, res importer.Result, source string) importer.Policy {
	t.Helper()
	for _, p := range res.Policies {
		if p.Source == source {
			return p
		}
	}
	t.Fatalf("no policy translated from decision %q", source)
	return importer.Policy{}
}

func hasCode(fs []importer.Finding, code string) bool {
	for _, f := range fs {
		if f.Code == code {
			return true
		}
	}
	return false
}

func codesOf(fs []importer.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Code)
	}
	sort.Strings(out)
	return out
}

// compile is the repo's own validation: the draft must compile with no error.
func compile(t *testing.T, doc map[string]any) *core.Policy {
	t.Helper()
	p, issues := core.Compile(doc, cel, core.Options{})
	if p == nil || issues.HasErrors() {
		t.Fatalf("the draft does not compile: %v", issues)
	}
	return p
}

// decide evaluates the policy on one JSON input, as the runtime does.
func decide(t *testing.T, p *core.Policy, input string) core.Output {
	t.Helper()
	var in map[string]any
	dec := json.NewDecoder(strings.NewReader(input))
	dec.UseNumber()
	if err := dec.Decode(&in); err != nil {
		t.Fatalf("input %s: %v", input, err)
	}
	return p.Evaluate(in)
}

// dmnInput, dmnOutput and dmnRule describe a one-table DMN file built by buildDMN.
type dmnInput struct{ expr, typeRef string }

type dmnOutput struct{ name, typeRef, values string }

type dmnRule struct {
	id  string
	in  []string
	out []string
}

func escape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// buildDMN writes a DMN 1.3 file with one decision table. Cell texts are escaped as XML text.
func buildDMN(decision, hitPolicy string, ins []dmnInput, outs []dmnOutput, rules []dmnRule) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"+
		"<definitions xmlns=\"https://www.omg.org/spec/DMN/20191111/MODEL/\" id=\"built\" name=\"Built\" namespace=\"https://dastur.example/test/built\">\n"+
		"  <decision id=\"%s\" name=\"%s\">\n    <decisionTable id=\"t\" hitPolicy=\"%s\">\n", decision, decision, hitPolicy)
	for i, in := range ins {
		tr := ""
		if in.typeRef != "" {
			tr = fmt.Sprintf(` typeRef="%s"`, in.typeRef)
		}
		fmt.Fprintf(&b, "      <input id=\"i%d\"><inputExpression id=\"ie%d\"%s><text>%s</text></inputExpression></input>\n", i, i, tr, escape(in.expr))
	}
	for j, out := range outs {
		tr := ""
		if out.typeRef != "" {
			tr = fmt.Sprintf(` typeRef="%s"`, out.typeRef)
		}
		name := ""
		if out.name != "" {
			name = fmt.Sprintf(` name="%s"`, out.name)
		}
		if out.values == "" {
			fmt.Fprintf(&b, "      <output id=\"o%d\"%s%s/>\n", j, name, tr)
			continue
		}
		fmt.Fprintf(&b, "      <output id=\"o%d\"%s%s><outputValues id=\"ov%d\"><text>%s</text></outputValues></output>\n", j, name, tr, j, escape(out.values))
	}
	for k, r := range rules {
		id := ""
		if r.id != "" {
			id = fmt.Sprintf(` id="%s"`, r.id)
		}
		fmt.Fprintf(&b, "      <rule%s>\n", id)
		for i, c := range r.in {
			fmt.Fprintf(&b, "        <inputEntry id=\"c%d_%d_%d\"><text>%s</text></inputEntry>\n", k, i, 0, escape(c))
		}
		for j, c := range r.out {
			fmt.Fprintf(&b, "        <outputEntry id=\"d%d_%d\"><text>%s</text></outputEntry>\n", k, j, escape(c))
		}
		b.WriteString("      </rule>\n")
	}
	b.WriteString("    </decisionTable>\n  </decision>\n</definitions>\n")
	return []byte(b.String())
}

// The two real DMN files, which the engine answers in TestAgainstCamunda.

func TestTransferApprovalDecidesLikeTheEngine(t *testing.T) {
	res := translate(t, corpus(t, "transfer-approval.dmn"), importer.Options{})
	p := only(t, res, "transfer-approval")
	if len(p.Refusals) != 0 || p.Document == nil {
		t.Fatalf("refused: %+v", p.Refusals)
	}
	if p.ID != "transfer-approval" {
		t.Errorf("id %q", p.ID)
	}
	for _, code := range []string{"EXTENSION_IGNORED", "UNIQUE_OVERLAP", "INVALID_INPUT_INDETERMINATE", "MULTIPLE_OUTPUTS_OBJECT", "EQUIVALENCE_NOT_CHECKED"} {
		if !hasCode(p.Warnings, code) {
			t.Errorf("missing warning %s in %v", code, codesOf(p.Warnings))
		}
	}
	pol := compile(t, p.Document)

	// The engine answers the decision output "decision": ALLOW for 200, REVIEW for 2500, and an empty list for 20000.
	out := decide(t, pol, `{"amount": 200}`)
	if out.Status != "FIRED" || out.Outcome.(map[string]any)["decision"] != "ALLOW" || out.Outcome.(map[string]any)["why"] != "Small transfer" {
		t.Errorf("200: %+v", out)
	}
	out = decide(t, pol, `{"amount": 2500}`)
	if out.Status != "FIRED" || out.Outcome.(map[string]any)["decision"] != "REVIEW" || out.Outcome.(map[string]any)["why"] != "A person looks at it" {
		t.Errorf("2500: %+v", out)
	}
	if out := decide(t, pol, `{"amount": 20000}`); out.Status != "NOT_APPLICABLE" {
		t.Errorf("20000: %+v", out)
	}
}

func TestRiskFlagsCollectsLikeTheEngine(t *testing.T) {
	res := translate(t, corpus(t, "risk-flags.dmn"), importer.Options{})
	p := only(t, res, "risk-flags")
	if len(p.Refusals) != 0 || p.Document == nil {
		t.Fatalf("refused: %+v", p.Refusals)
	}
	pol := compile(t, p.Document)
	if out := decide(t, pol, `{"amount": 10}`); out.Status != "NOT_APPLICABLE" {
		t.Errorf("10: %+v", out)
	}
	if out := decide(t, pol, `{"amount": 2000}`); out.Status != "FIRED" || !reflect.DeepEqual(out.Outcome, []any{"large"}) {
		t.Errorf("2000: %+v", out)
	}
	// The engine answers two results here; the draft collects both, in rule order.
	if out := decide(t, pol, `{"amount": 6000}`); out.Status != "FIRED" || !reflect.DeepEqual(out.Outcome, []any{"large", "huge"}) {
		t.Errorf("6000: %+v", out)
	}
}

func TestDraftDefaultsAreTheSafeOnes(t *testing.T) {
	p := only(t, translate(t, corpus(t, "transfer-approval.dmn"), importer.Options{}), "transfer-approval")
	want := map[string]any{"language": "cel@1", "default": "none", "onIndeterminate": "error", "mode": "shadow"}
	for k, v := range want {
		if p.Document[k] != v {
			t.Errorf("%s = %v, want %v", k, p.Document[k], v)
		}
	}
}

func TestDeterministic(t *testing.T) {
	for _, file := range [][]byte{corpus(t, "transfer-approval.dmn"), corpus(t, "risk-flags.dmn"), fixture(t, "warnings.dmn")} {
		a, _ := json.Marshal(translate(t, file, importer.Options{}).Policies)
		b, _ := json.Marshal(translate(t, file, importer.Options{}).Policies)
		if string(a) != string(b) {
			t.Fatalf("two translations of one file differ")
		}
	}
}

// Each FEEL form of the subset, decided by the translated draft.
func TestFEELForms(t *testing.T) {
	cases := []struct {
		name, typeRef, expr, cell string
		yes, no                   []string
	}{
		{"empty entry is any", "integer", "amount", "", []string{`{"amount":5}`, `{}`}, nil},
		{"any", "integer", "amount", "-", []string{`{"amount":5}`, `{}`}, nil},
		{"less than", "integer", "amount", "< 1000", []string{`{"amount":999}`, `{"amount":-1}`}, []string{`{"amount":1000}`, `{"amount":1001}`, `{}`}},
		{"less or equal", "integer", "amount", "<= 1000", []string{`{"amount":1000}`}, []string{`{"amount":1001}`}},
		{"greater", "integer", "amount", "> 1000", []string{`{"amount":1001}`}, []string{`{"amount":1000}`}},
		{"greater or equal", "integer", "amount", ">= 1000", []string{`{"amount":1000}`}, []string{`{"amount":999}`}},
		{"equal", "integer", "amount", "7", []string{`{"amount":7}`}, []string{`{"amount":8}`}},
		{"closed interval", "integer", "amount", "[1000..10000]", []string{`{"amount":1000}`, `{"amount":10000}`, `{"amount":5000}`}, []string{`{"amount":999}`, `{"amount":10001}`}},
		{"open interval", "integer", "amount", "(1000..10000)", []string{`{"amount":1001}`, `{"amount":9999}`}, []string{`{"amount":1000}`, `{"amount":10000}`}},
		{"reversed brackets", "integer", "amount", "]1000..10000[", []string{`{"amount":1001}`}, []string{`{"amount":1000}`, `{"amount":10000}`}},
		{"half open right", "integer", "amount", "[1000..10000)", []string{`{"amount":1000}`, `{"amount":9999}`}, []string{`{"amount":10000}`}},
		{"half open left", "integer", "amount", "(1000..10000]", []string{`{"amount":10000}`, `{"amount":1001}`}, []string{`{"amount":1000}`}},
		{"reversed half open", "integer", "amount", "]1000..10000]", []string{`{"amount":10000}`}, []string{`{"amount":1000}`}},
		{"negative interval", "integer", "amount", "[-10..-1]", []string{`{"amount":-10}`, `{"amount":-1}`}, []string{`{"amount":-11}`, `{"amount":0}`}},
		{"negative comparison", "integer", "amount", "< -5", []string{`{"amount":-6}`}, []string{`{"amount":-5}`, `{"amount":0}`}},
		{"literal list", "integer", "amount", "1, 2, 3", []string{`{"amount":2}`}, []string{`{"amount":4}`}},
		{"list of comparisons", "integer", "amount", "<0, >100", []string{`{"amount":-1}`, `{"amount":101}`}, []string{`{"amount":50}`, `{"amount":0}`}},
		{"not literal", "integer", "amount", "not(1000)", []string{`{"amount":999}`, `{}`}, []string{`{"amount":1000}`}},
		{"not list", "integer", "amount", "not(< 5, > 10)", []string{`{"amount":7}`}, []string{`{"amount":3}`, `{"amount":11}`, `{}`}},
		{"text", "string", "tier", `"ALLOW"`, []string{`{"tier":"ALLOW"}`}, []string{`{"tier":"DENY"}`, `{}`}},
		{"text with comma", "string", "tier", `"a,b"`, []string{`{"tier":"a,b"}`}, []string{`{"tier":"a"}`}},
		{"text with quotes", "string", "tier", `"say \"hi\""`, []string{`{"tier":"say \"hi\""}`}, []string{`{"tier":"say hi"}`}},
		{"text with backslash", "string", "tier", `"back\\slash"`, []string{`{"tier":"back\\slash"}`}, []string{`{"tier":"backslash"}`}},
		{"text list", "string", "tier", `"A", "B"`, []string{`{"tier":"B"}`}, []string{`{"tier":"C"}`}},
		{"not text list", "string", "tier", `not("A","B")`, []string{`{"tier":"C"}`, `{}`}, []string{`{"tier":"A"}`, `{"tier":"B"}`}},
		{"boolean", "boolean", "vip", "true", []string{`{"vip":true}`}, []string{`{"vip":false}`, `{}`}},
		{"double comparison", "double", "amount", "< 1.5", []string{`{"amount":1}`}, []string{`{"amount":1.5}`, `{"amount":2}`}},
		{"double whole number", "double", "amount", "1000", []string{`{"amount":1000.0}`}, []string{`{"amount":999.9}`}},
		{"untyped whole number", "", "amount", ">= 2", []string{`{"amount":2}`}, []string{`{"amount":1}`, `{"amount":null}`}},
		{"untyped against decimal", "", "amount", "< 1.5", []string{`{"amount":1}`}, []string{`{"amount":2}`}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := buildDMN("forms", "FIRST", []dmnInput{{c.expr, c.typeRef}}, []dmnOutput{{"hit", "string", ""}},
				[]dmnRule{{in: []string{c.cell}, out: []string{`"yes"`}}})
			p := only(t, translate(t, file, importer.Options{}), "forms")
			if len(p.Refusals) != 0 {
				t.Fatalf("refused: %+v", p.Refusals)
			}
			pol := compile(t, p.Document)
			for _, in := range c.yes {
				if out := decide(t, pol, in); out.Status != "FIRED" || out.Outcome != "yes" {
					t.Errorf("%s should match: %+v", in, out)
				}
			}
			for _, in := range c.no {
				if out := decide(t, pol, in); out.Status != "NOT_APPLICABLE" {
					t.Errorf("%s should not match: %+v", in, out)
				}
			}
		})
	}
}

// A null input is not a missing one: the schema refuses it, so the decision is INDETERMINATE (warning INVALID_INPUT_INDETERMINATE).
func TestNullInputIsIndeterminate(t *testing.T) {
	file := buildDMN("nulls", "FIRST", []dmnInput{{"amount", "integer"}}, []dmnOutput{{"hit", "string", ""}},
		[]dmnRule{{in: []string{"< 1000"}, out: []string{`"yes"`}}})
	p := only(t, translate(t, file, importer.Options{}), "nulls")
	pol := compile(t, p.Document)
	if out := decide(t, pol, `{"amount":null}`); out.Status != "INDETERMINATE" {
		t.Errorf("null: %+v", out)
	}
}

// DMN's PRIORITY orders the outputs by the declared outputValues; the first listed is the highest.
func TestPriorityFollowsTheDeclaredOrder(t *testing.T) {
	file := buildDMN("levels", "PRIORITY", []dmnInput{{"tier", "string"}},
		[]dmnOutput{{"level", "string", `"high","medium","low"`}},
		[]dmnRule{{id: "any", in: []string{"-"}, out: []string{`"low"`}}, {id: "gold", in: []string{`"gold"`}, out: []string{`"high"`}}})
	p := only(t, translate(t, file, importer.Options{}), "levels")
	if len(p.Refusals) != 0 || !hasCode(p.Warnings, "PRIORITY_COMPUTED") {
		t.Fatalf("priority: %+v %+v", p.Refusals, p.Warnings)
	}
	pol := compile(t, p.Document)
	if out := decide(t, pol, `{"tier":"gold"}`); out.Status != "FIRED" || out.Outcome != "high" {
		t.Errorf("gold: %+v", out)
	}
	if out := decide(t, pol, `{"tier":"bronze"}`); out.Status != "FIRED" || out.Outcome != "low" {
		t.Errorf("bronze: %+v", out)
	}
}

// Every warning the fixtures trigger, per decision. A warning never refuses.
func TestWarnings(t *testing.T) {
	res := translate(t, fixture(t, "warnings.dmn"), importer.Options{})
	want := map[string][]string{
		"Credit_Check":   {"ID_NORMALIZED", "ROW_ID_NORMALIZED", "ROW_ID_GENERATED", "EXTENSION_IGNORED", "AUTHORITY_REQUIREMENT_IGNORED", "INVALID_INPUT_INDETERMINATE", "EQUIVALENCE_NOT_CHECKED"},
		"unique-untyped": {"INPUT_TYPE_UNSTATED", "UNIQUE_OVERLAP", "EQUIVALENCE_NOT_CHECKED"},
		"priority-table": {"PRIORITY_COMPUTED", "INVALID_INPUT_INDETERMINATE", "EQUIVALENCE_NOT_CHECKED"},
		"two-outputs":    {"MULTIPLE_OUTPUTS_OBJECT", "INVALID_INPUT_INDETERMINATE", "EQUIVALENCE_NOT_CHECKED"},
	}
	for source, codes := range want {
		p := only(t, res, source)
		if len(p.Refusals) != 0 || p.Document == nil {
			t.Errorf("%s refused: %+v", source, p.Refusals)
			continue
		}
		for _, code := range codes {
			if !hasCode(p.Warnings, code) {
				t.Errorf("%s: missing warning %s, got %v", source, code, codesOf(p.Warnings))
			}
		}
	}
	if id := only(t, res, "Credit_Check").ID; id != "credit-check" {
		t.Errorf("normalized id %q", id)
	}
}

// Every refusal the fixtures trigger, per decision. A refused decision has no document.
func TestRefusals(t *testing.T) {
	cases := []struct {
		file  string
		opts  importer.Options
		codes map[string]string
	}{
		{"refused-hit-policy.dmn", importer.Options{}, map[string]string{
			"policy-any": "HIT_POLICY_ANY", "policy-rule-order": "HIT_POLICY_RULE_ORDER", "policy-output-order": "HIT_POLICY_OUTPUT_ORDER",
			"policy-unknown": "HIT_POLICY_UNKNOWN", "policy-collect-sum": "COLLECT_AGGREGATOR", "policy-unique-aggregation": "AGGREGATION_NOT_SUPPORTED",
			"policy-priority-no-values": "PRIORITY_NEEDS_OUTPUT_VALUES", "policy-priority-unknown-value": "PRIORITY_OUTPUT_VALUE_UNKNOWN",
			"policy-default-output": "DEFAULT_OUTPUT",
		}},
		{"refused-cells.dmn", importer.Options{}, map[string]string{
			"cell-not-in-subset": "CELL_NOT_IN_SUBSET", "cell-bad-escape": "CELL_NOT_IN_SUBSET", "cell-equals-sign": "CELL_NOT_IN_SUBSET",
			"cell-type-mismatch": "CELL_TYPE_MISMATCH", "cell-fraction": "CELL_TYPE_MISMATCH", "cell-string-order": "STRING_ORDER_NOT_SUPPORTED",
			"cell-too-long": "EXPRESSION_TOO_LONG",
		}},
		{"refused-inputs-outputs.dmn", importer.Options{}, map[string]string{
			"input-not-path": "INPUT_EXPRESSION_NOT_PATH", "input-reserved": "INPUT_NAME_RESERVED", "input-type-unsupported": "INPUT_TYPE_NOT_SUPPORTED",
			"input-path-conflict": "INPUT_PATH_CONFLICT", "input-variable-override": "INPUT_VARIABLE_OVERRIDE", "output-type-missing": "OUTPUT_TYPE_MISSING",
			"output-type-unsupported": "OUTPUT_TYPE_NOT_SUPPORTED", "output-not-literal": "OUTPUT_NOT_LITERAL", "output-type-mismatch": "OUTPUT_TYPE_MISMATCH",
			"output-name-missing": "OUTPUT_NAME_MISSING", "output-name-duplicate": "OUTPUT_NAME_DUPLICATE", "no-outputs": "NO_OUTPUTS",
		}},
		{"refused-columns.dmn", importer.Options{MaxColumns: 2}, map[string]string{"too-many-columns": "TOO_MANY_COLUMNS"}},
		{"refused-graph.dmn", importer.Options{}, map[string]string{
			"graph-required-decision": "REQUIRED_DECISION", "graph-knowledge": "KNOWLEDGE_REQUIREMENT",
			"graph-literal": "DECISION_NOT_TABLE", "graph-no-expression": "DECISION_NOT_TABLE",
		}},
		{"refused-ids.dmn", importer.Options{}, map[string]string{
			"_": "ID_NOT_NORMALIZABLE", "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx": "ID_TOO_LONG",
			"a-b": "ID_DUPLICATE", "row-duplicate": "ROW_ID_DUPLICATE", "row-not-normalizable": "ROW_ID_NOT_NORMALIZABLE",
		}},
		{"refused-shape.dmn", importer.Options{}, map[string]string{"shape-missing-output": "RULE_SHAPE", "shape-missing-input": "RULE_SHAPE"}},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			res := translate(t, fixture(t, c.file), c.opts)
			for source, code := range c.codes {
				p := only(t, res, source)
				if p.Document != nil {
					t.Errorf("%s: a refused decision must have no document", source)
				}
				if !hasCode(p.Refusals, code) {
					t.Errorf("%s: missing refusal %s, got %+v", source, code, p.Refusals)
				}
			}
		})
	}
}

// Refusals are all or nothing: a table with one bad cell keeps none of its rules.
func TestOneBadCellRefusesTheWholeTable(t *testing.T) {
	file := buildDMN("mixed", "FIRST", []dmnInput{{"amount", "integer"}}, []dmnOutput{{"hit", "string", ""}},
		[]dmnRule{{in: []string{"< 5"}, out: []string{`"a"`}}, {in: []string{"!= 9"}, out: []string{`"b"`}}})
	p := only(t, translate(t, file, importer.Options{}), "mixed")
	if p.Document != nil || len(p.Refusals) != 1 {
		t.Fatalf("expected one refusal and no document, got %+v", p)
	}
}

func TestDMNNamespacesAreRead(t *testing.T) {
	for _, ns := range []string{
		"http://www.omg.org/spec/DMN/20151101/dmn.xsd",
		"http://www.omg.org/spec/DMN/20180521/MODEL/",
		"https://www.omg.org/spec/DMN/20191111/MODEL/",
		"https://www.omg.org/spec/DMN/20211108/MODEL/",
		"https://www.omg.org/spec/DMN/20230324/MODEL/",
	} {
		file := []byte(fmt.Sprintf(`<definitions xmlns="%s" id="x" name="x" namespace="y"/>`, ns))
		if _, err := importer.DMN(file, importer.Options{}); err != nil {
			t.Errorf("%s: %v", ns, err)
		}
	}
}

func TestFilesThatAreNotDMNOrBreakALimit(t *testing.T) {
	dmnNS := `xmlns="https://www.omg.org/spec/DMN/20191111/MODEL/"`
	deep := strings.Repeat("<x>", 100) + strings.Repeat("</x>", 100)
	cases := []struct {
		name string
		file []byte
		opts importer.Options
	}{
		{"empty", []byte{}, importer.Options{}},
		{"malformed", []byte(`<definitions ` + dmnNS + `><decision`), importer.Options{}},
		{"not a definitions root", []byte(`<root ` + dmnNS + `/>`), importer.Options{}},
		{"another namespace", []byte(`<definitions xmlns="http://example.com/other"/>`), importer.Options{}},
		{"a DTD with an entity", []byte(`<!DOCTYPE definitions [<!ENTITY x "y">]><definitions ` + dmnNS + `>&x;</definitions>`), importer.Options{}},
		{"an undefined entity", []byte(`<definitions ` + dmnNS + `>&nope;</definitions>`), importer.Options{}},
		{"deeply nested", []byte(`<definitions ` + dmnNS + `>` + deep + `</definitions>`), importer.Options{}},
		{"over the size limit", corpus(t, "transfer-approval.dmn"), importer.Options{MaxBytes: 100}},
		{"too many decisions", fixture(t, "warnings.dmn"), importer.Options{MaxDecisions: 1}},
		{"too many rules", corpus(t, "transfer-approval.dmn"), importer.Options{MaxRules: 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := importer.DMN(c.file, c.opts); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

// A decision name over 2000 characters would not fit the description of a policy.
func TestLongDecisionNameIsRefused(t *testing.T) {
	file := buildDMN("long-name", "FIRST", []dmnInput{{"amount", "integer"}}, []dmnOutput{{"hit", "string", ""}},
		[]dmnRule{{in: []string{"-"}, out: []string{`"yes"`}}})
	file = bytes.Replace(file, []byte(`name="long-name"`), []byte(`name="`+strings.Repeat("n", 2001)+`"`), 1)
	p := only(t, translate(t, file, importer.Options{}), "long-name")
	if p.Document != nil || !hasCode(p.Refusals, "DESCRIPTION_TOO_LONG") {
		t.Fatalf("want DESCRIPTION_TOO_LONG and no document, got %+v", p)
	}
}
