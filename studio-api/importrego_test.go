package studio

import (
	"os"
	"strings"
	"testing"
)

// The Rego import (FEAT-026.2, ADR-044, subset rego/1): POST /v1/import?from=rego
// takes the Rego module itself. Each rule name of the module is one draft,
// named by its package and rule; a refused rule is reported and the others go on.

// postRego sends a Rego module to the import route; the body is text, not JSON.
func postRego(c client, path string, file []byte) (int, map[string]any, []byte) {
	s, m, _, raw := c.do("POST", path, file, "Content-Type", "text/plain")
	return s, m, raw
}

// regoFixture reads a Rego module of this package's testdata.
func regoFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/rego/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestImportRegoMakesDrafts(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, raw := postRego(c, "/v1/import?from=rego", regoFixture(t, "authz.rego"))
		if s != 200 || m["applied"] != true || resultsOf(m) != "authz-allow:created authz-large-payment:created" {
			t.Fatalf("import: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		if src, _ := m["source"].(map[string]any); src["language"] != "rego" || src["subset"] != "rego/1" {
			t.Errorf("source: %v", m["source"])
		}
		for _, id := range []string{"authz-allow", "authz-large-payment"} {
			doc, _ := draftOfPolicy(t, c, id)
			if doc["id"] != id || doc["mode"] != "shadow" || doc["language"] != "cel@1" {
				t.Errorf("%s: the draft %v", id, doc)
			}
			if _, has := doc["namespace"]; has {
				t.Errorf("%s: a file without a namespace gives no namespace: %v", id, doc["namespace"])
			}
		}
		// Drafts only: nothing is published.
		if _, d, _, _ := c.do("GET", "/v1/policies/authz-allow", nil); d["hasDraft"] != true || d["latestVersion"] != nil {
			t.Errorf("an import creates drafts only: %v", d)
		}
	})
}

func TestImportRegoDryRunStoresNothing(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, raw := postRego(c, "/v1/import?from=rego&dryRun=true", regoFixture(t, "authz.rego"))
		if s != 200 || m["dryRun"] != true || m["applied"] != false || resultsOf(m) != "authz-allow:created authz-large-payment:created" {
			t.Fatalf("dry run: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		if got := policyIDs(t, c); got != "" {
			t.Errorf("a dry run stored %q", got)
		}
	})
}

// A refused rule is reported and stored nowhere; the other rule is stored.
func TestImportRegoRefusedRuleDoesNotStopOthers(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, raw := postRego(c, "/v1/import?from=rego", regoFixture(t, "one-refused.rego"))
		if s != 200 || m["applied"] != true || resultsOf(m) != "authz-allow:created authz-limit:refused" {
			t.Fatalf("import: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		if r := findingsOf(entryOf(t, m, "authz-limit"), "refusals"); !contains(r, "FUNCTION") {
			t.Errorf("the refusal is reported: %s", raw)
		}
		if s, _, _, _ := c.do("GET", "/v1/policies/authz-limit", nil); s != 404 {
			t.Errorf("a refused rule is stored: %d", s)
		}
		if got := policyIDs(t, c); got != "authz-allow" {
			t.Errorf("stored %q, want only the translated rule", got)
		}
	})
}

// When every rule is refused, nothing is applied, and the report says so.
func TestImportRegoAllRefusedIsNotApplied(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, raw := postRego(c, "/v1/import?from=rego", regoFixture(t, "all-refused.rego"))
		if s != 200 || m["applied"] != false || resultsOf(m) != "authz-limit:refused" {
			t.Fatalf("import: %d %s", s, raw)
		}
		if got := policyIDs(t, c); got != "" {
			t.Errorf("stored %q", got)
		}
	})
}

