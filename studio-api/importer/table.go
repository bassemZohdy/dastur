package importer

import (
	"fmt"
	"sort"
	"strings"
)

// maxCELChars is the longest expression a policy can hold (spec/policy.schema.json, $defs/expression).
const maxCELChars = 4000

// maxDescriptionChars is the longest description a policy can hold.
const maxDescriptionChars = 2000

// hitPolicies maps the DMN hit policies of the subset to the policy's.
var hitPolicies = map[string]string{"UNIQUE": "unique", "FIRST": "first", "PRIORITY": "priority", "COLLECT": "collect"}

// nonExpression are the children of a decision that are not its expression.
var nonExpression = map[string]bool{
	"description": true, "variable": true, "informationRequirement": true,
	"authorityRequirement": true, "knowledgeRequirement": true, "extensionElements": true,
}

// column is one input of a table: a column of the policy's table, with its path and type.
// A column whose path is nil was refused, and its entries are not translated.
type column struct {
	id    string
	label string
	path  []string
	vt    valueType
}

// output is one output of a table, with the name it has in an object outcome.
type output struct {
	name string
	vt   valueType
}

// tableDraft is what a decision table becomes: the table body, the input schema and the outcome type.
type tableDraft struct {
	body        map[string]any
	inputSchema map[string]any
	outcomeType map[string]any
}

// translateDecision translates one decision. seen holds the policy ids the
// file has already taken, so that a second decision with the same id is refused.
func translateDecision(d *element, o Options, seen map[string]bool) Policy {
	rep := &report{}
	raw, _ := d.attr("id")
	id := policyID(raw, rep, seen)
	extensions(d, raw, rep)
	requirements(d, raw, rep)
	draft := decisionTable(d, raw, o, rep)
	name, _ := d.attr("name")
	if len(name) > maxDescriptionChars {
		rep.refuse("DESCRIPTION_TOO_LONG", raw, "the decision name is over %d characters", maxDescriptionChars)
	}
	if len(rep.refusals) > 0 || draft == nil {
		rep.finish()
		return Policy{ID: id, Source: raw, Warnings: rep.warnings, Refusals: rep.refusals}
	}
	// The standing warning is appended after the cap, so that a decision with
	// many findings still carries it (as the Cedar translation does).
	rep.finish()
	rep.warnings = append(rep.warnings, Finding{Code: "EQUIVALENCE_NOT_CHECKED", At: raw, Message: "the draft is not checked against the decision it came from; run it in shadow mode beside the source (ADR-023)"})
	doc := map[string]any{
		"id":              id,
		"scope":           map[string]any{"kind": "dmn"},
		"inputSchema":     draft.inputSchema,
		"outcomeType":     draft.outcomeType,
		"language":        "cel@1",
		"body":            draft.body,
		"default":         "none",
		"onIndeterminate": "error",
		"mode":            "shadow",
	}
	if name != "" {
		doc["description"] = name
	}
	return Policy{ID: id, Source: raw, Document: doc, Warnings: rep.warnings}
}

// policyID normalizes the decision id to the id rule of policies and refuses
// an id that cannot be normalized, one that is too long, or one an earlier decision took.
func policyID(raw string, rep *report, seen map[string]bool) string {
	norm, ok := normalizeID(raw)
	switch {
	case !ok:
		rep.refuse("ID_NOT_NORMALIZABLE", raw, "decision id %q has no letter or digit", raw)
		return raw
	case len(norm) > maxIDChars:
		rep.refuse("ID_TOO_LONG", raw, "decision id %q normalizes to more than %d characters", raw, maxIDChars)
		return norm
	case seen[norm]:
		rep.refuse("ID_DUPLICATE", raw, "decision id %q normalizes to %s, which an earlier decision has", raw, norm)
		return norm
	}
	seen[norm] = true
	if norm != raw {
		rep.warn("ID_NORMALIZED", raw, "decision id %q is written %q in the draft", raw, norm)
	}
	return norm
}

