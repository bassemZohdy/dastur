package importer

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// regoOrderError is a CEL expression that always errors. It is chosen when a
// Rego ordering compares a value of another type, which the draft cannot
// order: the rule is INDETERMINATE (spec/import-rego.md, "Ordering").
const regoOrderError = `((({})["rego: a value of another type is ordered"]) == 0)`

// Bounds of one translation (spec/import-rego.md, "Limits"). Each bound stops
// the work at the point it is reached, so a hostile file cannot make the
// output or the findings grow without limit.
const (
	regoMaxBodyStatements = 64
	regoMaxInMembers      = 64
	regoMaxDefinitions    = 64
	regoMaxFindings       = 50
	regoMaxQuoteChars     = 40
	regoMaxNumberChars    = 64
)

// regoTranslator translates the rules of one unit. It records every construct
// outside the subset in rep, at the position of the construct.
type regoTranslator struct {
	rep          *report
	other        map[string]bool // aliases of imports that are not accepted
	shadowsInput bool            // an import binds input to another document, so input is refused
	keys         map[string]bool // top-level input keys read by the unit
}

// regoClause is one rule or else branch of a unit: its value and its condition.
type regoClause struct {
	value     bool
	cond      string
	line, col int
}

// at is the position text of a node.
func regoAt(n *regoNode) string {
	if n == nil {
		return "module"
	}
	return fmt.Sprintf("line %d, column %d", n.line, n.col)
}

// refuse records a refusal, unless the unit already has regoMaxFindings of them.
func (t *regoTranslator) refuse(code string, n *regoNode, format string, args ...any) {
	if len(t.rep.refusals) < regoMaxFindings {
		t.rep.refuse(code, regoAt(n), format, args...)
	}
}

// warn records a warning, unless the unit already has regoMaxFindings of them.
func (t *regoTranslator) warn(code string, n *regoNode, format string, args ...any) {
	if len(t.rep.warnings) < regoMaxFindings {
		t.rep.warn(code, regoAt(n), format, args...)
	}
}

// regoQuote quotes a piece of the file for a finding, cut to regoMaxQuoteChars.
func regoQuote(s string) string {
	if len(s) > regoMaxQuoteChars {
		s = s[:regoMaxQuoteChars] + "..."
	}
	return strconv.Quote(s)
}

// refuseNode refuses with the code and message the parser gave the node.
func (t *regoTranslator) refuseNode(n *regoNode) bool {
	t.refuse(n.code, n, "%s", n.text)
	return false
}

// refuseExpr refuses an expression whose form is outside the subset, with the code of its form.
func (t *regoTranslator) refuseExpr(n *regoNode) bool {
	switch n.kind {
	case rnRefused:
		return t.refuseNode(n)
	case rnCall:
		t.refuse("BUILTIN_CALL", n, "the call of %s is not in the subset", regoQuote(n.name))
	case rnNeg:
		t.refuse("ARITHMETIC", n, "a negated expression is arithmetic, which is not in the subset")
	case rnBin:
		switch n.op {
		case "=", ":=":
			t.refuse("ASSIGNMENT", n, "assignment or unification in a body is not in the subset")
		case "+", "-", "*", "/", "%":
			t.refuse("ARITHMETIC", n, "arithmetic (%s) is not in the subset", n.op)
		default:
			t.refuse("EXPRESSION_NOT_SUPPORTED", n, "the operator %s is not in the subset", n.op)
		}
	default:
		t.refuse("EXPRESSION_NOT_SUPPORTED", n, "this expression is not in the subset")
	}
	return false
}

// regoPresence is the condition that the input path is defined: each key
// before the last holds a map and holds the next key. A missing key, or a key
// of a non-object, is undefined in Rego, so the condition is false and never
// an error. It returns false when the condition is over maxCELChars.
func regoPresence(parts []string) (string, bool) {
	p := "(" + strconv.Quote(parts[0]) + " in input)"
	for i := 1; i < len(parts); i++ {
		parent := regoAccess(parts[:i])
		p = "(" + p + " && type(" + parent + ") == map && " + strconv.Quote(parts[i]) + " in " + parent + ")"
		if len(p) > maxCELChars {
			return "", false
		}
	}
	return p, true
}

