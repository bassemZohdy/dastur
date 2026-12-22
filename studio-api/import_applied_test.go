package studio

import "testing"

// applied says whether a draft or an outcome type was stored (the contract of
// ImportReport). An import in which every unit is refused or skipped stores
// nothing, so it is not applied.
func TestImportAppliedNeedsAStoredDraft(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		before := policyIDs(t, c)
		s, m, _, raw := c.do("POST", "/v1/import?from=cedar", cedarBody(cedarFixture(t, "importer/testdata/cedar/refused-scope.cedar"), docsAccess))
		if s != 200 || resultsOf(m) != "docs-access:refused" {
			t.Fatalf("refused set: %d %s", s, raw)
		}
		if m["applied"] != false || policyIDs(t, c) != before {
			t.Errorf("a refused set is not applied and stores nothing: applied=%v", m["applied"])
		}
		file := dmnFixture(t, "two-decisions.dmn")
		if s, _, _, raw := c.do("POST", "/v1/import?from=dmn", file, "Content-Type", "application/xml"); s != 200 {
			t.Fatalf("first import: %d %s", s, raw)
		}
		stored := policyIDs(t, c)
		s, m, _, raw = c.do("POST", "/v1/import?from=dmn&onExisting=skip", file, "Content-Type", "application/xml")
		if s != 200 || resultsOf(m) != "tier-discount:skipped large-order:skipped" {
			t.Fatalf("skip: %d %s", s, raw)
		}
		if m["applied"] != false || policyIDs(t, c) != stored {
			t.Errorf("an import that only skips stores nothing: applied=%v", m["applied"])
		}
	})
}
