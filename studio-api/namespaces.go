package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/model"
	"github.com/bassemZohdy/dastur/spec"
)

// Namespace is a team or unit that owns policies, and what it requires of
// them (FR-2.17, FR-7.8, ADR-024). Namespaces are declared by the operator
// in a file; a policy names one in its namespace field.
type Namespace struct {
	ID          string                `json:"id"`
	Description string                `json:"description,omitempty"`
	Constraints *NamespaceConstraints `json:"constraints,omitempty"`
	// Adapters are defaults for the adapters of its policies (FEAT-017.2),
	// by adapter name. A policy's own setting wins; Studio copies a default
	// into the version when it is published.
	Adapters map[string]core.AdapterSettings `json:"adapters,omitempty"`
	// Review "required": a publish or a promotion of a policy of this
	// namespace waits for the approval of a second person (ADR-025).
	Review string `json:"review,omitempty"`
}

// NamespaceConstraints are checked with every validation of a policy of
// the namespace, so a draft that breaks one is invalid and cannot be
// published.
type NamespaceConstraints struct {
	DefaultOutcome       []any    `json:"defaultOutcome,omitempty"`
	IndeterminateOutcome []any    `json:"indeterminateOutcome,omitempty"`
	Modes                []string `json:"modes,omitempty"`
	// AllowedEvaluators limits the evaluators the policy's leaves may name.
	AllowedEvaluators []string `json:"allowedEvaluators,omitempty"`
	// ForbidAgentEnforcement: an agent leaf only in shadow or advisory mode.
	ForbidAgentEnforcement bool `json:"forbidAgentEnforcement,omitempty"`
	// Models limits how leaves use declared models (FEAT-022.4).
	Models *ModelConstraints `json:"models,omitempty"`
}

// ModelConstraints are the namespace constraints for models. ForbidExternal
// refuses a leaf (or fallback) whose model is declared locality external;
// RequireOnUnavailable lists the onUnavailable modes a leaf may have (absent
// means indeterminate); empty means any.
type ModelConstraints struct {
	ForbidExternal       bool     `json:"forbidExternal,omitempty"`
	RequireOnUnavailable []string `json:"requireOnUnavailable,omitempty"`
}

// NamespaceSchema is the schema of the namespaces file.
const NamespaceSchema = "namespaces.schema.json"

// LoadNamespaces reads the namespaces file. An empty path means that this
// Studio has no namespaces.
func LoadNamespaces(path string) ([]Namespace, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseNamespaces(path, raw)
}

// ParseNamespaces checks a namespaces document (YAML or JSON, by the
// extension of name) against its schema.
func ParseNamespaces(name string, raw []byte) ([]Namespace, error) {
	doc, err := spec.Decode(name, raw)
	if err != nil {
		return nil, err
	}
	schema, err := spec.Schema(NamespaceSchema)
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(doc); err != nil {
		return nil, fmt.Errorf("%s does not match spec/%s: %s", name, NamespaceSchema, oneLine(err))
	}
	plain, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var file struct {
		Namespaces []Namespace `json:"namespaces"`
	}
	if err := json.Unmarshal(plain, &file); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, n := range file.Namespaces {
		if seen[n.ID] {
			return nil, fmt.Errorf("%s: namespace %q is listed twice", name, n.ID)
		}
		seen[n.ID] = true
	}
	return file.Namespaces, nil
}

// oneLine puts a schema error, which spans lines, on one.
func oneLine(err error) string {
	lines := strings.Split(strings.TrimSpace(err.Error()), "\n")
	if len(lines) > 1 {
		lines = lines[1:] // the first names the schema
	}
	for i := range lines {
		lines[i] = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), "- "))
	}
	return strings.Join(lines, "; ")
}

func (s *Service) namespace(id string) *Namespace {
	for i := range s.Namespaces {
		if s.Namespaces[i].ID == id {
			return &s.Namespaces[i]
		}
	}
	return nil
}

// ListNamespaces returns the namespaces of this Studio.
func (s *Service) ListNamespaces(context.Context) ([]Namespace, *Error) {
	out := s.Namespaces
	if out == nil {
		out = []Namespace{}
	}
	return out, nil
}

