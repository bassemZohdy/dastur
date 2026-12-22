package studio

import (
	"os"
	"strings"
	"testing"
)

// The DMN import (FEAT-018.2): POST /v1/import?from=dmn takes the DMN file
// itself, translates each decision with the importer and stores the
// translated ones through the JSON import's own path.

// dmnFixture reads a DMN file of this package's testdata.
func dmnFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/dmn/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// postDMN sends a DMN file to the import route; the body is XML, not JSON.
func postDMN(c client, path string, file []byte) (int, map[string]any, []byte) {
	s, m, _, raw := c.do("POST", path, file, "Content-Type", "application/xml")
	return s, m, raw
}

// findingsOf returns the codes of a list of warnings or refusals in a report entry.
func findingsOf(entry map[string]any, key string) []string {
	out := []string{}
	list, _ := entry[key].([]any)
	for _, f := range list {
		out = append(out, f.(map[string]any)["code"].(string))
	}
	return out
}

func entryOf(t *testing.T, m map[string]any, id string) map[string]any {
	t.Helper()
	for _, p := range m["policies"].([]any) {
		if p := p.(map[string]any); p["id"] == id {
			return p
		}
	}
	t.Fatalf("no entry %s in %v", id, m["policies"])
	return nil
}

func TestImportDMNMakesDrafts(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, raw := postDMN(c, "/v1/import?from=dmn", dmnFixture(t, "two-decisions.dmn"))
		if s != 200 || m["applied"] != true || resultsOf(m) != "tier-discount:created large-order:created" {
			t.Fatalf("import: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		if src, _ := m["source"].(map[string]any); src["language"] != "dmn" || src["subset"] != "dmn/1" {
			t.Errorf("source: %v", m["source"])
		}
		for _, id := range []string{"tier-discount", "large-order"} {
			if w := findingsOf(entryOf(t, m, id), "warnings"); !contains(w, "EQUIVALENCE_NOT_CHECKED") {
				t.Errorf("%s: warnings %v", id, w)
			}
			doc, _ := draftOfPolicy(t, c, id)
			if doc["id"] != id || doc["mode"] != "shadow" || doc["language"] != "cel@1" {
				t.Errorf("%s: the draft %v", id, doc)
			}
			if _, has := doc["namespace"]; has {
				t.Errorf("%s: a file without a namespace gives no namespace: %v", id, doc["namespace"])
			}
		}
		// Drafts only: nothing is published.
		if _, d, _, _ := c.do("GET", "/v1/policies/tier-discount", nil); d["hasDraft"] != true || d["latestVersion"] != nil {
			t.Errorf("an import creates drafts only: %v", d)
		}
	})
}

func TestImportDMNDryRunStoresNothing(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, raw := postDMN(c, "/v1/import?from=dmn&dryRun=true", dmnFixture(t, "two-decisions.dmn"))
		if s != 200 || m["dryRun"] != true || m["applied"] != false || resultsOf(m) != "tier-discount:created large-order:created" {
			t.Fatalf("dry run: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		if got := policyIDs(t, c); got != "" {
			t.Errorf("a dry run stored %q", got)
		}
	})
}

// A refused decision is reported and stored nowhere; the others go on.
func TestImportDMNRefusedDecisionDoesNotStopOthers(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, raw := postDMN(c, "/v1/import?from=dmn", dmnFixture(t, "one-refused.dmn"))
		if s != 200 || m["applied"] != true || resultsOf(m) != "tier-discount:created any-hits:refused" {
			t.Fatalf("import: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		refused := entryOf(t, m, "any-hits")
		if r := findingsOf(refused, "refusals"); len(r) == 0 {
			t.Errorf("the refusal is reported: %s", raw)
		}
		if s, _, _, _ := c.do("GET", "/v1/policies/any-hits", nil); s != 404 {
			t.Errorf("a refused decision is stored: %d", s)
		}
		if got := policyIDs(t, c); got != "tier-discount" {
			t.Errorf("stored %q, want only the translated decision", got)
		}
	})
}

func TestImportDMNOnExisting(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		file := dmnFixture(t, "two-decisions.dmn")
		if s, _, raw := postDMN(c, "/v1/import?from=dmn", file); s != 200 {
			t.Fatalf("first import: %d %s", s, raw)
		}
		// fail (the default): each one conflicts, and nothing is stored.
		s, m, raw := postDMN(c, "/v1/import?from=dmn", file)
		if s != 200 || m["applied"] != false || resultsOf(m) != "tier-discount:conflict large-order:conflict" {
			t.Fatalf("conflict: %d %s", s, raw)
		}
		s, m, raw = postDMN(c, "/v1/import?from=dmn&onExisting=skip", file)
		if s != 200 || m["applied"] != false || resultsOf(m) != "tier-discount:skipped large-order:skipped" {
			t.Fatalf("skip: %d %s", s, raw)
		}
		s, m, raw = postDMN(c, "/v1/import?from=dmn&onExisting=replace", file)
		if s != 200 || m["applied"] != true || resultsOf(m) != "tier-discount:replaced large-order:replaced" {
			t.Fatalf("replace: %d %s", s, raw)
		}
	})
}

