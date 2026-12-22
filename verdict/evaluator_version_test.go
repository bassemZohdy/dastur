package verdict

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/config"
)

// versionedAnswer is an evaluator server that answers FIRED and reports the
// version it is given (empty: none).
func versionedAnswer(t *testing.T, reported string) *httptest.Server {
	t.Helper()
	answer := `{"status":"FIRED","outcome":"DENY","reason":"Too risky"`
	if reported != "" {
		answer += `,"version":"` + reported + `"`
	}
	answer += `}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, answer)
	}))
	t.Cleanup(s.Close)
	return s
}

// startRecording starts a runtime with the evaluators file and a decision
// sink, so that the records of decisions can be read.
func startRecording(t *testing.T, file string) (*Runtime, *MemorySource, *MemorySink) {
	t.Helper()
	cfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0",
		allowUnsignedFixtures, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_LISTEN=127.0.0.1:0", "DASTUR_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true",
		"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0", "DASTUR_VERDICT_SYNC_INTERVAL=1h",
		"DASTUR_VERDICT_EVALUATORS_FILE=" + file,
	}})
	if err != nil {
		t.Fatal(err)
	}
	src, sink := &MemorySource{}, &MemorySink{}
	rt, err := New(cfg, Options{Source: src, Decisions: sink, Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return rt, src, sink
}

// nodeVersion is the evaluatorVersion of the evaluator leaf of an output in
// its JSON form: the trace node that names an evaluator.
func nodeVersion(out map[string]any) string {
	trace, _ := out["trace"].(map[string]any)
	nodes, _ := trace["evaluated"].([]any)
	for _, n := range nodes {
		node, _ := n.(map[string]any)
		if _, leaf := node["evaluator"]; leaf {
			v, _ := node["evaluatorVersion"].(string)
			return v
		}
	}
	return ""
}

// The version of the evaluator that answered is in the trace of the answer
// on every interface that answers a decision, and in its decision record.
// The evaluator that reports one wins over the one configured for it; the
// one that reports none is recorded with its configured version.
func TestDecisionTraceCarriesTheEvaluatorVersion(t *testing.T) {
	reporting := versionedAnswer(t, "risk-v4")
	quiet := versionedAnswer(t, "")
	file := filepath.Join(t.TempDir(), "evaluators.yaml")
	writeEvaluators(t, file, "evaluators:\n"+
		"  - {name: risk-engine, type: engine, protocol: http, url: \""+reporting.URL+"\", version: rev-7}\n"+
		"  - {name: quiet-engine, type: engine, protocol: http, url: \""+quiet.URL+"\", version: rev-9}\n")
	rt, src, sink := startRecording(t, file)
	src.Set(buildBundle(t,
		leafPolicy(t, "with-reporting", `{kind: evaluator, id: risk, evaluator: risk-engine, type: engine, timeout: 2s}`),
		leafPolicy(t, "with-quiet", `{kind: evaluator, id: risk, evaluator: quiet-engine, type: engine, timeout: 2s}`),
	))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
		t.Fatalf("sync: %s %v", r, err)
	}

	h := &httpTarget{t: t, rt: rt, src: src}
	g := &grpcTarget{httpTarget: *h, client: dial(t, rt)}
	request := func(policy string) map[string]any {
		return map[string]any{"policy": policy, "input": map[string]any{"tool": "search"}}
	}
	if got := nodeVersion(decideOn(t, rt, "with-reporting")); got != "risk-v4" {
		t.Errorf("HTTP, reported: %q", got)
	}
	if got := nodeVersion(decideOn(t, rt, "with-quiet")); got != "rev-9" {
		t.Errorf("HTTP, configured: %q", got)
	}
	if out, code, err := g.Decide(request("with-reporting")); err != nil || code != "" || nodeVersion(out) != "risk-v4" {
		t.Errorf("gRPC, reported: %v %q %v", out, code, err)
	}
	if out, code, err := g.Decide(request("with-quiet")); err != nil || code != "" || nodeVersion(out) != "rev-9" {
		t.Errorf("gRPC, configured: %v %q %v", out, code, err)
	}
	s, batch, _ := h.post("/v1/decide/batch", map[string]any{"requests": []any{request("with-reporting"), request("with-quiet")}})
	results, _ := batch["results"].([]any)
	if s != http.StatusOK || len(results) != 2 || nodeVersion(results[0].(map[string]any)["output"].(map[string]any)) != "risk-v4" || nodeVersion(results[1].(map[string]any)["output"].(map[string]any)) != "rev-9" {
		t.Errorf("batch: %d %v", s, batch)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt.Shutdown(ctx)
	versions := map[string]string{}
	for _, r := range sink.Records() {
		for _, n := range r.Output.Trace.Evaluated {
			if n.Evaluator != "" {
				versions[r.Policy+"/"+r.Interface] = n.EvaluatorVersion
			}
		}
	}
	if versions["with-reporting/http"] != "risk-v4" || versions["with-quiet/http"] != "rev-9" ||
		versions["with-reporting/grpc"] != "risk-v4" || versions["with-quiet/grpc"] != "rev-9" {
		t.Errorf("decision records: %v", versions)
	}
}

// The configured version follows the evaluators file when it is reloaded.
func TestConfiguredVersionFollowsTheReload(t *testing.T) {
	quiet := versionedAnswer(t, "")
	file := filepath.Join(t.TempDir(), "evaluators.yaml")
	writeEvaluators(t, file, "evaluators:\n  - {name: quiet-engine, type: engine, protocol: http, url: \""+quiet.URL+"\", version: rev-1}\n")
	rt, src, _ := startRecording(t, file)
	src.Set(buildBundle(t, leafPolicy(t, "with-quiet", `{kind: evaluator, id: risk, evaluator: quiet-engine, type: engine, timeout: 2s}`)))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
		t.Fatalf("sync: %s %v", r, err)
	}
	if got := nodeVersion(decideOn(t, rt, "with-quiet")); got != "rev-1" {
		t.Fatalf("before the reload: %q", got)
	}
	writeEvaluators(t, file, "evaluators:\n  - {name: quiet-engine, type: engine, protocol: http, url: \""+quiet.URL+"\", version: rev-2}\n")
	if err := rt.ReloadEvaluators(); err != nil {
		t.Fatal(err)
	}
	if got := nodeVersion(decideOn(t, rt, "with-quiet")); got != "rev-2" {
		t.Errorf("after the reload: %q", got)
	}
}

// A version in shadow mode is logged with the version of the evaluator its
// leaf asked, and the caller's answer is not that version's verdict.
func TestShadowRecordCarriesTheEvaluatorVersion(t *testing.T) {
	reporting := versionedAnswer(t, "risk-v4")
	file := filepath.Join(t.TempDir(), "evaluators.yaml")
	writeEvaluators(t, file, "evaluators:\n  - {name: risk-engine, type: engine, protocol: http, url: \""+reporting.URL+"\"}\n")
	rt, src, sink := startRecording(t, file)
	shadow := leafPolicy(t, "shadow-leaf", `{kind: evaluator, id: risk, evaluator: risk-engine, type: engine, timeout: 2s}`)
	shadow["mode"] = "shadow"
	src.Set(buildBundle(t, shadow))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
		t.Fatalf("sync: %s %v", r, err)
	}
	if s, out, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "shadow-leaf", "input": map[string]any{"tool": "search"}}); s == 0 {
		t.Fatalf("no answer: %v", out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt.Shutdown(ctx)
	shadows := 0
	for _, r := range sink.Records() {
		if !r.Shadow {
			continue
		}
		shadows++
		for _, n := range r.Output.Trace.Evaluated {
			if n.Evaluator != "" && n.EvaluatorVersion != "risk-v4" {
				t.Errorf("shadow record: evaluatorVersion %q", n.EvaluatorVersion)
			}
		}
	}
	if shadows != 1 {
		t.Errorf("shadow records: %d", shadows)
	}
}
