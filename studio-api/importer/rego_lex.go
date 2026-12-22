package importer

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// regoTokKind is the kind of a Rego token.
type regoTokKind int

const (
	regoEOF        regoTokKind = iota
	regoIdent                  // a name or a keyword
	regoNumber                 // a number, text as written (unsigned)
	regoString                 // a double-quoted or raw string; val holds its value
	regoUnreadable             // a string whose escapes cannot be read exactly (a lone surrogate)
	regoInterp                 // an interpolated string $"...", not in the subset
	regoPunct                  // an operator or a bracket; val holds it
)

// regoToken is one token with its position. nl is true when a newline comes
// between the previous token and this one.
type regoToken struct {
	kind      regoTokKind
	val       string
	line, col int
	nl        bool // a newline comes before this token
	gap       bool // whitespace, a newline or a comment comes before this token
}

// regoSyntaxError is text that is not Rego, with the position of the first
// token that is wrong. The line and column are 1-based; the column counts bytes.
type regoSyntaxError struct {
	line, col int
	msg       string
}

func (e *regoSyntaxError) Error() string {
	return fmt.Sprintf("importer: Rego syntax error at line %d, column %d: %s", e.line, e.col, e.msg)
}

var regoPunctTwo = map[string]bool{":=": true, "==": true, "!=": true, "<=": true, ">=": true}

const regoPunctOne = "{}[](),;.:|&=<>+-*/%"

func regoIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func regoIdentPart(c byte) bool { return regoIdentStart(c) || regoDigit(c) }

func regoDigit(c byte) bool { return c >= '0' && c <= '9' }

// lexRego splits the source into tokens. A comment runs from # to the end of
// its line. The text must be valid UTF-8 and must not contain a NUL byte.
func lexRego(src []byte) ([]regoToken, error) {
	if bad := invalidUTF8At(src); bad >= 0 {
		line, col := regoPosition(src, bad)
		return nil, &regoSyntaxError{line: line, col: col, msg: "the text is not valid UTF-8"}
	}
	var toks []regoToken
	line, lineStart, nl, gap := 1, 0, false, true
	emit := func(kind regoTokKind, val string, l, c int) {
		toks = append(toks, regoToken{kind: kind, val: val, line: l, col: c, nl: nl, gap: gap})
		nl, gap = false, false
	}
	for i := 0; i < len(src); {
		c := src[i]
		col := i - lineStart + 1
		switch {
		case c == '\n':
			line++
			i++
			lineStart = i
			nl, gap = true, true
		case c == ' ' || c == '\t' || c == '\r':
			i++
			gap = true
		case c == '#':
			gap = true
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == 0:
			return nil, &regoSyntaxError{line: line, col: col, msg: "a NUL byte is not allowed"}
		case c == '"' || (c == '$' && i+1 < len(src) && src[i+1] == '"'):
			start, kind := i, regoString
			if c == '$' {
				start, kind = i+1, regoInterp
			}
			end, ok := regoStringEnd(src, start)
			if !ok {
				return nil, &regoSyntaxError{line: line, col: col, msg: "the string is not terminated on its line"}
			}
			val, unreadable, err := regoUnquote(string(src[start+1 : end]))
			if err != nil {
				return nil, &regoSyntaxError{line: line, col: col, msg: err.Error()}
			}
			if unreadable {
				kind = regoUnreadable
			}
			if kind == regoInterp {
				val = ""
			}
			emit(kind, val, line, col)
			i = end + 1
		case c == '`':
			end := bytes.IndexByte(src[i+1:], '`')
			if end < 0 {
				return nil, &regoSyntaxError{line: line, col: col, msg: "the raw string is not terminated"}
			}
			content := src[i+1 : i+1+end]
			emit(regoString, string(content), line, col)
			for k := i + 1; k < i+1+end; k++ {
				if src[k] == '\n' {
					line++
					lineStart = k + 1
				}
			}
			i += end + 2
		case regoIdentStart(c):
			j := i
			for j < len(src) && regoIdentPart(src[j]) {
				j++
			}
			emit(regoIdent, string(src[i:j]), line, col)
			i = j
		case regoDigit(c):
			if c == '0' && i+1 < len(src) && regoDigit(src[i+1]) {
				return nil, &regoSyntaxError{line: line, col: col, msg: "a number cannot start with 0 followed by a digit"}
			}
			j := regoNumberEnd(src, i)
			emit(regoNumber, string(src[i:j]), line, col)
			i = j
		default:
			if i+1 < len(src) && regoPunctTwo[string(src[i:i+2])] {
				emit(regoPunct, string(src[i:i+2]), line, col)
				i += 2
			} else if strings.IndexByte(regoPunctOne, c) >= 0 {
				emit(regoPunct, string(c), line, col)
				i++
			} else {
				return nil, &regoSyntaxError{line: line, col: col, msg: fmt.Sprintf("the character %s is not allowed here", strconv.QuoteRune(rune(c)))}
			}
		}
	}
	toks = append(toks, regoToken{kind: regoEOF, line: line, col: len(src) - lineStart + 1, nl: true, gap: true})
	return toks, nil
}

