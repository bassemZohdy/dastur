package importer

import (
	"fmt"
	"strconv"
	"strings"
)

// regoKeywords are the words that cannot name a rule or a variable.
var regoKeywords = map[string]bool{
	"if": true, "else": true, "default": true, "not": true, "some": true, "every": true,
	"with": true, "as": true, "in": true, "contains": true, "import": true, "package": true,
	"true": true, "false": true, "null": true,
}

// regoBinPrec are the binary operators and their binding strength. A
// comparison and in are one level and cannot be chained.
var regoBinPrec = map[string]int{
	"=": 1, ":=": 1, "|": 2, "&": 3,
	"==": 4, "!=": 4, "<": 4, "<=": 4, ">": 4, ">=": 4, "in": 4,
	"+": 5, "-": 5, "*": 6, "/": 6, "%": 6,
}

const (
	// regoMaxPathSegments and regoMaxPathChars cap an input path (ADR-044 limits, spec/import-rego.md).
	regoMaxPathSegments = 16
	regoMaxPathChars    = 256
)

// regoNodeKind is the kind of an expression node.
type regoNodeKind int

const (
	rnRef       regoNodeKind = iota // a reference: root name and keys
	rnLit                           // a literal: string, number, bool or null
	rnComposite                     // an array, set or object literal
	rnCall                          // a function call (refused)
	rnNot                           // not of a statement
	rnBin                           // a binary operator
	rnNeg                           // unary minus of an expression (refused)
	rnRefused                       // a construct the parser can delimit but the subset does not translate
)

// regoKeyKind is the kind of one key of a reference.
type regoKeyKind int

const (
	regoKeyString   regoKeyKind = iota // .name or ["text"]
	regoKeyNumber                      // [3]
	regoKeyVariable                    // [x] or [_]
	regoKeyExpr                        // [any other expression]
)

// regoKey is one key of a reference.
type regoKey struct {
	kind      regoKeyKind
	text      string
	line, col int
}

// regoNode is one expression. Only the fields of its kind are set.
type regoNode struct {
	kind      regoNodeKind
	line, col int
	root      string // rnRef: the first name
	keys      []regoKey
	litKind   string // rnLit: string, number, bool or null
	text      string // rnLit: the value or the source text; rnBin: operator; rnRefused: message
	neg       bool   // rnLit number: a leading minus
	composite string // rnComposite: array, set or object
	elems     []*regoNode
	name      string // rnCall
	op        string // rnBin
	x, y      *regoNode
	code      string // rnRefused: the refusal code
}

// regoRule is one rule head with its value and body. A rule with no value
// and an if (or no value at all) has value nil, which is true.
type regoRule struct {
	line, col int
	name      string
	isDefault bool
	isFunc    bool
	isPartial bool
	v0        bool // a body without if
	assigned  bool
	hasBody   bool
	value     *regoNode
	body      []*regoNode
}

// regoDef is one complete definition of a name: its head, then its else branches in order.
type regoDef struct {
	head  regoRule
	elses []regoRule
}

// regoModule is a parsed module.
type regoModule struct {
	pkg   string
	other map[string]bool // aliases of imports that are not accepted (rego.v1, future.keywords are)
	// shadowsInput is true when an import binds the alias input to another document (import data.input).
	shadowsInput bool
	defs         []regoDef
}

type regoParser struct {
	toks     []regoToken
	pos      int
	maxDepth int
	depth    int
	skipNL   int // > 0 inside brackets: newlines do not end an expression
}

func (p *regoParser) peek() regoToken { return p.toks[p.pos] }

func (p *regoParser) next() regoToken {
	t := p.toks[p.pos]
	if t.kind != regoEOF {
		p.pos++
	}
	return t
}

func (p *regoParser) isP(v string) bool {
	t := p.peek()
	return t.kind == regoPunct && t.val == v
}

func (p *regoParser) isKw(v string) bool {
	t := p.peek()
	return t.kind == regoIdent && t.val == v
}

func (p *regoParser) errf(t regoToken, format string, args ...any) error {
	return &regoSyntaxError{line: t.line, col: t.col, msg: fmt.Sprintf(format, args...)}
}