// regoAccess is the value at the input path. It is read only where regoPresence holds.
func regoAccess(parts []string) string {
	var b strings.Builder
	b.WriteString("input")
	for _, p := range parts {
		b.WriteString("[")
		b.WriteString(strconv.Quote(p))
		b.WriteString("]")
	}
	return b.String()
}

// regoOperand is one side of a comparison: an input path (ref) or a literal.
type regoOperand struct {
	ref       bool
	pres, val string
	lit       *regoNode
}

// operand translates one side of a comparison or a membership.
func (t *regoTranslator) operand(n *regoNode) (regoOperand, bool) {
	switch n.kind {
	case rnRef:
		return t.refOperand(n)
	case rnLit:
		return regoOperand{lit: n}, true
	case rnComposite:
		t.refuse("COMPOSITE_LITERAL", n, "a %s literal is compared only as a member of in", n.composite)
		return regoOperand{}, false
	}
	t.refuseExpr(n)
	return regoOperand{}, false
}

// refOperand translates a reference. Only input with string keys is in the
// subset: a rule, a variable, data or an import is refused.
func (t *regoTranslator) refOperand(n *regoNode) (regoOperand, bool) {
	if n.root == "input" && t.shadowsInput {
		t.refuse("IMPORT_NOT_SUPPORTED", n, "an import binds input to another document here, so input is not read")
		return regoOperand{}, false
	}
	if n.root != "input" {
		switch {
		case n.root == "data":
			t.refuse("REFERENCE_NOT_SUPPORTED", n, "the data document is not in the subset")
		case t.other[n.root]:
			t.refuse("IMPORT_NOT_SUPPORTED", n, "the import of %s is not in the subset", regoQuote(n.root))
		default:
			t.refuse("REFERENCE_NOT_SUPPORTED", n, "%s is not input: rules, variables and other names are not in the subset", regoQuote(n.root))
		}
		return regoOperand{}, false
	}
	if len(n.keys) == 0 {
		t.refuse("REFERENCE_NOT_SUPPORTED", n, "input alone is not a value; name one of its keys")
		return regoOperand{}, false
	}
	parts := make([]string, 0, len(n.keys))
	for _, k := range n.keys {
		switch k.kind {
		case regoKeyString:
			parts = append(parts, k.text)
		case regoKeyNumber:
			t.refuse("INDEX_NOT_SUPPORTED", n, "an index into an array is not in the subset")
			return regoOperand{}, false
		case regoKeyVariable:
			t.refuse("ITERATION", n, "a variable key %s iterates over input, which is not in the subset", regoQuote(k.text))
			return regoOperand{}, false
		default:
			t.refuse("KEY_NOT_LITERAL", n, "a key that is not a string literal is not in the subset")
			return regoOperand{}, false
		}
	}
	pres, ok := regoPresence(parts)
	if !ok {
		t.refuse("EXPRESSION_TOO_LONG", n, "the input path is over %d characters in the draft", maxCELChars)
		return regoOperand{}, false
	}
	t.keys[parts[0]] = true
	return regoOperand{ref: true, pres: pres, val: regoAccess(parts)}, true
}

// literal is the CEL text of a literal, or false when it is refused.
func (t *regoTranslator) literal(n *regoNode) (string, bool) {
	switch n.litKind {
	case "string":
		return strconv.Quote(n.text), true
	case "bool", "null":
		return n.text, true
	}
	return t.number(n)
}

