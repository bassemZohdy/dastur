package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/bassemZohdy/policy-manager/telemetry/telemetrytest"
)

const (
	traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	parent  = "00f067aa0ba902b7"
)

func ctxOf(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// Off, it opens nothing: the handler is the one it was given.
func TestDisabledChangesNothing(t *testing.T) {
	c := telemetrytest.New(t)
	p, err := New(Options{Enabled: false, Endpoint: c.URL, Service: "x"})
	if err != nil {
		t.Fatal(err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	h := p.HTTP(next, func(*http.Request) string { return "x" })
	if _, same := h.(http.HandlerFunc); !same {
		t.Errorf("a disabled provider must return the handler it was given, got %T", h)
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if err := p.Shutdown(ctxOf(t)); err != nil {
		t.Fatal(err)
	}
	if c.Requests() != 0 {
		t.Errorf("nothing may be exported while tracing is off, got %d requests", c.Requests())
	}
}

// On, a request continues the caller's trace and is exported over OTLP.
func TestEnabledContinuesTheCallersTrace(t *testing.T) {
	c := telemetrytest.New(t)
	p, err := New(Options{Enabled: true, Endpoint: c.URL, Service: "svc"})
	if err != nil {
		t.Fatal(err)
	}
	h := p.HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Annotate(r.Context(), attr("thing", "a"))
		_, child := Child(r.Context(), "inner")
		child.End()
		w.WriteHeader(http.StatusTeapot)
	}), func(r *http.Request) string { return r.Method + " /named" })
	req := httptest.NewRequest("POST", "/anything/1234", nil)
	req.Header.Set("traceparent", "00-"+traceID+"-"+parent+"-01")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if err := p.Shutdown(ctxOf(t)); err != nil {
		t.Fatal(err)
	}
	s := c.Find(t, "POST /named")
	if s.TraceID != traceID || s.ParentSpanID != parent || s.Service != "svc" || s.Attrs["thing"] != "a" || s.Attrs["http.response.status_code"] != int64(418) {
		t.Errorf("span: %+v", s)
	}
	if in := c.Find(t, "inner"); in.TraceID != traceID || in.ParentSpanID != s.SpanID {
		t.Errorf("a child span belongs to the request's: %+v", in)
	}
}

// A caller that did not sample the trace keeps it out; a request without
// context starts a trace.
func TestSampling(t *testing.T) {
	c := telemetrytest.New(t)
	p, _ := New(Options{Enabled: true, Endpoint: c.URL, Service: "svc"})
	h := p.HTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), func(r *http.Request) string { return r.Header.Get("X-Name") })
	out := httptest.NewRequest("GET", "/", nil)
	out.Header.Set("X-Name", "unsampled")
	out.Header.Set("traceparent", "00-"+traceID+"-"+parent+"-00")
	h.ServeHTTP(httptest.NewRecorder(), out)
	fresh := httptest.NewRequest("GET", "/", nil)
	fresh.Header.Set("X-Name", "fresh")
	h.ServeHTTP(httptest.NewRecorder(), fresh)
	p.Shutdown(ctxOf(t))
	if s := c.Find(t, "fresh"); s.ParentSpanID != "" || s.TraceID == "" {
		t.Errorf("a request without context starts a trace: %+v", s)
	}
	for _, s := range c.Spans() {
		if s.Name == "unsampled" {
			t.Errorf("a trace the caller left out must stay out: %+v", s)
		}
	}
}

func TestTracesURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://c:4318":           "http://c:4318/v1/traces",
		"http://c:4318/":          "http://c:4318/v1/traces",
		"https://c/custom/traces": "https://c/custom/traces",
	} {
		if got, err := tracesURL(in); err != nil || got != want {
			t.Errorf("%s: %s, %v; want %s", in, got, err, want)
		}
	}
}

func attr(k, v string) attribute.KeyValue { return attribute.String(k, v) }

// The same export over OTLP/gRPC, to a stand-in that speaks it.
func TestGRPCExport(t *testing.T) {
	c := telemetrytest.NewGRPC(t)
	p, err := New(Options{Enabled: true, Endpoint: c.URL, Protocol: "grpc", Service: "svc"})
	if err != nil {
		t.Fatal(err)
	}
	h := p.HTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), func(r *http.Request) string { return "grpc-export" })
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("traceparent", "00-"+traceID+"-"+parent+"-01")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if err := p.Shutdown(ctxOf(t)); err != nil {
		t.Fatal(err)
	}
	if s := c.Find(t, "grpc-export"); s.TraceID != traceID || s.ParentSpanID != parent || s.Service != "svc" {
		t.Errorf("span: %+v", s)
	}
}

func TestUnknownProtocol(t *testing.T) {
	if _, err := New(Options{Enabled: true, Endpoint: "http://c:4317", Protocol: "udp"}); err == nil {
		t.Error("an unknown protocol must be refused")
	}
}

// A client span puts its context in the header and, with no span in ctx,
// starts a trace; disabled, it sets nothing.
func TestClientInjectsTraceContext(t *testing.T) {
	c := telemetrytest.New(t)
	p, _ := New(Options{Enabled: true, Endpoint: c.URL, Service: "svc"})
	h := http.Header{}
	ctx, span := p.Client(context.Background(), h, "call")
	if !span.SpanContext().IsValid() || h.Get("traceparent") == "" {
		t.Fatalf("header %v, span %v", h, span.SpanContext())
	}
	_, inner := p.Client(ctx, http.Header{}, "inner")
	inner.End()
	span.End()
	p.Shutdown(ctxOf(t))
	root, in := c.Find(t, "call"), c.Find(t, "inner")
	if root.ParentSpanID != "" || in.ParentSpanID != root.SpanID || in.TraceID != root.TraceID {
		t.Errorf("root %+v, inner %+v", root, in)
	}
	off, _ := New(Options{})
	h = http.Header{}
	off.Client(context.Background(), h, "call")
	if len(h) != 0 {
		t.Errorf("disabled sets no header: %v", h)
	}
}
