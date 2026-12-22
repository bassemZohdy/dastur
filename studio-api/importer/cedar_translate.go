package importer

import (
	"fmt"
	"strconv"
	"strings"
)

// cedarErrorExpr is a CEL expression that always errors. The ternary that
// selects it makes a type mismatch an error, as in Cedar, where CEL would
// otherwise answer false or true.
// It indexes an empty map: the error is at evaluation, where a constant conversion would fail the compile.
const cedarErrorExpr = `((({})["cedar: a type error"]) == 0)`

// cedarPaths are the input paths of the entities, as segments.
type cedarPaths struct {
	principal, resource entityPaths
	action              []string
	context             []string
}

// entityPaths are the paths of an entity's type, id and attributes.
type entityPaths struct {
	typ, id, attrs []string
}

// ct translates the expressions of one policy. It records every construct
// outside the subset in rep, at the position of the policy.
type ct struct {
	paths cedarPaths
	rep   *report
	at    string
}

func (c *ct) refuse(code string, n *cNode, format string, args ...any) (string, bool) {
	at := c.at
	if n != nil && n.line > 0 {
		at = fmt.Sprintf("line %d, column %d", n.line, n.col)
	}
	c.rep.refuse(code, at, format, args...)
	return "", false
}

func valuePath(path []string) string {
	return "input." + strings.Join(path, ".")
}

// hasChain is true when every prefix of path is present in the input.
func hasChain(path []string) string {
	parts := make([]string, 0, len(path))
	for i := 1; i <= len(path); i++ {
		parts = append(parts, "has(input."+strings.Join(path[:i], ".")+")")
	}
	return strings.Join(parts, " && ")
}

// optionalMap is the map at path, or an empty map when the path is absent. A
// Cedar context or entity is always there, so an absent one has no attributes.
func optionalMap(path []string) string {
	return "((" + hasChain(path) + ") ? (" + valuePath(path) + ") : ({}))"
}

// entityVar returns the paths of a variable that is an entity, or nil for action and context.
func (c *ct) entityVar(name string) *entityPaths {
	switch name {
	case "principal":
		return &c.paths.principal
	case "resource":
		return &c.paths.resource
	}
	return nil
}

// base is the value an attribute is read from: the attributes of an entity or the context.
func (c *ct) base(n *cNode) (string, bool) {
	if n.kind == "var" {
		switch n.name {
		case "principal", "resource":
			return optionalMap(c.entityVar(n.name).attrs), true
		case "context":
			return optionalMap(c.paths.context), true
		}
		return c.refuse("ATTRIBUTE_ON_ACTION", n, "action has no attributes in the mapping")
	}
	return c.value(n)
}

// value translates an operand whose value is a plain value of the input.
func (c *ct) value(n *cNode) (string, bool) {
	switch n.kind {
	case "var":
		return c.refuse("ENTITY_AS_VALUE", n, "%s is an entity; compare it with an entity uid", n.name)
	case "uid":
		return c.refuse("ENTITY_REFERENCE_NOT_SUPPORTED", n, "the entity uid %s::%q is compared only with principal, action or resource", n.name, n.strVal)
	}
	return c.expr(n)
}

// expr translates a boolean or value expression. Cedar's && and || short-circuit
// and do not absorb an error, so they become ternaries: the left operand is the
// condition, and an error in it is an error of the whole.
func (c *ct) expr(n *cNode) (string, bool) {
	s, ok := c.exprNode(n)
	// Every construct contains the text of its operands, so an operand over the
	// limit makes the whole over it: refusing here bounds the output while it is
	// built, not only after the policy is complete.
	if ok && len(s) > maxCELChars {
		return c.refuse("EXPRESSION_TOO_LONG", n, "an expression of the policy is over %d characters", maxCELChars)
	}
	return s, ok
}

