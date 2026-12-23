package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/spec"
	"github.com/bassemZohdy/dastur/studioclient"
)

// maxCheckInputs is the most inputs check_policy evaluates in one call.
const maxCheckInputs = 20

// formatTests are the test cases of the example that policy_format shows. They
// are written out here, because the embedded examples hold policies only: a
// test-cases file beside a policy there would fail the policy checks.
const formatTests = `tests:
- name: night is frozen
  input: { hourUtc: 23 }
  expect: { status: FIRED, outcome: HOLD, rule: night-freeze }
- name: day is open
  input: { hourUtc: 12 }
  expect: { status: NOT_APPLICABLE }
- name: a bad hour holds
  input: { hourUtc: 99 }
  expect: { outcome: HOLD, onIndeterminateApplied: true }
`

// draftView is the part of a draft that the tools show: the document, its
// revision and its validation findings, as Studio sends them.
type draftView struct {
	ID             string          `json:"id"`
	Revision       int             `json:"revision"`
	BasedOnVersion int             `json:"basedOnVersion"`
	Document       json.RawMessage `json:"document"`
	Validation     json.RawMessage `json:"validation"`
}

// The inputs of the tools. The SDK makes each field without omitempty required
// and refuses fields it does not know. A pointer tells an absent field from a
// zero value, and the other checks (the id, the version, the number of inputs)
// are made in code, because the schema tags carry only a description.

type emptyIn struct{}

type listPoliciesIn struct {
	Q         *string `json:"q,omitempty" jsonschema:"text to find in the id, description, owner or scope kind of a policy"`
	Namespace *string `json:"namespace,omitempty" jsonschema:"only the policies of this namespace; an empty string asks for the policies that belong to none"`
}

type getPolicyIn struct {
	ID      string `json:"id" jsonschema:"the policy id"`
	Version *int   `json:"version,omitempty" jsonschema:"a published version, 1 or more; without it, the draft"`
}

type checkPolicyIn struct {
	Document map[string]any   `json:"document" jsonschema:"the whole policy document"`
	Inputs   []map[string]any `json:"inputs,omitempty" jsonschema:"at most 20 inputs; each one is evaluated and its decision returned"`
	StandIns map[string]any   `json:"standIns,omitempty" jsonschema:"the answer of each evaluator leaf, by the leaf id, so that it is not asked"`
}

type saveDraftIn struct {
	Document map[string]any `json:"document" jsonschema:"the whole policy document; its id names the policy"`
	Tests    map[string]any `json:"tests,omitempty" jsonschema:"the test cases, a document with a tests list as policy_format shows it; without it the saved cases stay"`
	Revision *int           `json:"revision,omitempty" jsonschema:"the revision get_policy returned for an existing policy, 0 when it has no draft; required for an existing policy"`
	Replace  bool           `json:"replace,omitempty" jsonschema:"overwrite a draft that this session did not save; without it such a draft is refused"`
}

type runTestsIn struct {
	ID string `json:"id" jsonschema:"the policy id"`
}

// policyFormat returns the schema of a policy and of its test cases, and one
// valid example with its test cases. Everything comes from the embedded
// contracts, so the assistant does not have to guess the shape.
func (s *mcpServer) policyFormat(ctx context.Context, _ *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, any, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	policySchema, err := embeddedDocument(spec.PolicySchema)
	if err != nil {
		return nil, nil, err
	}
	testsSchema, err := embeddedDocument(spec.TestCasesSchema)
	if err != nil {
		return nil, nil, err
	}
	example, err := embeddedDocument("examples/valid/single-rule-no-default.yaml")
	if err != nil {
		return nil, nil, err
	}
	tests, err := core.ParseDocument("tests.yaml", []byte(formatTests))
	if err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{
		"policySchema":    policySchema,
		"testCasesSchema": testsSchema,
		"example":         map[string]any{"policy": example, "tests": tests},
		"note":            "Write a document of this shape. The id must match the id rule of policySchema.",
	}, nil
}

