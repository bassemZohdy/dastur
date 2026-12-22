package importer

import (
	"fmt"
	"strconv"
)

// CedarSubsetVersion names the Cedar subset this package translates (spec/import-cedar.md).
const CedarSubsetVersion = "cedar/1"

// CedarWarningCodes are the warnings a Cedar draft can carry. Each is named in spec/import-cedar.md.
var CedarWarningCodes = []string{
	"ROW_ID_NORMALIZED", "ROW_ID_GENERATED", "ANNOTATION_DROPPED",
	"CEDAR_ERROR_SKIPPED", "ENTITY_DATA_NOT_IMPORTED", "EQUIVALENCE_NOT_CHECKED",
	"FINDINGS_OMITTED",
}

// CedarRefusalCodes are the codes that refuse a policy set. Each is named in spec/import-cedar.md.
var CedarRefusalCodes = []string{
	"SCOPE_IN", "SCOPE_ACTION_IN", "SCOPE_ACTION_IS", "SCOPE_IS_IN", "SCOPE_NOT_ENTITY", "ACTION_TYPE",
	"TEMPLATE_NOT_SUPPORTED", "SET_NOT_SUPPORTED", "RECORD_NOT_SUPPORTED", "IN_NOT_SUPPORTED",
	"LIKE_NOT_SUPPORTED", "IS_NOT_SUPPORTED", "IF_NOT_SUPPORTED", "ARITHMETIC_NOT_SUPPORTED",
	"EXTENSION_NOT_SUPPORTED", "ENTITY_AS_VALUE", "ENTITY_REFERENCE_NOT_SUPPORTED", "ENTITY_COMPARISON",
	"ATTRIBUTE_ON_ACTION", "COMPARE_LITERALS", "ORDER_NOT_LONG", "UNKNOWN_NAME",
	"ROW_ID_NOT_NORMALIZABLE", "ROW_ID_DUPLICATE", "NO_POLICIES", "EXPRESSION_TOO_LONG",
	"FINDINGS_OMITTED",
}

// CedarMapping says where the decision input holds the principal, the action,
// the resource and the context of a Cedar request. Each path is a dotted
// path into the input, for example subject.type. A field that is left empty
// takes the default of the AuthZEN shape (spec/import-cedar.md, "The mapping").
// It is also readable from JSON, so a CLI can take it from a file.
type CedarMapping struct {
	// PolicyID is the id of the draft. A Cedar file names none, so the owner
	// gives it. It must be a valid policy id.
	PolicyID  string        `json:"policyId"`
	Principal EntityMapping `json:"principal"`
	Action    ActionMapping `json:"action"`
	Resource  EntityMapping `json:"resource"`
	// Context is the path of the context record. Default: context.
	Context string `json:"context,omitempty"`
}

// EntityMapping gives the paths of an entity: its type name, its id, and its attributes.
type EntityMapping struct {
	Type       string `json:"type,omitempty"`
	ID         string `json:"id,omitempty"`
	Attributes string `json:"attributes,omitempty"`
}

// ActionMapping gives the path of the action's name, which is the action's id.
type ActionMapping struct {
	ID string `json:"id,omitempty"`
}

// resolved fills the defaults and checks the mapping. It returns the paths as segments.
func (m CedarMapping) resolved() (cedarPaths, string, error) {
	if !idShape.MatchString(m.PolicyID) || len(m.PolicyID) > maxIDChars {
		return cedarPaths{}, "", fmt.Errorf("importer: the policy id %q is not a valid policy id", m.PolicyID)
	}
	def := func(v, fallback string) string {
		if v == "" {
			return fallback
		}
		return v
	}
	p := m.Principal
	r := m.Resource
	paths := map[string]string{
		"principal.type":       def(p.Type, "subject.type"),
		"principal.id":         def(p.ID, "subject.id"),
		"principal.attributes": def(p.Attributes, "subject.properties"),
		"action.id":            def(m.Action.ID, "action.name"),
		"resource.type":        def(r.Type, "resource.type"),
		"resource.id":          def(r.ID, "resource.id"),
		"resource.attributes":  def(r.Attributes, "resource.properties"),
		"context":              def(m.Context, "context"),
	}
	segs := map[string][]string{}
	for name, path := range paths {
		s, err := mappingSegments(path)
		if err != nil {
			return cedarPaths{}, "", fmt.Errorf("importer: the mapping of %s: %v", name, err)
		}
		segs[name] = s
	}
	out := cedarPaths{
		principal: entityPaths{typ: segs["principal.type"], id: segs["principal.id"], attrs: segs["principal.attributes"]},
		resource:  entityPaths{typ: segs["resource.type"], id: segs["resource.id"], attrs: segs["resource.attributes"]},
		action:    segs["action.id"],
		context:   segs["context"],
	}
	return out, m.PolicyID, nil
}

// mappingSegments reads a dotted input path, whose names must be usable in a condition.
func mappingSegments(path string) ([]string, error) {
	segs, cerr := inputPath(path)
	if cerr != nil {
		return nil, fmt.Errorf("%s is not a dotted path of names", path)
	}
	return segs, nil
}