// exprNode translates one node; expr bounds its output.
func (c *ct) exprNode(n *cNode) (string, bool) {
	switch n.kind {
	case "lit":
		return celLiteralOf(n), true
	case "neg":
		if n.x.kind == "lit" && n.x.litKind == "long" {
			return "(-" + strconv.FormatInt(n.x.longVal, 10) + ")", true
		}
		return c.refuse("ARITHMETIC_NOT_SUPPORTED", n, "negation of an expression is arithmetic, which the subset does not translate")
	case "not":
		x, ok := c.expr(n.x)
		return "!(" + x + ")", ok
	case "and", "or":
		x, ok1 := c.expr(n.x)
		y, ok2 := c.expr(n.y)
		if !ok1 || !ok2 {
			return "", false
		}
		if n.kind == "and" {
			return "((" + x + ") ? (" + y + ") : false)", true
		}
		return "((" + x + ") ? true : (" + y + "))", true
	case "attr":
		b, ok := c.base(n.x)
		if !ok {
			return "", false
		}
		return "(" + b + ")[" + strconv.Quote(n.name) + "]", true
	case "has":
		b, ok := c.base(n.x)
		if !ok {
			return "", false
		}
		return "((type(" + b + ") == map) ? (" + strconv.Quote(n.name) + " in " + b + ") : " + cedarErrorExpr + ")", true
	case "cmp":
		return c.comparison(n)
	case "add", "mul":
		return c.refuse("ARITHMETIC_NOT_SUPPORTED", n, "arithmetic (%s) is not in the subset", n.op)
	case "in":
		return c.refuse("IN_NOT_SUPPORTED", n, "in in a condition follows the entity hierarchy, which the file does not give")
	case "like":
		return c.refuse("LIKE_NOT_SUPPORTED", n, "like is not in the subset")
	case "is":
		return c.refuse("IS_NOT_SUPPORTED", n, "is in a condition is not in the subset")
	case "if":
		return c.refuse("IF_NOT_SUPPORTED", n, "if-then-else is not in the subset")
	case "call":
		return c.refuse("EXTENSION_NOT_SUPPORTED", n, "the extension function %s is not in the subset", n.op)
	case "method":
		if strings.HasPrefix(n.op, "contains") {
			return c.refuse("SET_NOT_SUPPORTED", n, "the set operation %s is not in the subset", n.op)
		}
		return c.refuse("EXTENSION_NOT_SUPPORTED", n, "the method %s is not in the subset", n.op)
	case "set":
		return c.refuse("SET_NOT_SUPPORTED", n, "a set literal is not in the subset")
	case "record":
		return c.refuse("RECORD_NOT_SUPPORTED", n, "a record literal is not in the subset")
	case "template":
		return c.refuse("TEMPLATE_NOT_SUPPORTED", n, "the template slot ?%s is not in the subset", n.name)
	case "uid", "var":
		return c.value(n)
	case "name":
		return c.refuse("UNKNOWN_NAME", n, "%s is not a variable of a policy (principal, action, resource or context)", n.name)
	}
	return c.refuse("UNKNOWN_NAME", n, "the construct %s is not in the subset", n.kind)
}

func celLiteralOf(n *cNode) string {
	switch n.litKind {
	case "bool":
		if n.boolVal {
			return "true"
		}
		return "false"
	case "long":
		return strconv.FormatInt(n.longVal, 10)
	}
	return strconv.Quote(n.strVal)
}

// comparison translates ==, != and the orderings.
func (c *ct) comparison(n *cNode) (string, bool) {
	if n.op == "==" || n.op == "!=" {
		return c.equality(n)
	}
	if isLiteral(n.x) && isLiteral(n.y) {
		return c.refuse("COMPARE_LITERALS", n, "two literals are compared; write the value they give")
	}
	for _, side := range []*cNode{n.x, n.y} {
		if isLiteral(side) && literalKindOf(side) != "long" {
			return c.refuse("ORDER_NOT_LONG", n, "Cedar orders only longs: %s on a %s is a type error", n.op, literalKindOf(side))
		}
	}
	x, ok1 := c.value(n.x)
	y, ok2 := c.value(n.y)
	if !ok1 || !ok2 {
		return "", false
	}
	if isLiteral(n.x) || isLiteral(n.y) {
		return "((" + x + ") " + n.op + " (" + y + "))", true
	}
	// Two attributes: Cedar orders longs only, so any other type is an error.
	return "((type(" + x + ") == int && type(" + y + ") == int) ? ((" + x + ") " + n.op + " (" + y + ")) : " + cedarErrorExpr + ")", true
}

func isLiteral(n *cNode) bool { return n.kind == "lit" || (n.kind == "neg" && n.x.kind == "lit") }

// literalKindOf is the kind of a literal operand, where a negation of a literal is a long.
func literalKindOf(n *cNode) string {
	if n.kind == "neg" {
		return n.x.litKind
	}
	return n.litKind
}

// equality translates == and != against a plain value, or an entity uid
// against principal, action or resource.
func (c *ct) equality(n *cNode) (string, bool) {
	negate := n.op == "!="
	lv, rv := c.entityOperand(n.x), c.entityOperand(n.y)
	switch {
	case lv != "" && rv != "":
		return c.refuse("ENTITY_COMPARISON", n, "two entities are compared; the subset compares an entity with a uid")
	case lv != "" || rv != "":
		ent, uid := n.x, n.y
		if rv != "" {
			ent, uid = n.y, n.x
		}
		if uid.kind == "template" {
			return c.refuse("TEMPLATE_NOT_SUPPORTED", uid, "the template slot ?%s is not in the subset", uid.name)
		}
		if uid.kind != "uid" || ent.kind != "var" {
			return c.refuse("ENTITY_REFERENCE_NOT_SUPPORTED", n, "an entity is compared only with an entity uid")
		}
		cond, ok := c.uidMatch(ent.name, uid)
		if !ok {
			return "", false
		}
		if negate {
			return "!(" + cond + ")", true
		}
		return cond, true
	}
	if isLiteral(n.x) && isLiteral(n.y) {
		return c.refuse("COMPARE_LITERALS", n, "two literals are compared; write the value they give")
	}
	x, ok1 := c.value(n.x)
	y, ok2 := c.value(n.y)
	if !ok1 || !ok2 {
		return "", false
	}
	op := " == "
	if negate {
		op = " != "
	}
	return "((" + x + ")" + op + "(" + y + "))", true
}