// number is the CEL double of a number literal. A literal is accepted only
// when it is exactly the shortest decimal of the double the draft reads: the
// input numbers are doubles (core/input.go), so another literal would compare
// with a different value.
func (t *regoTranslator) number(n *regoNode) (string, bool) {
	text := n.text
	if len(text) > regoMaxNumberChars || regoExponentLength(text) > 3 {
		t.refuse("NUMBER_NOT_EXACT", n, "the number %s is too long to read exactly", regoQuote(text))
		return "", false
	}
	r, ok := new(big.Rat).SetString(text)
	if !ok {
		t.refuse("NUMBER_NOT_EXACT", n, "the number %s is not read", regoQuote(text))
		return "", false
	}
	if n.neg {
		r.Neg(r)
	}
	f, _ := r.Float64()
	if math.IsInf(f, 0) {
		t.refuse("NUMBER_NOT_EXACT", n, "the number %s is out of the range of a double", regoQuote(text))
		return "", false
	}
	short := strconv.FormatFloat(f, 'g', -1, 64)
	back, ok := new(big.Rat).SetString(short)
	if !ok || back.Cmp(r) != 0 {
		t.refuse("NUMBER_NOT_EXACT", n, "the number %s is not the shortest decimal of its double, so it is not read exactly", regoQuote(text))
		return "", false
	}
	out := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(out, ".") {
		out += ".0"
	}
	return "(" + out + ")", true
}

// regoExponentLength is the number of digits after the exponent marker.
func regoExponentLength(text string) int {
	i := strings.IndexAny(text, "eE")
	if i < 0 {
		return 0
	}
	exp := strings.TrimLeft(text[i+1:], "+-")
	return len(exp)
}

// equality translates == and != between two references, or a reference and a literal.
func (t *regoTranslator) equality(n *regoNode) (string, bool) {
	l, ok1 := t.operand(n.x)
	r, ok2 := t.operand(n.y)
	if !ok1 || !ok2 {
		return "", false
	}
	if l.lit != nil && r.lit != nil {
		t.refuse("TWO_LITERALS", n, "two literals are compared; write the value they give")
		return "", false
	}
	if l.lit == nil && r.lit == nil {
		return "(" + l.pres + " && " + r.pres + " && (" + l.val + " " + n.op + " " + r.val + "))", true
	}
	ref, lit := l, r
	if l.lit != nil {
		ref, lit = r, l
	}
	text, ok := t.literal(lit.lit)
	if !ok {
		return "", false
	}
	return "(" + ref.pres + " && (" + ref.val + " " + n.op + " " + text + "))", true
}

// ordering translates <, <=, > and >= between a reference and a number or a
// string literal. Rego orders values of other types too; the draft cannot,
// so such a value makes the rule INDETERMINATE and the warning says so.
func (t *regoTranslator) ordering(n *regoNode) (string, bool) {
	l, ok1 := t.operand(n.x)
	r, ok2 := t.operand(n.y)
	if !ok1 || !ok2 {
		return "", false
	}
	if l.lit != nil && r.lit != nil {
		t.refuse("TWO_LITERALS", n, "two literals are compared; write the value they give")
		return "", false
	}
	if l.lit == nil && r.lit == nil {
		t.refuse("ORDER_NOT_SUPPORTED", n, "two references are ordered; the subset orders a reference with a literal")
		return "", false
	}
	ref, lit, op := l, r, n.op
	if l.lit != nil {
		ref, lit = r, l
		op = map[string]string{"<": ">", "<=": ">=", ">": "<", ">=": "<="}[n.op]
	}
	var typeCheck string
	switch lit.lit.litKind {
	case "number":
		typeCheck = "(type(" + ref.val + ") == int || type(" + ref.val + ") == double)"
	case "string":
		typeCheck = "(type(" + ref.val + ") == string)"
	default:
		t.refuse("ORDER_NOT_SUPPORTED", n, "ordering against null or a boolean is not in the subset")
		return "", false
	}
	text, ok := t.literal(lit.lit)
	if !ok {
		return "", false
	}
	t.warn("TYPE_ORDER_NOT_KEPT", n, "Rego orders a value of another type; the draft makes such a value INDETERMINATE")
	return "(" + ref.pres + " && (" + typeCheck + " ? (" + ref.val + " " + op + " " + text + ") : " + regoOrderError + "))", true
}