// embeddedDocument decodes a contract file of package spec.
func embeddedDocument(name string) (map[string]any, error) {
	raw, err := spec.Files.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", name, err)
	}
	return core.ParseDocument(name, raw)
}

// listPolicies lists the policies, by text or by namespace. An absent
// namespace and an empty one differ, so the parameter is passed on as it was
// given.
func (s *mcpServer) listPolicies(ctx context.Context, _ *mcp.CallToolRequest, in listPoliciesIn) (*mcp.CallToolResult, any, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	query := url.Values{}
	if in.Q != nil {
		query.Set("q", *in.Q)
	}
	if in.Namespace != nil {
		query.Set("namespace", *in.Namespace)
	}
	path := "/v1/policies"
	if enc := query.Encode(); enc != "" {
		path += "?" + enc
	}
	// Studio's answer is passed on as it was written, so a number in it keeps its digits.
	var out json.RawMessage
	if _, err := s.studio.Call(http.MethodGet, path, nil, &out); err != nil {
		return nil, nil, err
	}
	return nil, out, nil
}

// getPolicy returns a draft with its test cases and referrers, or a published
// version with its test cases.
func (s *mcpServer) getPolicy(ctx context.Context, _ *mcp.CallToolRequest, in getPolicyIn) (*mcp.CallToolResult, any, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	if err := checkPolicyID(in.ID); err != nil {
		return nil, nil, err
	}
	base := studioPolicy(in.ID)
	if in.Version != nil {
		if err := checkVersion(*in.Version); err != nil {
			return nil, nil, err
		}
		var version, tests json.RawMessage
		vpath := fmt.Sprintf("%s/versions/%d", base, *in.Version)
		if _, err := s.studio.Call(http.MethodGet, vpath, nil, &version); err != nil {
			return nil, nil, err
		}
		if _, err := s.studio.Call(http.MethodGet, vpath+"/tests", nil, &tests); err != nil {
			return nil, nil, err
		}
		return nil, map[string]any{"version": version, "tests": tests}, nil
	}
	var draft draftView
	if _, err := s.studio.Call(http.MethodGet, base+"/draft", nil, &draft); err != nil {
		return nil, nil, err
	}
	var tests, referrers json.RawMessage
	if _, err := s.studio.Call(http.MethodGet, base+"/tests", nil, &tests); err != nil {
		return nil, nil, err
	}
	if _, err := s.studio.Call(http.MethodGet, base+"/referrers", nil, &referrers); err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{
		"draft":          draft,
		"tests":          tests,
		"referrers":      referrers,
		"revisionToSave": draft.Revision,
		"note": fmt.Sprintf("To save a change, pass revision %d to save_draft. 0 means the policy has no draft yet.",
			draft.Revision),
	}, nil
}

// checkPolicy validates a document and, when it is valid, evaluates each
// input. It stores nothing. An invalid document is a normal answer with its
// findings, not a tool error.
func (s *mcpServer) checkPolicy(ctx context.Context, _ *mcp.CallToolRequest, in checkPolicyIn) (*mcp.CallToolResult, any, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	if len(in.Inputs) > maxCheckInputs {
		return nil, nil, fmt.Errorf("check_policy takes at most %d inputs; got %d", maxCheckInputs, len(in.Inputs))
	}
	var v struct {
		Valid  bool            `json:"valid"`
		Issues json.RawMessage `json:"issues"`
	}
	if _, err := s.studio.Call(http.MethodPost, "/v1/validate", map[string]any{"document": in.Document}, &v); err != nil {
		return nil, nil, err
	}
	if !v.Valid {
		return nil, map[string]any{
			"valid":     false,
			"issues":    v.Issues,
			"decisions": []any{},
			"note":      "The document is invalid, so no input was evaluated. Fix the findings and check again.",
		}, nil
	}
	decisions := make([]map[string]any, 0, len(in.Inputs))
	for _, input := range in.Inputs {
		body := map[string]any{"document": in.Document, "input": input}
		if in.StandIns != nil {
			body["standIns"] = in.StandIns
		}
		var out struct {
			Output json.RawMessage `json:"output"`
		}
		if _, err := s.studio.Call(http.MethodPost, "/v1/test-run", body, &out); err != nil {
			return nil, nil, err
		}
		decisions = append(decisions, map[string]any{"input": input, "output": out.Output})
	}
	answer := map[string]any{"valid": true, "issues": v.Issues, "decisions": decisions}
	if len(in.Inputs) == 0 {
		answer["note"] = "The document is valid. No inputs were given, so no decision was evaluated."
	}
	return nil, answer, nil
}

