package importer

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// valueType is the type an input or an output declares with typeRef.
// untyped is a missing typeRef: an input is then untyped, and an output is refused.
type valueType int

const (
	untyped valueType = iota
	stringType
	integerType
	doubleType
	booleanType
)

// typeOf maps a typeRef to a valueType. The second result is false for a type
// the subset does not read (date, time, duration, a name of the file, and so on).
func typeOf(ref string) (valueType, bool) {
	switch ref {
	case "":
		return untyped, true
	case "string":
		return stringType, true
	case "integer", "long":
		return integerType, true
	case "double":
		return doubleType, true
	case "boolean":
		return booleanType, true
	}
	return untyped, false
}

// schema is the JSON Schema of a value of the type. An untyped input accepts any value.
func (t valueType) schema() map[string]any {
	switch t {
	case stringType:
		return map[string]any{"type": "string"}
	case integerType:
		return map[string]any{"type": "integer"}
	case doubleType:
		return map[string]any{"type": "number"}
	case booleanType:
		return map[string]any{"type": "boolean"}
	}
	return map[string]any{}
}

// cellError is a finding about one entry of a table: its refusal code and its message.
type cellError struct {
	code    string
	message string
}

func notInSubset(format string, args ...any) *cellError {
	return &cellError{code: "CELL_NOT_IN_SUBSET", message: fmt.Sprintf(format, args...)}
}

// literal kinds of the subset: a string, a number as written, or a boolean.
type litKind int

const (
	litString litKind = iota
	litNumber
	litBool
)

type literal struct {
	kind litKind
	text string // the string value, or the number as written
	flag bool   // the boolean value
}

var numberText = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// parseLiteral reads a literal of the subset: a string in double quotes, a
// number (optional minus, no exponent) or true or false.
func parseLiteral(s string) (literal, error) {
	switch {
	case s == "true" || s == "false":
		return literal{kind: litBool, flag: s == "true"}, nil
	case strings.HasPrefix(s, `"`):
		v, err := unquote(s)
		if err != nil {
			return literal{}, err
		}
		return literal{kind: litString, text: v}, nil
	case numberText.MatchString(s):
		return literal{kind: litNumber, text: s}, nil
	}
	return literal{}, fmt.Errorf("%s is not a literal of the subset: a string in double quotes, a number, true or false", s)
}

// unquote reads a double-quoted string. The escapes of the subset are \" and \\.
func unquote(s string) (string, error) {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", errors.New("a string must start and end with a double quote")
	}
	inner := s[1 : len(s)-1]
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		switch c := inner[i]; c {
		case '\\':
			if i+1 >= len(inner) || (inner[i+1] != '"' && inner[i+1] != '\\') {
				return "", errors.New("the only escapes of a string in this subset are \\\" and \\\\")
			}
			b.WriteByte(inner[i+1])
			i++
		case '"':
			return "", errors.New("a double quote inside a string must be escaped")
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

// splitTop splits s at the commas that are outside quotes and outside not(...).
// Only not( opens a group in the subset: a round bracket of an interval such
// as (1000..10000] is a bound, not a group. It fails when a quote or a not( is
// not closed.
func splitTop(s string) ([]string, error) {
	var parts []string
	notDepth, start, inQuote := 0, 0, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inQuote:
			if c == '\\' {
				i++
			} else if c == '"' {
				inQuote = false
			}
		case c == '"':
			inQuote = true
		case c == '(' && i >= 3 && s[i-3:i] == "not":
			notDepth++
		case c == ')' && notDepth > 0:
			notDepth--
		case c == ',' && notDepth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	if inQuote || notDepth != 0 {
		return nil, errors.New("a quote or a not( is not closed")
	}
	return append(parts, s[start:]), nil
}

// inputPath reads an input expression: a name, or names joined by dots. Each
// name must be a CEL identifier that is not a reserved word.
func inputPath(text string) ([]string, *cellError) {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) > maxInputPathChars {
		return nil, &cellError{code: "INPUT_PATH_TOO_LONG", message: fmt.Sprintf("the input expression is over %d characters", maxInputPathChars)}
	}
	segments := strings.Split(trimmed, ".")
	if len(segments) > maxInputSegments {
		return nil, &cellError{code: "INPUT_PATH_TOO_LONG", message: fmt.Sprintf("the input expression has %d names, over the limit of %d", len(segments), maxInputSegments)}
	}
	for _, s := range segments {
		if !identifier.MatchString(s) {
			return nil, &cellError{code: "INPUT_EXPRESSION_NOT_PATH", message: fmt.Sprintf("the input expression %q is not a name or a dotted path of names", text)}
		}
		if celReserved[s] {
			return nil, &cellError{code: "INPUT_NAME_RESERVED", message: fmt.Sprintf("the name %s is a reserved word of the condition language", s)}
		}
	}
	return segments, nil
}

