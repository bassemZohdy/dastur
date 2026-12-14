package core

import (
	"math"
	"strings"

	"github.com/bassemZohdy/policy-manager/core/engine"
)

// Rule indexing (TASK-015, NFR-1, NFR-2).
//
// A rule whose condition is a conjunction that contains an equality
// between an input field and a constant, such as
//
//	input.tier == "gold" && input.amount >= 1000.0
//
// cannot match when the field is present and has another value, whatever
// the other terms say (a conjunction with a false term is false, also when
// another term would be an error). At compile time such rules are grouped
// by field and constant. For each decision the index marks the rules that
// the input's values rule out, and the evaluation does not run their
// conditions: it appends the trace entry the evaluation would have made,
// NOT_APPLICABLE with no error, so outputs and traces are identical to a
// scan of every rule (ADR-010).
//
// What is indexed: the direct rules of the policy's rule set whose
// condition the engine can Describe (engine.Describer) as a conjunction of
// comparisons, with an == term on an input field against a string, a
// boolean or a number. Not indexed, and always evaluated: conditions with
// ||, function calls or any other form, decision table rows, references and
// evaluator leaves. The index excludes a rule only when the input has the
// field with a value of the kind the constant has; a missing field, a null
// or a value of another kind leaves every rule of that field to be
// evaluated, so INDETERMINATE decisions stay as they are. Numbers are
// compared as float64 and only within +-2^53, where int and float equality
// agree with CEL's.

// minIndexedRules is the number of indexable rules from which a rule set
// gets an index; below it a scan is as fast as the lookup.
const minIndexedRules = 8

type indexKind uint8

const (
	kindString indexKind = iota + 1
	kindBool
	kindNumber
)

// indexKey is a constant or an input value in comparable form.
type indexKey struct {
	kind indexKind
	s    string
	n    float64 // a number, or 1 for true and 0 for false
}

func keyOf(v any) (indexKey, bool) {
	switch x := v.(type) {
	case string:
		return indexKey{kind: kindString, s: x}, true
	case bool:
		k := indexKey{kind: kindBool}
		if x {
			k.n = 1
		}
		return k, true
	case int64:
		if x > maxSafeInteger || x < -maxSafeInteger {
			return indexKey{}, false
		}
		return indexKey{kind: kindNumber, n: float64(x)}, true
	case int:
		return keyOf(int64(x))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > maxSafeInteger {
			return indexKey{}, false
		}
		if x == 0 {
			x = 0 // -0 and 0 are equal
		}
		return indexKey{kind: kindNumber, n: x}, true
	}
	return indexKey{}, false
}

type ruleIndex struct {
	size   int // children of the indexed rule set
	fields []*indexField
}

// indexField holds the rules indexed on one input field.
type indexField struct {
	path    []string            // input.a.b is [a b]
	all     map[indexKind][]int // positions of the rules indexed on this field, by the kind of their constant
	buckets map[indexKey][]int
}

// buildIndex indexes the direct rules of set, or returns nil when there are
// too few to be worth it.
func buildIndex(set *node, eng engine.Engine) *ruleIndex {
	d, ok := eng.(engine.Describer)
	if !ok || !set.set || set.hitPolicy != "" {
		return nil
	}
	ix := &ruleIndex{size: len(set.children)}
	byField := map[string]*indexField{}
	indexed := 0
	var picks []*node
	for pos, c := range set.children {
		if c.set || c.ref != nil || c.leaf != nil || c.isRow || c.when == nil || len(c.sources) != 1 {
			continue
		}
		simple, ok := d.Describe(c.sources[0])
		if !ok || simple.Never {
			continue
		}
		for _, t := range simple.Terms {
			if t.Op != "==" || len(t.Values) != 1 || !strings.HasPrefix(t.Field, "input.") {
				continue
			}
			key, ok := keyOf(t.Values[0])
			if !ok {
				continue
			}
			f := byField[t.Field]
			if f == nil {
				f = &indexField{path: strings.Split(strings.TrimPrefix(t.Field, "input."), "."), all: map[indexKind][]int{}, buckets: map[indexKey][]int{}}
				byField[t.Field] = f
				ix.fields = append(ix.fields, f)
			}
			f.all[key.kind] = append(f.all[key.kind], pos)
			f.buckets[key] = append(f.buckets[key], pos)
			c.indexed = true
			indexed++
			picks = append(picks, c)
			break // one term per rule is enough to rule it out
		}
	}
	if indexed < minIndexedRules {
		for _, c := range picks {
			c.indexed = false
		}
		return nil
	}
	for pos, c := range set.children {
		c.pos = pos
	}
	return ix
}

// excluded marks the rules the input rules out: a rule indexed on a field
// the input has, with a constant that differs from the input's value. nil
// when no rule is ruled out.
func (ix *ruleIndex) excluded(plain map[string]any) []bool {
	var ex []bool
	for _, f := range ix.fields {
		var v any = plain
		for _, name := range f.path {
			m, ok := v.(map[string]any)
			if !ok {
				v = nil
				break
			}
			v = m[name]
		}
		key, ok := keyOf(v)
		if !ok {
			continue
		}
		if ex == nil {
			ex = make([]bool, ix.size)
		}
		for _, pos := range f.all[key.kind] {
			ex[pos] = true
		}
		for _, pos := range f.buckets[key] {
			ex[pos] = false
		}
	}
	return ex
}