// The namespace of the drafts is the caller's, and it is checked as the JSON import checks it.
func TestImportDMNNamespace(t *testing.T) {
	iss, c := newOIDCStudio(t, withNamespaces(t))
	admin := c.as(iss, "ada", "admin")
	secAuthor := c.as(iss, "dana", "author@security")
	file := dmnFixture(t, "two-decisions.dmn")

	// Not the namespace the caller may write: refused, nothing stored.
	s, m, raw := postDMN(secAuthor, "/v1/import?from=dmn&namespace=pricing", file)
	if s != 200 || m["applied"] != false || !strings.Contains(string(raw), "FORBIDDEN") {
		t.Fatalf("another namespace: %d %s", s, raw)
	}
	if got := policyIDs(t, admin); got != "" {
		t.Errorf("nothing stored: %q", got)
	}
	// A namespace constraint the translated draft breaks (security wants a DENY default): invalid.
	s, m, raw = postDMN(secAuthor, "/v1/import?from=dmn&namespace=security", file)
	if s != 200 || m["applied"] != false || resultsOf(m) != "tier-discount:invalid large-order:invalid" {
		t.Fatalf("constraint: %d %s", s, raw)
	}
	// An unconstrained namespace: the drafts carry it.
	s, m, raw = postDMN(admin, "/v1/import?from=dmn&namespace=pricing", file)
	if s != 200 || m["applied"] != true {
		t.Fatalf("pricing: %d %s", s, raw)
	}
	if doc, _ := draftOfPolicy(t, admin, "tier-discount"); doc["namespace"] != "pricing" {
		t.Errorf("namespace of the draft: %v", doc["namespace"])
	}
}

func TestImportDMNAudit(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		postDMN(c, "/v1/import?from=dmn", dmnFixture(t, "one-refused.dmn"))
		_, m, _, raw := c.do("GET", "/v1/audit", nil)
		conforms(t, "audit", "studio-api.openapi.yaml#/paths/~1v1~1audit/get/responses/200/content/application~1json/schema", raw)
		var found map[string]any
		for _, e := range m["entries"].([]any) {
			if e := e.(map[string]any); e["action"] == ActionImport && e["policy"] == "tier-discount" {
				found = e["details"].(map[string]any)
			}
		}
		if found == nil {
			t.Fatalf("no policy.import entry for tier-discount: %s", raw)
		}
		if found["language"] != "dmn" || found["subset"] != "dmn/1" || found["decision"] != "tier-discount" {
			t.Errorf("source in the entry: %v", found)
		}
		warnings, _ := found["warnings"].([]any)
		if len(warnings) == 0 {
			t.Fatalf("no warnings in the entry: %v", found)
		}
		w := warnings[0].(map[string]any)
		if w["code"] == "" || w["message"] == "" || w["at"] == nil {
			t.Errorf("a warning carries code, message and at: %v", w)
		}
	})
}

func TestImportDMNRejectsWhatIsNotDMN(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	cases := []struct {
		name, path string
		body       []byte
		code       string
	}{
		{"a JSON policy is not DMN", "/v1/import?from=dmn", []byte(`{"id": "x"}`), "MALFORMED_REQUEST"},
		{"an unknown from", "/v1/import?from=xml", dmnFixture(t, "two-decisions.dmn"), "MALFORMED_REQUEST"},
		{"namespace without from", "/v1/import?namespace=pricing", raw0(guard(t, "plain", nil)), "MALFORMED_REQUEST"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, m, raw := postDMN(c, tc.path, tc.body)
			if s != 400 || code(m) != tc.code {
				t.Fatalf("%d %s", s, raw)
			}
		})
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a rejected file stored %q", got)
	}
	if s, m, raw := postDMN(c, "/v1/import?from=xml", dmnFixture(t, "two-decisions.dmn")); s != 400 || !strings.Contains(string(raw), "dmn") {
		t.Errorf("the message names the values: %d %v", s, m)
	}
}

func TestImportDMNPolicyTooLarge(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_LIMITS_MAX_POLICY_BYTES=1024")
	file := []byte(strings.Replace(string(dmnFixture(t, "two-decisions.dmn")), "<definitions", "<!-- "+strings.Repeat("x", 2000)+" -->\n<definitions", 1))
	s, m, raw := postDMN(c, "/v1/import?from=dmn", file)
	if s != 413 || code(m) != "REQUEST_TOO_LARGE" {
		t.Fatalf("%d %s", s, raw)
	}
	if got := policyIDs(t, c); got != "" {
		t.Errorf("a too large file stored %q", got)
	}
}

func TestImportDMNBodyIsLimited(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_INTERFACES_MAX_REQUEST_BYTES=2048")
	file := []byte(strings.Replace(string(dmnFixture(t, "two-decisions.dmn")), "<definitions", "<!-- "+strings.Repeat("x", 4000)+" -->\n<definitions", 1))
	if s, m, _ := postDMN(c, "/v1/import?from=dmn", file); s != 413 || code(m) != "REQUEST_TOO_LARGE" {
		t.Errorf("%d %v", s, m)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