// extensions refuses an extension attribute that renames an input, and warns
// about the other extension attributes, which the subset does not read.
func extensions(d *element, raw string, rep *report) {
	var found []string
	d.walk(func(e *element) {
		for _, a := range e.attrs {
			switch a.Name.Space {
			case "", "xmlns", d.name.Space, xmlNamespace:
				continue
			}
			if a.Name.Local == "inputVariable" {
				rep.refuse("INPUT_VARIABLE_OVERRIDE", idOf(e, raw), "the attribute inputVariable makes an input read another variable")
			}
			found = append(found, "{"+a.Name.Space+"}"+a.Name.Local)
		}
	})
	if len(found) > 0 {
		rep.warn("EXTENSION_IGNORED", raw, "attributes of another namespace are not read: %s", strings.Join(found, ", "))
	}
}

// requirements refuses the decision requirements the draft cannot hold, and
// warns about the authority requirements, which do not change the decision's logic.
func requirements(d *element, raw string, rep *report) {
	for _, r := range d.named("informationRequirement") {
		if r.first("requiredDecision") != nil {
			rep.refuse("REQUIRED_DECISION", idOf(r, raw), "the decision reads another decision; a table cannot hold a policy reference (spec/import-dmn.md)")
		}
		if r.first("requiredKnowledge") != nil {
			rep.refuse("KNOWLEDGE_REQUIREMENT", idOf(r, raw), "the decision calls a function or a knowledge source; the subset does not read it")
		}
	}
	if len(d.named("knowledgeRequirement")) > 0 {
		rep.refuse("KNOWLEDGE_REQUIREMENT", raw, "the decision calls a function or a knowledge source; the subset does not read it")
	}
	if len(d.named("authorityRequirement")) > 0 {
		rep.warn("AUTHORITY_REQUIREMENT_IGNORED", raw, "the authority requirements are not read; they do not change the decision's logic")
	}
}

// decisionTable finds the expression of the decision. Only a decision table is in the subset.
func decisionTable(d *element, raw string, o Options, rep *report) *tableDraft {
	var exprs []*element
	for _, k := range d.kids {
		if k.name.Space == d.name.Space && !nonExpression[k.name.Local] {
			exprs = append(exprs, k)
		}
	}
	if len(exprs) != 1 || exprs[0].name.Local != "decisionTable" {
		rep.refuse("DECISION_NOT_TABLE", raw, "the decision is not a decision table; only tables are in the subset")
		return nil
	}
	return translateTable(exprs[0], raw, o, rep)
}

// translateTable translates a decision table: its hit policy, inputs, outputs
// and rules. The caller decides from rep whether a draft is produced.
func translateTable(t *element, raw string, o Options, rep *report) *tableDraft {
	hit, ok := hitPolicyOf(t, raw, rep)
	ins, outs, rules := t.named("input"), t.named("output"), t.named("rule")
	switch {
	case len(outs) == 0:
		rep.refuse("NO_OUTPUTS", raw, "the table has no output")
		return nil
	case len(ins) > o.MaxColumns:
		rep.refuse("TOO_MANY_COLUMNS", raw, "the table has %d inputs, over the limit of %d", len(ins), o.MaxColumns)
		return nil
	case len(outs) > o.MaxOutputs:
		rep.refuse("TOO_MANY_OUTPUTS", raw, "the table has %d outputs, over the limit of %d", len(outs), o.MaxOutputs)
		return nil
	case !ok:
		return nil
	}
	set := newInputSet()
	cols := translateInputs(ins, raw, set, rep)
	outputs := translateOutputs(outs, raw, rep)
	var list []any
	if hit == "PRIORITY" {
		list = priorityValues(outs, outputs, raw, rep)
		rep.warn("PRIORITY_COMPUTED", raw, "each rule's priority is its output's place in outputValues, the first being the highest")
	}
	if hit == "UNIQUE" {
		rep.warn("UNIQUE_OVERLAP", raw, "a unique table with two matching rules is INDETERMINATE (AMBIGUOUS_MATCH); DMN reports an error for the same case")
	}
	if len(outs) > 1 {
		rep.warn("MULTIPLE_OUTPUTS_OBJECT", raw, "the outcome is an object with one key per output, not a single value")
	}
	if anyTyped(cols) {
		rep.warn("INVALID_INPUT_INDETERMINATE", raw, "an input that is null or of another type than its typeRef makes the decision INDETERMINATE (INVALID_INPUT); DMN reads it as null and no rule matches")
	}
	rows := translateRows(rules, cols, outputs, hit, list, raw, rep)
	elem := outcomeSchema(outputs)
	outcome := map[string]any{"kind": "value", "schema": elem}
	if hit == "COLLECT" {
		outcome["schema"] = map[string]any{"type": "array", "items": elem}
	}
	return &tableDraft{
		body:        map[string]any{"kind": "table", "hitPolicy": hitPolicies[hit], "columns": columnsOf(cols), "rows": rows},
		inputSchema: set.schema(),
		outcomeType: outcome,
	}
}

