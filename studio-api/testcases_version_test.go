package studio

import (
	"fmt"
	"testing"
)

// Saved test cases belong to a version (ADR-041): a published version
// keeps the ones it was published with, a new draft starts with them, the
// publish check runs the draft's own, and a rollback brings the older
// version's back. On every store adapter.
func TestTestCasesBelongToAVersion(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		const p = "/v1/policies/maintenance-window"
		night := map[string]any{"name": "night is frozen", "input": map[string]any{"hourUtc": 23}, "expect": map[string]any{"status": "FIRED", "outcome": "HOLD"}}
		day := map[string]any{"name": "day is open", "input": map[string]any{"hourUtc": 12}, "expect": map[string]any{"status": "NOT_APPLICABLE"}}
		names := func(path string) []string {
			t.Helper()
			s, m, _, raw := c.do("GET", path, nil)
			if s != 200 {
				t.Fatalf("GET %s: %d %s", path, s, raw)
			}
			conforms(t, "tests", api+"Tests", raw)
			out := []string{}
			for _, x := range m["tests"].([]any) {
				out = append(out, x.(map[string]any)["name"].(string))
			}
			return out
		}
		doc := example(t, "single-rule-no-default.yaml")
		if s, _, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %s", s, raw)
		}
		c.do("PUT", p+"/tests", map[string]any{"tests": []any{night, day}})
		if s, _, _, raw := c.do("POST", p+"/publish", nil); s != 201 {
			t.Fatalf("publish v1: %d %s", s, raw)
		}
		both := fmt.Sprint([]string{"night is frozen", "day is open"})
		if got := names(p + "/versions/1/tests"); fmt.Sprint(got) != both {
			t.Fatalf("version 1 keeps its cases: %v", got)
		}
		if got := names(p + "/tests"); fmt.Sprint(got) != both {
			t.Fatalf("with no draft the policy shows the latest version's cases: %v", got)
		}
		// The cases of a published version are frozen: they are edited in a draft.
		if s, m, _, _ := c.do("PUT", p+"/tests", map[string]any{"tests": []any{night}}); s != 409 || code(m) != "CONFLICT" {
			t.Fatalf("tests of a published version cannot change without a draft: %d %v", s, m)
		}
		if s, m, _, _ := c.do("GET", p+"/versions/7/tests", nil); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("tests of a missing version: %d %v", s, m)
		}

		// A new draft starts with them; editing the draft's cases leaves version 1 alone.
		_, d, _, _ := c.do("GET", p+"/draft", nil)
		if s, _, _, raw := c.do("PUT", p+"/draft", map[string]any{"document": d["document"], "revision": 0}); s != 200 {
			t.Fatalf("save draft: %d %s", s, raw)
		}
		if got := names(p + "/tests"); fmt.Sprint(got) != both {
			t.Fatalf("a new draft starts with the cases of its version: %v", got)
		}
		evening := map[string]any{"name": "evening is frozen", "input": map[string]any{"hourUtc": 22}, "expect": map[string]any{"status": "FIRED"}}
		if s, _, _, raw := c.do("PUT", p+"/tests", map[string]any{"tests": []any{night, day, evening}}); s != 200 {
			t.Fatalf("put draft tests: %d %s", s, raw)
		}
		if got := names(p + "/versions/1/tests"); len(got) != 2 {
			t.Fatalf("version 1 must not change: %v", got)
		}

		// The publish check runs the draft's own cases.
		failing := map[string]any{"name": "morning is frozen", "input": map[string]any{"hourUtc": 9}, "expect": map[string]any{"status": "FIRED"}}
		c.do("PUT", p+"/tests", map[string]any{"tests": []any{failing}})
		if s, m, _, _ := c.do("POST", p+"/publish", nil); s != 422 || code(m) != "TESTS_FAILED" {
			t.Fatalf("the draft's failing case blocks the publish: %d %v", s, m)
		}
		c.do("PUT", p+"/tests", map[string]any{"tests": []any{night, day, evening}})
		if s, m, _, raw := c.do("POST", p+"/publish", nil); s != 201 || m["version"] != float64(2) {
			t.Fatalf("publish v2: %d %s", s, raw)
		}
		if got := names(p + "/versions/2/tests"); len(got) != 3 {
			t.Fatalf("version 2 keeps its three cases: %v", got)
		}
		if got := names(p + "/versions/1/tests"); len(got) != 2 {
			t.Fatalf("version 1 still has two: %v", got)
		}

		// A rollback brings back the older version's cases with its document.
		if s, _, _, raw := c.do("POST", p+"/rollback", map[string]any{"version": 1}); s != 200 {
			t.Fatalf("rollback: %d %s", s, raw)
		}
		if got := names(p + "/tests"); fmt.Sprint(got) != both {
			t.Fatalf("the rollback draft has the cases of version 1: %v", got)
		}
		if s, m, _, raw := c.do("POST", p+"/publish", nil); s != 201 || m["version"] != float64(3) {
			t.Fatalf("publish the rollback: %d %s", s, raw)
		}
		if got := names(p + "/versions/3/tests"); fmt.Sprint(got) != both {
			t.Fatalf("version 3 carries the cases of version 1: %v", got)
		}

		// Discarding the draft discards its cases too.
		c.do("POST", p+"/rollback", map[string]any{"version": 2})
		c.do("PUT", p+"/tests", map[string]any{"tests": []any{day}})
		c.do("DELETE", p+"/draft", nil)
		if got := names(p + "/tests"); fmt.Sprint(got) != both {
			t.Fatalf("after a discard the latest version's cases show: %v", got)
		}
	})
}
