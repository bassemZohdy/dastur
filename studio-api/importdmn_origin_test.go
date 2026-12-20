package studio

import (
	"testing"
)

// FEAT-018.6: GET /v1/policies/{id}/import answers the latest import of a
// policy that came from another language, so that a reviewer, who has read
// but not audit, sees its warnings.

func TestImportOriginOfDMNDraft(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		if s, _, _, raw := c.do("POST", "/v1/import?from=dmn", dmnFixture(t, "two-decisions.dmn"), "Content-Type", "application/xml"); s != 200 {
			t.Fatalf("import: %d %s", s, raw)
		}
		s, m, _, raw := c.do("GET", "/v1/policies/tier-discount/import", nil)
		if s != 200 {
			t.Fatalf("origin: %d %s", s, raw)
		}
		conforms(t, "import origin", api+"ImportOrigin", raw)
		if m["language"] != "dmn" || m["subset"] != "dmn/1" || m["decision"] != "tier-discount" || m["revision"] != float64(1) {
			t.Errorf("origin: %v", m)
		}
		if m["actor"] == "" || m["time"] == nil {
			t.Errorf("who and when: %v", m)
		}
		warnings, _ := m["warnings"].([]any)
		if !hasOriginCode(warnings, "EQUIVALENCE_NOT_CHECKED") {
			t.Errorf("warnings: %v", warnings)
		}
	})
}

func hasOriginCode(list []any, code string) bool {
	for _, w := range list {
		if w.(map[string]any)["code"] == code {
			return true
		}
	}
	return false
}

// A policy that does not exist is NOT_FOUND. A policy that exists but was
// never imported from another language is 204 with no body, and so is one
// that was imported from JSON only.
func TestImportOriginNotFound(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	if s, m, _, _ := c.do("GET", "/v1/policies/nothing-here/import", nil); s != 404 || code(m) != "NOT_FOUND" {
		t.Errorf("a missing policy: %d %v", s, m)
	}
	seedExportable(t, c)
	if s, _, _, raw := c.do("GET", "/v1/policies/maintenance-window/import", nil); s != 204 || len(raw) != 0 {
		t.Errorf("a policy saved in the editor: %d %s", s, raw)
	}
	// A JSON import of a policy does not count either.
	_, one, _, _ := c.do("GET", "/v1/policies/maintenance-window/export", nil)
	if s, _, _, raw := c.do("POST", "/v1/import?onExisting=replace", one); s != 200 {
		t.Fatalf("json import: %d %s", s, raw)
	}
	if s, _, _, raw := c.do("GET", "/v1/policies/maintenance-window/import", nil); s != 204 || len(raw) != 0 {
		t.Errorf("a JSON import is not an origin: %d %s", s, raw)
	}
}

// The latest DMN import wins; a later JSON import does not hide it.
func TestImportOriginLatestWins(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	file := dmnFixture(t, "two-decisions.dmn")
	if s, _, _, raw := c.do("POST", "/v1/import?from=dmn", file, "Content-Type", "application/xml"); s != 200 {
		t.Fatalf("first: %d %s", s, raw)
	}
	if s, _, _, raw := c.do("POST", "/v1/import?from=dmn&onExisting=replace", file, "Content-Type", "application/xml"); s != 200 {
		t.Fatalf("second: %d %s", s, raw)
	}
	_, m, _, _ := c.do("GET", "/v1/policies/tier-discount/import", nil)
	if m["revision"] != float64(2) {
		t.Errorf("the latest import wins: %v", m)
	}
	_, one, _, _ := c.do("GET", "/v1/policies/tier-discount/export", nil)
	if s, _, _, raw := c.do("POST", "/v1/import?onExisting=replace", one); s != 200 {
		t.Fatalf("json import: %d %s", s, raw)
	}
	if s, m, _, _ := c.do("GET", "/v1/policies/tier-discount/import", nil); s != 200 || m["language"] != "dmn" {
		t.Errorf("a JSON import does not hide the DMN origin: %d %v", s, m)
	}
}

// The origin is read like the policy: a caller who may not read the namespace is refused.
func TestImportOriginNamespace(t *testing.T) {
	iss, c := newOIDCStudio(t, withNamespaces(t))
	admin := c.as(iss, "ada", "admin")
	outsider := c.as(iss, "val", "viewer@security")
	if s, _, _, raw := admin.do("POST", "/v1/import?from=dmn&namespace=pricing", dmnFixture(t, "two-decisions.dmn"), "Content-Type", "application/xml"); s != 200 {
		t.Fatalf("import: %d %s", s, raw)
	}
	if s, m, _, _ := outsider.do("GET", "/v1/policies/tier-discount/import", nil); s != 403 || code(m) != "FORBIDDEN" {
		t.Errorf("another namespace: %d %v", s, m)
	}
	if s, _, _, raw := admin.do("GET", "/v1/policies/tier-discount/import", nil); s != 200 {
		t.Errorf("admin: %d %s", s, raw)
	}
}