func (p *regoParser) expectP(v string) error {
	if !p.isP(v) {
		return p.errf(p.peek(), "expected %q, found %s", v, regoDescribe(p.peek()))
	}
	p.next()
	return nil
}

func (p *regoParser) enter() error {
	p.depth++
	if p.depth > p.maxDepth {
		return limitf("importer: the Rego nesting is deeper than the limit of %d", p.maxDepth)
	}
	return nil
}

func (p *regoParser) leave() { p.depth-- }

// regoDescribe names a token for a syntax error.
func regoDescribe(t regoToken) string {
	switch t.kind {
	case regoEOF:
		return "the end of the file"
	case regoString, regoUnreadable, regoInterp:
		return "a string"
	case regoNumber:
		return "the number " + t.val
	}
	return strconv.Quote(t.val)
}

// parseRegoModule parses the package, the imports and the rules of a module.
// Nesting deeper than maxDepth is a limit error.
func parseRegoModule(toks []regoToken, maxDepth int) (*regoModule, error) {
	p := &regoParser{toks: toks, maxDepth: maxDepth}
	m := &regoModule{other: map[string]bool{}}
	if !p.isKw("package") {
		return nil, p.errf(p.peek(), "the module must start with a package declaration")
	}
	p.next()
	name, err := p.dotted()
	if err != nil {
		return nil, err
	}
	m.pkg = name
	if err := p.endStatement(); err != nil {
		return nil, err
	}
	for p.isKw("import") {
		if err := p.parseImport(m); err != nil {
			return nil, err
		}
		if err := p.endStatement(); err != nil {
			return nil, err
		}
	}
	for p.peek().kind != regoEOF {
		if p.isKw("import") {
			if err := p.parseImport(m); err != nil {
				return nil, err
			}
			if err := p.endStatement(); err != nil {
				return nil, err
			}
			continue
		}
		d, err := p.parseDef()
		if err != nil {
			return nil, err
		}
		m.defs = append(m.defs, d)
		if err := p.endStatement(); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// endStatement checks that a top-level statement ends: a newline, a semicolon or the end of the file.
func (p *regoParser) endStatement() error {
	t := p.peek()
	if t.kind == regoEOF || t.nl {
		return nil
	}
	return p.errf(t, "expected a new line here, found %s", regoDescribe(t))
}

// dotted reads a name with dots, such as a package name.
func (p *regoParser) dotted() (string, error) {
	t := p.next()
	if t.kind != regoIdent || regoKeywords[t.val] {
		return "", p.errf(t, "expected a name, found %s", regoDescribe(t))
	}
	parts := []string{t.val}
	for p.isP(".") {
		p.next()
		u := p.next()
		if u.kind != regoIdent {
			return "", p.errf(u, "expected a name after '.', found %s", regoDescribe(u))
		}
		parts = append(parts, u.val)
	}
	return strings.Join(parts, "."), nil
}

// parseImport reads one import. rego.v1 and future.keywords are accepted and
// ignored; any other import is recorded so that a use of its alias is refused.
func (p *regoParser) parseImport(m *regoModule) error {
	p.next()
	path, err := p.dotted()
	if err != nil {
		return err
	}
	alias := path[strings.LastIndex(path, ".")+1:]
	if p.isKw("as") {
		p.next()
		a := p.next()
		if a.kind != regoIdent || regoKeywords[a.val] {
			return p.errf(a, "expected a name after as, found %s", regoDescribe(a))
		}
		if a.val == "input" || a.val == "data" || a.val == "rego" {
			return p.errf(a, "an import cannot be named %s", a.val)
		}
		alias = a.val
	}
	accepted := path == "rego.v1" || path == "future.keywords" || strings.HasPrefix(path, "future.keywords.")
	if !accepted {
		m.other[alias] = true
	}
	if alias == "input" && path != "input" {
		m.shadowsInput = true
	}
	return nil
}

// parseDef reads one rule with its else branches.
func (p *regoParser) parseDef() (regoDef, error) {
	head, err := p.parseRule()
	if err != nil {
		return regoDef{}, err
	}
	if head.isDefault && p.isKw("else") {
		return regoDef{}, p.errf(p.peek(), "an else cannot follow a default rule")
	}
	d := regoDef{head: head}
	for p.isKw("else") {
		el, err := p.parseElse()
		if err != nil {
			return regoDef{}, err
		}
		d.elses = append(d.elses, el)
	}
	return d, nil
}

// parseRule reads a rule head, its value and its body. The head forms
// accepted are name, name(args), name[key], name.key and name contains key;
// the last three and the function form are partial or function rules, which
// are delimited here and refused by the translator.
func (p *regoParser) parseRule() (regoRule, error) {
	t := p.peek()
	r := regoRule{line: t.line, col: t.col}
	if p.isKw("default") {
		p.next()
		r.isDefault = true
	}
	nameTok := p.next()
	if nameTok.kind != regoIdent || regoKeywords[nameTok.val] || nameTok.val == "input" || nameTok.val == "data" {
		return r, p.errf(nameTok, "expected a rule name, found %s", regoDescribe(nameTok))
	}
	r.name = nameTok.val
	switch {
	case p.isP("("):
		p.next()
		r.isFunc = true
		if err := p.skipUntil(")"); err != nil {
			return r, err
		}
	case p.isP("["):
		p.next()
		r.isPartial = true
		if err := p.skipUntil("]"); err != nil {
			return r, err
		}
	case p.isP("."):
		p.next()
		r.isPartial = true
		if k := p.next(); k.kind != regoIdent {
			return r, p.errf(k, "expected a key name, found %s", regoDescribe(k))
		}
	case p.isKw("contains"):
		p.next()
		r.isPartial = true
		if _, err := p.parseBinary(3); err != nil {
			return r, err
		}
	}
	if p.isP(":=") || p.isP("=") {
		p.next()
		r.assigned = true
		v, err := p.parseBinary(3)
		if err != nil {
			return r, err
		}
		r.value = v
	}
	if err := p.parseBody(&r.body, &r.hasBody, &r.v0); err != nil {
		return r, err
	}
	if !r.assigned && !r.hasBody {
		return r, p.errf(nameTok, "the rule %s needs := or if", r.name)
	}
	if r.isDefault && (r.hasBody || !r.assigned) {
		return r, p.errf(nameTok, "a default rule has a value and no body")
	}
	return r, nil
}

// parseElse reads one else branch: an optional value, then an optional body.
func (p *regoParser) parseElse() (regoRule, error) {
	t := p.next()
	r := regoRule{line: t.line, col: t.col}
	if p.isP(":=") || p.isP("=") {
		p.next()
		r.assigned = true
		v, err := p.parseBinary(3)
		if err != nil {
			return r, err
		}
		r.value = v
	}
	if err := p.parseBody(&r.body, &r.hasBody, &r.v0); err != nil {
		return r, err
	}
	if !r.assigned && !r.hasBody {
		return r, p.errf(t, "an else needs := or if")
	}
	return r, nil
}

// parseBody reads an if body: a block in braces, or one statement. A block
// with no if (v0 syntax) is read and marked.
func (p *regoParser) parseBody(body *[]*regoNode, hasBody, v0 *bool) error {
	if p.isKw("if") {
		p.next()
		*hasBody = true
		if p.isP("{") {
			b, err := p.parseBlock()
			*body = b
			return err
		}
		st, err := p.parseStatement()
		if err != nil {
			return err
		}
		*body = []*regoNode{st}
		return nil
	}
	if p.isP("{") {
		*hasBody = true
		*v0 = true
		b, err := p.parseBlock()
		*body = b
		return err
	}
	return nil
}

// parseBlock reads a braced body: statements separated by newlines or semicolons.
func (p *regoParser) parseBlock() ([]*regoNode, error) {
	if err := p.expectP("{"); err != nil {
		return nil, err
	}
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	var stmts []*regoNode
	for {
		if p.isP("}") {
			p.next()
			return stmts, nil
		}
		if p.peek().kind == regoEOF {
			return nil, p.errf(p.peek(), "the body is not closed with }")
		}
		st, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, st)
		t := p.peek()
		if p.isP(";") {
			// A semicolon separates two expressions: OPA rejects one at the start, the end or doubled.
			p.next()
			if p.isP(";") || p.isP("}") {
				return nil, p.errf(p.peek(), "a ; must separate two expressions of a body")
			}
			continue
		}
		if p.isP("}") || t.nl {
			continue
		}
		return nil, p.errf(t, "expected a new line or ';' after the expression, found %s", regoDescribe(t))
	}
}

// parseStatement reads one expression of a body, with its not and its with
// clauses. some and every are delimited and refused.
func (p *regoParser) parseStatement() (*regoNode, error) {
	t := p.peek()
	if p.isKw("some") || p.isKw("every") {
		code, kw := "SOME", "some"
		if p.isKw("every") {
			code, kw = "EVERY", "every"
		}
		if err := p.skipStatement(); err != nil {
			return nil, err
		}
		return &regoNode{kind: rnRefused, code: code, line: t.line, col: t.col, text: "the " + kw + " declaration is not in the subset"}, nil
	}
	neg := false
	if p.isKw("not") {
		p.next()
		neg = true
	}
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	e, err := p.parseBinary(1)
	if err != nil {
		return nil, err
	}
	withSeen := false
	for p.isKw("with") {
		p.next()
		if _, err := p.parseUnary(); err != nil {
			return nil, err
		}
		if !p.isKw("as") {
			return nil, p.errf(p.peek(), "expected as after the target of with, found %s", regoDescribe(p.peek()))
		}
		p.next()
		if _, err := p.parseBinary(3); err != nil {
			return nil, err
		}
		withSeen = true
	}
	if withSeen {
		return &regoNode{kind: rnRefused, code: "WITH", line: t.line, col: t.col, text: "with is not in the subset"}, nil
	}
	if neg {
		return &regoNode{kind: rnNot, x: e, line: t.line, col: t.col}, nil
	}
	return e, nil
}

// skipStatement consumes the tokens of a statement that is refused, up to a
// semicolon, a closing brace or a newline outside brackets.
func (p *regoParser) skipStatement() error {
	depth, first := 0, true
	for {
		t := p.peek()
		if t.kind == regoEOF {
			if depth == 0 {
				return nil
			}
			return p.errf(t, "the file ends inside a bracket")
		}
		if !first && depth == 0 && t.nl && p.skipNL == 0 {
			return nil
		}
		if depth == 0 && (p.isP(";") || p.isP("}")) {
			return nil
		}
		if t.kind == regoPunct {
			switch t.val {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
				if depth < 0 {
					return p.errf(t, "unexpected %q", t.val)
				}
			}
		}
		p.next()
		first = false
	}
}

// skipUntil consumes the tokens up to and including the closer that matches
// an opener already consumed. It is used for the parts that are refused.
func (p *regoParser) skipUntil(closer string) error {
	depth := 0
	for {
		t := p.next()
		if t.kind == regoEOF {
			return p.errf(t, "expected %q, found the end of the file", closer)
		}
		if t.kind != regoPunct {
			continue
		}
		switch t.val {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			if depth == 0 {
				if t.val == closer {
					return nil
				}
				return p.errf(t, "expected %q, found %q", closer, t.val)
			}
			depth--
		}
	}
}

// parseBinary reads an expression whose operators bind at least minPrec. A
// newline outside brackets ends it.
func (p *regoParser) parseBinary(minPrec int) (*regoNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		op, ok := p.binaryOp()
		if !ok {
			return left, nil
		}
		prec := regoBinPrec[op]
		if prec < minPrec {
			return left, nil
		}
		p.next()
		right, err := p.parseBinary(prec + 1)
		if err != nil {
			return nil, err
		}
		n := &regoNode{kind: rnBin, op: op, x: left, y: right, line: left.line, col: left.col}
		if prec == 4 && left.kind == rnBin && regoBinPrec[left.op] == 4 {
			n = &regoNode{kind: rnRefused, code: "EXPRESSION_NOT_SUPPORTED", text: "relations cannot be chained", line: left.line, col: left.col}
		}
		left = n
	}
}

