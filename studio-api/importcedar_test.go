package studio

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// FEAT-018.5: POST /v1/import?from=cedar takes a JSON body with the Cedar
// policy set as text and the mapping of its request. One policy set is one
// draft; it goes through the same import as a DMN file.

// cedarFixture reads a Cedar file of the importer's testdata.
func cedarFixture(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// cedarBody is the body of a Cedar import: the policy set and the mapping.
func cedarBody(source string, mapping map[string]any) map[string]any {
	return map[string]any{"source": source, "mapping": mapping}
}

const accessFile = "importer/cedarcheck/testdata/cedar/access.cedar"

var docsAccess = map[string]any{"policyId": "docs-access"}

// standingWarnings are the three warnings every Cedar draft carries.
var standingWarnings = []string{"CEDAR_ERROR_SKIPPED", "ENTITY_DATA_NOT_IMPORTED", "EQUIVALENCE_NOT_CHECKED"}

func TestImportCedarMakesOneDraft(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, _, raw := c.do("POST", "/v1/import?from=cedar", cedarBody(cedarFixture(t, accessFile), docsAccess))
		if s != 200 || m["applied"] != true || resultsOf(m) != "docs-access:created" {
			t.Fatalf("import: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		if src, _ := m["source"].(map[string]any); src["language"] != "cedar" || src["subset"] != "cedar/1" {
			t.Errorf("source: %v", m["source"])
		}
		entry := entryOf(t, m, "docs-access")
		for _, code := range standingWarnings {
			if !contains(findingsOf(entry, "warnings"), code) {
				t.Errorf("warnings %v lack %s", findingsOf(entry, "warnings"), code)
			}
		}
		doc, _ := draftOfPolicy(t, c, "docs-access")
		body := doc["body"].(map[string]any)
		rules := body["rules"].([]any)
		if doc["id"] != "docs-access" || doc["mode"] != "shadow" || body["combinator"] != "deny-overrides" || doc["default"].(map[string]any)["outcome"] != "DENY" {
			t.Errorf("the draft: %v", doc)
		}
		if len(rules) != 3 || rules[0].(map[string]any)["id"] != "own-docs" || rules[2].(map[string]any)["then"].(map[string]any)["outcome"] != "DENY" {
			t.Errorf("rules: %v", rules)
		}
		if s, _, _, _ := c.do("GET", "/v1/policies/docs-access/import", nil); s != 200 {
			t.Errorf("the origin of the draft: %d", s)
		}
	})
}

func TestImportCedarDryRunStoresNothing(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, _, raw := c.do("POST", "/v1/import?from=cedar&dryRun=true", cedarBody(cedarFixture(t, accessFile), docsAccess))
		if s != 200 || m["dryRun"] != true || m["applied"] != false || resultsOf(m) != "docs-access:created" {
			t.Fatalf("dry run: %d %s", s, raw)
		}
		if got := policyIDs(t, c); got != "" {
			t.Errorf("a dry run stored %q", got)
		}
	})
}

// A policy set outside the subset is refused as a whole, and nothing is stored.
func TestImportCedarRefusedSetStoresNothing(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	s, m, _, raw := c.do("POST", "/v1/import?from=cedar", cedarBody(cedarFixture(t, "importer/testdata/cedar/refused-scope.cedar"), docsAccess))
	if s != 200 || m["applied"] != false || resultsOf(m) != "docs-access:refused" {
		t.Fatalf("refused set: %d %s", s, raw)
	}
	conforms(t, "import report", api+"ImportReport", raw)
	if r := findingsOf(entryOf(t, m, "docs-access"), "refusals"); len(r) == 0 {
		t.Errorf("the refusal is reported: %s", raw)
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a refused set stored %q", got)
	}
}

// A syntax error is MALFORMED_REQUEST with its line and column, and nothing is stored.
func TestImportCedarSyntaxErrorIsMalformed(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	s, m, _, raw := c.do("POST", "/v1/import?from=cedar", cedarBody(cedarFixture(t, "importer/testdata/cedar/syntax.cedar"), docsAccess))
	if s != 400 || code(m) != "MALFORMED_REQUEST" || !strings.Contains(string(raw), "line") || !strings.Contains(string(raw), "column") {
		t.Fatalf("syntax error: %d %s", s, raw)
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a syntax error stored %q", got)
	}
}

// The body must hold the source and a policy id, and be JSON.
func TestImportCedarBodyIsChecked(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	source := cedarFixture(t, accessFile)
	cases := map[string]any{
		"no policy id":              cedarBody(source, map[string]any{}),
		"no source":                 map[string]any{"mapping": docsAccess},
		"a bad policy id":           cedarBody(source, map[string]any{"policyId": "Not A Valid Id"}),
		"no mapping":                map[string]any{"source": source},
		"a source that is not text": map[string]any{"source": 7, "mapping": docsAccess},
	}
	for name, body := range cases {
		if s, m, _, raw := c.do("POST", "/v1/import?from=cedar", body); s != 400 || code(m) != "MALFORMED_REQUEST" {
			t.Errorf("%s: %d %s", name, s, raw)
		}
	}
	if s, m, _, raw := c.do("POST", "/v1/import?from=cedar", "permit (principal, action, resource);", "Content-Type", "text/plain"); s != 400 || code(m) != "MALFORMED_REQUEST" {
		t.Errorf("not JSON: %d %s", s, raw)
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a rejected body stored %q", got)
	}
}