// membership translates `input.x in [literals]` and `in {literals}`.
func (t *regoTranslator) membership(n *regoNode) (string, bool) {
	l, ok := t.operand(n.x)
	if !ok {
		return "", false
	}
	if l.lit != nil {
		t.refuse("IN_NOT_SUPPORTED", n, "in takes a reference on the left")
		return "", false
	}
	c := n.y
	if c.kind != rnComposite || (c.composite != "array" && c.composite != "set") {
		t.refuse("IN_NOT_SUPPORTED", n, "in takes a literal array or set on the right")
		return "", false
	}
	if len(c.elems) > regoMaxInMembers {
		t.refuse("IN_TOO_LARGE", n, "in takes at most %d members", regoMaxInMembers)
		return "", false
	}
	items := make([]string, 0, len(c.elems))
	for _, e := range c.elems {
		switch {
		case e.kind == rnLit:
			text, ok := t.literal(e)
			if !ok {
				return "", false
			}
			items = append(items, text)
		case e.kind == rnComposite:
			t.refuse("COMPOSITE_LITERAL", e, "a %s is not a member of in in the subset", e.composite)
			return "", false
		default:
			t.refuse("IN_NOT_SUPPORTED", e, "the members of in are literals")
			return "", false
		}
	}
	// CEL hashes a literal list for in, so a map or a list on the left panics in the
	// engine (core turns that into INDETERMINATE). Only a scalar is tested; a
	// composite is never a member of a list of scalars, so it is false.
	scalar := "(type(" + l.val + ") == string || type(" + l.val + ") == int || type(" + l.val + ") == double || type(" + l.val + ") == bool || type(" + l.val + ") == null_type)"
	return "(" + l.pres + " && (" + scalar + " ? (" + l.val + " in [" + strings.Join(items, ", ") + "]) : false))", true
}

// cond translates one statement of a body to a CEL boolean that is true when
// the statement holds in Rego, and false when it is undefined or false.
func (t *regoTranslator) cond(n *regoNode) (string, bool) {
	switch n.kind {
	case rnRefused:
		return "", t.refuseNode(n)
	case rnNot:
		x, ok := t.cond(n.x)
		if !ok {
			return "", false
		}
		return "!(" + x + ")", true
	case rnBin:
		switch n.op {
		case "==", "!=":
			return t.equality(n)
		case "<", "<=", ">", ">=":
			return t.ordering(n)
		case "in":
			return t.membership(n)
		}
		return "", t.refuseExpr(n)
	case rnRef:
		o, ok := t.refOperand(n)
		if !ok {
			return "", false
		}
		return "(" + o.pres + " && (" + o.val + " != false))", true
	}
	return "", t.refuseExpr(n)
}

// body translates the statements of a body to one condition. The statements
// are built one at a time, and the build stops at the first one that takes
// the condition over maxCELChars.
func (t *regoTranslator) body(stmts []*regoNode, at *regoNode) (string, bool) {
	if len(stmts) > regoMaxBodyStatements {
		t.refuse("BODY_TOO_LARGE", at, "a body has at most %d expressions", regoMaxBodyStatements)
		return "", false
	}
	if len(stmts) == 0 {
		return "true", true
	}
	parts := make([]string, 0, len(stmts))
	total, good := 0, true
	for _, st := range stmts {
		c, ok := t.cond(st)
		if !ok {
			good = false
			continue
		}
		total += len(c)
		if total > maxCELChars {
			t.refuse("EXPRESSION_TOO_LONG", st, "the condition of the rule is over %d characters", maxCELChars)
			return "", false
		}
		parts = append(parts, "("+c+")")
	}
	if !good {
		return "", false
	}
	return strings.Join(parts, " && "), true
}

// value reads a rule value: nil is true, and otherwise a literal true or false.
func (t *regoTranslator) value(v *regoNode) (bool, bool) {
	if v == nil {
		return true, true
	}
	switch v.kind {
	case rnLit:
		if v.litKind == "bool" {
			return v.text == "true", true
		}
		t.refuse("NON_BOOLEAN_VALUE", v, "the value %s is not true or false", regoQuote(v.text))
		return false, false
	case rnRefused:
		return false, t.refuseNode(v)
	}
	t.refuse("VALUE_NOT_LITERAL", v, "the value of a rule is not a literal true or false")
	return false, false
}

