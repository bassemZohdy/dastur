package importer_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// regoRun translates a module with the default options and fails the test on an error.
func regoRun(t *testing.T, src string) importer.Result {
	t.Helper()
	res, err := importer.Rego([]byte(src), importer.Options{})
	if err != nil {
		t.Fatalf("Rego: %v", err)
	}
	if res.SubsetVersion != "rego/1" {
		t.Fatalf("subset version %q", res.SubsetVersion)
	}
	return res
}

// regoPolicy returns the policy whose source is source.
func regoPolicy(t *testing.T, res importer.Result, source string) importer.Policy {
	t.Helper()
	for _, p := range res.Policies {
		if p.Source == source {
			return p
		}
	}
	t.Fatalf("no policy for %s in %+v", source, res.Policies)
	return importer.Policy{}
}

// refusedCodes lists the refusal codes of every policy of a result.
func refusedCodes(res importer.Result) []string {
	var out []string
	for _, p := range res.Policies {
		for _, f := range p.Refusals {
			out = append(out, f.Code)
		}
	}
	return out
}

// verdict is the answer of a draft: "NOT_APPLICABLE", "INDETERMINATE", or "FIRED true|false".
func verdict(t *testing.T, p *core.Policy, input string) string {
	t.Helper()
	out := decide(t, p, input)
	switch out.Status {
	case core.Fired:
		return fmt.Sprintf("FIRED %v", out.Outcome)
	case core.NotApplicable:
		return "NOT_APPLICABLE"
	}
	return out.Status
}

const regoAuthz = `package authz

import rego.v1

default allow := false

allow if {
	input.role == "admin"
}

allow if input.user.active
`

// A module that translates: the default, two definitions (OR), and the decisions on several inputs.
func TestRegoBasicDecides(t *testing.T) {
	p := regoPolicy(t, regoRun(t, regoAuthz), "authz.allow")
	if len(p.Refusals) != 0 || p.Document == nil || p.ID != "authz-allow" {
		t.Fatalf("refused or wrong id: %+v %q", p.Refusals, p.ID)
	}
	pol := compile(t, p.Document)
	cases := []struct{ input, want string }{
		{`{"role": "admin"}`, "FIRED true"},
		{`{"role": "user"}`, "FIRED false"},
		{`{"user": {"active": true}}`, "FIRED true"},
		{`{"user": {"active": false}}`, "FIRED false"},
		{`{"user": ["active"]}`, "FIRED false"},
		{`{"user": "active"}`, "FIRED false"},
		{`{}`, "FIRED false"},
	}
	for _, c := range cases {
		if got := verdict(t, pol, c.input); got != c.want {
			t.Errorf("%s: got %s, want %s", c.input, got, c.want)
		}
	}
}

// Without a default, an undefined rule is NOT_APPLICABLE: no rule fires.
func TestRegoNoDefaultIsNotApplicable(t *testing.T) {
	p := regoPolicy(t, regoRun(t, "package p\n\nallow if input.x == 1\n"), "p.allow")
	if p.Document["default"] != "none" {
		t.Fatalf("default %v, want none", p.Document["default"])
	}
	if got := verdict(t, compile(t, p.Document), `{"x": 2}`); got != "NOT_APPLICABLE" {
		t.Errorf("got %s", got)
	}
}