// The mapping says where the request is; the paths of the draft follow it.
func TestImportCedarCustomMapping(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	mapping := map[string]any{"policyId": "docs-access", "principal": map[string]any{"type": "who.kind", "id": "who.key", "attributes": "who.props"}}
	if s, _, _, raw := c.do("POST", "/v1/import?from=cedar", cedarBody(cedarFixture(t, accessFile), mapping)); s != 200 {
		t.Fatalf("import: %d %s", s, raw)
	}
	doc, _ := draftOfPolicy(t, c, "docs-access")
	raw, _ := json.Marshal(doc)
	if strings.Contains(string(raw), `"subject`) {
		t.Errorf("the principal follows the mapping: %s", raw)
	}
	props := doc["inputSchema"].(map[string]any)["properties"].(map[string]any)
	if _, ok := props["who"]; !ok {
		t.Errorf("the input schema has the mapped path: %v", props)
	}
}

// The namespace of a Cedar draft is the caller's, checked as for a DMN file.
func TestImportCedarNamespace(t *testing.T) {
	iss, c := newOIDCStudio(t, withNamespaces(t))
	admin := c.as(iss, "ada", "admin")
	secAuthor := c.as(iss, "dana", "author@security")
	body := cedarBody(cedarFixture(t, accessFile), docsAccess)
	if s, m, _, raw := secAuthor.do("POST", "/v1/import?from=cedar&namespace=pricing", body); s != 200 || m["applied"] != false || !strings.Contains(string(raw), "FORBIDDEN") {
		t.Fatalf("another namespace: %d %s", s, raw)
	}
	if got := policyIDs(t, admin); got != "" {
		t.Errorf("nothing stored: %q", got)
	}
	if s, m, _, raw := admin.do("POST", "/v1/import?from=cedar&namespace=pricing", body); s != 200 || m["applied"] != true {
		t.Fatalf("pricing: %d %s", s, raw)
	}
	if doc, _ := draftOfPolicy(t, admin, "docs-access"); doc["namespace"] != "pricing" {
		t.Errorf("namespace of the draft: %v", doc["namespace"])
	}
}

func TestImportCedarOnExisting(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	body := cedarBody(cedarFixture(t, accessFile), docsAccess)
	if s, _, _, raw := c.do("POST", "/v1/import?from=cedar", body); s != 200 {
		t.Fatalf("first: %d %s", s, raw)
	}
	if s, m, _, raw := c.do("POST", "/v1/import?from=cedar", body); s != 200 || m["applied"] != false || resultsOf(m) != "docs-access:conflict" {
		t.Fatalf("conflict: %d %s", s, raw)
	}
	if s, m, _, raw := c.do("POST", "/v1/import?from=cedar&onExisting=skip", body); s != 200 || resultsOf(m) != "docs-access:skipped" {
		t.Fatalf("skip: %d %s", s, raw)
	}
	if s, m, _, raw := c.do("POST", "/v1/import?from=cedar&onExisting=replace", body); s != 200 || resultsOf(m) != "docs-access:replaced" {
		t.Fatalf("replace: %d %s", s, raw)
	}
}

// The audit entry of a Cedar draft names its language and subset, and has no decision;
// the origin reads the same, with no decision either.
func TestImportCedarAuditAndOrigin(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	if s, _, _, raw := c.do("POST", "/v1/import?from=cedar", cedarBody(cedarFixture(t, accessFile), docsAccess)); s != 200 {
		t.Fatalf("import: %d %s", s, raw)
	}
	_, m, _, raw := c.do("GET", "/v1/audit", nil)
	var details map[string]any
	for _, e := range m["entries"].([]any) {
		if e := e.(map[string]any); e["action"] == ActionImport && e["policy"] == "docs-access" {
			details = e["details"].(map[string]any)
		}
	}
	if details == nil {
		t.Fatalf("no policy.import entry: %s", raw)
	}
	if details["language"] != "cedar" || details["subset"] != "cedar/1" {
		t.Errorf("source in the entry: %v", details)
	}
	if _, has := details["decision"]; has {
		t.Errorf("a Cedar entry has no decision: %v", details)
	}
	if w, _ := details["warnings"].([]any); len(w) < 3 {
		t.Errorf("warnings in the entry: %v", details["warnings"])
	}
	s, o, _, raw := c.do("GET", "/v1/policies/docs-access/import", nil)
	if s != 200 {
		t.Fatalf("origin: %d %s", s, raw)
	}
	conforms(t, "import origin", api+"ImportOrigin", raw)
	if o["language"] != "cedar" || o["subset"] != "cedar/1" || o["revision"] != float64(1) {
		t.Errorf("origin: %v", o)
	}
	if _, has := o["decision"]; has {
		t.Errorf("origin of a Cedar draft has no decision: %v", o)
	}
}

func TestImportFromNamesTheLanguages(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	s, m, _, raw := c.do("POST", "/v1/import?from=xml", cedarBody("x", docsAccess))
	if s != 400 || code(m) != "MALFORMED_REQUEST" || !strings.Contains(string(raw), "dmn") || !strings.Contains(string(raw), "cedar") {
		t.Errorf("unknown from: %d %s", s, raw)
	}
}

func TestImportCedarPolicySetTooLarge(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_LIMITS_MAX_POLICY_BYTES=1024")
	source := "// " + strings.Repeat("x", 2000) + "\n" + cedarFixture(t, accessFile)
	if s, m, _, raw := c.do("POST", "/v1/import?from=cedar", cedarBody(source, docsAccess)); s != 413 || code(m) != "REQUEST_TOO_LARGE" {
		t.Errorf("%d %s", s, raw)
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a too large set stored %q", got)
	}
}
