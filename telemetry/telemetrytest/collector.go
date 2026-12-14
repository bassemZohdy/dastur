// Package telemetrytest is a stand-in for an OpenTelemetry collector: an
// OTLP/HTTP endpoint that keeps the spans it is sent, for tests.
package telemetrytest

import (
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"
)

// Span is what a test needs of a received span.
type Span struct {
	Name         string
	TraceID      string // 32 hex digits
	SpanID       string
	ParentSpanID string // empty for a root
	Service      string // service.name of the sender
	Attrs        map[string]any
	Error        bool // the span's status is error
}

// Collector receives OTLP/HTTP trace exports.
type Collector struct {
	URL string // the endpoint to configure, without a path

	mu       sync.Mutex
	spans    []Span
	requests int
}

// New starts a collector that stops with the test.
func New(t testing.TB) *Collector {
	c := &Collector{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var in collector.ExportTraceServiceRequest
		if r.Method != http.MethodPost || r.URL.Path != "/v1/traces" || r.Header.Get("Content-Type") != "application/x-protobuf" || proto.Unmarshal(body, &in) != nil {
			http.Error(w, "not an OTLP/HTTP trace export", http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		c.requests++
		for _, rs := range in.ResourceSpans {
			service := ""
			for _, kv := range rs.GetResource().GetAttributes() {
				if kv.Key == "service.name" {
					service = kv.Value.GetStringValue()
				}
			}
			for _, ss := range rs.ScopeSpans {
				for _, s := range ss.Spans {
					out := Span{Name: s.Name, TraceID: hex.EncodeToString(s.TraceId), SpanID: hex.EncodeToString(s.SpanId), Service: service, Attrs: map[string]any{}, Error: s.GetStatus().GetCode().String() == "STATUS_CODE_ERROR"}
					if len(s.ParentSpanId) > 0 {
						out.ParentSpanID = hex.EncodeToString(s.ParentSpanId)
					}
					for _, kv := range s.Attributes {
						out.Attrs[kv.Key] = value(kv.Value)
					}
					c.spans = append(c.spans, out)
				}
			}
		}
		c.mu.Unlock()
		out, _ := proto.Marshal(&collector.ExportTraceServiceResponse{})
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.Write(out)
	}))
	t.Cleanup(srv.Close)
	c.URL = srv.URL
	return c
}

func value(v *common.AnyValue) any {
	switch x := v.GetValue().(type) {
	case *common.AnyValue_StringValue:
		return x.StringValue
	case *common.AnyValue_IntValue:
		return x.IntValue
	case *common.AnyValue_BoolValue:
		return x.BoolValue
	case *common.AnyValue_DoubleValue:
		return x.DoubleValue
	}
	return nil
}

// Spans are the spans received so far.
func (c *Collector) Spans() []Span {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Span(nil), c.spans...)
}

// Requests is the number of exports received, whatever they held.
func (c *Collector) Requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests
}

// Find returns the span with this name, waiting for it to arrive.
func (c *Collector) Find(t testing.TB, name string) Span {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for {
		for _, s := range c.Spans() {
			if s.Name == name {
				return s
			}
		}
		if time.Now().After(until) {
			t.Fatalf("no span named %q arrived; got %v", name, c.Spans())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
