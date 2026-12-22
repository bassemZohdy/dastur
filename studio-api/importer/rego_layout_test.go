package importer_test

import (
	"errors"
	"testing"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// regoErr translates a module and returns its error, or nil.
func regoErr(src string) error {
	_, err := importer.Rego([]byte(src), importer.Options{})
	return err
}

// hasRefusal reports whether a draft of the result is refused with the code.
func hasRegoRefusal(res importer.Result, code string) bool {
	for _, p := range res.Policies {
		for _, f := range p.Refusals {
			if f.Code == code {
				return true
			}
		}
	}
	return false
}

// A bracket, a dot or a call on a new line starts a new statement. A bracket
// that is a statement of its own is refused, never read as a key of the one before.
func TestRegoBracketOnNewLineIsAStatement(t *testing.T) {
	for name, src := range map[string]string{
		"not":     "package p\n\nx if {\n  not input.a\n  [\"b\"]\n}\n",
		"plain":   "package p\n\nx if {\n  input.a\n  [\"b\"]\n}\n",
		"comment": "package p\n\nx if {\n  input.a # c\n  [\"b\"]\n}\n",
	} {
		res := regoRun(t, src)
		p := regoPolicy(t, res, "p.x")
		if p.Document != nil || !hasRegoRefusal(res, "EXPRESSION_NOT_SUPPORTED") {
			t.Errorf("%s: want a refusal of the bracket statement, got document %v refusals %+v", name, p.Document != nil, p.Refusals)
		}
	}
}

// A parenthesized comparison on a new line is a statement of its own, and it
// holds when the input says so: it was read as a call before.
func TestRegoParenOnNewLineIsAStatement(t *testing.T) {
	pol := compile(t, regoPolicy(t, regoRun(t, "package p\n\nx if {\n  input.a\n  (input.n == 1)\n}\n"), "p.x").Document)
	if got := verdict(t, pol, `{"a": {"b": false}, "n": 1}`); got != "FIRED true" {
		t.Errorf("both statements hold: got %s", got)
	}
	if got := verdict(t, pol, `{"a": {"b": false}, "n": 2}`); got != "NOT_APPLICABLE" {
		t.Errorf("n differs: got %s", got)
	}
	if got := verdict(t, pol, `{"n": 1}`); got != "NOT_APPLICABLE" {
		t.Errorf("a is missing: got %s", got)
	}
}

// A space before the bracket, the dot or the call, or a newline inside a
// parenthesis, is a syntax error in OPA, so it is one here.
func TestRegoSpacedBracketDotOrCallIsSyntaxError(t *testing.T) {
	for _, body := range []string{
		`input.a ["b"] == true`,
		`input .a == true`,
		`input. a == true`,
		"not (input.a\n[\"b\"])",
		`count (input.a) == 1`,
	} {
		if err := regoErr("package p\n\nx if { " + body + " }\n"); err == nil {
			t.Errorf("%s: accepted", body)
		}
	}
}

// Spaces inside the brackets are fine, and so is a key on the next line inside them.
func TestRegoSpacesInsideBracketsAreFine(t *testing.T) {
	pol := compile(t, regoPolicy(t, regoRun(t, "package p\n\nx if { input.a[ \"b\" ] == true }\ny if { input[\n\"a\"\n] == 1 }\n"), "p.x").Document)
	if got := verdict(t, pol, `{"a": {"b": true}}`); got != "FIRED true" {
		t.Errorf("a[ \"b\" ]: got %s", got)
	}
	pol = compile(t, regoPolicy(t, regoRun(t, "package p\n\nx if { input.a[ \"b\" ] == true }\ny if { input[\n\"a\"\n] == 1 }\n"), "p.y").Document)
	if got := verdict(t, pol, `{"a": 1}`); got != "FIRED true" {
		t.Errorf("input[newline]: got %s", got)
	}
}

// An import named input or data does not shadow input in OPA only when the
// import is input itself. import data.input binds input to the data document.
func TestRegoImportShadowingInput(t *testing.T) {
	for _, src := range []string{
		"package p\n\nimport data.input\n\nx if input.a\n",
		"package p\n\nimport data.foo.input\n\nx if input.a\n",
	} {
		res := regoRun(t, src)
		if p := regoPolicy(t, res, "p.x"); p.Document != nil || !hasRegoRefusal(res, "IMPORT_NOT_SUPPORTED") {
			t.Errorf("%q: want IMPORT_NOT_SUPPORTED with no draft, got %+v", src, p.Refusals)
		}
	}
	// import input on its own is valid and harmless: the unit still reads the request.
	pol := compile(t, regoPolicy(t, regoRun(t, "package p\n\nimport input\n\nx if input.a == 1\n"), "p.x").Document)
	if got := verdict(t, pol, `{"a": 1}`); got != "FIRED true" {
		t.Errorf("import input: got %s", got)
	}
}

// An import whose alias is input or data, given with as, is a syntax error (OPA rejects it).
func TestRegoAliasInputOrDataIsSyntaxError(t *testing.T) {
	for _, line := range []string{
		"import rego.v1 as input",
		"import future.keywords as data",
		"import data.foo as input",
		"import rego.v1 as rego",
	} {
		if err := regoErr("package p\n\n" + line + "\n\nx if input.a\n"); err == nil {
			t.Errorf("%s: accepted", line)
		}
	}
}

// A rule named input or data is a syntax error (OPA: rules must not shadow input).
func TestRegoRuleNamedInputOrDataIsSyntaxError(t *testing.T) {
	for _, src := range []string{"package p\n\ninput := 1\n", "package p\n\ndata if input.a\n"} {
		if err := regoErr(src); err == nil {
			t.Errorf("%q: accepted", src)
		}
	}
}

// An else after a default rule is a syntax error.
func TestRegoElseAfterDefaultIsSyntaxError(t *testing.T) {
	if err := regoErr("package p\n\ndefault x := true\nelse := false if input.a\n"); err == nil {
		t.Error("an else after default is accepted")
	}
}

// A number cannot start with 0 followed by a digit; 0, 0.5 and 0e1 are fine.
func TestRegoLeadingZero(t *testing.T) {
	for _, n := range []string{"01", "00", "007"} {
		if err := regoErr("package p\n\nx if input.a == " + n + "\n"); err == nil {
			t.Errorf("%s accepted", n)
		}
	}
	for _, n := range []string{"0", "0.5", "0e1"} {
		if err := regoErr("package p\n\nx if input.a == " + n + "\n"); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

// A semicolon separates two expressions of a body. OPA rejects one at the start,
// at the end, doubled, and at the top level.
func TestRegoSemicolons(t *testing.T) {
	for _, src := range []string{
		"package p\n\nx if { ; input.a }\n",
		"package p\n\nx if { input.a ;; input.b }\n",
		"package p\n\nx if { input.a ; }\n",
		"package p\n\nx if input.a;\n",
		"package p; import rego.v1\n\nx if input.a\n",
		"package p\n\nx if input.a; y if input.b\n",
	} {
		if err := regoErr(src); err == nil {
			t.Errorf("%q accepted", src)
		}
	}
	pol := compile(t, regoPolicy(t, regoRun(t, "package p\n\nx if { input.a == 1; input.b == 2 }\n"), "p.x").Document)
	if got := verdict(t, pol, `{"a": 1, "b": 2}`); got != "FIRED true" {
		t.Errorf("a semicolon between two expressions: got %s", got)
	}
}

// An import after the rules is valid in OPA, and it is read here.
func TestRegoImportAfterRule(t *testing.T) {
	res := regoRun(t, "package p\n\nx if input.a\n\nimport data.foo as bar\n")
	if len(res.Policies) != 1 || res.Policies[0].Document == nil {
		t.Errorf("an import after a rule is refused: %+v", res.Policies)
	}
}

// Stricter than OPA, on purpose (spec/import-rego.md): an operator at the
// start of the next line, two rules on one line, and a package named by a keyword.
func TestRegoStricterThanOPAIsStated(t *testing.T) {
	if err := regoErr("package p\n\nx if { input.a\n== 1 }\n"); err == nil {
		t.Error("an operator at the start of a line is accepted")
	}
	if err := regoErr("package p\n\nx if input.a y if input.b\n"); err == nil {
		t.Error("two rules on one line are accepted")
	}
}

// A raw string keeps its CRLF, and a surrogate pair escape is one character.
func TestRegoRawCRLFAndSurrogatePair(t *testing.T) {
	pol := compile(t, regoPolicy(t, regoRun(t, "package p\n\nx if input.s == `a\r\nb`\n"), "p.x").Document)
	if got := verdict(t, pol, "{\"s\": \"a\\r\\nb\"}"); got != "FIRED true" {
		t.Errorf("CRLF raw: got %s", got)
	}
	if got := verdict(t, pol, "{\"s\": \"a\\nb\"}"); got != "NOT_APPLICABLE" {
		t.Errorf("LF is not CRLF: got %s", got)
	}
	pol = compile(t, regoPolicy(t, regoRun(t, "package p\n\nx if input.s == \"\\ud83d\\ude00\"\n"), "p.x").Document)
	if got := verdict(t, pol, `{"s": "😀"}`); got != "FIRED true" {
		t.Errorf("surrogate pair: got %s", got)
	}
}

// Every file of testdata/rego/shapes that OPA rejects is an error here, or
// gives no draft: that is checked by TestRegoAcceptsNoFileOPARejects. This
// test covers only the errors the list above names without OPA.
func TestRegoLayoutErrorIsNotLimit(t *testing.T) {
	err := regoErr("package p\n\nx if { input.a ;; input.b }\n")
	if err == nil || errors.Is(err, importer.ErrLimit) {
		t.Errorf("a syntax error: %v", err)
	}
}