// hitPolicyOf reads the hit policy. DMN's default is UNIQUE. Only UNIQUE,
// FIRST, PRIORITY and a plain COLLECT are in the subset.
func hitPolicyOf(t *element, raw string, rep *report) (string, bool) {
	name := attrOf(t, "hitPolicy")
	if name == "" {
		name = "UNIQUE"
	}
	agg := attrOf(t, "aggregation")
	switch name {
	case "UNIQUE", "FIRST", "PRIORITY":
		if agg != "" {
			rep.refuse("AGGREGATION_NOT_SUPPORTED", raw, "an aggregation (%s) is only read with COLLECT", agg)
			return name, false
		}
		return name, true
	case "COLLECT":
		if agg != "" {
			rep.refuse("COLLECT_AGGREGATOR", raw, "COLLECT with the aggregator %s is not the plain collect of the subset", agg)
			return name, false
		}
		return name, true
	case "ANY":
		rep.refuse("HIT_POLICY_ANY", raw, "the hit policy ANY is not in the subset")
	case "RULE ORDER":
		rep.refuse("HIT_POLICY_RULE_ORDER", raw, "the hit policy RULE ORDER is not in the subset")
	case "OUTPUT ORDER":
		rep.refuse("HIT_POLICY_OUTPUT_ORDER", raw, "the hit policy OUTPUT ORDER is not in the subset")
	default:
		rep.refuse("HIT_POLICY_UNKNOWN", raw, "the hit policy %q is not known", name)
	}
	return name, false
}

// translateInputs reads the input expressions, their types and their paths.
// It returns one column per input, refused or not, so that the entries of
// the rules line up with the columns.
func translateInputs(ins []*element, raw string, set *inputSet, rep *report) []column {
	cols := make([]column, 0, len(ins))
	for i, in := range ins {
		at := idOf(in, raw)
		ie := in.first("inputExpression")
		text := textOf(ie)
		label := attrOf(in, "label")
		if label == "" {
			label = text
		}
		col := column{id: fmt.Sprintf("input-%d", i+1), label: label}
		path, cerr := inputPath(text)
		if cerr != nil {
			refuseCell(rep, at, cerr)
			cols = append(cols, col)
			continue
		}
		ref := attrOf(ie, "typeRef")
		vt, ok := typeOf(ref)
		if !ok {
			rep.refuse("INPUT_TYPE_NOT_SUPPORTED", at, "the input type %s is not in the subset", ref)
			cols = append(cols, col)
			continue
		}
		if ref == "" {
			rep.warn("INPUT_TYPE_UNSTATED", at, "input %s has no typeRef, so its values are not checked against a type", text)
		}
		if !set.add(path, vt) {
			rep.refuse("INPUT_PATH_CONFLICT", at, "input %s clashes with another input: a name is a value or the parent of others, with one type", text)
			cols = append(cols, col)
			continue
		}
		col.path, col.vt = path, vt
		cols = append(cols, col)
	}
	return cols
}

