package verdict

import (
	"path/filepath"
	"strings"
	"testing"
)

// An opa evaluator that points at another Verdict: that endpoint refuses the
// provenance parameter with 400 (ADR-043), and the leaf must still decide,
// on the first decision and on the ones after it.
func TestOPAEvaluatorAgainstVerdictRefusingProvenance(t *testing.T) {
	base := opaConformanceStart(t)
	t.Setenv("DASTUR_TEST_VERDICT_KEY", opaKey)
	file := filepath.Join(t.TempDir(), "evaluators.yaml")
	writeEvaluators(t, file, "evaluators:\n  - {name: risk-engine, type: engine, protocol: opa, url: \""+
		strings.TrimSuffix(base, "/v1/data/")+"\", bearerTokenEnv: DASTUR_TEST_VERDICT_KEY}\n")
	rt, src, _ := startRecording(t, file)
	src.Set(buildBundle(t, leafPolicy(t, "with-verdict",
		`{kind: evaluator, id: risk, evaluator: risk-engine, type: engine, timeout: 2s, params: {path: acct/decision}}`)))
	if r, err := rt.SyncOnce(t.Context()); r != "updated" || err != nil {
		t.Fatalf("sync: %s %v", r, err)
	}
	input := opaInput("alice", "x", "read")["input"].(map[string]any)
	input["tool"] = "search"
	for i := 1; i <= 2; i++ {
		s, out, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "with-verdict", "input": input})
		if s != 200 {
			t.Fatalf("decision %d: %d %v", i, s, out)
		}
		trace, _ := out["trace"].(map[string]any)
		if _, bad := trace["indeterminate"]; bad {
			t.Fatalf("decision %d is indeterminate, the refused provenance failed it: %v", i, out)
		}
		if nodes, _ := trace["evaluated"].([]any); len(nodes) == 0 || nodes[len(nodes)-1].(map[string]any)["status"] == "INDETERMINATE" {
			t.Fatalf("decision %d: the leaf did not answer: %v", i, out)
		}
	}
}
