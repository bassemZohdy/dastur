package studio

import (
	"fmt"
	"testing"
)

// A policy with an evaluator leaf is testable in Studio without the
// evaluator: a test run, a saved test case and a replay name the answer the
// leaf gives (ADR-030, TASK-016).
func TestStandInsForEvaluatorLeaves(t *testing.T) {
	rt, err := newStudioErr(t, "DASTUR_STUDIO_DECISIONS_ENABLED=true", "DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
	if err != nil {
		t.Fatal(err)
	}
	c := client{t: t, h: rt.Handler(), token: testToken}
	doc := example(t, "guardrail-with-evaluator.yaml")
	delete(doc, "version")
	id := doc["id"].(string)
	input := map[string]any{"tool": "browser"}
	run := func(standIns any) (int, map[string]any) {
		body := map[string]any{"document": doc, "input": input}
		if standIns != nil {
			body["standIns"] = standIns
		}
		s, m, _, _ := c.do("POST", "/v1/test-run", body)
		return s, m
	}

	// A test run.
	s, m := run(map[string]any{"risk-check": map[string]any{"status": "FIRED", "outcome": "DENY", "reason": "Stand-in says no"}})
	out, _ := m["output"].(map[string]any)
	if s != 200 || out["outcome"] != "DENY" || out["reason"] != "Stand-in says no" {
		t.Fatalf("fired stand-in: %d %v", s, m)
	}
	s, m = run(map[string]any{"risk-check": map[string]any{"status": "NOT_APPLICABLE"}})
	out, _ = m["output"].(map[string]any)
	if s != 200 || out["outcome"] != "ALLOW" {
		t.Fatalf("not applicable stand-in falls to the default: %d %v", s, m)
	}
	if s, m := run(map[string]any{"block-shell": map[string]any{"status": "NOT_APPLICABLE"}}); s != 400 || code(m) != "MALFORMED_REQUEST" {
		t.Errorf("a stand-in for a node that is no leaf: %d %v", s, m)
	}
	if s, m := run(map[string]any{"risk-check": map[string]any{"status": "MAYBE"}}); s != 400 || code(m) != "MALFORMED_REQUEST" {
		t.Errorf("a stand-in with a bad status: %d %v", s, m)
	}

	// A saved test case, run and gating a publish.
	if s, m, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
		t.Fatalf("create: %d %v %s", s, m, raw)
	}
	tests := []any{
		map[string]any{"name": "engine denies", "input": input, "standIns": map[string]any{"risk-check": map[string]any{"status": "FIRED", "outcome": "DENY"}}, "expect": map[string]any{"outcome": "DENY"}},
		map[string]any{"name": "engine has no view", "input": input, "standIns": map[string]any{"risk-check": map[string]any{"status": "NOT_APPLICABLE"}}, "expect": map[string]any{"outcome": "ALLOW"}},
	}
	if s, m, _, raw := c.do("PUT", "/v1/policies/"+id+"/tests", map[string]any{"tests": tests}); s != 200 {
		t.Fatalf("put tests: %d %v %s", s, m, raw)
	}
	if s, m, _, _ := c.do("GET", "/v1/policies/"+id+"/tests", nil); s != 200 || fmt.Sprint(m["tests"].([]any)[0].(map[string]any)["standIns"]) != "map[risk-check:map[outcome:DENY status:FIRED]]" {
		t.Errorf("stand-ins are kept with the case: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/tests/run", nil); s != 200 || m["passed"] != true || m["total"] != float64(2) {
		t.Fatalf("run saved cases: %d %v", s, m)
	}
	if s, m, _, _ := c.do("PUT", "/v1/policies/"+id+"/tests", map[string]any{"tests": []any{
		map[string]any{"name": "bad", "input": input, "standIns": map[string]any{"risk-check": map[string]any{"status": "FIRED", "outcome": "DENY"}}, "expect": map[string]any{"outcome": "ALLOW"}}}}); s != 200 {
		t.Fatalf("put failing case: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s == 201 || code(m) != "TESTS_FAILED" {
		t.Errorf("a failing stand-in case gates the publish: %d %v", s, m)
	}
	if s, m, _, _ := c.do("PUT", "/v1/policies/"+id+"/tests", map[string]any{"tests": []any{
		map[string]any{"name": "x", "input": input, "standIns": map[string]any{"risk-check": map[string]any{"status": "BAD"}}, "expect": map[string]any{"outcome": "ALLOW"}}}}); s != 400 {
		t.Errorf("a case with a bad stand-in is refused: %d %v", s, m)
	}

	// A replay: what the recorded decisions would be if the leaf answered so.
	runtime := client{t: t, h: c.h, token: bundleKey}
	var batch []any
	for i := 1; i <= 2; i++ {
		r := decisionRecord(fmt.Sprintf("r-%d", i), "2026-12-11T09:1"+fmt.Sprint(i)+":00Z", id, 1, "FIRED", "ALLOW", nil)
		r["input"] = input
		batch = append(batch, r)
	}
	if s, m, _, _ := runtime.do("POST", "/v1/decisions", map[string]any{"records": batch}); s != 200 {
		t.Fatalf("store: %d %v", s, m)
	}
	replay := func(standIns any) map[string]any {
		body := map[string]any{"document": doc}
		if standIns != nil {
			body["standIns"] = standIns
		}
		s, m, _, raw := c.do("POST", "/v1/policies/"+id+"/replay", body)
		if s != 200 {
			t.Fatalf("replay: %d %s", s, raw)
		}
		return m
	}
	if m := replay(nil); m["changed"] != float64(2) {
		t.Errorf("without a stand-in the leaf is unavailable and fails closed: %v", m)
	}
	if m := replay(map[string]any{"risk-check": map[string]any{"status": "NOT_APPLICABLE"}}); m["replayed"] != float64(2) || m["changed"] != float64(0) {
		t.Errorf("with a stand-in: %v", m)
	}
	if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/replay", map[string]any{"document": doc, "standIns": map[string]any{"nope": map[string]any{"status": "NOT_APPLICABLE"}}}); s != 400 {
		t.Errorf("replay with a stand-in for no leaf: %d %v", s, m)
	}
}