// translateOutputs reads the outputs: their types, their names and the absence of a default.
func translateOutputs(outs []*element, raw string, rep *report) []output {
	res := make([]output, 0, len(outs))
	names := map[string]bool{}
	for _, o := range outs {
		at := idOf(o, raw)
		ref, name := attrOf(o, "typeRef"), attrOf(o, "name")
		vt, ok := typeOf(ref)
		switch {
		case ref == "":
			rep.refuse("OUTPUT_TYPE_MISSING", at, "an output has no typeRef, so its values cannot be checked")
		case !ok:
			rep.refuse("OUTPUT_TYPE_NOT_SUPPORTED", at, "the output type %s is not in the subset", ref)
		}
		if textOf(o.first("defaultOutputEntry")) != "" {
			rep.refuse("DEFAULT_OUTPUT", at, "a default output entry gives a value where no rule matches; the subset answers NOT_APPLICABLE instead")
		}
		if len(outs) > 1 && name == "" {
			rep.refuse("OUTPUT_NAME_MISSING", at, "with several outputs each needs a name, which is its key in the outcome")
		}
		if name != "" && names[name] {
			rep.refuse("OUTPUT_NAME_DUPLICATE", at, "two outputs are named %s", name)
		}
		names[name] = true
		res = append(res, output{name: name, vt: vt})
	}
	return res
}

// priorityValues reads the outputValues of a PRIORITY table: one output, with
// its values in order, the first being the highest priority.
func priorityValues(outs []*element, outputs []output, raw string, rep *report) []any {
	at := idOf(outs[0], raw)
	if len(outs) != 1 || textOf(outs[0].first("outputValues")) == "" {
		rep.refuse("PRIORITY_NEEDS_OUTPUT_VALUES", at, "PRIORITY needs one output with outputValues, which give the order of priority")
		return nil
	}
	parts, err := splitTop(textOf(outs[0].first("outputValues")))
	if err != nil {
		rep.refuse("PRIORITY_NEEDS_OUTPUT_VALUES", at, "the outputValues do not read: %v", err)
		return nil
	}
	var list []any
	for _, p := range parts {
		v, cerr := outputValue(p, outputs[0].vt)
		if cerr != nil {
			refuseCell(rep, at, cerr)
			return nil
		}
		list = append(list, v)
	}
	return list
}