// binaryOp returns the binary operator at the next token, if one continues the expression.
func (p *regoParser) binaryOp() (string, bool) {
	t := p.peek()
	if t.nl && p.skipNL == 0 {
		return "", false
	}
	if t.kind == regoPunct || (t.kind == regoIdent && t.val == "in") {
		if _, ok := regoBinPrec[t.val]; ok {
			return t.val, true
		}
	}
	return "", false
}

// parseUnary reads a unary minus, or a number with a leading minus as one literal.
func (p *regoParser) parseUnary() (*regoNode, error) {
	t := p.peek()
	if !p.isP("-") {
		return p.parsePrimary()
	}
	p.next()
	if n := p.peek(); n.kind == regoNumber {
		p.next()
		return &regoNode{kind: rnLit, litKind: "number", text: n.val, neg: true, line: t.line, col: t.col}, nil
	}
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	x, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	return &regoNode{kind: rnNeg, x: x, line: t.line, col: t.col}, nil
}

func (p *regoParser) parsePrimary() (*regoNode, error) {
	t := p.peek()
	switch t.kind {
	case regoNumber:
		p.next()
		return &regoNode{kind: rnLit, litKind: "number", text: t.val, line: t.line, col: t.col}, nil
	case regoString:
		p.next()
		return &regoNode{kind: rnLit, litKind: "string", text: t.val, line: t.line, col: t.col}, nil
	case regoUnreadable:
		p.next()
		return &regoNode{kind: rnRefused, code: "STRING_NOT_READABLE", text: "a string with a lone surrogate escape cannot be read exactly", line: t.line, col: t.col}, nil
	case regoInterp:
		p.next()
		return &regoNode{kind: rnRefused, code: "INTERPOLATED_STRING", text: "interpolated strings are not in the subset", line: t.line, col: t.col}, nil
	case regoPunct:
		switch t.val {
		case "(":
			return p.parseParen()
		case "[", "{":
			return p.parseCollection()
		}
	case regoIdent:
		return p.parseIdentExpr()
	}
	return nil, p.errf(t, "expected an expression, found %s", regoDescribe(t))
}

