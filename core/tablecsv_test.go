package core

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func tableBody(t *testing.T, text string) map[string]any {
	t.Helper()
	var body map[string]any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body
}

const csvTable = `{
  "kind": "table", "hitPolicy": "priority", "description": "fees",
  "columns": [ {"id": "tier", "label": "Customer tier"}, {"id": "amount"} ],
  "rows": [
    {"id": "gold", "description": "Gold, any amount", "priority": 10, "when": {"tier": "input.tier == \"gold\""}, "then": {"outcome": 0, "reason": "Gold pays nothing"}},
    {"id": "small", "when": {"tier": "input.tier == \"standard\"", "amount": "input.amount < 1000.0"}, "then": {"outcome": 1.50, "reason": "Flat fee, below 1000"}},
    {"id": "large", "priority": -2, "when": {"amount": "input.amount >= 1000.0"}, "then": {"outcomeExpr": "input.amount * 0.002", "obligations": [{"to": "ops", "type": "notify"}]}},
    {"id": "odd", "when": {}, "then": {"outcome": "=1+1", "reason": "two\nlines, a \"quote\" and 'more"}},
    {"id": "text-number", "when": {"amount": "-input.amount > 0.0"}, "then": {"outcome": "12"}},
    {"id": "empty-text", "when": {}, "then": {"outcome": ""}},
    {"id": "apostrophe", "when": {}, "then": {"outcome": "'quoted", "reason": "@here"}},
    {"id": "object", "when": {}, "then": {"outcome": {"fee": 12345678901234567890, "kind": "flat"}}},
    {"id": "yes", "when": {}, "then": {"outcome": true}},
    {"id": "true-text", "when": {}, "then": {"outcome": "true"}}
  ]
}`

// FEAT-013.2: what a table has in its rows comes back from CSV as it was.
func TestTableCSVRoundTrip(t *testing.T) {
	body := tableBody(t, csvTable)
	raw, err := TableCSV(body)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, "id,description,priority,when:tier,when:amount,outcome,outcomeExpr,reason,obligations\n") {
		t.Fatalf("header:\n%s", text)
	}
	// No cell starts with a character a spreadsheet takes for a formula.
	for _, want := range []string{",'=1+1,", ",'-2,", ",'-input.amount > 0.0,", ",''quoted,", ",'@here,", `,"""12""",`} {
		if !strings.Contains(text, want) {
			t.Errorf("the file should have %s:\n%s", want, text)
		}
	}
	back := tableBody(t, csvTable)
	back["rows"] = []any{}
	n, err := TableFromCSV(raw, back)
	if err != nil || n != 10 {
		t.Fatalf("import: %d %v", n, err)
	}
	// int64 priorities compare with the numbers of the document as JSON.
	a, _ := json.Marshal(body)
	b, _ := json.Marshal(back)
	if !bytes.Equal(a, b) {
		t.Errorf("the table changed on its way through CSV:\n%s\n%s", a, b)
	}
	// A second export of what was imported is the same file.
	again, err := TableCSV(back)
	if err != nil || !bytes.Equal(again, raw) {
		t.Errorf("second export differs: %v\n%s", err, again)
	}
}

// A file written by hand or by a spreadsheet: columns in another order, a
// byte order mark, a new column, and one left out.
func TestTableFromCSVByHand(t *testing.T) {
	body := tableBody(t, csvTable)
	file := "\xef\xbb\xbfoutcome,when:region,id,when:tier\r\n" +
		"ALLOW,\"input.region == \"\"eu\"\"\",eu,\r\n" +
		"-1,,rest,\"input.tier == \"\"gold\"\"\"\r\n"
	n, err := TableFromCSV([]byte(file), body)
	if err != nil || n != 2 {
		t.Fatalf("import: %d %v", n, err)
	}
	want := tableBody(t, `{"kind":"table","hitPolicy":"priority","description":"fees",
	  "columns":[{"id":"region"},{"id":"tier","label":"Customer tier"}],
	  "rows":[
	    {"id":"eu","when":{"region":"input.region == \"eu\""},"then":{"outcome":"ALLOW"}},
	    {"id":"rest","when":{"tier":"input.tier == \"gold\""},"then":{"outcome":-1}}]}`)
	a, _ := json.Marshal(want)
	b, _ := json.Marshal(body)
	if !bytes.Equal(a, b) {
		t.Errorf("got  %s\nwant %s", b, a)
	}
}

