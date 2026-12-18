package studioclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

// The import and export of rules (TASK-031): the rules of a policy's top
// level rule set, as a file of their own, so that a set of rules can move
// between policies. The Studio UI does the same on the editor document
// (studio-ui/src/rules.ts); keep the two in step.

// RulesFormat is the value of "format" in a rules file.
const RulesFormat = "dastur.rules/v1"

const maxNodeID = 63

// RulesFile is a rules file: { "format", "combinator"?, "rules": [...] }.
type RulesFile struct {
	Format     string           `json:"format"`
	Combinator string           `json:"combinator,omitempty"`
	Rules      []map[string]any `json:"rules"`
}

var combinators = []string{"deny-overrides", "first-match", "permit-overrides", "priority", "sum", "max"}

// ParseRulesFile reads a rules file and checks its shape. The rules
// themselves are checked by Studio's validation once they are in a draft.
func ParseRulesFile(raw []byte) (*RulesFile, error) {
	var rf RulesFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rf); err != nil {
		return nil, fmt.Errorf("not a rules file: %w", err)
	}
	if rf.Format != RulesFormat {
		return nil, fmt.Errorf("unsupported format %q: a rules file says %q", rf.Format, RulesFormat)
	}
	if len(rf.Rules) == 0 {
		return nil, errors.New("the rules file has no rules")
	}
	if rf.Combinator != "" && !slices.Contains(combinators, rf.Combinator) {
		return nil, fmt.Errorf("unknown combinator %q", rf.Combinator)
	}
	for i, r := range rf.Rules {
		if id, _ := r["id"].(string); id == "" {
			return nil, fmt.Errorf("rule %d has no id", i+1)
		}
	}
	return &rf, nil
}

// RulesOf is the rules file of a policy document's top level rule set.
func RulesOf(doc map[string]any) (*RulesFile, error) {
	body, _ := doc["body"].(map[string]any)
	rules, _ := body["rules"].([]any)
	if body["kind"] != "ruleSet" {
		return nil, errors.New("the policy body is not a rule set: only a rule set has rules to export")
	}
	rf := &RulesFile{Format: RulesFormat, Rules: []map[string]any{}}
	rf.Combinator, _ = body["combinator"].(string)
	for _, r := range rules {
		m, ok := r.(map[string]any)
		if !ok {
			return nil, errors.New("a rule is not an object")
		}
		rf.Rules = append(rf.Rules, m)
	}
	return rf, nil
}

// Rename is a rule id that was changed because the policy has it.
type Rename struct{ From, To string }

// idsOf adds the id of a node and of the nodes below it: rules of rule
// sets and rows of tables.
func idsOf(node any, used map[string]bool) {
	m, ok := node.(map[string]any)
	if !ok {
		return
	}
	if id, ok := m["id"].(string); ok {
		used[id] = true
	}
	for _, key := range []string{"rules", "rows"} {
		if list, ok := m[key].([]any); ok {
			for _, n := range list {
				idsOf(n, used)
			}
		}
	}
}

func uniqueID(id string, used map[string]bool) string {
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		base := id
		if len(base)+len(suffix) > maxNodeID {
			base = base[:maxNodeID-len(suffix)]
		}
		if cand := base + suffix; !used[cand] {
			return cand
		}
	}
}

// renameClashes gives each node whose id is used a numeric suffix, and
// records the id as used. It goes through nested rules and rows.
func renameClashes(node map[string]any, used map[string]bool, renamed *[]Rename) {
	if id, ok := node["id"].(string); ok {
		if used[id] {
			to := uniqueID(id, used)
			*renamed = append(*renamed, Rename{From: id, To: to})
			node["id"], id = to, to
		}
		used[id] = true
	}
	for _, key := range []string{"rules", "rows"} {
		if list, ok := node[key].([]any); ok {
			for _, n := range list {
				if m, ok := n.(map[string]any); ok {
					renameClashes(m, used, renamed)
				}
			}
		}
	}
}

