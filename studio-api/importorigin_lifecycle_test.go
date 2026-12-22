package studio

import (
	"testing"

	"github.com/bassemZohdy/dastur/core/authn/authntest"
)

// newOIDCStudioWith is newOIDCStudio over the given store, so that the same
// scenario runs on the memory store and on PostgreSQL.
func newOIDCStudioWith(t *testing.T, store Store, env ...string) (*authntest.Issuer, client) {
	t.Helper()
	iss := authntest.New(oidcAudience)
	t.Cleanup(iss.Close)
	_, c := newStudio(t, store, append([]string{
		"DASTUR_STUDIO_AUTH_MODE=oidc", "DASTUR_STUDIO_AUTH_OIDC_ISSUER=" + iss.URL, "DASTUR_STUDIO_AUTH_OIDC_AUDIENCE=" + oidcAudience,
	}, env...)...)
	c.token = ""
	return iss, c
}

// The origin of a policy belongs to the life of the present policy. A policy
// that was never published and whose draft is discarded does not exist, so its
// origin is NOT_FOUND; a policy of the same id made later has no origin from
// the import of the old one.
func TestImportOriginEndsWithTheDiscardedPolicy(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := newOIDCStudioWith(t, store, withNamespaces(t))
		author := c.as(iss, "dana", "author@pricing")
		viewer := c.as(iss, "sam", "viewer@security")
		if s, m, _, raw := author.do("POST", "/v1/import?from=dmn&namespace=pricing", dmnFixture(t, "two-decisions.dmn"), "Content-Type", "application/xml"); s != 200 {
			t.Fatalf("import: %d %v %s", s, m, raw)
		}
		if s, m, _, _ := viewer.do("GET", "/v1/policies/tier-discount/import", nil); s != 403 || code(m) != "FORBIDDEN" {
			t.Fatalf("a viewer of security reads the origin of a pricing policy: %d %v", s, m)
		}
		if s, m, _, _ := author.do("DELETE", "/v1/policies/tier-discount/draft", nil); s != 204 {
			t.Fatalf("discard: %d %v", s, m)
		}
		// The policy does not exist any more: the origin of the import is not read.
		if s, m, _, raw := viewer.do("GET", "/v1/policies/tier-discount/import", nil); s != 404 || code(m) != "NOT_FOUND" {
			t.Fatalf("a discarded policy has no origin: %d %s", s, raw)
		}
		// A policy of the same id made in security has no origin from the old import.
		maker := c.as(iss, "wren", "author@security")
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		doc["id"] = "tier-discount"
		doc["namespace"] = "security"
		doc["default"] = map[string]any{"outcome": "DENY"}
		if s, m, _, _ := maker.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		if s, _, _, raw := viewer.do("GET", "/v1/policies/tier-discount/import", nil); s != 204 || len(raw) != 0 {
			t.Errorf("a new policy shows the origin of the old one: %d %s", s, raw)
		}
	})
}

// A policy that does not exist is NOT_FOUND, not an empty origin.
func TestImportOriginOfAnUnknownPolicyIsNotFound(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := newOIDCStudioWith(t, store, withNamespaces(t))
		viewer := c.as(iss, "sam", "viewer@security")
		if s, m, _, _ := viewer.do("GET", "/v1/policies/never-made/import", nil); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("an unknown policy: %d %v", s, m)
		}
	})
}