// translateRows translates the rules to rows. A rule that is refused is
// dropped; the decision is refused as a whole in that case.
func translateRows(rules []*element, cols []column, outs []output, hit string, list []any, raw string, rep *report) []any {
	ids := map[string]bool{}
	rows := make([]any, 0, len(rules))
	for n, r := range rules {
		id := rowID(r, n+1, raw, ids, rep)
		if id == "" {
			continue
		}
		if row, ok := translateRow(r, id, cols, outs, hit, list, rep); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// rowID returns the id of a rule as a row: its own normalized id, or row-N
// when it has none. It returns "" when the id is refused.
func rowID(r *element, n int, raw string, ids map[string]bool, rep *report) string {
	given := attrOf(r, "id")
	var id string
	if given == "" {
		id = fmt.Sprintf("row-%d", n)
		rep.warn("ROW_ID_GENERATED", id, "rule %d has no id; its row is %s", n, id)
	} else {
		norm, ok := normalizeID(given)
		if !ok || len(norm) > maxIDChars {
			rep.refuse("ROW_ID_NOT_NORMALIZABLE", given, "rule id %q has no letter or digit, or is longer than %d characters", given, maxIDChars)
			return ""
		}
		if norm != given {
			rep.warn("ROW_ID_NORMALIZED", given, "rule id %q is written %q in the draft", given, norm)
		}
		id = norm
	}
	if ids[id] {
		rep.refuse("ROW_ID_DUPLICATE", id, "two rules have the id %s", id)
		return ""
	}
	ids[id] = true
	return id
}

// translateRow translates one rule. The cells must match the inputs and the
// outputs one for one; an entry that is refused leaves the row out.
func translateRow(r *element, id string, cols []column, outs []output, hit string, list []any, rep *report) (map[string]any, bool) {
	entries, results := r.named("inputEntry"), r.named("outputEntry")
	if len(entries) != len(cols) || len(results) != len(outs) {
		rep.refuse("RULE_SHAPE", id, "rule %s has %d input and %d output entries; its table has %d inputs and %d outputs", id, len(entries), len(results), len(cols), len(outs))
		return nil, false
	}
	ok := true
	when := map[string]any{}
	for i, e := range entries {
		c := cols[i]
		if c.path == nil {
			ok = false
			continue
		}
		cond, cerr := cell(textOf(e), c.path, c.vt)
		if cerr != nil {
			refuseCell(rep, id, cerr)
			ok = false
			continue
		}
		if len(cond) > maxCELChars {
			rep.refuse("EXPRESSION_TOO_LONG", id, "the entry of input %s is over %d characters", c.label, maxCELChars)
			ok = false
			continue
		}
		if cond != "" {
			when[c.id] = cond
		}
	}
	values := make([]any, len(outs))
	for j, e := range results {
		v, cerr := outputValue(textOf(e), outs[j].vt)
		if cerr != nil {
			refuseCell(rep, id, cerr)
			ok = false
			continue
		}
		values[j] = v
	}
	if !ok {
		return nil, false
	}
	row := map[string]any{"id": id, "when": when, "then": map[string]any{"outcome": outcomeOf(outs, values)}}
	if hit == "PRIORITY" && list != nil {
		pr, found := priorityOf(values[0], list)
		if !found {
			rep.refuse("PRIORITY_OUTPUT_VALUE_UNKNOWN", id, "the output %v of rule %s is not in outputValues", values[0], id)
			return nil, false
		}
		row["priority"] = pr
	}
	return row, true
}

// priorityOf returns the priority of an output: the count of values after
// it, plus one, so that the first listed value has the highest priority.
func priorityOf(v any, list []any) (int, bool) {
	for i, x := range list {
		if x == v {
			return len(list) - i, true
		}
	}
	return 0, false
}

// outcomeOf is the outcome of a row: its value with one output, or an object with one key per output.
func outcomeOf(outs []output, values []any) any {
	if len(outs) == 1 {
		return values[0]
	}
	m := map[string]any{}
	for j, o := range outs {
		m[o.name] = values[j]
	}
	return m
}

// outcomeSchema is the schema of one outcome: the type of the output, or an
// object with one required key per output.
func outcomeSchema(outs []output) map[string]any {
	if len(outs) == 1 {
		return outs[0].vt.schema()
	}
	props := map[string]any{}
	names := make([]string, 0, len(outs))
	for _, o := range outs {
		props[o.name] = o.vt.schema()
		names = append(names, o.name)
	}
	sort.Strings(names)
	return map[string]any{"type": "object", "properties": props, "required": names, "additionalProperties": false}
}

func columnsOf(cols []column) []any {
	res := make([]any, 0, len(cols))
	for _, c := range cols {
		col := map[string]any{"id": c.id}
		if c.label != "" {
			col["label"] = c.label
		}
		res = append(res, col)
	}
	return res
}

func anyTyped(cols []column) bool {
	for _, c := range cols {
		if c.path != nil && c.vt != untyped {
			return true
		}
	}
	return false
}

// refuseCell records a finding of an entry as a refusal.
func refuseCell(rep *report, at string, e *cellError) {
	rep.refuse(e.code, at, "%s", e.message)
}

// attrOf returns the unqualified attribute of e, or "" when e is nil or has no such attribute.
func attrOf(e *element, local string) string {
	if e == nil {
		return ""
	}
	v, _ := e.attr(local)
	return v
}