// saveDraft saves a document as a draft and its test cases when they are
// given. It never publishes. Without replace it refuses to overwrite a draft
// this session did not save, and test cases that were not saved by this
// session. A refusal writes nothing.
func (s *mcpServer) saveDraft(ctx context.Context, _ *mcp.CallToolRequest, in saveDraftIn) (*mcp.CallToolResult, any, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	id, _ := in.Document["id"].(string)
	if err := checkPolicyID(id); err != nil {
		return nil, nil, err
	}
	doc := withoutVersionKey(in.Document)
	tests, err := encodeTests(in.Tests)
	if err != nil {
		return nil, nil, err
	}
	st, err := s.studio.Compare(doc, nil)
	if err != nil {
		return nil, nil, err
	}
	base := studioPolicy(id)
	prev := s.saved[id]
	var saved draftView
	own, replaced := false, false
	if !st.Exists {
		if _, err := s.studio.Call(http.MethodPost, "/v1/policies", map[string]any{"document": doc}, &saved); err != nil {
			return nil, nil, err
		}
	} else {
		if in.Revision == nil {
			return nil, nil, fmt.Errorf("policy %s exists: pass revision, the one get_policy returned (0 when it has no draft)", id)
		}
		if st.Revision > 0 {
			if own, replaced, err = s.guardDraft(id, st, tests != nil, in.Replace); err != nil {
				return nil, nil, err
			}
		}
		body := map[string]any{"document": doc, "revision": *in.Revision}
		if _, err := s.studio.Call(http.MethodPut, base+"/draft", body, &saved); err != nil {
			return nil, nil, err
		}
	}
	// The base for the test cases is what this session last saw stored. It is
	// read again when the cases are new to this session: a new draft, a draft
	// from a published version, or a replace that brings test cases. A save of
	// the document alone keeps the base, and a replace without test cases leaves
	// it unknown, because the cases of the draft were not agreed to.
	rec := savedDraft{revision: saved.Revision, document: doc}
	switch {
	case !st.Exists || st.Revision == 0 || (tests != nil && (in.Replace || !own)):
		canon, err := s.storedBase(id)
		if err != nil {
			return nil, nil, fmt.Errorf("the draft was saved as revision %d, but its test cases could not be read: %w", saved.Revision, err)
		}
		rec.tests = canon
	case own:
		rec.tests = prev.tests
	}
	s.saved[id] = rec
	if tests != nil {
		if _, err := s.studio.Call(http.MethodPut, base+"/tests", tests, nil); err != nil {
			return nil, nil, fmt.Errorf("the draft was saved as revision %d, but its test cases were not saved: %w. "+
				"Call save_draft again with the same document, the test cases and revision %d", saved.Revision, err, saved.Revision)
		}
		canon, err := s.storedBase(id)
		if err != nil {
			return nil, nil, fmt.Errorf("the test cases were saved, but could not be read back: %w", err)
		}
		rec.tests = canon
		s.saved[id] = rec
	}
	changes := st.Changes
	if changes == nil {
		changes = []core.Change{}
	}
	return nil, map[string]any{
		"id":         id,
		"revision":   saved.Revision,
		"validation": saved.Validation,
		"changes":    changes,
		"testsSaved": tests != nil,
		"replaced":   replaced,
		"note":       "Saved as a draft. Nothing is live until a person compares it with the published version and publishes it in Studio.",
	}, nil
}

