package studio

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/telemetry/telemetrytest"
)

const (
	callerTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerSpan  = "00f067aa0ba902b7"
	callerParen = "00-" + callerTrace + "-" + callerSpan + "-01"
)

// publishTraced creates a policy, publishes it with the caller's trace
// context and returns the answer of the publish.
func publishTraced(t *testing.T, c *telemetrytest.Collector, on bool) (*Runtime, map[string]any) {
	t.Helper()
	enabled := "false"
	if on {
		enabled = "true"
	}
	rt, cl := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_TRACING_ENABLED="+enabled, "DASTUR_STUDIO_TRACING_ENDPOINT="+c.URL)
	doc := example(t, "guardrail-agent-tool.yaml")
	if s, m, _, raw := cl.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
		t.Fatalf("create: %d %s %v", s, raw, m)
	}
	s, m, _, raw := cl.do("POST", "/v1/policies/"+doc["id"].(string)+"/publish", nil, "traceparent", callerParen)
	if s != 201 {
		t.Fatalf("publish: %d %s", s, raw)
	}
	return rt, m
}

func shutdown(t *testing.T, rt *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

// NFR-9: with tracing on, a publish is a span that carries the trace of
// the caller and is exported over OTLP, with the work of the publish as a
// span under it.
func TestPublishSpanContinuesTheCallersTrace(t *testing.T) {
	c := telemetrytest.New(t)
	rt, _ := publishTraced(t, c, true)
	shutdown(t, rt) // sends what is queued
	request := c.Find(t, "POST /v1/policies/{id}/publish")
	if request.TraceID != callerTrace || request.ParentSpanID != callerSpan || request.Service != "dastur-studio" || request.Attrs["http.response.status_code"] != int64(201) {
		t.Errorf("the request span must continue the caller's trace: %+v", request)
	}
	work := c.Find(t, "studio.publish")
	if work.TraceID != callerTrace || work.ParentSpanID != request.SpanID || work.Attrs["studio.policy"] != "agent-tool-guardrail" || work.Attrs["studio.version"] != int64(1) {
		t.Errorf("the publish span belongs to the request's: %+v", work)
	}
	// The path names a policy; the span name must not, or every policy
	// would make a name of its own.
	for _, s := range c.Spans() {
		if s.Name == "POST /v1/policies/agent-tool-guardrail/publish" {
			t.Errorf("span names follow the route, not the path: %s", s.Name)
		}
	}
}

// A publish that is refused is an error span, and does not claim a version.
func TestRefusedPublishIsAnErrorSpan(t *testing.T) {
	c := telemetrytest.New(t)
	rt, cl := newStudio(t, NewMemoryStore(), "DASTUR_STUDIO_TRACING_ENABLED=true", "DASTUR_STUDIO_TRACING_ENDPOINT="+c.URL)
	if s, _, _, raw := cl.do("POST", "/v1/policies", map[string]any{"document": map[string]any{"id": "records-access", "scope": map[string]any{"kind": "data-access"}}}); s != 201 {
		t.Fatalf("create: %d %s", s, raw)
	}
	if s, _, _, _ := cl.do("POST", "/v1/policies/records-access/publish", nil); s != 422 {
		t.Fatalf("an invalid draft must be refused with 422, got %d", s)
	}
	shutdown(t, rt)
	request := c.Find(t, "POST /v1/policies/{id}/publish")
	if request.Attrs["http.response.status_code"] != int64(422) || request.Error {
		t.Errorf("a refusal is the caller's error, not the server's: %+v", request)
	}
	if work := c.Find(t, "studio.publish"); !work.Error || work.Attrs["studio.version"] != nil {
		t.Errorf("a refused publish is an error span and names no version: %+v", work)
	}
}

// With tracing off nothing is exported, and the publish answers as it does
// with tracing on.
func TestTracingOffExportsNothingAndChangesNoPublish(t *testing.T) {
	c := telemetrytest.New(t)
	off, answerOff := publishTraced(t, c, false)
	shutdown(t, off)
	if c.Requests() != 0 || len(c.Spans()) != 0 {
		t.Errorf("nothing may be exported with tracing off: %d requests, %v", c.Requests(), c.Spans())
	}
	on, answerOn := publishTraced(t, c, true)
	shutdown(t, on)
	// The publish time and the bundle hash come from the clock of each Studio.
	for _, m := range []map[string]any{answerOff, answerOn} {
		delete(m, "publishedAt")
	}
	if !reflect.DeepEqual(answerOff, answerOn) {
		t.Errorf("tracing changed the publish:\noff: %v\non:  %v", answerOff, answerOn)
	}
}
