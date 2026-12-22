package core

import (
	"reflect"
	"regexp"
	"strings"
)

// MaxSendPaths is the most input fields a leaf names in its send part.
const MaxSendPaths = 50

// sendName is one segment of a path in the input: a name, as in classify.text.
var sendName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// sendPaths compiles the send part of a leaf (FEAT-027): the input fields the
// evaluator is sent, each a dotted path such as prompt or message.content.
// It must be a non-empty list of unique paths, at most MaxSendPaths long.
// A bad part is reported at path and nil is returned.
func sendPaths(v any, path string, fail func(code, path, format string, a ...any)) [][]string {
	list, ok := v.([]any)
	if !ok || len(list) == 0 || len(list) > MaxSendPaths {
		fail("SEND_INVALID", path, "send is a list of one to %d input fields", MaxSendPaths)
		return nil
	}
	seen := map[string]bool{}
	out := make([][]string, 0, len(list))
	for i, e := range list {
		text, _ := e.(string)
		segs := strings.Split(text, ".")
		valid := true
		for _, s := range segs {
			valid = valid && sendName.MatchString(s)
		}
		if !valid {
			fail("SEND_INVALID", path, "send entry %d, %q, is not an input field path such as prompt or message.content", i, text)
			return nil
		}
		if seen[text] {
			fail("SEND_INVALID", path, "send names the input field %s twice", text)
			return nil
		}
		seen[text] = true
		out = append(out, segs)
	}
	return out
}

// sendFields is the input a leaf with a send part is sent: only the named
// fields, nested as they are in the input, and a field that is not there is
// left out. A field that the policy's log redaction covers, by itself or by
// a parent or a child of it, is not sent: its name is returned and the leaf
// cannot be decided (ADR-032). The argument is not changed.
func (l *leafEval) sendFields(red *Redaction, raw map[string]any) (map[string]any, string) {
	safe := red.Input(raw)
	out := map[string]any{}
	for _, path := range l.send {
		v, ok := lookup(raw, path)
		if !ok {
			continue
		}
		if sv, sok := lookup(safe, path); sok != ok || !reflect.DeepEqual(sv, v) {
			return nil, strings.Join(path, ".")
		}
		setPath(out, path, v)
	}
	return out, ""
}

// lookup returns the value at a path of names, and whether it is there.
func lookup(v any, path []string) (any, bool) {
	for _, name := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[name]; !ok {
			return nil, false
		}
	}
	return v, true
}

// setPath sets the value at a path in out, creating the objects on the way.
// Each object on the way is copied, so the input that out may share is
// never changed.
func setPath(out map[string]any, path []string, v any) {
	for _, name := range path[:len(path)-1] {
		next := map[string]any{}
		old, _ := out[name].(map[string]any)
		for k, x := range old {
			next[k] = x
		}
		out[name] = next
		out = next
	}
	out[path[len(path)-1]] = v
}