// entityOperand names the entity variable of an operand, or "" when the operand is not one.
func (c *ct) entityOperand(n *cNode) string {
	if n.kind == "var" && (n.name == "principal" || n.name == "resource" || n.name == "action") {
		return n.name
	}
	return ""
}

// uidMatch translates the match of an entity variable with an entity uid literal.
// Action has the type Action; principal and resource compare their type and id.
func (c *ct) uidMatch(variable string, uid *cNode) (string, bool) {
	if variable == "action" {
		if uid.name != "Action" {
			return c.refuse("ACTION_TYPE", uid, "action is compared with %s::%q; an action is an Action", uid.name, uid.strVal)
		}
		return "(" + valuePath(c.paths.action) + ") == " + strconv.Quote(uid.strVal), true
	}
	e := c.entityVar(variable)
	return "((" + valuePath(e.typ) + ") == " + strconv.Quote(uid.name) + ") ? ((" + valuePath(e.id) + ") == " + strconv.Quote(uid.strVal) + ") : false", true
}

// scopeCondition translates one scope element of a policy. An unconstrained element gives "".
func (c *ct) scopeCondition(sc cScope) (string, bool) {
	at := fmt.Sprintf("line %d, column %d", sc.line, sc.col)
	refuse := func(code, format string, args ...any) (string, bool) {
		c.rep.refuse(code, at, format, args...)
		return "", false
	}
	if sc.variable == "action" {
		switch sc.op {
		case "":
			return "", true
		case "==":
			if sc.ent != nil && sc.ent.kind == "template" {
				return refuse("TEMPLATE_NOT_SUPPORTED", "the scope uses a template slot, which is not in the subset")
			}
			if sc.ent == nil || sc.ent.kind != "uid" {
				return refuse("SCOPE_NOT_ENTITY", "action == takes an entity uid")
			}
			return c.uidMatch("action", sc.ent)
		case "in":
			return refuse("SCOPE_ACTION_IN", "action in follows the action hierarchy, which the file does not give; write action == Action::\"id\"")
		}
		return refuse("SCOPE_ACTION_IS", "action takes no is")
	}
	switch sc.op {
	case "":
		return "", true
	case "==":
		if sc.ent != nil && sc.ent.kind == "template" {
			return refuse("TEMPLATE_NOT_SUPPORTED", "the scope uses a template slot, which is not in the subset")
		}
		if sc.ent == nil || sc.ent.kind != "uid" {
			return refuse("SCOPE_NOT_ENTITY", "%s == takes an entity uid", sc.variable)
		}
		return c.uidMatch(sc.variable, sc.ent)
	case "is":
		e := c.entityVar(sc.variable)
		return "(" + valuePath(e.typ) + ") == " + strconv.Quote(sc.typeName), true
	case "in":
		return refuse("SCOPE_IN", "%s in follows the entity hierarchy, which the file does not give", sc.variable)
	}
	return refuse("SCOPE_IS_IN", "%s is T in follows the entity hierarchy, which the file does not give", sc.variable)
}

// policyCondition translates a whole policy to one boolean: its scope, then its
// when and unless clauses in file order, each one a short-circuit.
func (c *ct) policyCondition(p cPolicy) (string, bool) {
	ok := true
	var parts []string
	for _, sc := range p.scopes {
		cond, good := c.scopeCondition(sc)
		ok = ok && good
		if cond != "" {
			parts = append(parts, cond)
		}
	}
	for _, cl := range p.conds {
		x, good := c.expr(cl.expr)
		ok = ok && good
		if cl.kind == "unless" {
			x = "!(" + x + ")"
		}
		parts = append(parts, x)
	}
	if !ok {
		return "", false
	}
	if len(parts) == 0 {
		return "true", true
	}
	return c.joinParts(parts)
}

// joinParts joins the parts of a policy, in order, into one condition. The join
// is checked after each part, so a policy with many clauses stops at the limit
// instead of re-copying a growing string.
func (c *ct) joinParts(parts []string) (string, bool) {
	cond := parts[0]
	for _, p := range parts[1:] {
		cond = "((" + cond + ") ? (" + p + ") : false)"
		if len(cond) > maxCELChars {
			return c.refuse("EXPRESSION_TOO_LONG", nil, "the conditions of the policy are over %d characters", maxCELChars)
		}
	}
	return cond, true
}