func (p *regoParser) parseParen() (*regoNode, error) {
	p.next()
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	p.skipNL++
	e, err := p.parseBinary(1)
	if err != nil {
		return nil, err
	}
	if err := p.expectP(")"); err != nil {
		return nil, err
	}
	p.skipNL--
	return e, nil
}

// parseIdentExpr reads a literal word, a reference or a call.
func (p *regoParser) parseIdentExpr() (*regoNode, error) {
	t := p.next()
	switch t.val {
	case "true", "false":
		return &regoNode{kind: rnLit, litKind: "bool", text: t.val, line: t.line, col: t.col}, nil
	case "null":
		return &regoNode{kind: rnLit, litKind: "null", text: "null", line: t.line, col: t.col}, nil
	}
	if regoKeywords[t.val] {
		return nil, p.errf(t, "%s cannot be used here", t.val)
	}
	n := &regoNode{kind: rnRef, root: t.val, line: t.line, col: t.col}
	if err := p.parseKeys(n); err != nil {
		return nil, err
	}
	if p.isP("(") && !p.peek().gap {
		return p.parseCall(n)
	}
	if len(n.keys) > regoMaxPathSegments || regoPathChars(n.keys) > regoMaxPathChars {
		return &regoNode{kind: rnRefused, code: "PATH_TOO_LONG", text: fmt.Sprintf("an input path has more than %d segments or %d characters", regoMaxPathSegments, regoMaxPathChars), line: t.line, col: t.col}, nil
	}
	return n, nil
}