// The namespace of the drafts is the caller's, and it is checked as the DMN import checks it.
func TestImportRegoNamespace(t *testing.T) {
	iss, c := newOIDCStudio(t, withNamespaces(t))
	admin := c.as(iss, "ada", "admin")
	secAuthor := c.as(iss, "dana", "author@security")
	file := regoFixture(t, "authz.rego")

	s, m, raw := postRego(secAuthor, "/v1/import?from=rego&namespace=pricing", file)
	if s != 200 || m["applied"] != false || !strings.Contains(string(raw), "FORBIDDEN") {
		t.Fatalf("another namespace: %d %s", s, raw)
	}
	if got := policyIDs(t, admin); got != "" {
		t.Errorf("nothing stored: %q", got)
	}
	s, m, raw = postRego(admin, "/v1/import?from=rego&namespace=pricing", file)
	if s != 200 || m["applied"] != true {
		t.Fatalf("pricing: %d %s", s, raw)
	}
	if doc, _ := draftOfPolicy(t, admin, "authz-allow"); doc["namespace"] != "pricing" {
		t.Errorf("namespace of the draft: %v", doc["namespace"])
	}
}

// A module with a syntax error is a 400 with the line and the column, and nothing is stored.
func TestImportRegoSyntaxErrorIsMalformed(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	s, m, raw := postRego(c, "/v1/import?from=rego", regoFixture(t, "broken.rego"))
	if s != 400 || code(m) != "MALFORMED_REQUEST" {
		t.Fatalf("%d %s", s, raw)
	}
	if !strings.Contains(string(raw), "line") || !strings.Contains(string(raw), "column") {
		t.Errorf("the message gives the line and the column: %s", raw)
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a broken module stored %q", got)
	}
}

func TestImportRegoPolicyTooLarge(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_LIMITS_MAX_POLICY_BYTES=1024")
	file := []byte("# " + strings.Repeat("x", 2000) + "\n" + string(regoFixture(t, "authz.rego")))
	s, m, raw := postRego(c, "/v1/import?from=rego", file)
	if s != 413 || code(m) != "REQUEST_TOO_LARGE" {
		t.Fatalf("%d %s", s, raw)
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a too large module stored %q", got)
	}
}

func TestImportRegoBodyIsLimited(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_INTERFACES_MAX_REQUEST_BYTES=2048")
	file := []byte("# " + strings.Repeat("x", 4000) + "\n" + string(regoFixture(t, "authz.rego")))
	if s, m, _ := postRego(c, "/v1/import?from=rego", file); s != 413 || code(m) != "REQUEST_TOO_LARGE" {
		t.Errorf("%d %v", s, m)
	}
}

func TestImportRegoRejectsWhatIsNotRego(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	if s, m, raw := postRego(c, "/v1/import?from=rego", []byte(`{"id": "x"}`)); s != 400 || code(m) != "MALFORMED_REQUEST" {
		t.Errorf("a JSON policy is not Rego: %d %s", s, raw)
	}
	if s, m, raw := postRego(c, "/v1/import?from=xml", regoFixture(t, "authz.rego")); s != 400 || code(m) != "MALFORMED_REQUEST" || !strings.Contains(string(raw), "rego") {
		t.Errorf("an unknown from is refused and names rego: %d %s", s, raw)
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a rejected file stored %q", got)
	}
}

func TestImportRegoAudit(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		postRego(c, "/v1/import?from=rego", regoFixture(t, "one-refused.rego"))
		_, m, _, raw := c.do("GET", "/v1/audit", nil)
		conforms(t, "audit", "studio-api.openapi.yaml#/paths/~1v1~1audit/get/responses/200/content/application~1json/schema", raw)
		var found map[string]any
		for _, e := range m["entries"].([]any) {
			if e := e.(map[string]any); e["action"] == ActionImport && e["policy"] == "authz-allow" {
				found = e["details"].(map[string]any)
			}
		}
		if found == nil {
			t.Fatalf("no policy.import entry for authz-allow: %s", raw)
		}
		if found["language"] != "rego" || found["subset"] != "rego/1" || found["decision"] != "authz.allow" {
			t.Errorf("source in the entry: %v", found)
		}
		if warnings, _ := found["warnings"].([]any); len(warnings) == 0 {
			t.Errorf("no warnings in the entry: %v", found)
		}
	})
}

// The origin of a Rego draft names the language and the rule it came from.
func TestImportRegoOrigin(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	postRego(c, "/v1/import?from=rego", regoFixture(t, "authz.rego"))
	s, o, _, raw := c.do("GET", "/v1/policies/authz-allow/import", nil)
	if s != 200 || o["language"] != "rego" || o["subset"] != "rego/1" || o["decision"] != "authz.allow" {
		t.Fatalf("origin: %d %s", s, raw)
	}
}