// Merge puts the rules of the file into the top level rule set of doc: at
// the end, or in place of its rules with replace (and the file's
// combinator, if it has one, becomes the set's). A rule id that the policy
// has already, or that an earlier rule of the file has, gets a numeric
// suffix; the renamed ids are returned. doc is changed only on success.
func (rf *RulesFile) Merge(doc map[string]any, replace bool) ([]Rename, error) {
	body, _ := doc["body"].(map[string]any)
	if body["kind"] != "ruleSet" {
		return nil, errors.New("the policy body is not a rule set: rules can be imported into a rule set only")
	}
	existing, _ := body["rules"].([]any)
	used := map[string]bool{}
	if id, ok := body["id"].(string); ok {
		used[id] = true
	}
	if !replace {
		for _, r := range existing {
			idsOf(r, used)
		}
	}
	// What the policy has outside its body (none) does not clash: node ids
	// are those of the body.
	var renamed []Rename
	add := make([]any, 0, len(rf.Rules))
	for _, r := range rf.Rules {
		var cp map[string]any
		raw, _ := json.Marshal(r)
		if err := json.Unmarshal(raw, &cp); err != nil {
			return nil, err
		}
		renameClashes(cp, used, &renamed)
		add = append(add, cp)
	}
	if replace {
		body["rules"] = add
		if rf.Combinator != "" {
			body["combinator"] = rf.Combinator
		}
	} else {
		body["rules"] = append(existing, add...)
	}
	return renamed, nil
}

// ExportRules reads the rules of the policy's draft, or of its latest
// version when it has no draft.
func (c *Client) ExportRules(id string) (*RulesFile, error) {
	var draft draftView
	if _, err := c.Call(http.MethodGet, policyPath(id)+"/draft", nil, &draft); err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(draft.Document, &doc); err != nil {
		return nil, fmt.Errorf("the document Studio has for %s: %w", id, err)
	}
	return RulesOf(doc)
}

// RulesImported is what ImportRules did.
type RulesImported struct {
	Revision int
	Renamed  []Rename
	// Errors are the validation errors of the saved draft, as "path code:
	// message". The draft is saved with them; the author fixes them.
	Errors []string
}

// ImportRules adds the rules to the draft of the policy, or replaces its
// rules, and saves the draft. A policy without a draft gets one started
// from its latest version, as the editor does. Nothing is published.
func (c *Client) ImportRules(id string, rf *RulesFile, replace bool) (*RulesImported, error) {
	var draft draftView
	if _, err := c.Call(http.MethodGet, policyPath(id)+"/draft", nil, &draft); err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(draft.Document, &doc); err != nil {
		return nil, fmt.Errorf("the document Studio has for %s: %w", id, err)
	}
	renamed, err := rf.Merge(doc, replace)
	if err != nil {
		return nil, err
	}
	revision, errs, err := c.saveDraft(id, doc, draft.Revision)
	if err != nil {
		return nil, err
	}
	out := &RulesImported{Revision: revision, Renamed: renamed, Errors: errs}
	return out, nil
}

// saveDraft saves doc as the next revision of the policy's draft. It returns
// the new revision and the validation errors of the saved draft, as "path
// code: message".
func (c *Client) saveDraft(id string, doc map[string]any, revision int) (int, []string, error) {
	var saved struct {
		Revision   int `json:"revision"`
		Validation struct {
			Issues []struct {
				Severity string `json:"severity"`
				Code     string `json:"code"`
				Path     string `json:"path"`
				Message  string `json:"message"`
			} `json:"issues"`
		} `json:"validation"`
	}
	if _, err := c.Call(http.MethodPut, policyPath(id)+"/draft", map[string]any{"document": doc, "revision": revision}, &saved); err != nil {
		return 0, nil, err
	}
	var errs []string
	for _, i := range saved.Validation.Issues {
		if i.Severity == "error" {
			text := i.Code + ": " + i.Message
			if i.Path != "" {
				text = i.Path + " " + text
			}
			errs = append(errs, text)
		}
	}
	return saved.Revision, errs, nil
}