// clause translates one rule or else branch.
func (t *regoTranslator) clause(r regoRule) (regoClause, bool) {
	at := &regoNode{line: r.line, col: r.col}
	v, okV := t.value(r.value)
	cond, okC := t.body(r.body, at)
	if len(cond) > maxCELChars {
		t.refuse("EXPRESSION_TOO_LONG", at, "the condition of the rule is over %d characters", maxCELChars)
		return regoClause{}, false
	}
	return regoClause{value: v, cond: cond, line: r.line, col: r.col}, okV && okC
}

// unit translates the definitions of one name. It returns the rules of the
// rule set and the default outcome, which is "none" when there is no default.
// A refusal is recorded in t.rep, and the rules are then not used.
func (t *regoTranslator) unit(u *regoUnit) ([]any, any) {
	clauses := 0
	for _, d := range u.defs {
		clauses += 1 + len(d.elses)
	}
	if clauses > regoMaxDefinitions {
		t.refuse("TOO_MANY_DEFINITIONS", &regoNode{line: u.line, col: u.col}, "a name has at most %d definitions and else branches", regoMaxDefinitions)
		return nil, nil
	}
	ok := true
	var chains [][]regoClause
	var defaults []regoRule
	for _, d := range u.defs {
		h := d.head
		at := &regoNode{line: h.line, col: h.col}
		switch {
		case h.isFunc:
			t.refuse("FUNCTION", at, "a function definition is not in the subset")
			ok = false
			continue
		case h.isPartial:
			t.refuse("PARTIAL_RULE", at, "a partial rule (contains, a key in brackets, or a dotted key) is not in the subset")
			ok = false
			continue
		}
		if h.v0 || regoHasV0(d.elses) {
			t.refuse("V0_BODY", at, "a body without if is Rego v0 syntax, which is not in the subset")
			ok = false
			continue
		}
		if h.isDefault {
			defaults = append(defaults, h)
			continue
		}
		var chain []regoClause
		for _, r := range append([]regoRule{h}, d.elses...) {
			cl, good := t.clause(r)
			if !good {
				ok = false
				continue
			}
			chain = append(chain, cl)
		}
		chains = append(chains, chain)
	}
	defVal, hasDef := false, false
	switch {
	case len(defaults) > 1:
		t.refuse("DEFAULT_DUPLICATE", &regoNode{line: defaults[1].line, col: defaults[1].col}, "a name has more than one default")
		ok = false
	case len(defaults) == 1:
		v, good := t.value(defaults[0].value)
		defVal, hasDef = v, true
		ok = ok && good
	}
	if !ok {
		return nil, nil
	}
	if len(chains) > 1 {
		first := chains[0][0].value
		for _, ch := range chains {
			for _, cl := range ch {
				if cl.value != first {
					t.refuse("CONFLICTING_VALUES", &regoNode{line: cl.line, col: cl.col}, "definitions of one name give different values, which Rego reports as an error")
					return nil, nil
				}
			}
		}
	}
	var rules []any
	if len(chains) == 0 && hasDef {
		rules = append(rules, ruleOf("rule-1", "true", defVal))
	}
	n := 0
	for _, ch := range chains {
		for _, cl := range ch {
			n++
			rules = append(rules, ruleOf(fmt.Sprintf("rule-%d", n), cl.cond, cl.value))
		}
	}
	var def any = "none"
	if hasDef {
		def = map[string]any{"outcome": defVal}
	}
	return rules, def
}

// regoHasV0 reports whether one of the else branches has a body without if.
func regoHasV0(elses []regoRule) bool {
	for _, e := range elses {
		if e.v0 {
			return true
		}
	}
	return false
}

// ruleOf is one rule of the rule set: a condition and the boolean it gives.
func ruleOf(id, when string, outcome bool) map[string]any {
	return map[string]any{"id": id, "when": when, "then": map[string]any{"outcome": outcome}}
}