// parseKeys reads the .name and [key] parts that follow the root of a
// reference. A part must follow the token before it directly: a space, a
// newline or a comment before its dot or bracket ends the reference, which
// is how OPA reads it (input.a ["b"] is a syntax error, input.a and then a new
// statement ["b"] is two statements).
func (p *regoParser) parseKeys(n *regoNode) error {
	for {
		if p.isP(".") && !p.peek().gap {
			p.next()
			f := p.next()
			if f.kind != regoIdent || f.gap {
				return p.errf(f, "expected a field name right after '.', found %s", regoDescribe(f))
			}
			n.keys = append(n.keys, regoKey{kind: regoKeyString, text: f.val, line: f.line, col: f.col})
			continue
		}
		if !p.isP("[") || p.peek().gap {
			return nil
		}
		open := p.next()
		if err := p.enter(); err != nil {
			return err
		}
		p.skipNL++
		k, err := p.parseBinary(1)
		if err != nil {
			return err
		}
		if err := p.expectP("]"); err != nil {
			return err
		}
		p.skipNL--
		p.leave()
		n.keys = append(n.keys, regoClassifyKey(k, open))
	}
}

// regoClassifyKey sorts a key in brackets: a string or a number literal, a
// variable name, or another expression.
func regoClassifyKey(k *regoNode, open regoToken) regoKey {
	key := regoKey{line: open.line, col: open.col}
	switch {
	case k.kind == rnLit && k.litKind == "string":
		key.kind, key.text = regoKeyString, k.text
	case k.kind == rnLit && k.litKind == "number":
		key.kind = regoKeyNumber
	case k.kind == rnRef && len(k.keys) == 0:
		key.kind, key.text = regoKeyVariable, k.root
	default:
		key.kind = regoKeyExpr
	}
	return key
}