// namespaceIssues checks what the policy's namespace requires. doc is the
// document; p is the compiled policy, or nil when it did not compile, in
// which case only what the document alone shows is checked.
func (s *Service) namespaceIssues(doc map[string]any, p *core.Policy, models map[string]*model.Declaration) core.Issues {
	name, ok := doc["namespace"].(string)
	if !ok || name == "" {
		return nil
	}
	fail := func(code, path, format string, a ...any) core.Issue {
		return core.Issue{Severity: "error", Code: code, Path: path, Message: fmt.Sprintf(format, a...)}
	}
	ns := s.namespace(name)
	if ns == nil {
		known := make([]string, 0, len(s.Namespaces))
		for _, n := range s.Namespaces {
			known = append(known, n.ID)
		}
		if len(known) == 0 {
			return core.Issues{fail("UNKNOWN_NAMESPACE", "/namespace", "this Studio has no namespaces (studio.namespaces.file is not set), so a policy cannot name one")}
		}
		return core.Issues{fail("UNKNOWN_NAMESPACE", "/namespace", "'%s' is not a namespace of this Studio; the namespaces are: %s", name, strings.Join(known, ", "))}
	}
	c := ns.Constraints
	if c == nil {
		return nil
	}
	var out core.Issues
	if mode, _ := doc["mode"].(string); len(c.Modes) > 0 && mode != "" && !slices.Contains(c.Modes, mode) {
		out = append(out, fail("NAMESPACE_CONSTRAINT", "/mode", "namespace %s allows the modes %s, and this policy is in mode %s", name, strings.Join(c.Modes, ", "), mode))
	}
	mode, _ := doc["mode"].(string)
	judge := func(l docLeaf, path, via string) {
		if len(c.AllowedEvaluators) > 0 && !slices.Contains(c.AllowedEvaluators, l.name) {
			where := path + "/evaluator"
			if strings.HasSuffix(l.path, "/onUnavailable/fallback") {
				where = l.path
			}
			out = append(out, fail("NAMESPACE_CONSTRAINT", where, "namespace %s allows the evaluators %s, and this policy names %s%s", name, strings.Join(c.AllowedEvaluators, ", "), l.name, via))
		}
		if mc := c.Models; mc != nil {
			if d := models[l.name]; mc.ForbidExternal && d != nil && d.Locality == "external" {
				out = append(out, fail("NAMESPACE_MODEL_EXTERNAL", l.path, "namespace %s forbids external models, and this policy uses the external model %s%s", name, l.name, via))
			}
			if len(mc.RequireOnUnavailable) > 0 && !l.fallback && !slices.Contains(mc.RequireOnUnavailable, l.unavail) {
				out = append(out, fail("NAMESPACE_ON_UNAVAILABLE", l.path+"/onUnavailable", "namespace %s requires onUnavailable to be one of %s, and the leaf %s uses %s%s", name, strings.Join(mc.RequireOnUnavailable, ", "), l.name, l.unavail, via))
			}
		}
		// An agent leaf of a referenced policy enforces when the policy
		// that refers to it does: the referencing mode decides.
		if c.ForbidAgentEnforcement && l.typ == "agent" && mode == core.ModeEnforce {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/mode", "namespace %s forbids an agent leaf in mode enforce, and this policy enforces the agent leaf %s%s; use shadow or advisory", name, l.name, via))
		}
	}
	for _, l := range evaluatorLeaves(doc["body"], "/body") {
		judge(l, l.path, "")
	}
	// A policy that refers to another carries that policy's leaves, so
	// they are judged too, to any depth. Where the references could not be
	// resolved the leaves cannot be seen, so a constrained namespace
	// refuses the reference (fail closed).
	if len(c.AllowedEvaluators) > 0 || c.ForbidAgentEnforcement || c.Models != nil || len(c.IndeterminateOutcome) > 0 {
		if p == nil {
			if hasPolicyRef(doc["body"]) {
				out = append(out, fail("NAMESPACE_CONSTRAINT", "/body", "namespace %s limits what a policy may do, and this policy refers to another policy that could not be resolved, so what it holds cannot be checked", name))
			}
		} else {
			seen := map[*core.Policy]bool{}
			var walk func(refs []*core.Policy)
			walk = func(refs []*core.Policy) {
				for _, ref := range refs {
					if seen[ref] {
						continue
					}
					seen[ref] = true
					for _, l := range evaluatorLeaves(ref.Doc["body"], "/body") {
						judge(l, "/body", " (in the referenced policy "+ref.ID+")")
					}
					// What a referenced policy answers for a child that
					// cannot decide is part of the answer of this one.
					for _, o := range childIndeterminateOutcomes(ref.Doc["body"], "/body") {
						if len(c.IndeterminateOutcome) > 0 && !containsValue(c.IndeterminateOutcome, o.value) {
							out = append(out, fail("NAMESPACE_CONSTRAINT", "/body", "namespace %s requires that what cannot be evaluated answers %s, and the referenced policy %s answers %s for a child that cannot decide", name, oneOf(c.IndeterminateOutcome), ref.ID, show(o.value)))
						}
					}
					for _, u := range unavailableAnswers(ref.Doc["body"], "/body") {
						if len(c.IndeterminateOutcome) == 0 {
							break
						}
						if msg := unavailableRefusal(c.IndeterminateOutcome, u); msg != "" {
							out = append(out, fail("NAMESPACE_CONSTRAINT", "/body", "namespace %s %s, in the referenced policy %s", name, msg, ref.ID))
						}
					}
					walk(ref.References())
				}
			}
			walk(p.References())
		}
	}
	if p == nil {
		return out
	}
	if len(c.DefaultOutcome) > 0 {
		if got, has := p.DefaultOutcome(); !has {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/default", "namespace %s requires a default with the outcome %s, and this policy has no default", name, oneOf(c.DefaultOutcome)))
		} else if !containsValue(c.DefaultOutcome, got) {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/default/outcome", "namespace %s requires the default outcome %s, and this policy's default is %s", name, oneOf(c.DefaultOutcome), show(got)))
		}
	}
	if len(c.IndeterminateOutcome) > 0 {
		// A rule set that answers for a child that cannot decide (ADR-041)
		// gives an outcome in place of INDETERMINATE, so it has to be one
		// the namespace accepts there too, or the requirement is undone.
		for _, o := range childIndeterminateOutcomes(doc["body"], "/body") {
			if !containsValue(c.IndeterminateOutcome, o.value) {
				out = append(out, fail("NAMESPACE_CONSTRAINT", o.path, "namespace %s requires that what cannot be evaluated answers %s, and this rule set answers %s for a child that cannot decide", name, oneOf(c.IndeterminateOutcome), show(o.value)))
			}
		}
		for _, u := range unavailableAnswers(doc["body"], "/body") {
			if msg := unavailableRefusal(c.IndeterminateOutcome, u); msg != "" {
				out = append(out, fail("NAMESPACE_CONSTRAINT", u.path, "namespace %s %s", name, msg))
			}
		}
		if got, has := p.IndeterminateOutcome(); !has {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/onIndeterminate", "namespace %s requires that a policy which cannot be evaluated answers %s, and this policy answers with no outcome (onIndeterminate: %s)", name, oneOf(c.IndeterminateOutcome), show(doc["onIndeterminate"])))
		} else if !containsValue(c.IndeterminateOutcome, got) {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/onIndeterminate", "namespace %s requires that a policy which cannot be evaluated answers %s, and this policy answers %s", name, oneOf(c.IndeterminateOutcome), show(got)))
		}
	}
	return out
}

