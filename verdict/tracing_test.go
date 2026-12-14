package verdict

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/bassemZohdy/policy-manager/spec/decisionpb"
	"github.com/bassemZohdy/policy-manager/telemetry/telemetrytest"
)

const (
	callerTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerSpan  = "00f067aa0ba902b7"
	callerParen = "00-" + callerTrace + "-" + callerSpan + "-01"
)

var guardrailInput = map[string]any{"tool": "send_email", "recipientDomain": "external.com"}

func tracedVerdict(t *testing.T, c *telemetrytest.Collector, on bool) *Runtime {
	t.Helper()
	return tracedVerdictWith(t, c, on)
}

func tracedVerdictWith(t *testing.T, c *telemetrytest.Collector, on bool, env ...string) *Runtime {
	t.Helper()
	enabled := "false"
	if on {
		enabled = "true"
	}
	rt, src, _ := start(t, append([]string{"PM_VERDICT_TRACING_ENABLED=" + enabled, "PM_VERDICT_TRACING_ENDPOINT=" + c.URL}, env...)...)
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	if _, err := rt.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	return rt
}

func stop(t *testing.T, rt *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func decideWithTrace(t *testing.T, rt *Runtime) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"policy": "agent-tool-guardrail", "input": guardrailInput})
	req, _ := http.NewRequest("POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", bytes.NewReader(body))
	req.Header.Set("traceparent", callerParen)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

// NFR-9: with tracing on, a decision is a span that carries the trace of
// the caller and is exported over OTLP.
func TestDecisionSpanContinuesTheCallersTrace(t *testing.T) {
	c := telemetrytest.New(t)
	rt := tracedVerdict(t, c, true)
	if s, m := decideWithTrace(t, rt); s != 200 || m["outcome"] != "DENY" {
		t.Fatalf("decide: %d %v", s, m)
	}
	stop(t, rt) // sends what is queued
	span := c.Find(t, "POST /v1/decide")
	if span.TraceID != callerTrace || span.ParentSpanID != callerSpan || span.Service != "policy-manager-verdict" {
		t.Errorf("the span must continue the caller's trace: %+v", span)
	}
	if span.Attrs["verdict.policy"] != "agent-tool-guardrail" || span.Attrs["verdict.status"] != "FIRED" || span.Attrs["http.response.status_code"] != int64(200) {
		t.Errorf("the span names the policy and the status: %+v", span.Attrs)
	}
	for k, v := range span.Attrs {
		if s, ok := v.(string); ok && (s == "send_email" || s == "external.com" || s == "DENY") {
			t.Errorf("the input and the outcome of a decision stay out of the trace: %s=%s", k, s)
		}
	}
}

// The same for the gRPC interface, from the metadata of the call.
func TestGRPCDecisionSpanContinuesTheCallersTrace(t *testing.T) {
	c := telemetrytest.New(t)
	rt := tracedVerdictWith(t, c, true, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true")
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	in, _ := structpb.NewStruct(guardrailInput)
	ctx := metadata.AppendToOutgoingContext(t.Context(), "traceparent", callerParen)
	out, err := pb.NewDecisionServiceClient(conn).Decide(ctx, &pb.DecideRequest{Policy: "agent-tool-guardrail", Input: in})
	if err != nil || out.GetOutcome() == nil {
		t.Fatalf("decide: %v %v", out, err)
	}
	stop(t, rt)
	span := c.Find(t, "/policymanager.decision.v1.DecisionService/Decide")
	if span.TraceID != callerTrace || span.ParentSpanID != callerSpan || span.Attrs["verdict.policy"] != "agent-tool-guardrail" || span.Attrs["rpc.grpc.status_code"] != "OK" {
		t.Errorf("span: %+v", span)
	}
}

// With tracing off nothing is exported, and the answer is the one it is
// with tracing on (NFR-9: tracing never changes a decision).
func TestTracingOffExportsNothingAndChangesNoDecision(t *testing.T) {
	c := telemetrytest.New(t)
	off := tracedVerdict(t, c, false)
	_, answerOff := decideWithTrace(t, off)
	stop(t, off)
	if c.Requests() != 0 || len(c.Spans()) != 0 {
		t.Errorf("nothing may be exported with tracing off: %d requests, %v", c.Requests(), c.Spans())
	}
	on := tracedVerdict(t, c, true)
	_, answerOn := decideWithTrace(t, on)
	stop(t, on)
	delete(answerOff, "decisionId") // unique to each decision (ADR-040)
	delete(answerOn, "decisionId")
	if !reflect.DeepEqual(answerOff, answerOn) {
		t.Errorf("tracing changed the decision:\noff: %v\non:  %v", answerOff, answerOn)
	}
}

// A request that no route answers shares one span name, so a caller cannot
// make the names unbounded.
func TestUnmatchedPathsShareOneSpanName(t *testing.T) {
	c := telemetrytest.New(t)
	rt := tracedVerdict(t, c, true)
	for _, p := range []string{"/nothing/1", "/nothing/2"} {
		resp, err := http.Get("http://" + rt.Addr(InterfaceHTTP) + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	stop(t, rt)
	for _, s := range c.Spans() {
		if s.Name != "GET unmatched" {
			t.Errorf("unexpected span name %q", s.Name)
		}
	}
	if len(c.Spans()) != 2 {
		t.Errorf("want 2 spans, got %v", c.Spans())
	}
}