// guardDraft decides whether a save may overwrite the stored draft. The draft is
// this session's only when Studio's revision is the one it saved and the stored
// document says what it saved. Test cases are checked only when the save
// brings some and replace is not set. It reports whether the draft is this
// session's, and whether a draft that was not its own is being replaced.
func (s *mcpServer) guardDraft(id string, st *studioclient.State, withTests, replace bool) (own, replaced bool, err error) {
	own, err = s.ownsDraft(id, st)
	if err != nil {
		return false, false, err
	}
	if !own {
		if !replace {
			return false, false, refusedDraft(id, st)
		}
		return false, true, nil
	}
	if !withTests || replace {
		return true, false, nil
	}
	same, err := s.testsAsSaved(id)
	if err != nil {
		return true, false, err
	}
	if !same {
		return true, false, fmt.Errorf("the draft of %s (revision %d) is unchanged, but the stored test cases were not saved by this session, so they were not replaced. "+
			"To overwrite them, call save_draft again with replace true", id, st.Revision)
	}
	return true, false, nil
}

// ownsDraft reports whether the stored draft is the one this session saved.
func (s *mcpServer) ownsDraft(id string, st *studioclient.State) (bool, error) {
	rec, ok := s.saved[id]
	if !ok || rec.revision != st.Revision {
		return false, nil
	}
	diff, err := s.studio.Compare(rec.document, nil)
	if err != nil {
		return false, err
	}
	return len(diff.Changes) == 0, nil
}

// testsAsSaved reports whether the stored test cases are the ones this session
// last saw stored. Without a record, they are not known to be its own.
func (s *mcpServer) testsAsSaved(id string) (bool, error) {
	rec := s.saved[id]
	if rec.tests == nil {
		return false, nil
	}
	list, err := s.storedTests(id)
	if err != nil {
		return false, err
	}
	now, err := canonicalJSON(list)
	if err != nil {
		return false, err
	}
	return bytes.Equal(now, rec.tests), nil
}

// storedBase returns the test cases Studio holds now, in canonical form, as the
// base for the next comparison.
func (s *mcpServer) storedBase(id string) ([]byte, error) {
	list, err := s.storedTests(id)
	if err != nil {
		return nil, err
	}
	return canonicalJSON(list)
}

// storedTests returns the test cases Studio holds for the draft, as the list.
func (s *mcpServer) storedTests(id string) (json.RawMessage, error) {
	var got struct {
		Tests json.RawMessage `json:"tests"`
	}
	if _, err := s.studio.Call(http.MethodGet, studioPolicy(id)+"/tests", nil, &got); err != nil {
		return nil, err
	}
	return got.Tests, nil
}