// regoPathChars is the number of characters of the names and strings of the keys of a path.
func regoPathChars(keys []regoKey) int {
	total := 0
	for _, k := range keys {
		total += len(k.text)
	}
	return total
}

// parseCall reads the arguments of a call of the reference n, which is refused later.
func (p *regoParser) parseCall(n *regoNode) (*regoNode, error) {
	var names []string
	names = append(names, n.root)
	for _, k := range n.keys {
		names = append(names, k.text)
	}
	call := &regoNode{kind: rnCall, name: strings.Join(names, "."), line: n.line, col: n.col}
	p.next()
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	p.skipNL++
	if !p.isP(")") {
		for {
			a, err := p.parseBinary(3)
			if err != nil {
				return nil, err
			}
			call.elems = append(call.elems, a)
			if !p.isP(",") {
				break
			}
			p.next()
		}
	}
	if err := p.expectP(")"); err != nil {
		return nil, err
	}
	p.skipNL--
	return call, nil
}

// parseCollection reads an array, a set or an object literal. A comprehension
// is delimited and refused.
func (p *regoParser) parseCollection() (*regoNode, error) {
	open := p.next()
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	p.skipNL++
	n := &regoNode{kind: rnComposite, line: open.line, col: open.col}
	closer := "}"
	if open.val == "[" {
		closer = "]"
		n.composite = "array"
	} else {
		n.composite = "object"
	}
	if p.isP(closer) {
		p.next()
		p.skipNL--
		return n, nil
	}
	first, err := p.parseBinary(3)
	if err != nil {
		return nil, err
	}
	if p.isP("|") {
		return p.refusedComprehension(open, closer)
	}
	if open.val == "{" && p.isP(":") {
		p.next()
		v, err := p.parseBinary(3)
		if err != nil {
			return nil, err
		}
		if p.isP("|") {
			return p.refusedComprehension(open, closer)
		}
		n.elems = append(n.elems, first, v)
		for p.isP(",") {
			p.next()
			if p.isP("}") {
				break
			}
			k, err := p.parseBinary(3)
			if err != nil {
				return nil, err
			}
			if err := p.expectP(":"); err != nil {
				return nil, err
			}
			v, err := p.parseBinary(3)
			if err != nil {
				return nil, err
			}
			n.elems = append(n.elems, k, v)
		}
	} else {
		if open.val == "{" {
			n.composite = "set"
		}
		n.elems = append(n.elems, first)
		for p.isP(",") {
			p.next()
			if p.isP(closer) {
				break
			}
			e, err := p.parseBinary(3)
			if err != nil {
				return nil, err
			}
			n.elems = append(n.elems, e)
		}
	}
	if err := p.expectP(closer); err != nil {
		return nil, err
	}
	p.skipNL--
	return n, nil
}

// refusedComprehension consumes the rest of a comprehension and returns a refusal node.
func (p *regoParser) refusedComprehension(open regoToken, closer string) (*regoNode, error) {
	if err := p.skipUntil(closer); err != nil {
		return nil, err
	}
	p.skipNL--
	return &regoNode{kind: rnRefused, code: "COMPREHENSION", text: "a comprehension is not in the subset", line: open.line, col: open.col}, nil
}
