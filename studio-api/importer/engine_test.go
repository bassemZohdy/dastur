package importer_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// absent marks a value that is not sent: the input is missing.
type absent struct{}

var missing = absent{}

// engCase is one decision of the engine corpus, with the values its single input takes.
type engCase struct {
	file, key string
	input     string // the variable, which is the DMN input name
	camunda   string // the Camunda variable type: Integer, Double, String, Boolean or Json
	typed     bool   // the DMN input declares a typeRef, so a value of another type is refused by the draft
	values    []any
	outputs   []string // the output names, in the order of the file
	collect   bool
	mayError  bool // the engine errors on an overlap (UNIQUE with two matching rules); the draft is AMBIGUOUS_MATCH
	refused   bool // the engine refuses to deploy the decision (PRIORITY, DMN-02007)
}

var (
	amounts = []any{-11, -10, -6, -5, -1, 0, 1, 2, 3, 4, 5, 7, 99, 100, 101, 999, 1000, 1001, 4999, 5000, 5001, 9999, 10000, 10001, 1.5, nil, missing}
	texts   = []any{"ALLOW", "DENY", "", "a,b", "a", "b", "A", "B", "C", `say "hi"`, "say hi", `back\slash`, "backslash", nil, missing}
	doubles = []any{1, 1.0, 1.5, 2.0, 999.9, 1000.0, 1000, 0.5, -0.5, -1.0, -2, 2.5, nil, missing}
	plain   = []any{1, 1.5, 2, 2.5, -1, nil, missing}
	bools   = []any{true, false, nil, missing}
	custs   = []any{map[string]any{"tier": "gold", "age": 20}, map[string]any{"tier": "silver", "age": 10}, map[string]any{"tier": "gold"}, map[string]any{"age": 30}, map[string]any{}, missing}
)

// engineCorpus lists the decisions that are compared with the engine. Each file
// under testdata/engine is generated from the forms of the subset; the first two
// files are the two real files of evaluators/testdata/dmn.
func engineCorpus() []engCase {
	ng := func(key string, in string, camunda string, typed bool, values []any, outs []string) engCase {
		return engCase{file: "engine/forms.dmn", key: key, input: in, camunda: camunda, typed: typed, values: values, outputs: outs}
	}
	var cases []engCase
	for _, k := range []string{"cmp-lt", "cmp-le", "cmp-gt", "cmp-ge", "cmp-eq", "iv-closed", "iv-open", "iv-caret", "iv-halfr", "iv-halfl", "iv-caretr", "iv-neg", "cmp-neg", "list-int", "list-cmp", "not-lit", "not-list", "dash"} {
		cases = append(cases, ng(k, "amount", "Integer", true, amounts, []string{"hit"}))
	}
	text := func(key, file string, in string, camunda string, typed bool, values []any, outs []string) engCase {
		return engCase{file: "engine/" + file, key: key, input: in, camunda: camunda, typed: typed, values: values, outputs: outs}
	}
	for _, k := range []string{"text-eq", "text-comma", "text-quote", "text-backslash", "text-list", "text-not"} {
		cases = append(cases, text(k, "strings.dmn", "tier", "String", true, texts, []string{"hit"}))
	}
	cases = append(cases, text("bool-true", "strings.dmn", "vip", "Boolean", true, bools, []string{"hit"}))
	cases = append(cases,
		text("dbl-lt", "numbers.dmn", "amount", "Double", true, doubles, []string{"hit"}),
		text("dbl-whole", "numbers.dmn", "amount", "Double", true, doubles, []string{"hit"}),
		text("dbl-neg", "numbers.dmn", "amount", "Double", true, doubles, []string{"hit"}),
		text("untyped-ge", "numbers.dmn", "amount", "Double", false, plain, []string{"hit"}),
		text("untyped-frac", "numbers.dmn", "amount", "Double", false, plain, []string{"hit"}),
		text("coll-single", "collect.dmn", "amount", "Integer", true, amounts, []string{"flag"}),
		text("coll-none", "collect.dmn", "amount", "Integer", true, amounts, []string{"flag"}),
		text("first-multi", "first-multi.dmn", "amount", "Integer", true, amounts, []string{"a", "b"}),
		text("unique-bands", "unique.dmn", "amount", "Integer", true, amounts, []string{"d"}),
		text("unique-overlap", "unique.dmn", "amount", "Integer", true, amounts, []string{"d"}),
		text("dotted-tier", "dotted.dmn", "customer", "Json", false, custs, []string{"d"}),
		text("dotted-age", "dotted.dmn", "customer", "Json", false, custs, []string{"d"}),
		text("empty-entry", "empty-entry.dmn", "amount", "Integer", true, amounts, []string{"d"}),
		text("ns-14-band", "ns-14.dmn", "amount", "Integer", true, amounts, []string{"d"}),
		text("ns-15-band", "ns-15.dmn", "amount", "Integer", true, amounts, []string{"d"}),
		text("priority-levels", "priority.dmn", "tier", "String", true, texts, []string{"level"}),
	)
	// Mark the collecting and the overlapping and the refused ones.
	for i := range cases {
		switch cases[i].key {
		case "coll-single", "coll-none":
			cases[i].collect = true
		case "unique-overlap":
			cases[i].mayError = true
		case "priority-levels":
			cases[i].refused = true
		}
	}
	cases = append(cases,
		engCase{file: "../../evaluators/testdata/dmn/transfer-approval.dmn", key: "transfer-approval", input: "amount", camunda: "Integer", typed: true, values: amounts, outputs: []string{"decision", "why"}},
		engCase{file: "../../evaluators/testdata/dmn/risk-flags.dmn", key: "risk-flags", input: "amount", camunda: "Integer", typed: true, values: amounts, outputs: []string{"flag"}, collect: true},
	)
	return cases
}