// referrerNamespaceIssues checks the policies that refer to the policy
// being published or promoted. active is what the environment would run
// after the change, and replace the document of the changed policy when it
// is not stored yet. A referrer carries the leaves and the answers of what
// it refers to, so a change there can break what its namespace requires
// although the referrer itself did not change (ADR-024). Each issue says
// which policy it is about.
func (s *Service) referrerNamespaceIssues(tx Tx, environment string, active map[string]int, changed string, replace map[string]any) (core.Issues, error) {
	opts := core.Options{MaxRules: s.MaxRules, OutcomeTypes: map[string]map[string]any{}, Evaluators: s.Evaluators, AgentReviewPending: true}
	types, err := s.outcomeTypes(tx)
	if err != nil {
		return nil, err
	}
	for name, o := range types {
		opts.OutcomeTypes[name] = o.definition()
	}
	if opts.Models, _, err = s.declarations(tx); err != nil {
		return nil, err
	}
	load := func(id string, version int) (map[string]any, error) {
		if id == changed && replace != nil {
			return replace, nil
		}
		v, err := tx.Version(id, version)
		if err != nil || v == nil {
			return nil, err
		}
		return core.ParseDocument(id+".json", v.Document)
	}
	linker := &core.Linker{Engines: s.Engines, Options: opts, Lookup: func(id string) (map[string]any, error) {
		version := active[id]
		if version == 0 {
			return nil, nil
		}
		doc, err := load(id, version)
		if err != nil || doc == nil {
			return nil, err
		}
		// Next to a shadow version, the version before it keeps answering.
		if mode, _ := doc["mode"].(string); mode == core.ModeShadow {
			behind, err := s.answeringBehind(tx, environment, id, version)
			if err != nil || behind == 0 {
				return doc, err
			}
			return load(id, behind)
		}
		return doc, nil
	}}
	// A promotion puts a stored version where the policies it refers to
	// may be other versions than at its publish, so the promoted policy is
	// checked as well; a publish already validated its own document.
	ids := make([]string, 0, len(active))
	for id := range active {
		if id != changed || replace == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	// Every node is walked once, so a policy that many others share is not
	// walked again for each of them.
	seen := map[*core.Policy]bool{}
	var reaches func(refs []*core.Policy) bool
	reaches = func(refs []*core.Policy) bool {
		for _, r := range refs {
			if seen[r] {
				continue
			}
			seen[r] = true
			if r.ID == changed || reaches(r.References()) {
				return true
			}
		}
		return false
	}
	var out core.Issues
	for _, id := range ids {
		doc, err := load(id, active[id])
		if err != nil {
			return nil, err
		}
		// What answers is checked, and next to it a shadow version, which
		// is evaluated and logged and may become the answer.
		docs := []map[string]any{doc}
		if mode, _ := doc["mode"].(string); mode == core.ModeShadow {
			behind, err := s.answeringBehind(tx, environment, id, active[id])
			if err != nil {
				return nil, err
			}
			if behind != 0 {
				d, err := load(id, behind)
				if err != nil {
					return nil, err
				}
				if d != nil {
					docs = append(docs, d)
				}
			}
		}
		for _, doc := range docs {
			if name, _ := doc["namespace"].(string); name == "" {
				continue
			}
			subject := fmt.Sprintf("the change to %s would leave policy %s, which refers to it, breaking its namespace", changed, id)
			if id == changed {
				subject = fmt.Sprintf("policy %s would break its namespace in %s", id, environment)
			}
			p, issues := linker.Compile(doc)
			if p == nil || issues.HasErrors() {
				// A bundle that cannot load is refused where it is built, but
				// a namespaced policy that cannot be checked is not let
				// through when the change concerns it.
				if id == changed || documentRefers(doc, changed) {
					out = append(out, core.Issue{Severity: "error", Code: "NAMESPACE_CONSTRAINT", Message: subject + ": it cannot be compiled to check it"})
				}
				continue
			}
			if id != changed && !reaches(p.References()) {
				continue
			}
			for _, i := range s.namespaceIssues(doc, p, opts.Models) {
				if i.Severity != "error" {
					continue
				}
				// Naming the referrer discloses nothing: a policy of a namespace can
				// be referred to only from the same namespace or, when it belongs
				// to none, from anywhere (REFERENCE_NAMESPACE), and only a role that
				// holds everywhere changes a policy that belongs to none.
				i.Message = subject + ": " + i.Message
				out = append(out, i)
			}
		}
	}
	return out, nil
}

// docLeaf is an evaluator leaf of a document: unavail is its onUnavailable
// mode (indeterminate when absent), fallback marks the fallback evaluator.
type docLeaf struct {
	path, name, typ, unavail string
	fallback                 bool
}

type childOutcome struct {
	path  string
	value any
}

// childIndeterminateOutcomes finds the outcomes that rule sets of a body
// give for a child that cannot decide (onChildIndeterminate: {outcome}).
func childIndeterminateOutcomes(v any, path string) []childOutcome {
	var out []childOutcome
	switch n := v.(type) {
	case map[string]any:
		if oc, ok := n["onChildIndeterminate"].(map[string]any); ok {
			if val, has := oc["outcome"]; has {
				out = append(out, childOutcome{path + "/onChildIndeterminate/outcome", val})
			}
		}
		keys := make([]string, 0, len(n))
		for k := range n {
			if k != "params" {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			out = append(out, childIndeterminateOutcomes(n[k], path+"/"+k)...)
		}
	case []any:
		for i, e := range n {
			out = append(out, childIndeterminateOutcomes(e, fmt.Sprintf("%s/%d", path, i))...)
		}
	}
	return out
}

// unavailableAnswer is the onUnavailable of an evaluator leaf that answers
// in place of the evaluator: skip, or fixed with its outcome.
type unavailableAnswer struct {
	path  string
	mode  string
	value any
}

// unavailableAnswers finds the leaves whose onUnavailable gives an answer
// by itself (skip and fixed). A leaf that is skipped or answers a fixed
// outcome when its evaluator is down is not INDETERMINATE, so a namespace
// that says what the undecidable answers must judge it too.
func unavailableAnswers(v any, path string) []unavailableAnswer {
	var out []unavailableAnswer
	switch n := v.(type) {
	case map[string]any:
		if n["kind"] == "evaluator" {
			if u, ok := n["onUnavailable"].(map[string]any); ok {
				switch u["mode"] {
				case "skip":
					out = append(out, unavailableAnswer{path + "/onUnavailable", "skip", nil})
				case "fixed":
					out = append(out, unavailableAnswer{path + "/onUnavailable/outcome", "fixed", u["outcome"]})
				}
			}
		}
		keys := make([]string, 0, len(n))
		for k := range n {
			if k != "params" {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			out = append(out, unavailableAnswers(n[k], path+"/"+k)...)
		}
	case []any:
		for i, e := range n {
			out = append(out, unavailableAnswers(e, fmt.Sprintf("%s/%d", path, i))...)
		}
	}
	return out
}

// unavailableRefusal says why a namespace that sets indeterminateOutcome
// refuses an onUnavailable answer, or "" when it accepts it.
func unavailableRefusal(allowed []any, u unavailableAnswer) string {
	switch {
	case u.mode == "skip":
		return fmt.Sprintf("requires that what cannot be evaluated answers %s, and a leaf with onUnavailable skip is passed over when its evaluator does not answer", oneOf(allowed))
	case !containsValue(allowed, u.value):
		return fmt.Sprintf("requires that what cannot be evaluated answers %s, and a leaf with onUnavailable fixed answers %s when its evaluator does not answer", oneOf(allowed), show(u.value))
	}
	return ""
}

// hasPolicyRef reports whether a body has a child that refers to a policy.
func hasPolicyRef(v any) bool {
	switch n := v.(type) {
	case map[string]any:
		if n["kind"] == "policy" {
			return true
		}
		for k, c := range n {
			if k != "params" && hasPolicyRef(c) {
				return true
			}
		}
	case []any:
		for _, e := range n {
			if hasPolicyRef(e) {
				return true
			}
		}
	}
	return false
}

// evaluatorLeaves finds the evaluator leaves in the body of a document,
// with their JSON pointers.
func evaluatorLeaves(v any, path string) []docLeaf {
	var out []docLeaf
	switch n := v.(type) {
	case map[string]any:
		if n["kind"] == "evaluator" {
			name, _ := n["evaluator"].(string)
			typ, _ := n["type"].(string)
			mode := "indeterminate"
			switch u := n["onUnavailable"].(type) {
			case map[string]any:
				if m, _ := u["mode"].(string); m != "" {
					mode = m
				}
			case string:
				mode = u
			}
			out = append(out, docLeaf{path: path, name: name, typ: typ, unavail: mode})
			// The fallback of onUnavailable is asked when the evaluator
			// does not answer: it is a leaf of the same type.
			if u, ok := n["onUnavailable"].(map[string]any); ok && u["mode"] == "fallback" {
				if fb, _ := u["fallback"].(string); fb != "" {
					out = append(out, docLeaf{path: path + "/onUnavailable/fallback", name: fb, typ: typ, unavail: "indeterminate", fallback: true})
				}
			}
		}
		keys := make([]string, 0, len(n))
		for k := range n {
			if k != "params" {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			out = append(out, evaluatorLeaves(n[k], path+"/"+k)...)
		}
	case []any:
		for i, e := range n {
			out = append(out, evaluatorLeaves(e, fmt.Sprintf("%s/%d", path, i))...)
		}
	}
	return out
}

func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	if s, ok := v.(string); ok {
		return s
	}
	return string(b)
}

func oneOf(values []any) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = show(v)
	}
	return strings.Join(parts, " or ")
}

// containsValue compares as JSON values, so that 1 and 1.0 are equal.
func containsValue(values []any, v any) bool {
	norm := func(x any) any {
		b, err := json.Marshal(x)
		if err != nil {
			return x
		}
		var out any
		if json.Unmarshal(b, &out) != nil {
			return x
		}
		return out
	}
	want := norm(v)
	for _, c := range values {
		if reflect.DeepEqual(norm(c), want) {
			return true
		}
	}
	return false
}

// namespaceOfDocument reads the namespace of a stored policy document.
func namespaceOfDocument(document []byte) string {
	var doc struct {
		Namespace string `json:"namespace"`
	}
	_ = json.Unmarshal(document, &doc)
	return doc.Namespace
}

// policyNamespace returns the namespace of a policy: that of its latest
// version, or of its draft while it was never published. found is false
// when the policy does not exist.
func policyNamespace(tx Tx, id string) (namespace string, found bool, err error) {
	latest, err := latestOf(tx, id)
	if err != nil {
		return "", false, err
	}
	if latest != nil {
		return namespaceOfDocument(latest.Document), true, nil
	}
	draft, err := tx.Draft(id)
	if err != nil || draft == nil {
		return "", false, err
	}
	return namespaceOfDocument(draft.Document), true, nil
}

// PolicyNamespace is policyNamespace in a transaction of its own.
func (s *Service) PolicyNamespace(ctx context.Context, id string) (namespace string, found bool, e *Error) {
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		namespace, found, err = policyNamespace(tx, id)
		return err
	})
	if err != nil {
		return "", false, internal(err)
	}
	return namespace, found, nil
}