func TestTableCSVMistakes(t *testing.T) {
	for name, tc := range map[string]struct{ file, want string }{
		"empty":           {"", "the file is empty"},
		"no rows":         {"id,when:a,outcome\n", "no rows"},
		"no id column":    {"when:a,outcome\nx,1\n", "no id column"},
		"no when column":  {"id,outcome\nx,1\n", "no when:"},
		"unknown column":  {"id,when:a,result\nx,true,1\n", `unknown column "result"`},
		"column twice":    {"id,when:a,when:a,outcome\nx,true,true,1\n", "twice"},
		"when without id": {"id,when:,outcome\nx,true,1\n", "without a column id"},
		"row without id":  {"id,when:a,outcome\nx,true,1\n,true,2\n", "line 3: the row has no id"},
		"both":            {"id,when:a,outcome,outcomeExpr\nx,true,1,input.a\n", "line 2: the row has both"},
		"neither":         {"id,when:a,outcome,outcomeExpr\nx,true,,\n", "line 2: the row has neither"},
		"priority":        {"id,priority,when:a,outcome\nx,high,true,1\n", `line 2: priority "high"`},
		"obligations":     {"id,when:a,outcome,obligations\nx,true,1,{}\n", "line 2: obligations must be a JSON array"},
		"short line":      {"id,when:a,outcome\nx,true\n", "wrong number of fields"},
	} {
		body := tableBody(t, csvTable)
		before, _ := json.Marshal(body)
		_, err := TableFromCSV([]byte(tc.file), body)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		if after, _ := json.Marshal(body); !bytes.Equal(before, after) {
			t.Errorf("%s: a refused file changed the table", name)
		}
	}
	ruleSet := map[string]any{"kind": "ruleSet"}
	if _, err := TableCSV(ruleSet); err == nil {
		t.Error("a rule set has no CSV")
	}
	if _, err := TableFromCSV([]byte("id,when:a,outcome\nx,true,1\n"), ruleSet); err == nil || !reflect.DeepEqual(ruleSet, map[string]any{"kind": "ruleSet"}) {
		t.Errorf("a rule set takes no CSV: %v %v", err, ruleSet)
	}
}

// The Studio UI writes the same file (studio-ui/src/tablecsv.ts); its test
// expects this text for the same table.
func TestTableCSVMatchesTheUI(t *testing.T) {
	body := tableBody(t, `{
  "kind": "table", "hitPolicy": "priority", "description": "fees",
  "columns": [ {"id": "tier", "label": "Customer tier"}, {"id": "amount"} ],
  "rows": [
    {"id": "gold", "description": "Gold, any amount", "priority": 10, "when": {"tier": "input.tier == \"gold\""}, "then": {"outcome": 0, "reason": "Gold pays nothing"}},
    {"id": "small", "when": {"tier": "input.tier == \"standard\"", "amount": "input.amount < 1000.0"}, "then": {"outcome": 1.5, "reason": "Flat fee, below 1000"}},
    {"id": "large", "priority": -2, "when": {"amount": "input.amount >= 1000.0"}, "then": {"outcomeExpr": "input.amount * 0.002", "obligations": [{"to": "ops", "type": "notify"}]}},
    {"id": "odd", "when": {}, "then": {"outcome": "=1+1", "reason": "two\nlines, a \"quote\" and 'more"}},
    {"id": "text-number", "when": {"amount": "-input.amount > 0.0"}, "then": {"outcome": "12"}},
    {"id": "empty-text", "when": {}, "then": {"outcome": ""}},
    {"id": "apostrophe", "when": {}, "then": {"outcome": "'quoted", "reason": "@here"}},
    {"id": "object", "when": {}, "then": {"outcome": {"fee": 12, "kind": "flat"}}},
    {"id": "yes", "when": {}, "then": {"outcome": true}},
    {"id": "true-text", "when": {}, "then": {"outcome": "true"}}
  ]
}`)
	want := `id,description,priority,when:tier,when:amount,outcome,outcomeExpr,reason,obligations
gold,"Gold, any amount",10,"input.tier == ""gold""",,0,,Gold pays nothing,
small,,,"input.tier == ""standard""",input.amount < 1000.0,1.5,,"Flat fee, below 1000",
large,,'-2,,input.amount >= 1000.0,,input.amount * 0.002,,"[{""to"":""ops"",""type"":""notify""}]"
odd,,,,,'=1+1,,"two
lines, a ""quote"" and 'more",
text-number,,,,'-input.amount > 0.0,"""12""",,,
empty-text,,,,,"""""",,,
apostrophe,,,,,''quoted,,'@here,
object,,,,,"{""fee"":12,""kind"":""flat""}",,,
yes,,,,,true,,,
true-text,,,,,"""true""",,,
`
	got, err := TableCSV(body)
	if err != nil || string(got) != want {
		t.Errorf("%v\n%s", err, got)
	}
}