// fits reports whether a value is of the Camunda type of its input (a whole
// number for an integer, a number for a double, and so on).
func fits(camunda string, v any) bool {
	switch camunda {
	case "Integer":
		switch n := v.(type) {
		case int:
			return true
		case float64:
			return n == float64(int64(n))
		}
	case "Double":
		switch v.(type) {
		case int, float64:
			return true
		}
	case "String":
		_, ok := v.(string)
		return ok
	case "Boolean":
		_, ok := v.(bool)
		return ok
	case "Json":
		_, ok := v.(map[string]any)
		return ok
	}
	return false
}

// engineDeploy puts a DMN file on the engine. A duplicate is not a new version.
func engineDeploy(base, file string, raw []byte) (int, []byte, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("deployment-name", file)
	_ = mw.WriteField("deployment-source", "dastur test")
	_ = mw.WriteField("enable-duplicate-filtering", "true")
	part, err := mw.CreateFormFile("data", filepath.Base(file))
	if err != nil {
		return 0, nil, err
	}
	_, _ = part.Write(raw)
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, base+"/deployment/create", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, answer, nil
}

// engineEvaluate asks the engine for one decision with one typed variable, or none when the input is missing.
func engineEvaluate(base string, c engCase, v any) (int, []byte, error) {
	vars := map[string]any{}
	if _, isMissing := v.(absent); !isMissing {
		value := v
		if c.camunda == "Json" {
			raw, err := json.Marshal(v)
			if err != nil {
				return 0, nil, err
			}
			value = string(raw)
		}
		vars[c.input] = map[string]any{"value": value, "type": c.camunda}
	}
	raw, err := json.Marshal(map[string]any{"variables": vars})
	if err != nil {
		return 0, nil, err
	}
	resp, err := http.Post(base+"/decision-definition/key/"+c.key+"/evaluate", "application/json", bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, answer, nil
}

// normalized returns the JSON form of v, so that numbers of different Go types compare equal.
func normalized(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// engineRows reads the answer of the engine (a list of rows, each a map from
// output name to a typed value) into the outcome of each row, as the draft
// would give it: the value for one output, an object for several.
func engineRows(t *testing.T, answer []byte, outs []string) []any {
	t.Helper()
	var rows []map[string]map[string]any
	if err := json.Unmarshal(answer, &rows); err != nil {
		t.Fatalf("the engine answer is not a list of rows: %v: %s", err, answer)
	}
	var res []any
	for _, row := range rows {
		if len(outs) == 1 {
			res = append(res, row[outs[0]]["value"])
			continue
		}
		m := map[string]any{}
		for _, name := range outs {
			m[name] = row[name]["value"]
		}
		res = append(res, m)
	}
	return res
}

// TestAgainstEngine compares every translated draft of the corpus with a real
// Operaton engine, when DASTUR_TEST_DMN names its REST API (for example
// http://host:8080/engine-rest). Skipped otherwise.
//
// For each input value of each decision: a draft that matches gives the rows
// the engine gives; no row gives NOT_APPLICABLE; a COLLECT table gives every
// row in order. A value of the wrong type for a typed input is INDETERMINATE
// in the draft (the documented difference); the test asserts that and only
// that. An engine error is accepted only for an overlap under UNIQUE, which
// the draft answers as AMBIGUOUS_MATCH.
func TestAgainstEngine(t *testing.T) {
	base := strings.TrimRight(os.Getenv("DASTUR_TEST_DMN"), "/")
	if base == "" {
		t.Skip("no DMN engine: set DASTUR_TEST_DMN to the base URL of an Operaton or Camunda 7 REST API")
	}
	deployed := map[string]bool{}
	var decisions, comparisons, wrongTypes, engineErrors int
	for _, c := range engineCorpus() {
		c := c
		t.Run(c.key, func(t *testing.T) {
			path := filepath.Join("testdata", c.file)
			if strings.HasPrefix(c.file, "../") {
				path = c.file // the two real files of the evaluators, relative to this package
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !deployed[c.file] {
				deployed[c.file] = true
				status, answer, err := engineDeploy(base, c.file, raw)
				if err != nil {
					t.Fatal(err)
				}
				if c.refused {
					if status == 200 {
						t.Fatalf("the engine deployed %s; the PRIORITY hit policy is now supported, so its mapping can be checked", c.file)
					}
					if !strings.Contains(string(answer), "ENGINE-22004") {
						t.Fatalf("the engine refused %s with an unexpected answer: %d %s", c.file, status, answer)
					}
					t.Logf("the engine refuses the PRIORITY table: %s", answer)
				} else if status != 200 {
					t.Fatalf("deploying %s: HTTP %d: %s", c.file, status, answer)
				}
			}
			res := translate(t, raw, importer.Options{})
			p := only(t, res, c.key)
			if c.refused {
				if p.Document == nil || len(p.Refusals) != 0 {
					t.Fatalf("the draft of the PRIORITY table is expected to exist (its mapping is unconfirmed): %+v", p.Refusals)
				}
				return
			}
			if p.Document == nil {
				t.Fatalf("refused: %+v", p.Refusals)
			}
			pol := compile(t, p.Document)
			decisions++
			for _, v := range c.values {
				compareOne(t, c, pol, base, v, &comparisons, &wrongTypes, &engineErrors)
			}
		})
	}
	t.Logf("decisions compared: %d, values compared with an answer: %d, typed values of the wrong type: %d, engine errors: %d",
		decisions, comparisons, wrongTypes, engineErrors)
}

// compareOne asks the engine and the draft for one value and checks the rules above.
func compareOne(t *testing.T, c engCase, pol *core.Policy, base string, v any, comparisons, wrongTypes, engineErrors *int) {
	t.Helper()
	draftInput := "{}"
	if _, isMissing := v.(absent); !isMissing {
		raw, err := json.Marshal(map[string]any{c.input: v})
		if err != nil {
			t.Fatal(err)
		}
		draftInput = string(raw)
	}
	draft := decide(t, pol, draftInput)
	status, answer, err := engineEvaluate(base, c, v)
	if err != nil {
		t.Fatal(err)
	}

	wrong := !isAbsent(v) && c.typed && !fits(c.camunda, v)
	if wrong {
		*wrongTypes++
		if draft.Status != "INDETERMINATE" {
			t.Errorf("%s: the value %v is of the wrong type and the draft is %s, want INDETERMINATE", describe(c, v), v, draft.Status)
		}
		// The engine side of the documented difference: a null is read as no value
		// (no error, rows only where a test matches null), and a fraction for an
		// integer input is refused by the engine's conversion (HTTP 400).
		if v == nil && status != 200 {
			t.Errorf("%s: the engine errors on a null input (HTTP %d); the documented difference assumes it answers", describe(c, v), status)
		}
		if v != nil && status == 200 {
			t.Errorf("%s: the engine accepts %v for a %s input; the documented difference assumes it refuses it", describe(c, v), v, c.camunda)
		}
		return
	}
	if status != 200 {
		*engineErrors++
		if !c.mayError {
			t.Errorf("%s: the engine answered HTTP %d: %s", describe(c, v), status, answer)
			return
		}
		if draft.Status != "INDETERMINATE" || draft.Trace.Indeterminate == nil || draft.Trace.Indeterminate.Cause != "AMBIGUOUS_MATCH" {
			t.Errorf("%s: the engine errors on an overlap; the draft must be INDETERMINATE with AMBIGUOUS_MATCH, got %+v", describe(c, v), draft)
		}
		return
	}
	*comparisons++
	rows := engineRows(t, answer, c.outputs)
	switch {
	case len(rows) == 0:
		if draft.Status != "NOT_APPLICABLE" {
			t.Errorf("%s: the engine gives no row and the draft is %s (%+v)", describe(c, v), draft.Status, draft.Outcome)
		}
	case c.collect:
		if draft.Status != "FIRED" || !reflect.DeepEqual(normalized(t, draft.Outcome), normalized(t, rows)) {
			t.Errorf("%s: the engine collects %v and the draft is %s %v", describe(c, v), rows, draft.Status, draft.Outcome)
		}
	case len(rows) == 1:
		if draft.Status != "FIRED" || !reflect.DeepEqual(normalized(t, draft.Outcome), normalized(t, rows[0])) {
			t.Errorf("%s: the engine gives %v and the draft is %s %v", describe(c, v), rows[0], draft.Status, draft.Outcome)
		}
	default:
		t.Errorf("%s: the engine gives %d rows for a table that is not COLLECT: %s", describe(c, v), len(rows), answer)
	}
}

func isAbsent(v any) bool {
	_, ok := v.(absent)
	return ok
}

func describe(c engCase, v any) string {
	return fmt.Sprintf("%s(%s=%v)", c.key, c.input, v)
}

// TestEngineAppliesNoDefaultOutput records what the engine does with a
// defaultOutputEntry, which the subset refuses (DEFAULT_OUTPUT): a value that
// matches no rule gives an empty list, so the default is not applied. Skipped
// without DASTUR_TEST_DMN.
func TestEngineAppliesNoDefaultOutput(t *testing.T) {
	base := strings.TrimRight(os.Getenv("DASTUR_TEST_DMN"), "/")
	if base == "" {
		t.Skip("no DMN engine: set DASTUR_TEST_DMN to the base URL of an Operaton or Camunda 7 REST API")
	}
	raw := fixtureEngine(t, "default-output.dmn")
	if status, answer, err := engineDeploy(base, "default-output.dmn", raw); err != nil || status != 200 {
		t.Fatalf("deploying the default-output table: %d %s %v", status, answer, err)
	}
	c := engCase{key: "default-output", input: "amount", camunda: "Integer", outputs: []string{"hit"}}
	status, answer, err := engineEvaluate(base, c, 9)
	if err != nil || status != 200 || string(bytes.TrimSpace(answer)) != "[]" {
		t.Fatalf("a value with no rule: want HTTP 200 and an empty list, got %d %s %v", status, answer, err)
	}
}

// fixtureEngine reads a file of testdata/engine.
func fixtureEngine(t *testing.T, name string) []byte {
	t.Helper()
	return fixture(t, filepath.Join("engine", name))
}
