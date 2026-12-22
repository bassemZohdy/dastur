package importer

import (
	"fmt"
	"strconv"
	"strings"
)

// The Cedar parser reads the policy grammar far enough to name every
// construct. Only the subset of cedar/1 is translated (cedar_translate.go).

type tokKind int

const (
	tokEOF tokKind = iota
	tokIdent
	tokString
	tokNumber
	tokPunct
)

type token struct {
	kind      tokKind
	val       string
	line, col int
}

// cedarSyntaxError is a syntax error with its position in the file.
type cedarSyntaxError struct {
	line, col int
	msg       string
}

func (e *cedarSyntaxError) Error() string {
	return fmt.Sprintf("importer: Cedar syntax error at line %d, column %d: %s", e.line, e.col, e.msg)
}

var twoCharPunct = map[string]bool{"::": true, "==": true, "!=": true, "<=": true, ">=": true, "&&": true, "||": true}

const oneCharPunct = "(){}[],;.:<>!+-*@?="

// lexCedar splits the source into tokens. A comment runs from // to the end of the line.
func lexCedar(src []byte) ([]token, error) {
	var toks []token
	line, lineStart := 1, 0
	i := 0
	for i < len(src) {
		c := src[i]
		col := i - lineStart + 1
		switch {
		case c == '\n':
			line++
			i++
			lineStart = i
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case isIdentStart(c):
			j := i
			for j < len(src) && isIdentPart(src[j]) {
				j++
			}
			toks = append(toks, token{kind: tokIdent, val: string(src[i:j]), line: line, col: col})
			i = j
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && src[j] >= '0' && src[j] <= '9' {
				j++
			}
			toks = append(toks, token{kind: tokNumber, val: string(src[i:j]), line: line, col: col})
			i = j
		case c == '"':
			val, end, err := lexString(src, i)
			if err != nil {
				return nil, &cedarSyntaxError{line: line, col: col, msg: err.Error()}
			}
			toks = append(toks, token{kind: tokString, val: val, line: line, col: col})
			i = end
		default:
			if i+1 < len(src) && twoCharPunct[string(src[i:i+2])] {
				toks = append(toks, token{kind: tokPunct, val: string(src[i : i+2]), line: line, col: col})
				i += 2
				continue
			}
			if strings.IndexByte(oneCharPunct, c) < 0 {
				return nil, &cedarSyntaxError{line: line, col: col, msg: fmt.Sprintf("the character %q is not part of Cedar", c)}
			}
			toks = append(toks, token{kind: tokPunct, val: string(c), line: line, col: col})
			i++
		}
	}
	toks = append(toks, token{kind: tokEOF, line: line, col: i - lineStart + 1})
	return toks, nil
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

// lexString reads a double-quoted string at src[start]. The escapes are \" \\ \' \n \r \t and \0.
// It returns the value and the index after the closing quote.
func lexString(src []byte, start int) (string, int, error) {
	var b strings.Builder
	for i := start + 1; i < len(src); i++ {
		switch src[i] {
		case '"':
			return b.String(), i + 1, nil
		case '\n':
			return "", 0, fmt.Errorf("a string literal may not span lines")
		case '\\':
			if i+1 >= len(src) {
				return "", 0, fmt.Errorf("the string ends inside an escape")
			}
			i++
			switch src[i] {
			case '"', '\\', '\'':
				b.WriteByte(src[i])
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '0':
				b.WriteByte(0)
			default:
				return "", 0, fmt.Errorf("the escape \\%c is not known", src[i])
			}
		default:
			b.WriteByte(src[i])
		}
	}
	return "", 0, fmt.Errorf("the string is not closed")
}

// cNode is an expression of the policy grammar. Kind says which fields are used.
type cNode struct {
	kind      string // lit, uid, var, attr, has, not, neg, and, or, cmp, add, mul, in, like, is, if, call, method, set, record, template, name
	op        string // the operator of cmp, add, mul, in; the name of a call or method
	x, y, z   *cNode // operands; for if: condition, then, else
	args      []*cNode
	keys      []string // record keys, in order
	name      string   // attribute or type name, or the name of a variable
	litKind   string   // for lit: bool, long or string
	boolVal   bool
	longVal   int64
	strVal    string // the string value of a lit, or the id of a uid
	line, col int
}

type cAnno struct {
	name, value string
	hasValue    bool
	line, col   int
}

type cScope struct {
	variable string // principal, action or resource
	op       string // "", "==", "in", "is" or "is-in"
	ent      *cNode
	list     []*cNode // the list of an action "in" [...]
	typeName string
	inEnt    *cNode
	line     int
	col      int
}

type cCond struct {
	kind string // when or unless
	expr *cNode
}

type cPolicy struct {
	annos     []cAnno
	effect    string
	scopes    [3]cScope // principal, action, resource
	conds     []cCond
	line, col int
}

type cparser struct {
	toks     []token
	pos      int
	depth    int
	maxDepth int
}

// parseCedar parses a policy set. Expressions nested deeper than maxDepth are a syntax error.
func parseCedar(src []byte, maxDepth int) ([]cPolicy, error) {
	toks, err := lexCedar(src)
	if err != nil {
		return nil, err
	}
	p := &cparser{toks: toks, maxDepth: maxDepth}
	var policies []cPolicy
	for p.peek().kind != tokEOF {
		pol, err := p.policy()
		if err != nil {
			return nil, err
		}
		policies = append(policies, pol)
	}
	return policies, nil
}

func (p *cparser) peek() token { return p.toks[p.pos] }

func (p *cparser) next() token {
	t := p.toks[p.pos]
	if t.kind != tokEOF {
		p.pos++
	}
	return t
}

// is reports whether the next token is the punctuation or keyword val.
func (p *cparser) is(val string) bool {
	t := p.peek()
	return (t.kind == tokPunct || t.kind == tokIdent) && t.val == val
}

func (p *cparser) errorAt(t token, format string, args ...any) error {
	return &cedarSyntaxError{line: t.line, col: t.col, msg: fmt.Sprintf(format, args...)}
}

func (p *cparser) expect(val string) error {
	if !p.is(val) {
		t := p.peek()
		return p.errorAt(t, "expected %s, found %s", val, describeToken(t))
	}
	p.next()
	return nil
}

func describeToken(t token) string {
	switch t.kind {
	case tokEOF:
		return "the end of the file"
	case tokString:
		return "a string"
	case tokNumber:
		return "the number " + t.val
	}
	return strconv.Quote(t.val)
}

func (p *cparser) policy() (cPolicy, error) {
	var pol cPolicy
	start := p.peek()
	pol.line, pol.col = start.line, start.col
	for p.is("@") {
		p.next()
		nameTok := p.next()
		if nameTok.kind != tokIdent {
			return pol, p.errorAt(nameTok, "an annotation needs a name")
		}
		an := cAnno{name: nameTok.val, line: nameTok.line, col: nameTok.col}
		if p.is("(") {
			p.next()
			s := p.next()
			if s.kind != tokString {
				return pol, p.errorAt(s, "an annotation value must be a string")
			}
			an.value, an.hasValue = s.val, true
			if err := p.expect(")"); err != nil {
				return pol, err
			}
		}
		pol.annos = append(pol.annos, an)
	}
	effect := p.next()
	if effect.kind != tokIdent || (effect.val != "permit" && effect.val != "forbid") {
		return pol, p.errorAt(effect, "a policy starts with permit or forbid, found %s", describeToken(effect))
	}
	pol.effect = effect.val
	if err := p.expect("("); err != nil {
		return pol, err
	}
	names := [3]string{"principal", "action", "resource"}
	for i := range names {
		if i > 0 {
			if err := p.expect(","); err != nil {
				return pol, err
			}
		}
		sc, err := p.scope(names[i], i == 1)
		if err != nil {
			return pol, err
		}
		pol.scopes[i] = sc
	}
	if err := p.expect(")"); err != nil {
		return pol, err
	}
	for p.is("when") || p.is("unless") {
		kind := p.next().val
		if err := p.expect("{"); err != nil {
			return pol, err
		}
		e, err := p.expr()
		if err != nil {
			return pol, err
		}
		if err := p.expect("}"); err != nil {
			return pol, err
		}
		pol.conds = append(pol.conds, cCond{kind: kind, expr: e})
	}
	if err := p.expect(";"); err != nil {
		return pol, err
	}
	return pol, nil
}

// scope reads one scope element: the variable, then == Expr, in Expr or in [Exprs] (action only), is Type, or is Type in Expr.
func (p *cparser) scope(variable string, isAction bool) (cScope, error) {
	t := p.peek()
	sc := cScope{variable: variable, line: t.line, col: t.col}
	if !p.is(variable) {
		return sc, p.errorAt(t, "expected %s in the scope, found %s", variable, describeToken(t))
	}
	p.next()
	switch {
	case p.is("=="):
		p.next()
		sc.op = "=="
		e, err := p.expr()
		if err != nil {
			return sc, err
		}
		sc.ent = e
	case p.is("in"):
		p.next()
		sc.op = "in"
		if isAction && p.is("[") {
			list, err := p.exprList("[", "]")
			if err != nil {
				return sc, err
			}
			sc.list = list
			return sc, nil
		}
		e, err := p.expr()
		if err != nil {
			return sc, err
		}
		sc.ent = e
	case p.is("is"):
		p.next()
		sc.op = "is"
		name, err := p.typeName()
		if err != nil {
			return sc, err
		}
		sc.typeName = name
		if p.is("in") {
			p.next()
			sc.op = "is-in"
			e, err := p.expr()
			if err != nil {
				return sc, err
			}
			sc.inEnt = e
		}
	}
	return sc, nil
}

// typeName reads a name with optional :: parts, as in Type or Ns::Type.
func (p *cparser) typeName() (string, error) {
	t := p.next()
	if t.kind != tokIdent {
		return "", p.errorAt(t, "expected a type name, found %s", describeToken(t))
	}
	name := t.val
	for p.is("::") && p.toks[p.pos+1].kind == tokIdent {
		p.next()
		name += "::" + p.next().val
	}
	return name, nil
}

// exprList reads a bracketed, comma-separated list of expressions.
func (p *cparser) exprList(open, close string) ([]*cNode, error) {
	if err := p.expect(open); err != nil {
		return nil, err
	}
	var out []*cNode
	for !p.is(close) {
		if len(out) > 0 {
			if err := p.expect(","); err != nil {
				return nil, err
			}
			if p.is(close) {
				break
			}
		}
		e, err := p.expr()
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, p.expect(close)
}

// expr reads an expression with the precedence of the Cedar grammar: || below && below
// relations, then + and -, then *, then the prefix ! and -, then member access.
func (p *cparser) expr() (*cNode, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > p.maxDepth {
		return nil, p.errorAt(p.peek(), "expressions are nested deeper than %d", p.maxDepth)
	}
	return p.binary(0)
}

var binaryLevels = [][]string{
	{"||"},
	{"&&"},
	{"==", "!=", "<", "<=", ">", ">=", "in", "has", "like", "is"},
	{"+", "-"},
	{"*"},
}

// relationLevel is the level of binaryLevels that holds the relations. Cedar's
// grammar allows one relation per operand pair: a has b has c, a < b < c and
// a == b == c are syntax errors there, so the parser stops after one.
const relationLevel = 2

// binary reads the operators of level and the tighter levels below it.
func (p *cparser) binary(level int) (*cNode, error) {
	if level == len(binaryLevels) {
		return p.unary()
	}
	left, err := p.binary(level + 1)
	if err != nil {
		return nil, err
	}
	for {
		op, ok := p.operatorAt(level)
		if !ok {
			return left, nil
		}
		left, err = p.binaryOperand(level, op, left)
		if err != nil {
			return nil, err
		}
		if level == relationLevel {
			return left, nil
		}
	}
}

// binaryOperand reads the operand after op and returns the node that joins it to left.
func (p *cparser) binaryOperand(level int, op string, left *cNode) (*cNode, error) {
	t := p.next()
	switch op {
	case "has":
		name, err := p.attrName()
		if err != nil {
			return nil, err
		}
		return &cNode{kind: "has", x: left, name: name, line: t.line, col: t.col}, nil
	case "like":
		pat := p.next()
		if pat.kind != tokString {
			return nil, p.errorAt(pat, "like needs a string pattern")
		}
		return &cNode{kind: "like", x: left, strVal: pat.val, line: t.line, col: t.col}, nil
	case "is":
		name, err := p.typeName()
		if err != nil {
			return nil, err
		}
		return &cNode{kind: "is", x: left, name: name, line: t.line, col: t.col}, nil
	}
	right, err := p.binary(level + 1)
	if err != nil {
		return nil, err
	}
	return &cNode{kind: binaryKind(op), op: op, x: left, y: right, line: t.line, col: t.col}, nil
}

func binaryKind(op string) string {
	switch op {
	case "&&":
		return "and"
	case "||":
		return "or"
	case "+", "-":
		return "add"
	case "*":
		return "mul"
	case "in":
		return "in"
	}
	return "cmp"
}

// operatorAt returns the operator of the given level that the next token is, if any.
func (p *cparser) operatorAt(level int) (string, bool) {
	t := p.peek()
	for _, op := range binaryLevels[level] {
		if (t.kind == tokPunct || t.kind == tokIdent) && t.val == op {
			return op, true
		}
	}
	return "", false
}

// attrName reads the name after has: an identifier or a string.
func (p *cparser) attrName() (string, error) {
	t := p.next()
	if t.kind == tokIdent || t.kind == tokString {
		return t.val, nil
	}
	return "", p.errorAt(t, "expected an attribute name after has, found %s", describeToken(t))
}

func (p *cparser) unary() (*cNode, error) {
	t := p.peek()
	if p.is("!") || p.is("-") {
		p.next()
		p.depth++
		defer func() { p.depth-- }()
		if p.depth > p.maxDepth {
			return nil, p.errorAt(t, "expressions are nested deeper than %d", p.maxDepth)
		}
		x, err := p.unary()
		if err != nil {
			return nil, err
		}
		kind := "not"
		if t.val == "-" {
			kind = "neg"
		}
		return &cNode{kind: kind, x: x, line: t.line, col: t.col}, nil
	}
	return p.member()
}

func (p *cparser) member() (*cNode, error) {
	x, err := p.primary()
	if err != nil {
		return nil, err
	}
	for p.is(".") || p.is("[") {
		t := p.next()
		if t.val == "[" {
			s := p.next()
			if s.kind != tokString {
				return nil, p.errorAt(s, "an index must be a string")
			}
			if err := p.expect("]"); err != nil {
				return nil, err
			}
			x = &cNode{kind: "attr", x: x, name: s.val, line: t.line, col: t.col}
			continue
		}
		name := p.next()
		if name.kind != tokIdent {
			return nil, p.errorAt(name, "expected a name after '.', found %s", describeToken(name))
		}
		if p.is("(") {
			args, err := p.exprList("(", ")")
			if err != nil {
				return nil, err
			}
			x = &cNode{kind: "method", op: name.val, x: x, args: args, line: name.line, col: name.col}
			continue
		}
		x = &cNode{kind: "attr", x: x, name: name.val, line: name.line, col: name.col}
	}
	return x, nil
}

func (p *cparser) primary() (*cNode, error) {
	t := p.peek()
	switch t.kind {
	case tokNumber:
		p.next()
		n, err := strconv.ParseInt(t.val, 10, 64)
		if err != nil {
			return nil, p.errorAt(t, "the number %s does not fit in a Cedar long", t.val)
		}
		return &cNode{kind: "lit", litKind: "long", longVal: n, line: t.line, col: t.col}, nil
	case tokString:
		p.next()
		return &cNode{kind: "lit", litKind: "string", strVal: t.val, line: t.line, col: t.col}, nil
	case tokIdent:
		return p.namePrimary()
	}
	switch {
	case p.is("("):
		p.next()
		e, err := p.expr()
		if err != nil {
			return nil, err
		}
		return e, p.expect(")")
	case p.is("["):
		items, err := p.exprList("[", "]")
		if err != nil {
			return nil, err
		}
		return &cNode{kind: "set", args: items, line: t.line, col: t.col}, nil
	case p.is("{"):
		return p.record()
	case p.is("?"):
		p.next()
		name := p.next()
		if name.kind != tokIdent {
			return nil, p.errorAt(name, "a template slot is a name such as ?principal")
		}
		return &cNode{kind: "template", name: name.val, line: t.line, col: t.col}, nil
	}
	return nil, p.errorAt(t, "expected an expression, found %s", describeToken(t))
}

// namePrimary reads a keyword, a variable, a call, an entity uid such as User::"alice", or a plain name.
func (p *cparser) namePrimary() (*cNode, error) {
	t := p.next()
	switch t.val {
	case "true", "false":
		return &cNode{kind: "lit", litKind: "bool", boolVal: t.val == "true", line: t.line, col: t.col}, nil
	case "if":
		cond, err := p.expr()
		if err != nil {
			return nil, err
		}
		if err := p.expect("then"); err != nil {
			return nil, err
		}
		then, err := p.expr()
		if err != nil {
			return nil, err
		}
		if err := p.expect("else"); err != nil {
			return nil, err
		}
		els, err := p.expr()
		if err != nil {
			return nil, err
		}
		return &cNode{kind: "if", x: cond, y: then, z: els, line: t.line, col: t.col}, nil
	case "principal", "action", "resource", "context":
		return &cNode{kind: "var", name: t.val, line: t.line, col: t.col}, nil
	}
	names := []string{t.val}
	for p.is("::") {
		p.next()
		if p.peek().kind == tokString {
			s := p.next()
			return &cNode{kind: "uid", name: strings.Join(names, "::"), strVal: s.val, line: t.line, col: t.col}, nil
		}
		n := p.next()
		if n.kind != tokIdent {
			return nil, p.errorAt(n, "expected a name after ::, found %s", describeToken(n))
		}
		names = append(names, n.val)
	}
	if p.is("(") {
		args, err := p.exprList("(", ")")
		if err != nil {
			return nil, err
		}
		return &cNode{kind: "call", op: strings.Join(names, "::"), args: args, line: t.line, col: t.col}, nil
	}
	return &cNode{kind: "name", name: strings.Join(names, "::"), line: t.line, col: t.col}, nil
}

// record reads a record literal { key: value, ... }.
func (p *cparser) record() (*cNode, error) {
	t := p.next()
	n := &cNode{kind: "record", line: t.line, col: t.col}
	for !p.is("}") {
		if len(n.keys) > 0 {
			if err := p.expect(","); err != nil {
				return nil, err
			}
			if p.is("}") {
				break
			}
		}
		k := p.next()
		if k.kind != tokIdent && k.kind != tokString {
			return nil, p.errorAt(k, "a record key is a name or a string, found %s", describeToken(k))
		}
		if err := p.expect(":"); err != nil {
			return nil, err
		}
		v, err := p.expr()
		if err != nil {
			return nil, err
		}
		n.keys = append(n.keys, k.val)
		n.args = append(n.args, v)
	}
	return n, p.expect("}")
}