// canonicalJSON renders a JSON value in one form: keys sorted, and numbers as
// written, so that two values compare equal exactly when they say the same.
func canonicalJSON(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 {
		return []byte("null"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// refusedDraft is the refusal for a draft that this session did not save. It
// lists what saving would overwrite.
func refusedDraft(id string, st *studioclient.State) error {
	what := core.FormatDiff(st.Changes)
	if what == "" {
		what = "(the document is the same; the test cases and the revision would change)\n"
	}
	return fmt.Errorf("the draft of %s (revision %d) was not saved by this session, so it was not changed. "+
		"To overwrite it, call save_draft again with replace true. What would change:\n%s", id, st.Revision, what)
}

// runTests runs the saved test cases of a draft and reports the results.
func (s *mcpServer) runTests(ctx context.Context, _ *mcp.CallToolRequest, in runTestsIn) (*mcp.CallToolResult, any, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	if err := checkPolicyID(in.ID); err != nil {
		return nil, nil, err
	}
	// The outputs stay raw: a typed copy would drop what it does not know, and
	// change the numbers in it.
	var rep reportAnswer
	if _, err := s.studio.Call(http.MethodPost, studioPolicy(in.ID)+"/tests/run", nil, &rep); err != nil {
		return nil, nil, err
	}
	return nil, rep.forAssistant(), nil
}

// reportAnswer is Studio's test report, with each output kept as written.
type reportAnswer struct {
	Passed   bool            `json:"passed"`
	Total    int             `json:"total"`
	Failed   int             `json:"failed"`
	Results  []caseAnswer    `json:"results"`
	Coverage json.RawMessage `json:"coverage"`
}

// caseAnswer is one test case in a report. The output is kept for a failed
// case only, because it is what explains the failure.
type caseAnswer struct {
	Name     string          `json:"name"`
	Passed   bool            `json:"passed"`
	Failures []string        `json:"failures,omitempty"`
	Output   json.RawMessage `json:"output,omitempty"`
}

// forAssistant keeps the output of a failed case only.
func (r reportAnswer) forAssistant() map[string]any {
	cases := make([]caseAnswer, 0, len(r.Results))
	for _, c := range r.Results {
		if c.Passed {
			c.Output = nil
		}
		cases = append(cases, c)
	}
	return map[string]any{
		"passed":   r.Passed,
		"total":    r.Total,
		"failed":   r.Failed,
		"results":  cases,
		"coverage": r.Coverage,
	}
}

// encodeTests turns the test-cases document of a tool call into JSON for
// Studio, after the same checks the command line makes. nil stays nil: the
// saved cases are then left alone.
func encodeTests(tests map[string]any) (json.RawMessage, error) {
	if tests == nil {
		return nil, nil
	}
	raw, err := json.Marshal(tests)
	if err != nil {
		return nil, err
	}
	if _, err := core.ParseTestCases("tests.json", raw); err != nil {
		return nil, fmt.Errorf("the test cases are not valid: %w", err)
	}
	return raw, nil
}

// withoutVersionKey returns the document without its version. Studio assigns
// the version on publish, so the author's copy never carries one.
func withoutVersionKey(doc map[string]any) map[string]any {
	out := make(map[string]any, len(doc))
	for k, v := range doc {
		if k != "version" {
			out[k] = v
		}
	}
	return out
}

// studioPolicy is the path of a policy in Studio's API. The id is checked
// before it gets here, so it cannot change the path.
func studioPolicy(id string) string { return "/v1/policies/" + url.PathEscape(id) }

// checkVersion refuses a version that Studio cannot have.
func checkVersion(v int) error {
	if v < 1 {
		return fmt.Errorf("version must be 1 or more; got %d", v)
	}
	return nil
}

// policyIDRule is the id pattern and length of spec/policy.schema.json, read
// from the schema so that the command line and the schema cannot disagree.
var policyIDRule = sync.OnceValues(loadPolicyIDRule)

// idRule is the id rule of the policy schema: its pattern and its length.
type idRule struct {
	pattern *regexp.Regexp
	maxLen  int
}

// loadPolicyIDRule reads the id rule from the embedded policy schema.
func loadPolicyIDRule() (idRule, error) {
	schema, err := embeddedDocument(spec.PolicySchema)
	if err != nil {
		return idRule{}, err
	}
	props, _ := schema["properties"].(map[string]any)
	id, _ := props["id"].(map[string]any)
	pattern, _ := id["pattern"].(string)
	// The decoder keeps numbers as json.Number, whose text is the number.
	maxLen, err := strconv.Atoi(fmt.Sprint(id["maxLength"]))
	if pattern == "" || err != nil {
		return idRule{}, errors.New("the policy schema has no id pattern or length")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return idRule{}, fmt.Errorf("the policy schema id pattern: %w", err)
	}
	return idRule{pattern: re, maxLen: maxLen}, nil
}

// checkPolicyID refuses an id that the policy schema refuses, so that a
// value such as ".." never reaches a request path.
func checkPolicyID(id string) error {
	rule, err := policyIDRule()
	if err != nil {
		return err
	}
	if id == "" || len(id) > rule.maxLen || !rule.pattern.MatchString(id) {
		return fmt.Errorf("%q is not a policy id: lower case letters and digits, with single hyphens between them, starting with a letter, at most %d characters", id, rule.maxLen)
	}
	return nil
}
