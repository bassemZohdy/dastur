package e2e

import (
	"context"
	"testing"
	"time"

	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/telemetry/telemetrytest"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// NFR-9: Verdict's pull of a bundle and its shipping of decisions carry the
// trace context, and Studio's span for the request is a child of Verdict's.
func TestTraceContinuesFromVerdictToStudio(t *testing.T) {
	c := telemetrytest.New(t)
	tracing := func(component string) []string {
		return []string{"PM_" + component + "_TRACING_ENABLED=true", "PM_" + component + "_TRACING_ENDPOINT=" + c.URL}
	}
	st := startStudio(t, studio.NewMemoryStore(), append(tracing("STUDIO"), "PM_STUDIO_DECISIONS_ENABLED=true")...)
	studioURL := "http://" + st.Addr()
	publish(t, studioURL, example(t, "guardrail-agent-tool.yaml"))
	vd := startVerdict(t, studioURL+"/v1/bundles/latest", append(tracing("VERDICT"), "PM_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "PM_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms")...)
	eventually(t, "the bundle", func() bool {
		s, _ := call(t, "GET", "http://"+vd.Addr(verdict.InterfaceManagement)+"/readyz", "", nil)
		return s == 200
	})
	if s, m := call(t, "POST", "http://"+vd.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}}); s != 200 {
		t.Fatalf("decide: %d %v", s, m)
	}
	eventually(t, "the decision in the store", func() bool {
		_, m := call(t, "GET", studioURL+"/v1/decisions", token, nil)
		l, _ := m["decisions"].([]any)
		return len(l) == 1
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	vd.Shutdown(ctx)
	st.Shutdown(ctx)

	for _, pair := range [][2]string{{"bundle.sync", "GET /v1/bundles/latest"}, {"decisions.ship", "POST /v1/decisions"}} {
		client, server := pair[0], pair[1]
		linked := false
		for _, s := range c.Spans() {
			if s.Name != server || s.Service != "policy-manager-studio" {
				continue
			}
			for _, p := range c.Spans() {
				if p.Name == client && p.Service == "policy-manager-verdict" && p.SpanID == s.ParentSpanID && p.TraceID == s.TraceID {
					linked = true
				}
			}
		}
		if !linked {
			t.Errorf("no Studio span %q is a child of a Verdict span %q; spans: %v", server, client, c.Spans())
		}
	}
}
