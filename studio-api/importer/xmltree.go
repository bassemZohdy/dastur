package importer

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// xmlNamespace is the namespace of the xml: prefix, which is not an extension.
const xmlNamespace = "http://www.w3.org/XML/1998/namespace"

// element is a node of the file as the reader keeps it: its name, its
// attributes, the text directly inside it and its children.
type element struct {
	name  xml.Name
	attrs []xml.Attr
	text  string
	kids  []*element
}

// parseTree reads the whole document into a tree. It refuses a DOCTYPE (a
// DTD is not needed by a DMN file and is where entities are declared), an
// undefined entity (strict mode) and nesting deeper than maxDepth.
func parseTree(r io.Reader, maxDepth int) (*element, error) {
	dec := xml.NewDecoder(r)
	dec.Strict = true
	var root *element
	var stack []*element
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("importer: not well-formed XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if len(stack) >= maxDepth {
				return nil, fmt.Errorf("importer: elements nested deeper than %d", maxDepth)
			}
			e := &element{name: t.Name, attrs: t.Attr}
			if len(stack) == 0 {
				if root == nil {
					root = e
				}
			} else {
				parent := stack[len(stack)-1]
				parent.kids = append(parent.kids, e)
			}
			stack = append(stack, e)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(t)
			}
		case xml.Directive:
			if strings.HasPrefix(string(t), "DOCTYPE") {
				return nil, errors.New("importer: a DOCTYPE is refused; a DMN file does not need one")
			}
		}
	}
	if root == nil {
		return nil, errors.New("importer: the file has no root element")
	}
	return root, nil
}

// named returns the children of e in its namespace with the local name.
func (e *element) named(local string) []*element {
	var out []*element
	for _, k := range e.kids {
		if k.name.Space == e.name.Space && k.name.Local == local {
			out = append(out, k)
		}
	}
	return out
}

// first returns the first child named local, or nil.
func (e *element) first(local string) *element {
	if kids := e.named(local); len(kids) > 0 {
		return kids[0]
	}
	return nil
}

// attr returns the unqualified attribute local.
func (e *element) attr(local string) (string, bool) {
	for _, a := range e.attrs {
		if a.Name.Space == "" && a.Name.Local == local {
			return a.Value, true
		}
	}
	return "", false
}

// textOf returns the trimmed text of the text child of e, or "" when there is none.
// DMN puts the expression of an entry in a text element.
func textOf(e *element) string {
	if e == nil {
		return ""
	}
	if t := e.first("text"); t != nil {
		return strings.TrimSpace(t.text)
	}
	return ""
}

// walk calls fn on e and on every element below it.
func (e *element) walk(fn func(*element)) {
	fn(e)
	for _, k := range e.kids {
		k.walk(fn)
	}
}

// idOf returns the id of an element for a finding, or the fallback.
func idOf(e *element, fallback string) string {
	if id, ok := e.attr("id"); ok && id != "" {
		return id
	}
	return fallback
}

var idShape = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// maxIDChars is the longest id a policy can have (spec/policy.schema.json).
const maxIDChars = 63

// normalizeID maps a DMN id to the id rule of policies: lower case, every
// character outside a to z and 0 to 9 becomes a dash, dashes do not repeat or
// end the id, and a leading digit gets the prefix d-. It returns false when no
// letter or digit is left.
func normalizeID(raw string) (string, bool) {
	var b strings.Builder
	dash := true
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimSuffix(b.String(), "-")
	if s == "" {
		return "", false
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "d-" + s
	}
	return s, idShape.MatchString(s)
}