// Cedar translates one Cedar policy set into one policy draft (ADR-044,
// subset cedar/1). The draft is a deny-overrides rule set: a permit is an ALLOW
// rule, a forbid is a DENY rule, and the default is DENY.
//
// The result holds one Policy, whose Document is nil when any construct of
// the file is outside the subset (all or nothing: a missing rule would change
// decisions). The error is returned for a file that does not parse, a file or
// nesting over a limit, or a mapping that is not valid.
func Cedar(file []byte, mapping CedarMapping, opts Options) (Result, error) {
	o := opts.withDefaults()
	paths, id, err := mapping.resolved()
	if err != nil {
		return Result{}, err
	}
	if len(file) > o.MaxBytes {
		return Result{}, limitf("importer: the file is %d bytes, over the limit of %d", len(file), o.MaxBytes)
	}
	policies, err := parseCedar(file, o.MaxDepth)
	if err != nil {
		return Result{}, err
	}
	if len(policies) > o.MaxRules {
		return Result{}, limitf("importer: %d policies, over the limit of %d", len(policies), o.MaxRules)
	}
	rep := &report{}
	rules := translateCedarPolicies(policies, paths, rep)
	if len(policies) == 0 {
		rep.refuse("NO_POLICIES", "file", "the policy set has no policy; a rule set needs a rule")
	}
	rep.finish()
	p := Policy{ID: id, Source: id, Warnings: rep.warnings, Refusals: rep.refusals}
	if len(rep.refusals) == 0 {
		p.Warnings = append(p.Warnings,
			Finding{Code: "CEDAR_ERROR_SKIPPED", At: "policy set", Message: "Cedar skips a policy whose condition errors and still answers, so a failing forbid can yield Allow there; here the rule is INDETERMINATE and the decision is DENY (fail-closed)"},
			Finding{Code: "ENTITY_DATA_NOT_IMPORTED", At: "policy set", Message: "the file has no entity data: attributes are read as plain values from the mapped paths, and an attribute whose value is an entity is not followed"},
			Finding{Code: "EQUIVALENCE_NOT_CHECKED", At: "policy set", Message: "the draft is not checked against the policy set it came from; run it in shadow mode beside the source (ADR-023)"},
		)
		p.Document = cedarDocument(id, paths, rules)
	}
	return Result{SubsetVersion: CedarSubsetVersion, Policies: []Policy{p}}, nil
}

// cedarDocument is the policy document of a translated policy set.
func cedarDocument(id string, paths cedarPaths, rules []any) map[string]any {
	props := map[string]any{}
	// A path of several names is inside an object; a single name has no type the file gives it.
	for _, path := range [][]string{paths.principal.typ, paths.principal.id, paths.principal.attrs,
		paths.resource.typ, paths.resource.id, paths.resource.attrs, paths.action, paths.context} {
		if len(path) > 1 {
			props[path[0]] = map[string]any{"type": "object"}
		} else if _, ok := props[path[0]]; !ok {
			props[path[0]] = map[string]any{}
		}
	}
	return map[string]any{
		"id":              id,
		"scope":           map[string]any{"kind": "cedar"},
		"inputSchema":     map[string]any{"type": "object", "properties": props},
		"outcomeType":     map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY"}, "closed": "DENY", "open": "ALLOW"},
		"language":        "cel@1",
		"body":            map[string]any{"kind": "ruleSet", "combinator": "deny-overrides", "rules": rules},
		"default":         map[string]any{"outcome": "DENY"},
		"onIndeterminate": "fail-closed",
		"mode":            "shadow",
	}
}

// translateCedarPolicies translates each policy to a rule, in file order. A
// policy with a refusal is dropped from the rules: the draft is refused as a whole.
func translateCedarPolicies(policies []cPolicy, paths cedarPaths, rep *report) []any {
	ids := map[string]bool{}
	var rules []any
	for i, pol := range policies {
		id := cedarRuleID(pol, i+1, ids, rep)
		c := &ct{paths: paths, rep: rep, at: fmt.Sprintf("line %d, column %d", pol.line, pol.col)}
		cond, ok := c.policyCondition(pol)
		if id == "" || !ok {
			continue
		}
		if len(cond) > maxCELChars {
			rep.refuse("EXPRESSION_TOO_LONG", c.at, "the conditions of the policy are over %d characters", maxCELChars)
			continue
		}
		outcome := "DENY"
		if pol.effect == "permit" {
			outcome = "ALLOW"
		}
		rules = append(rules, map[string]any{"id": id, "when": cond, "then": map[string]any{"outcome": outcome}})
	}
	return rules
}

// cedarRuleID returns the id of a policy as a rule: its @id normalized, or
// policy-N when it has none. Other annotations are dropped with a warning.
// It returns "" when the id is refused.
func cedarRuleID(pol cPolicy, n int, ids map[string]bool, rep *report) string {
	at := fmt.Sprintf("line %d, column %d", pol.line, pol.col)
	given, hasID := "", false
	for _, an := range pol.annos {
		if an.name == "id" && an.hasValue && !hasID {
			given, hasID = an.value, true
			continue
		}
		rep.warn("ANNOTATION_DROPPED", fmt.Sprintf("line %d, column %d", an.line, an.col), "the annotation @%s is not read", an.name)
	}
	var id string
	if !hasID {
		id = "policy-" + strconv.Itoa(n)
		rep.warn("ROW_ID_GENERATED", at, "the policy has no @id; its rule is %s", id)
	} else {
		norm, ok := normalizeID(given)
		if !ok || len(norm) > maxIDChars {
			rep.refuse("ROW_ID_NOT_NORMALIZABLE", at, "the @id %q has no letter or digit, or is longer than %d characters", given, maxIDChars)
			return ""
		}
		if norm != given {
			rep.warn("ROW_ID_NORMALIZED", at, "the @id %q is written %q in the draft", given, norm)
		}
		id = norm
	}
	if ids[id] {
		rep.refuse("ROW_ID_DUPLICATE", at, "two policies have the rule id %s", id)
		return ""
	}
	ids[id] = true
	return id
}