// invalidUTF8At returns the index of the first byte that does not start valid UTF-8, or -1.
func invalidUTF8At(src []byte) int {
	for i := 0; i < len(src); {
		r, size := utf8.DecodeRune(src[i:])
		if r == utf8.RuneError && size <= 1 {
			return i
		}
		i += size
	}
	return -1
}

// regoPosition is the line and column of the byte at index i.
func regoPosition(src []byte, i int) (int, int) {
	line, lineStart := 1, 0
	for k := 0; k < i && k < len(src); k++ {
		if src[k] == '\n' {
			line++
			lineStart = k + 1
		}
	}
	return line, i - lineStart + 1
}

// regoNumberEnd is the index after the number that starts at i: digits, an
// optional fraction and an optional exponent.
func regoNumberEnd(src []byte, i int) int {
	j := i
	for j < len(src) && regoDigit(src[j]) {
		j++
	}
	if j+1 < len(src) && src[j] == '.' && regoDigit(src[j+1]) {
		j++
		for j < len(src) && regoDigit(src[j]) {
			j++
		}
	}
	if j < len(src) && (src[j] == 'e' || src[j] == 'E') {
		k := j + 1
		if k < len(src) && (src[k] == '+' || src[k] == '-') {
			k++
		}
		if k < len(src) && regoDigit(src[k]) {
			j = k
			for j < len(src) && regoDigit(src[j]) {
				j++
			}
		}
	}
	return j
}

// regoStringEnd returns the index of the closing quote of the string whose
// opening quote is at start. A string ends on its line; a backslash skips the
// next byte. It returns false for a string that is not terminated.
func regoStringEnd(src []byte, start int) (int, bool) {
	for j := start + 1; j < len(src); {
		switch src[j] {
		case '\\':
			if j+1 >= len(src) || src[j+1] == '\n' {
				return 0, false
			}
			j += 2
		case '"':
			return j, true
		case '\n':
			return 0, false
		default:
			j++
		}
	}
	return 0, false
}

// regoUnquote reads the escapes of a double-quoted string body, as JSON
// does, except that a raw tab is kept (OPA accepts it). unreadable is true for
// an escape that names a lone surrogate, which has no exact value here.
func regoUnquote(raw string) (val string, unreadable bool, err error) {
	var b strings.Builder
	for i := 0; i < len(raw); {
		if raw[i] != '\\' {
			b.WriteByte(raw[i])
			i++
			continue
		}
		if i+1 >= len(raw) {
			return "", false, fmt.Errorf("the escape at the end of the string is not complete")
		}
		switch raw[i+1] {
		case '"', '\\', '/':
			b.WriteByte(raw[i+1])
			i += 2
		case 'b':
			b.WriteByte('\b')
			i += 2
		case 'f':
			b.WriteByte('\f')
			i += 2
		case 'n':
			b.WriteByte('\n')
			i += 2
		case 'r':
			b.WriteByte('\r')
			i += 2
		case 't':
			b.WriteByte('\t')
			i += 2
		case 'u':
			r, ok := regoHex4(raw, i+2)
			if !ok {
				return "", false, fmt.Errorf("the escape \\u must be followed by four hexadecimal digits")
			}
			i += 6
			if r >= 0xDC00 && r <= 0xDFFF {
				return "", true, nil
			}
			if r >= 0xD800 && r <= 0xDBFF {
				r2, ok2 := 0, false
				if i+6 <= len(raw) && raw[i] == '\\' && raw[i+1] == 'u' {
					r2, ok2 = regoHex4(raw, i+2)
				}
				if !ok2 || r2 < 0xDC00 || r2 > 0xDFFF {
					return "", true, nil
				}
				r = 0x10000 + (r-0xD800)<<10 + (r2 - 0xDC00)
				i += 6
			}
			b.WriteRune(rune(r))
		default:
			return "", false, fmt.Errorf("the escape \\%c is not in the language", raw[i+1])
		}
	}
	return b.String(), false, nil
}

// regoHex4 reads four hexadecimal digits at index i of s.
func regoHex4(s string, i int) (int, bool) {
	if i+4 > len(s) {
		return 0, false
	}
	n, err := strconv.ParseUint(s[i:i+4], 16, 32)
	if err != nil {
		return 0, false
	}
	return int(n), true
}
