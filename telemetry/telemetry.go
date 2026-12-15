// Package telemetry is OpenTelemetry tracing for Verdict and Studio (NFR-9).
//
// It is off unless configured. A disabled Provider creates no exporter and
// records nothing, and its HTTP wrapper returns the handler it was given, so
// the decision path is exactly what it is without this package. An enabled
// Provider continues the W3C trace context a caller sends and exports spans
// over OTLP/HTTP from a batch queue, off the request path: a slow or absent
// collector costs a dropped batch, never a slower request.
package telemetry

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/metadata"
)

const scope = "github.com/bassemZohdy/policy-manager"

// Options say whether and where spans go.
type Options struct {
	Enabled  bool
	Endpoint string        // collector, for example http://collector:4318 (http) or http://collector:4317 (grpc)
	Protocol string        // "http" (the default) or "grpc"
	Timeout  time.Duration // one export; zero is 5 s
	Service  string        // service.name, for example policy-manager-verdict
	Version  string        // service.version; empty leaves it out
}

// Provider creates spans for one process.
type Provider struct {
	tp   *sdktrace.TracerProvider // nil when disabled
	prop propagation.TextMapPropagator
}

// New returns a Provider. Disabled, it opens nothing.
func New(o Options) (*Provider, error) {
	if !o.Enabled {
		return &Provider{}, nil
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	var exp *otlptrace.Exporter
	var err error
	switch o.Protocol {
	case "", "http":
		var endpoint string
		if endpoint, err = tracesURL(o.Endpoint); err != nil {
			return nil, err
		}
		exp, err = otlptracehttp.New(context.Background(), otlptracehttp.WithEndpointURL(endpoint), otlptracehttp.WithTimeout(timeout))
	case "grpc":
		if _, err = url.Parse(o.Endpoint); err != nil {
			return nil, err
		}
		exp, err = otlptracegrpc.New(context.Background(), otlptracegrpc.WithEndpointURL(o.Endpoint), otlptracegrpc.WithTimeout(timeout))
	default:
		return nil, fmt.Errorf("unknown protocol %q: use http or grpc", o.Protocol)
	}
	if err != nil {
		return nil, err
	}
	attrs := []attribute.KeyValue{semconv.ServiceName(o.Service)}
	if o.Version != "" {
		attrs = append(attrs, semconv.ServiceVersion(o.Version))
	}
	return &Provider{
		tp: sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(exp, sdktrace.WithExportTimeout(timeout)),
			// A caller that sampled a trace out keeps it out; a request with
			// no context starts a trace of its own.
			sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
			sdktrace.WithResource(resource.NewSchemaless(attrs...)),
		),
		prop: propagation.TraceContext{},
	}, nil
}

// tracesURL adds the OTLP traces path to an endpoint that has none.
func tracesURL(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/traces"
	}
	return u.String(), nil
}

// Enabled reports whether spans are recorded.
func (p *Provider) Enabled() bool { return p != nil && p.tp != nil }

// Shutdown sends the spans still queued and stops the exporter.
func (p *Provider) Shutdown(ctx context.Context) error {
	if !p.Enabled() {
		return nil
	}
	return p.tp.Shutdown(ctx)
}

// ForceFlush sends the spans still queued.
func (p *Provider) ForceFlush(ctx context.Context) error {
	if !p.Enabled() {
		return nil
	}
	return p.tp.ForceFlush(ctx)
}

// Start begins a span that continues the trace context in carrier, if any.
// The caller ends it. A disabled Provider returns ctx and a span that does
// nothing.
func (p *Provider) Start(ctx context.Context, carrier propagation.TextMapCarrier, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	if !p.Enabled() {
		return ctx, trace.SpanFromContext(ctx)
	}
	if carrier != nil {
		ctx = p.prop.Extract(ctx, carrier)
	}
	return p.tp.Tracer(scope).Start(ctx, name, append([]trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindServer)}, opts...)...)
}

// Client begins a span for a call to another service and puts its trace
// context into header, so that the callee continues the trace. It starts a
// trace of its own when ctx has none. The caller ends it. A disabled Provider
// returns ctx and a span that does nothing, and sets no header.
func (p *Provider) Client(ctx context.Context, header http.Header, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	if !p.Enabled() {
		return ctx, trace.SpanFromContext(ctx)
	}
	ctx, span := p.tp.Tracer(scope).Start(ctx, name, append([]trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindClient)}, opts...)...)
	p.prop.Inject(ctx, propagation.HeaderCarrier(header))
	return ctx, span
}

// Child begins a span under the span in ctx, for work inside a request. It
// needs no Provider: without a recording span in ctx it does nothing.
func Child(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	parent := trace.SpanFromContext(ctx)
	if !parent.IsRecording() {
		return ctx, parent
	}
	return parent.TracerProvider().Tracer(scope).Start(ctx, name, trace.WithAttributes(attrs...))
}

// Annotate adds attributes to the span in ctx. It does nothing when no span
// is recording.
func Annotate(ctx context.Context, attrs ...attribute.KeyValue) {
	if s := trace.SpanFromContext(ctx); s.IsRecording() {
		s.SetAttributes(attrs...)
	}
}

// Fail marks the span in ctx as failed.
func Fail(ctx context.Context, description string) {
	if s := trace.SpanFromContext(ctx); s.IsRecording() {
		s.SetStatus(codes.Error, description)
	}
}

// HTTP wraps next so that each request is a span. name gives the span's
// name from the request; it runs after next, so it can read what the router
// matched. Disabled, it returns next.
func (p *Provider) HTTP(next http.Handler, name func(*http.Request) string) http.Handler {
	if !p.Enabled() {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, span := p.Start(r.Context(), propagation.HeaderCarrier(r.Header), r.Method, trace.WithAttributes(
			attribute.String("http.request.method", r.Method),
			attribute.String("network.protocol.name", "http"),
		))
		defer span.End()
		rec := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(rec, r.WithContext(ctx))
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		span.SetName(name(r))
		span.SetAttributes(attribute.Int("http.response.status_code", status))
		if status >= 500 {
			span.SetStatus(codes.Error, strconv.Itoa(status))
		}
	})
}

// GRPC begins a span for a unary call from its incoming metadata. The
// returned func ends it with the call's outcome.
func (p *Provider) GRPC(ctx context.Context, method string) (context.Context, func(err error, code string)) {
	if !p.Enabled() {
		return ctx, func(error, string) {}
	}
	md, _ := metadata.FromIncomingContext(ctx)
	ctx, span := p.Start(ctx, mdCarrier(md), method, trace.WithAttributes(
		attribute.String("rpc.system", "grpc"),
		attribute.String("rpc.method", method),
	))
	return ctx, func(err error, code string) {
		span.SetAttributes(attribute.String("rpc.grpc.status_code", code))
		if err != nil {
			span.SetStatus(codes.Error, code)
		}
		span.End()
	}
}

// mdCarrier reads trace context from gRPC metadata, whose keys are lower case.
type mdCarrier metadata.MD

func (m mdCarrier) Get(key string) string {
	if v := metadata.MD(m).Get(strings.ToLower(key)); len(v) > 0 {
		return v[0]
	}
	return ""
}
func (m mdCarrier) Set(key, value string) { metadata.MD(m).Set(key, value) }
func (m mdCarrier) Keys() []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// statusWriter remembers the status. It passes Flush through, which the
// notification stream of Studio needs, and Unwrap for http.ResponseController.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