// maxInputSegments and maxInputPathChars bound an input path. Each guard of a
// cell repeats the prefixes of its path, so a long path costs memory that
// grows with the square of its length.
const (
	maxInputSegments  = 16
	maxInputPathChars = 256
)

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var celReserved = map[string]bool{
	"as": true, "break": true, "const": true, "continue": true, "else": true, "for": true, "function": true,
	"if": true, "import": true, "let": true, "loop": true, "package": true, "namespace": true, "return": true,
	"var": true, "void": true, "while": true, "in": true, "true": true, "false": true, "null": true,
}

// guard is the condition that the input has the path: every prefix of it is
// present. A missing input is FEEL's null.
func guard(path []string) string {
	parts := make([]string, 0, len(path))
	for i := 1; i <= len(path); i++ {
		parts = append(parts, "has(input."+strings.Join(path[:i], ".")+")")
	}
	return strings.Join(parts, " && ")
}

// cell translates one input entry to a condition on input. The result is ""
// for "-" and for an empty entry, which match any value and need no condition.
// Each part of a list carries its own presence guard, so that a not(...) can
// match a missing input, as Operaton does.
func cell(text string, path []string, vt valueType) (string, *cellError) {
	t := strings.TrimSpace(text)
	// An empty entry is any value, as in Operaton 2.2.2 (spec/import-dmn.md).
	if t == "" || t == "-" {
		return "", nil
	}
	parts, err := splitTop(t)
	if err != nil {
		return "", notInSubset("the entry %s: %v", t, err)
	}
	alts, cerr := alternatives(parts, path, vt)
	if cerr != nil {
		return "", cerr
	}
	return strings.Join(alts, " || "), nil
}

// presence is the condition that the input is there: every prefix of its
// path is present. An untyped input also has to be non-null, because no
// schema refuses a null for it; a typed null is refused by the schema.
func presence(path []string, vt valueType) string {
	g := guard(path)
	if vt == untyped {
		g += " && input." + strings.Join(path, ".") + " != null"
	}
	return g
}

// allLiterals reports whether every part of a list is a literal.
func allLiterals(parts []string) bool {
	for _, p := range parts {
		if _, err := parseLiteral(strings.TrimSpace(p)); err != nil {
			return false
		}
	}
	return true
}

// alternatives translates the parts of a comma list. Each part is a unary test; the list means or.
func alternatives(parts []string, path []string, vt valueType) ([]string, *cellError) {
	out := make([]string, 0, len(parts))
	size := 0
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" || t == "-" {
			return nil, notInSubset("a list may not hold an empty test or -")
		}
		cond, err := unaryTest(t, path, vt)
		if err != nil {
			return nil, err
		}
		// Each test repeats the guard of the path: the list is refused as soon as it is over the limit.
		size += len(cond) + 2
		if size > maxCELChars {
			return nil, &cellError{code: "EXPRESSION_TOO_LONG", message: fmt.Sprintf("the entry is over %d characters", maxCELChars)}
		}
		out = append(out, "("+cond+")")
	}
	return out, nil
}

var celOperator = map[string]string{"<=": "<=", ">=": ">=", "<": "<", ">": ">"}

// unaryTest translates one test: not(...), a comparison, an interval or a
// literal. A test other than not(...) is false for a missing or null input.
// not(...) is the negation of its guarded parts, so a missing input matches it.
func unaryTest(t string, path []string, vt valueType) (string, *cellError) {
	if strings.HasPrefix(t, "not(") && strings.HasSuffix(t, ")") {
		inner, err := splitTop(t[4 : len(t)-1])
		if err != nil {
			return "", notInSubset("the test %s: %v", t, err)
		}
		alts, cerr := alternatives(inner, path, vt)
		if cerr != nil {
			return "", cerr
		}
		if allLiterals(inner) {
			// Equality with a missing input is false, so not(literals) matches it, as Operaton does.
			return "!(" + strings.Join(alts, " || ") + ")", nil
		}
		// An ordering test with a missing input is null, and not(null) matches nothing.
		return presence(path, vt) + " && !(" + strings.Join(alts, " || ") + ")", nil
	}
	if strings.HasPrefix(t, "=") {
		return "", notInSubset("the form = is not read: write the literal, as Operaton 2.2.2 refuses the = form")
	}
	field := "input." + strings.Join(path, ".")
	cond, cerr := leafTest(t, field, vt)
	if cerr != nil {
		return "", cerr
	}
	return presence(path, vt) + " && (" + cond + ")", nil
}

// leafTest translates a comparison, an interval or a literal on field.
func leafTest(t, field string, vt valueType) (string, *cellError) {
	for _, op := range []string{"<=", ">=", "<", ">"} {
		if strings.HasPrefix(t, op) {
			lit, err := parseLiteral(strings.TrimSpace(t[len(op):]))
			if err != nil {
				return "", notInSubset("%v", err)
			}
			return compare(field, celOperator[op], lit, vt)
		}
	}
	if len(t) >= 3 && strings.ContainsRune("[(]", rune(t[0])) && strings.ContainsRune("])[", rune(t[len(t)-1])) {
		return interval(t, field, vt)
	}
	lit, err := parseLiteral(t)
	if err != nil {
		return "", notInSubset("%v", err)
	}
	return compare(field, "==", lit, vt)
}

