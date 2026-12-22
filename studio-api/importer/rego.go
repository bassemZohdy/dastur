package importer

import "fmt"

// RegoSubsetVersion names the Rego subset this package translates (spec/import-rego.md).
const RegoSubsetVersion = "rego/1"

// RegoWarningCodes are the warnings a Rego draft can carry. Each is named in spec/import-rego.md.
var RegoWarningCodes = []string{"ID_NORMALIZED", "TYPE_ORDER_NOT_KEPT", "EQUIVALENCE_NOT_CHECKED"}

// RegoRefusalCodes are the codes that refuse a rule. Each is named in spec/import-rego.md.
var RegoRefusalCodes = []string{
	"PARTIAL_RULE", "FUNCTION", "CONFLICTING_VALUES", "DEFAULT_DUPLICATE", "TOO_MANY_DEFINITIONS",
	"V0_BODY", "NON_BOOLEAN_VALUE", "VALUE_NOT_LITERAL", "REFERENCE_NOT_SUPPORTED", "IMPORT_NOT_SUPPORTED",
	"WITH", "SOME", "EVERY", "COMPREHENSION", "ITERATION", "KEY_NOT_LITERAL", "INDEX_NOT_SUPPORTED",
	"ASSIGNMENT", "ARITHMETIC", "BUILTIN_CALL", "INTERPOLATED_STRING", "STRING_NOT_READABLE",
	"COMPOSITE_LITERAL", "TWO_LITERALS", "ORDER_NOT_SUPPORTED", "IN_NOT_SUPPORTED", "IN_TOO_LARGE",
	"EXPRESSION_NOT_SUPPORTED", "NUMBER_NOT_EXACT", "PATH_TOO_LONG", "BODY_TOO_LARGE",
	"EXPRESSION_TOO_LONG", "ID_NOT_NORMALIZABLE", "ID_TOO_LONG", "ID_DUPLICATE",
}

// regoUnit is one complete name of a module, with all its definitions in file order.
type regoUnit struct {
	name      string
	line, col int
	defs      []regoDef
}

// Rego translates the rules of one Rego module into policy drafts (ADR-044,
// subset rego/1). Each complete name of the module is one unit and one
// Policy, whose source is "<package>.<name>". A unit with a construct outside
// the subset is refused as a whole; the other units are unaffected.
//
// The file is read, never run: no module is loaded, no built-in is called and
// no network address is used. The bytes must be valid UTF-8 and must not
// contain a NUL byte. The error is returned for a file that does not parse
// (with its line and column), a module with no rule, and a file or nesting
// over a limit (errors.Is(err, ErrLimit)).
func Rego(file []byte, opts Options) (Result, error) {
	o := opts.withDefaults()
	if len(file) > o.MaxBytes {
		return Result{}, limitf("importer: the file is %d bytes, over the limit of %d", len(file), o.MaxBytes)
	}
	toks, err := lexRego(file)
	if err != nil {
		return Result{}, err
	}
	m, err := parseRegoModule(toks, o.MaxDepth)
	if err != nil {
		return Result{}, err
	}
	clauses := 0
	for _, d := range m.defs {
		clauses += 1 + len(d.elses)
	}
	if clauses > o.MaxRules {
		return Result{}, limitf("importer: %d rules, over the limit of %d", clauses, o.MaxRules)
	}
	units := groupRegoUnits(m.defs)
	if len(units) == 0 {
		return Result{}, fmt.Errorf("importer: the module %s has no rule; a rule set needs a rule", m.pkg)
	}
	if len(units) > o.MaxDecisions {
		return Result{}, limitf("importer: %d rule names, over the limit of %d", len(units), o.MaxDecisions)
	}
	res := Result{SubsetVersion: RegoSubsetVersion, Policies: []Policy{}}
	seen := map[string]bool{}
	for _, u := range units {
		res.Policies = append(res.Policies, translateRegoUnit(m.pkg, u, m.other, m.shadowsInput, seen))
	}
	return res, nil
}

// groupRegoUnits groups the definitions by name, in the order the names first appear.
func groupRegoUnits(defs []regoDef) []*regoUnit {
	index := map[string]*regoUnit{}
	var units []*regoUnit
	for _, d := range defs {
		u := index[d.head.name]
		if u == nil {
			u = &regoUnit{name: d.head.name, line: d.head.line, col: d.head.col}
			index[d.head.name] = u
			units = append(units, u)
		}
		u.defs = append(u.defs, d)
	}
	return units
}

// translateRegoUnit makes the Policy of one unit. seen holds the ids already given to earlier units.
func translateRegoUnit(pkg string, u *regoUnit, other map[string]bool, shadowsInput bool, seen map[string]bool) Policy {
	src := pkg + "." + u.name
	rep := &report{}
	tr := &regoTranslator{rep: rep, other: other, shadowsInput: shadowsInput, keys: map[string]bool{}}
	at := &regoNode{line: u.line, col: u.col}
	id, ok := normalizeID(src)
	switch {
	case !ok:
		tr.refuse("ID_NOT_NORMALIZABLE", at, "the rule %s has no letter or digit for an id", regoQuote(src))
	case len(id) > maxIDChars:
		tr.refuse("ID_TOO_LONG", at, "the id %s is longer than %d characters", regoQuote(id), maxIDChars)
	case seen[id]:
		tr.refuse("ID_DUPLICATE", at, "the id %s is the id of an earlier rule", regoQuote(id))
	}
	if ok {
		seen[id] = true
		if id != src {
			tr.warn("ID_NORMALIZED", at, "the rule %s is written %s in the draft", regoQuote(src), regoQuote(id))
		}
	}
	p := Policy{ID: id, Source: src}
	rules, def := tr.unit(u)
	if len(rep.refusals) == 0 {
		rep.warnings = append(rep.warnings, Finding{Code: "EQUIVALENCE_NOT_CHECKED", At: "rule set", Message: "the draft is not checked against the module it came from; run it in shadow mode beside the source (ADR-023)"})
		p.Document = regoDocument(id, tr.keys, rules, def)
	}
	p.Warnings, p.Refusals = rep.warnings, rep.refusals
	return p
}

// regoDocument is the policy document of a translated unit. The input schema
// lists the top-level keys the unit reads, with no type and no required key,
// so that a missing or oddly typed input reaches the condition.
func regoDocument(id string, keys map[string]bool, rules []any, def any) map[string]any {
	props := map[string]any{}
	for k := range keys {
		props[k] = map[string]any{}
	}
	return map[string]any{
		"id":              id,
		"scope":           map[string]any{"kind": "rego"},
		"inputSchema":     map[string]any{"type": "object", "properties": props},
		"outcomeType":     map[string]any{"kind": "value", "schema": map[string]any{"type": "boolean"}},
		"language":        "cel@1",
		"body":            map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": rules},
		"default":         def,
		"onIndeterminate": "error",
		"mode":            "shadow",
	}
}