// documentRefers reports whether a policy document names the policy as a
// child (kind policy), anywhere in its body.
func documentRefers(v any, policy string) bool {
	switch n := v.(type) {
	case map[string]any:
		if k, _ := n["kind"].(string); k == "policy" {
			if id, _ := n["policy"].(string); id == policy {
				return true
			}
		}
		for _, c := range n {
			if documentRefers(c, policy) {
				return true
			}
		}
	case []any:
		for _, c := range n {
			if documentRefers(c, policy) {
				return true
			}
		}
	}
	return false
}

// withAdapterDefaults gives the document the adapter settings its namespace
// holds as defaults, for every setting the policy leaves unset. It returns
// doc's adapters member as it should be, and whether it differs.
func (s *Service) withAdapterDefaults(doc map[string]any) (map[string]any, bool) {
	name, _ := doc["namespace"].(string)
	ns := s.namespace(name)
	if ns == nil || len(ns.Adapters) == 0 {
		return nil, false
	}
	out := map[string]any{}
	if own, ok := doc["adapters"].(map[string]any); ok {
		for k, v := range own {
			if m, ok := v.(map[string]any); ok {
				c := map[string]any{}
				for f, x := range m {
					c[f] = x
				}
				out[k] = c
			}
		}
	}
	changed := false
	for adapter, d := range ns.Adapters {
		m, _ := out[adapter].(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		for f, v := range map[string]string{"onShadowOnly": d.OnShadowOnly, "onIndeterminate": d.OnIndeterminate, "onEscalate": d.OnEscalate, "resultShape": d.ResultShape} {
			if _, set := m[f]; !set && v != "" {
				m[f], changed = v, true
			}
		}
		if len(m) > 0 {
			out[adapter] = m
		}
	}
	return out, changed
}