// interval reads [a..b], (a..b), ]a..b[ and the half-open forms. A square
// bracket at the left includes the lower bound, and one at the right includes
// the upper bound. A round bracket or ] at the left, and a round bracket or [
// at the right, leave that bound out.
func interval(t, field string, vt valueType) (string, *cellError) {
	bounds := strings.Split(t[1:len(t)-1], "..")
	if len(bounds) != 2 {
		return "", notInSubset("the interval %s needs two bounds separated by ..", t)
	}
	lo, err := parseLiteral(strings.TrimSpace(bounds[0]))
	if err != nil {
		return "", notInSubset("%v", err)
	}
	hi, err := parseLiteral(strings.TrimSpace(bounds[1]))
	if err != nil {
		return "", notInSubset("%v", err)
	}
	if cerr := checkLiteral(lo, "<", vt); cerr != nil {
		return "", cerr
	}
	if cerr := checkLiteral(hi, "<", vt); cerr != nil {
		return "", cerr
	}
	loOp, hiOp := ">", "<"
	if t[0] == '[' {
		loOp = ">="
	}
	if t[len(t)-1] == ']' {
		hiOp = "<="
	}
	loCond, cerr := compare(field, loOp, lo, vt)
	if cerr != nil {
		return "", cerr
	}
	hiCond, cerr := compare(field, hiOp, hi, vt)
	if cerr != nil {
		return "", cerr
	}
	return loCond + " && " + hiCond, nil
}

// compare checks a literal against the input type and the operator, and writes the condition.
func compare(field, op string, lit literal, vt valueType) (string, *cellError) {
	if cerr := checkLiteral(lit, op, vt); cerr != nil {
		return "", cerr
	}
	val, cerr := celLiteral(lit, vt)
	if cerr != nil {
		return "", cerr
	}
	return field + " " + op + " " + val, nil
}

// checkLiteral refuses a literal that the input type cannot be compared with
// (CELL_TYPE_MISMATCH), and ordering on text (STRING_ORDER_NOT_SUPPORTED): the
// subset orders numbers only, so that the text order of FEEL and of CEL is not
// assumed to be the same.
func checkLiteral(lit literal, op string, vt valueType) *cellError {
	ordering := op != "=="
	mismatch := func(what string) *cellError {
		return &cellError{code: "CELL_TYPE_MISMATCH", message: fmt.Sprintf("%s does not match the input type", what)}
	}
	switch lit.kind {
	case litString:
		if vt == integerType || vt == doubleType || vt == booleanType {
			return mismatch("a text value")
		}
		if ordering && (vt == stringType || vt == untyped) {
			return &cellError{code: "STRING_ORDER_NOT_SUPPORTED", message: "text may be compared for equality only, not ordered"}
		}
	case litNumber:
		if vt == stringType || vt == booleanType {
			return mismatch("a number")
		}
		if vt == integerType && strings.Contains(lit.text, ".") {
			return mismatch("a fraction for a whole-number input")
		}
	case litBool:
		if vt == stringType || vt == integerType || vt == doubleType || ordering {
			return mismatch("a boolean")
		}
	}
	return nil
}

// celLiteral writes a literal as CEL. A whole number for a double input is
// written with .0, so the comparison is between two doubles. An untyped whole
// number that does not fit in 64 bits is written as a double.
func celLiteral(lit literal, vt valueType) (string, *cellError) {
	switch lit.kind {
	case litString:
		return strconv.Quote(lit.text), nil
	case litBool:
		if lit.flag {
			return "true", nil
		}
		return "false", nil
	}
	whole := !strings.Contains(lit.text, ".")
	switch vt {
	case integerType:
		if _, err := strconv.ParseInt(lit.text, 10, 64); err != nil {
			return "", notInSubset("%s does not fit in 64 bits", lit.text)
		}
		return lit.text, nil
	case doubleType:
		if whole {
			return lit.text + ".0", nil
		}
		return lit.text, nil
	}
	if whole {
		if _, err := strconv.ParseInt(lit.text, 10, 64); err != nil {
			return lit.text + ".0", nil
		}
	}
	return lit.text, nil
}

// outputValue reads an output entry: a literal of the subset of the output's type.
func outputValue(text string, vt valueType) (any, *cellError) {
	lit, err := parseLiteral(strings.TrimSpace(text))
	if err != nil {
		return nil, &cellError{code: "OUTPUT_NOT_LITERAL", message: fmt.Sprintf("an output must be a literal: %v", err)}
	}
	mismatch := &cellError{code: "OUTPUT_TYPE_MISMATCH", message: fmt.Sprintf("%s does not match the output type", text)}
	switch vt {
	case stringType:
		if lit.kind == litString {
			return lit.text, nil
		}
	case booleanType:
		if lit.kind == litBool {
			return lit.flag, nil
		}
	case integerType:
		if lit.kind == litNumber && !strings.Contains(lit.text, ".") {
			if v, err := strconv.ParseInt(lit.text, 10, 64); err == nil {
				return v, nil
			}
		}
	case doubleType:
		if lit.kind == litNumber {
			if v, err := strconv.ParseFloat(lit.text, 64); err == nil {
				return v, nil
			}
		}
	}
	return nil, mismatch
}