// The translated else chain: a three branch chain over one numeric input.
func TestRegoElseChainValues(t *testing.T) {
	src := "package p\n\nok := true if input.n == 4 else := false if input.n == 5\n"
	pol := compile(t, regoPolicy(t, regoRun(t, src), "p.ok").Document)
	for in, want := range map[string]string{`{"n": 4}`: "FIRED true", `{"n": 5}`: "FIRED false", `{"n": 6}`: "NOT_APPLICABLE", `{"n": 4.0}`: "FIRED true"} {
		if got := verdict(t, pol, in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

// Each supported comparison, with the defined and the undefined cases of Rego.
func TestRegoComparisonsAndDefinedness(t *testing.T) {
	src := `package c

eq if input.a == "x"
ne if input.a != "x"
lt if input.n < 10
ge if input.n >= 10.5
two if input.a == input.b
in1 if input.a in ["x", "y"]
in2 if input.n in {1, 2}
neg if input.n == -3
truthy if input.flag
notflag if not input.flag
nothing if not input.a == "x"
`
	res := regoRun(t, src)
	cases := map[string][]struct{ input, want string }{
		"c.eq":      {{`{"a": "x"}`, "FIRED true"}, {`{"a": "y"}`, "NOT_APPLICABLE"}, {`{}`, "NOT_APPLICABLE"}, {`{"a": ["x"]}`, "NOT_APPLICABLE"}},
		"c.ne":      {{`{"a": "y"}`, "FIRED true"}, {`{"a": "x"}`, "NOT_APPLICABLE"}, {`{}`, "NOT_APPLICABLE"}, {`{"a": 1}`, "FIRED true"}},
		"c.lt":      {{`{"n": 9}`, "FIRED true"}, {`{"n": 10}`, "NOT_APPLICABLE"}, {`{"n": 9.0}`, "FIRED true"}, {`{}`, "NOT_APPLICABLE"}},
		"c.ge":      {{`{"n": 10.5}`, "FIRED true"}, {`{"n": 10.49}`, "NOT_APPLICABLE"}, {`{"n": 10.5}`, "FIRED true"}},
		"c.two":     {{`{"a": 1, "b": 1.0}`, "FIRED true"}, {`{"a": 1, "b": "1"}`, "NOT_APPLICABLE"}, {`{"a": 1}`, "NOT_APPLICABLE"}},
		"c.in1":     {{`{"a": "y"}`, "FIRED true"}, {`{"a": "z"}`, "NOT_APPLICABLE"}, {`{"a": ["x"]}`, "NOT_APPLICABLE"}},
		"c.in2":     {{`{"n": 2.0}`, "FIRED true"}, {`{"n": 3}`, "NOT_APPLICABLE"}, {`{"n": "2"}`, "NOT_APPLICABLE"}},
		"c.neg":     {{`{"n": -3}`, "FIRED true"}, {`{"n": 3}`, "NOT_APPLICABLE"}},
		"c.truthy":  {{`{"flag": true}`, "FIRED true"}, {`{"flag": null}`, "FIRED true"}, {`{"flag": 0}`, "FIRED true"}, {`{"flag": ""}`, "FIRED true"}, {`{"flag": false}`, "NOT_APPLICABLE"}, {`{}`, "NOT_APPLICABLE"}},
		"c.notflag": {{`{"flag": false}`, "FIRED true"}, {`{}`, "FIRED true"}, {`{"flag": true}`, "NOT_APPLICABLE"}, {`{"flag": null}`, "NOT_APPLICABLE"}},
		"c.nothing": {{`{}`, "FIRED true"}, {`{"a": "x"}`, "NOT_APPLICABLE"}, {`{"a": "y"}`, "FIRED true"}},
	}
	for source, rows := range cases {
		p := regoPolicy(t, res, source)
		if len(p.Refusals) != 0 {
			t.Fatalf("%s refused: %+v", source, p.Refusals)
		}
		pol := compile(t, p.Document)
		for _, c := range rows {
			if got := verdict(t, pol, c.input); got != c.want {
				t.Errorf("%s %s: got %s, want %s", source, c.input, got, c.want)
			}
		}
	}
}

// A key with a hyphen or a reserved word is read with a bracket.
func TestRegoBracketKeys(t *testing.T) {
	res := regoRun(t, "package k\n\nin_key if input[\"a-b\"].c == 1\nreserved if input.in == \"x\"\n")
	if got := verdict(t, compile(t, regoPolicy(t, res, "k.in_key").Document), `{"a-b": {"c": 1}}`); got != "FIRED true" {
		t.Errorf("a-b: %s", got)
	}
	if got := verdict(t, compile(t, regoPolicy(t, res, "k.reserved").Document), `{"in": "x"}`); got != "FIRED true" {
		t.Errorf("in: %s", got)
	}
}

// Ordering a value of another type makes the rule INDETERMINATE, with the warning.
func TestRegoOrderingOtherTypeIsIndeterminate(t *testing.T) {
	p := regoPolicy(t, regoRun(t, "package o\n\nadult if input.age >= 18\n"), "o.adult")
	if !hasCode(p.Warnings, "TYPE_ORDER_NOT_KEPT") {
		t.Fatalf("no TYPE_ORDER_NOT_KEPT: %+v", p.Warnings)
	}
	pol := compile(t, p.Document)
	for in, want := range map[string]string{`{"age": 20}`: "FIRED true", `{"age": 10}`: "NOT_APPLICABLE", `{}`: "NOT_APPLICABLE", `{"age": "x"}`: "INDETERMINATE"} {
		if got := verdict(t, pol, in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

// The first rule INDETERMINATE stops the rule set, even when a later rule fires (the documented first-match rule).
func TestRegoIndeterminateBlocksLaterRule(t *testing.T) {
	src := "package f\n\nok := true if input.age >= 18 else := false if input.x == 1\n"
	pol := compile(t, regoPolicy(t, regoRun(t, src), "f.ok").Document)
	if got := verdict(t, pol, `{"age": "x", "x": 1}`); got != "INDETERMINATE" {
		t.Errorf("got %s, want INDETERMINATE", got)
	}
}

// The draft validates with core for every fixture that translates.
func TestRegoEveryDocumentCompiles(t *testing.T) {
	for _, src := range []string{regoAuthz, "package c\n\nlt if input.n < 10\n", "package d\n\ndefault x := false\n"} {
		for _, p := range regoRun(t, src).Policies {
			if p.Document != nil {
				compile(t, p.Document)
			}
		}
	}
}

// refusal fixtures: one module per refusal code, each whose unit is refused with that code.
var regoRefusalFixtures = []struct{ code, src string }{
	{"PARTIAL_RULE", "package r\n\nr contains x if input.x == 1\n"},
	{"FUNCTION", "package r\n\nf(x) := true if input.x == x\n"},
	{"CONFLICTING_VALUES", "package r\n\na := true if input.x == 1\na := false if input.y == 1\n"},
	{"DEFAULT_DUPLICATE", "package r\n\ndefault a := true\ndefault a := false\n"},
	{"TOO_MANY_DEFINITIONS", "package r\n\n" + strings.Repeat("a if input.x == 1\n", 65)},
	{"V0_BODY", "package r\n\na { input.x == 1 }\n"},
	{"NON_BOOLEAN_VALUE", "package r\n\na := \"yes\" if input.x == 1\n"},
	{"VALUE_NOT_LITERAL", "package r\n\na := input.x if input.x == 1\n"},
	{"REFERENCE_NOT_SUPPORTED", "package r\n\na if b\n"},
	{"IMPORT_NOT_SUPPORTED", "package r\n\nimport data.lib\n\na if lib.f\n"},
	{"WITH", "package r\n\na if input.x == 1 with input as {}\n"},
	{"SOME", "package r\n\na if {\n\tsome x\n\tinput.x == 1\n}\n"},
	{"EVERY", "package r\n\na if {\n\tevery x in input.xs { x == 1 }\n}\n"},
	{"COMPREHENSION", "package r\n\na if input.x == [y | y := 1]\n"},
	{"ITERATION", "package r\n\na if input.xs[_] == 1\n"},
	{"KEY_NOT_LITERAL", "package r\n\na if input[input.k] == 1\n"},
	{"INDEX_NOT_SUPPORTED", "package r\n\na if input.xs[0] == 1\n"},
	{"ASSIGNMENT", "package r\n\na if {\n\tx := 1\n\tinput.x == x\n}\n"},
	{"ARITHMETIC", "package r\n\na if input.x + 1 == 2\n"},
	{"BUILTIN_CALL", "package r\n\na if count(input.xs) > 0\n"},
	{"INTERPOLATED_STRING", "package r\n\na if input.x == $\"a\"\n"},
	{"STRING_NOT_READABLE", "package r\n\na if input.x == \"\\ud800\"\n"},
	{"COMPOSITE_LITERAL", "package r\n\na if input.x == [1]\n"},
	{"TWO_LITERALS", "package r\n\na if 1 == 1\n"},
	{"ORDER_NOT_SUPPORTED", "package r\n\na if input.x < input.y\n"},
	{"IN_NOT_SUPPORTED", "package r\n\na if \"a\" in input.xs\n"},
	{"IN_TOO_LARGE", "package r\n\na if input.x in [" + strings.TrimSuffix(strings.Repeat("1, ", 65), ", ") + "]\n"},
	{"EXPRESSION_NOT_SUPPORTED", "package r\n\na if 1\n"},
	{"NUMBER_NOT_EXACT", "package r\n\na if input.x == 9007199254740993\n"},
	{"PATH_TOO_LONG", "package r\n\na if input.a.b.c.d.e.f.g.h.i.j.k.l.m.n.o.p.q == 1\n"},
	{"BODY_TOO_LARGE", "package r\n\na if {\n" + strings.Repeat("\tinput.x == 1\n", 65) + "}\n"},
	{"EXPRESSION_TOO_LONG", "package r\n\na if {\n" + strings.Repeat("\tinput.abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz == 1\n", 60) + "}\n"},
	{"ID_TOO_LONG", "package " + strings.Repeat("p", 40) + "\n\n" + strings.Repeat("r", 40) + " if input.x == 1\n"},
	{"ID_NOT_NORMALIZABLE", "package _\n\n__ if input.x == 1\n"},
	{"ID_DUPLICATE", "package r\n\na_b if input.x == 1\nA_B if input.x == 2\n"},
}

// Each fixture refuses its unit with its code, and the code is one of the documented refusals.
func TestRegoRefusalCodes(t *testing.T) {
	documented := map[string]bool{}
	for _, c := range importer.RegoRefusalCodes {
		documented[c] = true
	}
	for _, f := range regoRefusalFixtures {
		t.Run(f.code, func(t *testing.T) {
			res := regoRun(t, f.src)
			found := false
			for _, p := range res.Policies {
				if p.Document != nil && len(p.Refusals) > 0 {
					t.Errorf("a refused unit has a document: %s", p.Source)
				}
				for _, r := range p.Refusals {
					if !documented[r.Code] {
						t.Errorf("undocumented code %s", r.Code)
					}
					if r.Code == f.code {
						found = true
					}
				}
			}
			if !found {
				t.Errorf("no refusal %s in %v", f.code, refusedCodes(res))
			}
		})
	}
}

// Every warning and refusal code the package can give is produced by a fixture.
func TestRegoEveryCodeIsProduced(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range regoRefusalFixtures {
		for _, c := range refusedCodes(regoRun(t, f.src)) {
			seen[c] = true
		}
	}
	for _, src := range []string{"package o\n\nadult if input.age >= 18\n", "package _\n\n__ if input.x == 1\n", regoAuthz} {
		for _, p := range regoRun(t, src).Policies {
			for _, w := range p.Warnings {
				seen[w.Code] = true
			}
		}
	}
	for _, c := range append(append([]string{}, importer.RegoWarningCodes...), importer.RegoRefusalCodes...) {
		if !seen[c] {
			t.Errorf("no fixture produces %s", c)
		}
	}
}

// A file that does not parse is an error with its line and column.
func TestRegoSyntaxErrorsHavePositions(t *testing.T) {
	cases := []struct{ src, where string }{
		{"allow if input.x == 1\n", "line 1, column 1"},
		{"package a\n\nx if {\n\tinput.x == \n}\n", "line 5, column 1"},
		{"package a\n\nx if { input.s == \"abc }\n", "line 3, column 19"},
		{"package a\n\nx if { input.x == 1 input.y == 2 }\n", "line 3"},
		{"package a\n\nx if { input.x == 1 ", "the body is not closed"},
		{"package a\n\nx if { ()\n", "line 3"},
	}
	for _, c := range cases {
		_, err := importer.Rego([]byte(c.src), importer.Options{})
		if err == nil || !strings.Contains(err.Error(), c.where) {
			t.Errorf("%q: error %v, want %q", c.src, err, c.where)
		}
		if errors.Is(err, importer.ErrLimit) {
			t.Errorf("%q: a syntax error is a limit: %v", c.src, err)
		}
	}
}

// A module with no rule is an error.
func TestRegoNoRuleIsAnError(t *testing.T) {
	if _, err := importer.Rego([]byte("package a\n\nimport rego.v1\n"), importer.Options{}); err == nil {
		t.Error("a module with no rule is accepted")
	}
}

// Limits: each is an error that matches ErrLimit.
func TestRegoLimits(t *testing.T) {
	deep := "package a\n\nx if { " + strings.Repeat("(", 200) + "1" + strings.Repeat(")", 200) + " == 1 }\n"
	cases := []struct {
		name string
		src  string
		opts importer.Options
	}{
		{"size", "package a\n\nx if input.x == 1\n", importer.Options{MaxBytes: 10}},
		{"depth", deep, importer.Options{MaxDepth: 8}},
		{"rules", "package a\n\nx if input.x == 1\nx if input.y == 1\nx if input.z == 1\n", importer.Options{MaxRules: 2}},
		{"names", "package a\n\nx if input.x == 1\ny if input.y == 1\nz if input.z == 1\n", importer.Options{MaxDecisions: 2}},
	}
	for _, c := range cases {
		_, err := importer.Rego([]byte(c.src), c.opts)
		if !errors.Is(err, importer.ErrLimit) {
			t.Errorf("%s: %v, want a limit error", c.name, err)
		}
	}
}

// Hostile input: each one is refused, or is an error, and never a panic.
func TestRegoHostileInput(t *testing.T) {
	huge := "package a\n\n" + strings.Repeat("x if input.x == 1\n", 80000)
	cases := map[string]string{
		"NUL":          "package a\n\nx if input.x == 1\x00\n",
		"unterminated": "package a\n\nx if { input.s == \"abc\n}\n",
		"invalid utf8": "package a\n\nx if { input.s == \"\xff\" }\n",
		"bad escape":   "package a\n\nx if { input.s == \"\\q\" }\n",
		"dangling":     "package a\n\nx if { input.s == \"\\",
		"empty":        "",
	}
	for name, src := range cases {
		if _, err := importer.Rego([]byte(src), importer.Options{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := importer.Rego([]byte(huge), importer.Options{}); !errors.Is(err, importer.ErrLimit) {
		t.Errorf("huge file: %v, want a limit", err)
	}
}

// Deeply nested and very long input stays within an allocation ceiling and a time ceiling.
func TestRegoAllocationAndTimeCeiling(t *testing.T) {
	long := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		long = append(long, "input.a1.a2.a3.a4.a5.a6.a7.a8.a9.b1.b2.b3.b4.b5.b6 == 1")
	}
	inputs := map[string]string{
		"nested":  "package a\n\nx if { " + strings.Repeat("(", 60) + "1" + strings.Repeat(")", 60) + " == 1 }\n",
		"chains":  "package a\n\nx if {\n" + strings.Join(long, "\n") + "\n}\n",
		"members": "package a\n\nx if input.x in [" + strings.TrimSuffix(strings.Repeat("\"v\", ", 64), ", ") + "]\n",
		"big":     "package a\n\nx if input.x == 1e999999999\n",
		"many":    "package a\n\n" + strings.Repeat("y if input.y == 1\n", 2000),
	}
	for name, src := range inputs {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		_, _ = importer.Rego([]byte(src), importer.Options{})
		elapsed := time.Since(start)
		runtime.ReadMemStats(&after)
		mb := (after.TotalAlloc - before.TotalAlloc) >> 20
		t.Logf("%s: %d bytes of input, %d MiB allocated, %v", name, len(src), mb, elapsed)
		if mb > 64 {
			t.Errorf("%s: allocated %d MiB, ceiling 64", name, mb)
		}
		if elapsed > 5*time.Second {
			t.Errorf("%s: took %v, ceiling 5s", name, elapsed)
		}
	}
}

// The subset document names every warning and every refusal code.
func TestRegoSubsetDocumentNamesEveryCode(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "import-rego.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, code := range append(append([]string{}, importer.RegoWarningCodes...), importer.RegoRefusalCodes...) {
		if !strings.Contains(doc, "`"+code+"`") {
			t.Errorf("spec/import-rego.md does not name %s", code)
		}
	}
}

// A draft from a module is valid JSON with the shape the subset states.
func TestRegoDocumentShape(t *testing.T) {
	p := regoPolicy(t, regoRun(t, regoAuthz), "authz.allow")
	raw, err := json.Marshal(p.Document)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["mode"] != "shadow" || doc["language"] != "cel@1" || doc["onIndeterminate"] != "error" {
		t.Errorf("draft fields: %v", doc)
	}
	scope := doc["scope"].(map[string]any)
	if scope["kind"] != "rego" {
		t.Errorf("scope %v", scope)
	}
	schema := doc["inputSchema"].(map[string]any)
	if _, ok := schema["required"]; ok {
		t.Error("input schema requires a key")
	}
}
