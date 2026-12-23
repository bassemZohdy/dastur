package verdict

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/authn/authntest"
	pb "github.com/bassemZohdy/dastur/spec/decisionpb"
)

func adapterPolicy(t *testing.T, id, mode, rules string) map[string]any {
	t.Helper()
	doc, err := core.ParseDocument("adapter.yaml", []byte(`
id: `+id+`
version: 2
scope: {kind: api-access}
inputSchema: {type: object}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
`+rules+`
default: {outcome: DENY, reason: Nothing allows this}
onIndeterminate: fail-closed
mode: `+mode+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

const apiRules = `    - {id: health, when: 'input.request.path == "/healthz"', then: {outcome: ALLOW}}
    - {id: admins, when: 'input.request.path.startsWith("/admin") && input.request.headers["x-role"] == "admin"', then: {outcome: ALLOW, reason: Admins may}}
    - {id: readers, when: 'input.request.method == "GET" && input.context.tier == "public"', then: {outcome: ALLOW}}`

func checkRequest(method, path string, headers, extensions map[string]string) *authv3.CheckRequest {
	return &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
		Source:            &authv3.AttributeContext_Peer{Address: &corev3.Address{Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{Address: "10.0.0.7", PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 51000}}}}, Principal: "spiffe://cluster/ns/web/sa/frontend"},
		Request:           &authv3.AttributeContext_Request{Http: &authv3.AttributeContext_HttpRequest{Id: "req-1", Method: method, Path: path, Host: "orders.internal", Scheme: "https", Protocol: "HTTP/2", Headers: headers}},
		ContextExtensions: extensions,
	}}
}

// FR-6.5, FR-8.14, ADR-034: with its flag on, Verdict is an Envoy external
// authorization service. A check is answered by the policy the route names
// or the configured one, with OK or denied, and never with OK when it could
// not be evaluated.
func TestExtAuthz(t *testing.T) {
	const key = "envoy-key-0123456789abcdef"
	rt, src, sink := start(t, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true",
		"DASTUR_VERDICT_INTERFACES_GRPC_EXT_AUTHZ_POLICY=api-access", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+key)
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := authv3.NewAuthorizationClient(conn)
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+key)
	check := func(req *authv3.CheckRequest) *authv3.CheckResponse {
		t.Helper()
		resp, err := client.Check(ctx, req)
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		return resp
	}
	meta := func(resp *authv3.CheckResponse) map[string]any {
		m, _ := resp.GetDynamicMetadata().AsMap()[extAuthzNamespace].(map[string]any)
		return m
	}

	// Before the first bundle nothing is allowed.
	resp := check(checkRequest("GET", "/healthz", nil, nil))
	if resp.GetStatus().GetCode() != int32(codes.Unavailable) || resp.GetDeniedResponse().GetStatus().GetCode() != 503 {
		t.Errorf("no bundle: %v", resp)
	}

	src.Set(buildBundle(t,
		adapterPolicy(t, "api-access", "enforce", apiRules),
		adapterPolicy(t, "reports-access", "enforce", `    - {id: nobody, when: 'false', then: {outcome: ALLOW}}`),
		adapterPolicy(t, "new-rules", "advisory", `    - {id: nobody, when: 'false', then: {outcome: ALLOW}}`)))
	rt.SyncOnce(context.Background())

	resp = check(checkRequest("GET", "/admin/users", map[string]string{"X-Role": "admin"}, nil))
	if resp.GetStatus().GetCode() != int32(codes.OK) || resp.GetOkResponse() == nil {
		t.Fatalf("allowed: %v", resp)
	}
	if m := meta(resp); m["policy"] != "api-access" || m["version"] != float64(2) || m["outcome"] != "ALLOW" || m["reason"] != "Admins may" || m["mode"] != "enforce" || !strings.HasPrefix(fmt.Sprint(m["bundle"]), "sha256:") {
		t.Errorf("the decision in the dynamic metadata: %v", m)
	}
	resp = check(checkRequest("DELETE", "/orders/7", map[string]string{"x-role": "user"}, map[string]string{"tier": "public"}))
	denied := resp.GetDeniedResponse()
	if resp.GetStatus().GetCode() != int32(codes.PermissionDenied) || denied.GetStatus().GetCode() != 403 || denied.GetBody() != "Nothing allows this\n" || meta(resp)["outcome"] != "DENY" {
		t.Errorf("denied with the reason of the policy: %v", resp)
	}
	// What the route says reaches the policy, and can name another policy.
	if resp := check(checkRequest("GET", "/orders/7", map[string]string{"x-role": "user"}, map[string]string{"tier": "public"})); resp.GetOkResponse() == nil {
		t.Errorf("a context extension is input: %v", resp)
	}
	if resp := check(checkRequest("GET", "/healthz", nil, map[string]string{"policy": "reports-access"})); resp.GetOkResponse() != nil || meta(resp)["policy"] != "reports-access" {
		t.Errorf("the route names the policy: %v", resp)
	}
	if resp := check(checkRequest("GET", "/healthz", nil, map[string]string{"policy": "not-there"})); resp.GetStatus().GetCode() != int32(codes.NotFound) || resp.GetDeniedResponse().GetStatus().GetCode() != 403 {
		t.Errorf("a policy that does not exist denies: %v", resp)
	}
	// A rule that cannot be evaluated (no x-role header) fails closed.
	resp = check(checkRequest("GET", "/admin/users", nil, nil))
	if resp.GetOkResponse() != nil || meta(resp)["outcome"] != "DENY" {
		t.Errorf("a failure is never an allow: %v", resp)
	}
	// An advisory policy does not bind: the request passes, and what the
	// policy said is in the metadata.
	resp = check(checkRequest("GET", "/x", nil, map[string]string{"policy": "new-rules"}))
	if m := meta(resp); resp.GetOkResponse() == nil || m["advisory"] != true || m["advice"] != "deny" || m["outcome"] != "DENY" {
		t.Errorf("advisory: %v", resp)
	}

	// The listener's authentication applies to the adapter, and a refused
	// key is a denial: a gRPC error would be read as a failure of Verdict.
	resp, err = client.Check(context.Background(), checkRequest("GET", "/healthz", nil, nil))
	if err != nil {
		t.Fatalf("without the key the check is a denial, not a gRPC error: %v", err)
	}
	assertRefusedCredentials(t, resp, "a valid API key is required")

	// Every check is a decision record like any other.
	shut, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Shutdown(shut)
	recs := sink.Records()
	if len(recs) != 6 {
		t.Fatalf("want 6 decision records, got %d", len(recs))
	}
	first := recs[0]
	request, _ := first.Input["request"].(map[string]any)
	source, _ := first.Input["source"].(map[string]any)
	if first.Interface != InterfaceExtAuthz || request["path"] != "/admin/users" || request["headers"].(map[string]any)["x-role"] != "admin" || source["address"] != "10.0.0.7" || source["principal"] != "spiffe://cluster/ns/web/sa/frontend" {
		t.Errorf("the record of a check: %+v", first)
	}
}

// credentialsBody is what an end user reads when Verdict refuses the
// proxy's credentials: nothing about Verdict's keys.
const credentialsBody = "The request could not be checked\n"

// assertRefusedCredentials checks the answer to a check whose credentials
// Verdict refuses: a denial with status 503 and the neutral body. The
// detail stays in the status message, for the logs.
func assertRefusedCredentials(t *testing.T, resp *authv3.CheckResponse, detail string) {
	t.Helper()
	denied := resp.GetDeniedResponse()
	if resp.GetStatus().GetCode() != int32(codes.Unauthenticated) || denied.GetStatus().GetCode() != 503 {
		t.Errorf("want a denial with UNAUTHENTICATED and status 503: %v", resp)
	}
	if denied.GetBody() != credentialsBody || strings.Contains(denied.GetBody(), detail) {
		t.Errorf("the body tells the end user about Verdict's credentials: %q", denied.GetBody())
	}
	if !strings.Contains(resp.GetStatus().GetMessage(), detail) {
		t.Errorf("the status message lost the detail: %q", resp.GetStatus().GetMessage())
	}
}

// A wrong key is a denial for Envoy, and counted as ext_authz. Decide keeps
// its gRPC error, and that one is counted as grpc.
func TestExtAuthzRefusedKeysAreDenials(t *testing.T) {
	const key = "envoy-key-0123456789abcdef"
	rt, _, _ := start(t, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true",
		"DASTUR_VERDICT_INTERFACES_GRPC_EXT_AUTHZ_POLICY=api-access", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+key)
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	wrong := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer wrong-key")
	resp, err := authv3.NewAuthorizationClient(conn).Check(wrong, checkRequest("GET", "/healthz", nil, nil))
	if err != nil {
		t.Fatalf("a wrong key is a denial, not a gRPC error: %v", err)
	}
	assertRefusedCredentials(t, resp, "a valid API key is required")
	if _, err := pb.NewDecisionServiceClient(conn).Decide(wrong, &pb.DecideRequest{Policy: "api-access"}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("Decide with a wrong key keeps its gRPC error: %v", err)
	}
	_, m := mgmtRaw(t, rt, "/metrics")
	if !strings.Contains(m, `verdict_request_errors_total{interface="ext_authz",code="UNAUTHENTICATED"} 1`) || !strings.Contains(m, `verdict_request_errors_total{interface="grpc",code="UNAUTHENTICATED"} 1`) {
		t.Errorf("the refusals are counted per interface, Check as ext_authz and Decide as grpc: %s", m)
	}
}

// slowRules takes time on a large body: the regular expression reads the
// whole body before it fails, so a millisecond request timeout cuts it off.
const slowRules = `    - {id: slow, when: 'input.request.body.matches("(a|b)*c(a|b)*d(a|b)*e$")', then: {outcome: ALLOW}}`

// A check that does not finish within the request timeout is a denial
// with status 503 and UNAVAILABLE (spec/ext-authz.md). Decide keeps its
// gRPC error, DEADLINE_EXCEEDED.
func TestExtAuthzTimeoutIsADenial(t *testing.T) {
	const key = "envoy-key-0123456789abcdef"
	const bodyBytes = 900000
	rt, src, _ := start(t, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true",
		"DASTUR_VERDICT_INTERFACES_GRPC_EXT_AUTHZ_POLICY=slow", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+key,
		"DASTUR_VERDICT_INTERFACES_GRPC_REQUEST_TIMEOUT=1ms")
	src.Set(buildBundle(t, adapterPolicy(t, "slow", "enforce", slowRules)))
	rt.SyncOnce(context.Background())
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+key)
	req := checkRequest("POST", "/orders", nil, nil)
	req.Attributes.Request.Http.Body = strings.Repeat("a", bodyBytes)
	resp, err := authv3.NewAuthorizationClient(conn).Check(ctx, req)
	if err != nil {
		t.Fatalf("a timed out check is a denial, not a gRPC error: %v", err)
	}
	denied := resp.GetDeniedResponse()
	if resp.GetStatus().GetCode() != int32(codes.Unavailable) || denied.GetStatus().GetCode() != 503 || denied.GetBody() != "the request did not finish within the request timeout\n" {
		t.Errorf("a timed out check: %v", resp)
	}
	input, err := structpb.NewStruct(map[string]any{"request": map[string]any{"body": strings.Repeat("a", bodyBytes)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pb.NewDecisionServiceClient(conn).Decide(ctx, &pb.DecideRequest{Policy: "slow", Input: input}); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("Decide keeps DEADLINE_EXCEEDED: %v", err)
	}
	_, m := mgmtRaw(t, rt, "/metrics")
	if !strings.Contains(m, `verdict_request_errors_total{interface="ext_authz",code="TIMEOUT"} 1`) || !strings.Contains(m, `verdict_request_errors_total{interface="grpc",code="TIMEOUT"} 1`) {
		t.Errorf("the timeouts are counted per interface: %s", m)
	}
}

// With the issuer's keys unavailable the proxy's token is refused: for
// ext_authz a denial, with the detail kept out of the body.
func TestExtAuthzJWTKeysUnavailable(t *testing.T) {
	iss := authntest.New("verdict-test")
	defer iss.Close()
	iss.SetDown(true)
	rt, _, _ := start(t, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true",
		"DASTUR_VERDICT_INTERFACES_GRPC_EXT_AUTHZ_POLICY=api-access", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=jwt",
		"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_JWT_ISSUER="+iss.URL, "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_JWT_AUDIENCE=verdict-test")
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+iss.Token("svc", nil))
	resp, err := authv3.NewAuthorizationClient(conn).Check(ctx, checkRequest("GET", "/healthz", nil, nil))
	if err != nil {
		t.Fatalf("keys unavailable is a denial, not a gRPC error: %v", err)
	}
	assertRefusedCredentials(t, resp, "signing keys are not available")
	if strings.Contains(resp.GetStatus().GetMessage(), "127.0.0.1") {
		t.Errorf("the status shows where the issuer is: %q", resp.GetStatus().GetMessage())
	}
}

func TestExtAuthzIsOffByDefaultAndNeedsAPolicy(t *testing.T) {
	rt, src, _ := start(t, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true")
	src.Set(buildBundle(t, adapterPolicy(t, "api-access", "enforce", apiRules)))
	rt.SyncOnce(context.Background())
	conn, _ := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	defer conn.Close()
	if _, err := authv3.NewAuthorizationClient(conn).Check(context.Background(), checkRequest("GET", "/healthz", nil, nil)); status.Code(err) != codes.Unimplemented {
		t.Errorf("with the flag off the service does not exist: %v", err)
	}

	// On, without a default policy: a route that names none is denied.
	rt2, src2, _ := start(t, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true")
	src2.Set(buildBundle(t, adapterPolicy(t, "api-access", "enforce", apiRules)))
	rt2.SyncOnce(context.Background())
	conn2, _ := grpc.NewClient(rt2.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	defer conn2.Close()
	client := authv3.NewAuthorizationClient(conn2)
	resp, err := client.Check(context.Background(), checkRequest("GET", "/healthz", nil, nil))
	if err != nil || resp.GetOkResponse() != nil || !strings.Contains(resp.GetStatus().GetMessage(), "no policy is mapped") {
		t.Errorf("no policy mapped: %v %v", resp, err)
	}
	if resp, err := client.Check(context.Background(), checkRequest("GET", "/healthz", nil, map[string]string{"policy": "api-access"})); err != nil || resp.GetOkResponse() == nil {
		t.Errorf("the route's policy: %v %v", resp, err)
	}
}

const guardRules = `    - {id: no-secrets, when: 'has(input.text) && input.text.contains("BEGIN PRIVATE KEY")', then: {outcome: DENY, reason: The text contains a private key, obligations: [{type: redact}]}}
    - {id: tools, when: 'input.stage == "tool_call" && input.tool.name == "shell"', then: {outcome: DENY, reason: Shell access is not allowed}}
    - {id: rest, when: 'true', then: {outcome: ALLOW}}`

// FR-6.5, ADR-034: an agent gateway asks before it passes something on,
// and gets allow or block from the policy mapped to the stage.
func TestGuardrailWebhook(t *testing.T) {
	const key = "gateway-key-0123456789abcdef"
	rt, src, sink := start(t, "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true", "DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICY=content-guardrail",
		"DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICIES=output=output-guardrail, audit=only-shadow, ghost=not-there",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+key)
	src.Set(buildBundle(t,
		adapterPolicy(t, "content-guardrail", "enforce", guardRules),
		adapterPolicy(t, "output-guardrail", "advisory", guardRules),
		adapterPolicy(t, "only-shadow", "shadow", guardRules)))
	rt.SyncOnce(context.Background())
	url := "http://" + rt.Addr(InterfaceHTTP) + guardrailCheck
	ask := func(body any) (int, map[string]any) {
		t.Helper()
		s, m, _ := httpDo(t, "POST", url, key, body)
		return s, m
	}

	s, m := ask(map[string]any{"stage": "input", "text": "what is the weather", "user": map[string]any{"id": "u1"}})
	decision, _ := m["decision"].(map[string]any)
	if s != 200 || m["action"] != "allow" || decision["policy"] != "content-guardrail" || decision["version"] != float64(2) || decision["outcome"] != "ALLOW" || decision["mode"] != "enforce" {
		t.Fatalf("allow: %d %v", s, m)
	}
	s, m = ask(map[string]any{"stage": "input", "text": "-----BEGIN PRIVATE KEY-----"})
	if s != 200 || m["action"] != "block" || m["reason"] != "The text contains a private key" || len(m["obligations"].([]any)) != 1 {
		t.Errorf("block with the reason and the obligations: %d %v", s, m)
	}
	if s, m := ask(map[string]any{"stage": "tool_call", "tool": map[string]any{"name": "shell", "arguments": map[string]any{"cmd": "ls"}}}); s != 200 || m["action"] != "block" {
		t.Errorf("a tool call: %d %v", s, m)
	}
	// A rule that cannot be evaluated: the failure setting answers, and it blocks.
	if s, m := ask(map[string]any{"stage": "tool_call"}); s != 200 || m["action"] != "block" {
		t.Errorf("a failure is never an allow: %d %v", s, m)
	}
	// The stage picks the policy. An advisory one does not block: its word is advice.
	s, m = ask(map[string]any{"stage": "output", "text": "-----BEGIN PRIVATE KEY-----"})
	advice, _ := m["advice"].(map[string]any)
	if s != 200 || m["action"] != "allow" || m["reason"] != nil || advice["action"] != "block" || advice["reason"] != "The text contains a private key" || m["decision"].(map[string]any)["mode"] != "advisory" {
		t.Errorf("advisory: %d %v", s, m)
	}
	// A policy that only has a shadow version has no answer: block.
	if s, m := ask(map[string]any{"stage": "audit", "text": "hello"}); s != 200 || m["action"] != "block" {
		t.Errorf("shadow only: %d %v", s, m)
	}

	// What cannot be answered is an error, not an action.
	for name, tc := range map[string]struct {
		body any
		code string
	}{
		"no stage":                          {map[string]any{"text": "x"}, "MALFORMED_REQUEST"},
		"not an object":                     {[]any{1}, "MALFORMED_REQUEST"},
		"a stage whose policy is not there": {map[string]any{"stage": "ghost"}, "POLICY_NOT_FOUND"},
	} {
		if s, m := ask(tc.body); s == 200 || errCode(m) != tc.code || m["action"] != nil {
			t.Errorf("%s: %d %v", name, s, m)
		}
	}
	if s, _, _ := httpDo(t, "POST", url, "", map[string]any{"stage": "input"}); s != 401 {
		t.Errorf("without the key: %d", s)
	}
	if s, _, _ := httpDo(t, "GET", url, key, nil); s != 405 {
		t.Errorf("GET: %d", s)
	}

	shut, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Shutdown(shut)
	recs := sink.Records()
	if len(recs) == 0 || recs[0].Interface != InterfaceGuardrail || recs[0].Input["stage"] != "input" {
		t.Errorf("decision records: %+v", recs)
	}

	// With the flag off the route does not exist.
	off, _, _ := start(t)
	if s, m, _ := httpDo(t, "POST", "http://"+off.Addr(InterfaceHTTP)+guardrailCheck, "", map[string]any{"stage": "input"}); s != 404 {
		t.Errorf("flag off: %d %v", s, m)
	}
}

// ADR-034 amendment 1: agentgateway's prompt guard webhook. Its request
// hook is stage input, its response hook stage output; yes is an empty
// action, no a reject with 403, and what cannot be answered an error.
func TestGuardrailAgentgateway(t *testing.T) {
	const key = "gateway-key-0123456789abcdef"
	rt, src, sink := start(t, "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICIES=input=content-guardrail, output=output-guardrail",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+key)
	src.Set(buildBundle(t,
		adapterPolicy(t, "content-guardrail", "enforce", guardRules),
		adapterPolicy(t, "output-guardrail", "enforce", `    - {id: quiet, when: 'input.text.contains("password")', then: {outcome: DENY}}
    - {id: rest, when: 'true', then: {outcome: ALLOW}}`),
		adapterPolicy(t, "advisory-guardrail", "advisory", guardRules)))
	rt.SyncOnce(context.Background())
	base := "http://" + rt.Addr(InterfaceHTTP)
	ask := func(path string, body any) (int, map[string]any) {
		t.Helper()
		s, m, _ := httpDo(t, "POST", base+path, key, body)
		return s, m
	}
	prompt := func(contents ...any) map[string]any {
		var msgs []any
		for _, c := range contents {
			msgs = append(msgs, map[string]any{"role": "user", "content": c})
		}
		return map[string]any{"body": map[string]any{"messages": msgs}}
	}
	answer := func(text string) map[string]any {
		return map[string]any{"body": map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": text}}}}}
	}

	if s, m := ask(guardrailAGRequest, prompt("what is the weather")); s != 200 || len(m) != 1 || len(m["action"].(map[string]any)) != 0 {
		t.Fatalf("pass: %d %v", s, m)
	}
	// The text of every message is read, including a list of parts.
	parts := []any{map[string]any{"type": "text", "text": "here is my key"}, map[string]any{"type": "text", "text": "-----BEGIN PRIVATE KEY-----"}}
	s, m := ask(guardrailAGRequest, prompt("hello", parts))
	act, _ := m["action"].(map[string]any)
	if s != 200 || act["body"] != "Blocked by policy" || act["status_code"] != float64(403) || act["reason"] != "The text contains a private key" || len(act) != 3 {
		t.Errorf("reject with the policy's reason in reason only: %d %v", s, m)
	}
	// The response hook is stage output; a reject without a reason names the policy.
	if s, m := ask(guardrailAGResponse, answer("the weather is fine")); s != 200 || len(m["action"].(map[string]any)) != 0 {
		t.Errorf("answer passes: %d %v", s, m)
	}
	s, m = ask(guardrailAGResponse, answer("the password is hunter2"))
	act, _ = m["action"].(map[string]any)
	if s != 200 || act["body"] != "Blocked by policy" || act["reason"] != "blocked by policy output-guardrail" {
		t.Errorf("answer rejected: %d %v", s, m)
	}
	// What cannot be answered is an error, so the gateway's failureMode applies.
	for name, tc := range map[string]struct {
		path string
		body any
		code string
	}{
		"no messages":          {guardrailAGRequest, map[string]any{"body": map[string]any{}}, "MALFORMED_REQUEST"},
		"messages on response": {guardrailAGResponse, prompt("x"), "MALFORMED_REQUEST"},
		"not an object":        {guardrailAGRequest, []any{1}, "MALFORMED_REQUEST"},
	} {
		if s, m := ask(tc.path, tc.body); s == 200 || errCode(m) != tc.code {
			t.Errorf("%s: %d %v", name, s, m)
		}
	}
	if s, _, _ := httpDo(t, "POST", base+guardrailAGRequest, "", prompt("x")); s != 401 {
		t.Errorf("without the key: %d", s)
	}

	// An advisory policy passes, and a stage with no policy is an error.
	adv, src2, _ := start(t, "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICIES=input=advisory-guardrail")
	src2.Set(buildBundle(t, adapterPolicy(t, "advisory-guardrail", "advisory", guardRules)))
	adv.SyncOnce(context.Background())
	if s, m, _ := httpDo(t, "POST", "http://"+adv.Addr(InterfaceHTTP)+guardrailAGRequest, "", prompt("-----BEGIN PRIVATE KEY-----")); s != 200 || len(m["action"].(map[string]any)) != 0 {
		t.Errorf("advisory passes: %d %v", s, m)
	}
	if s, m, _ := httpDo(t, "POST", "http://"+adv.Addr(InterfaceHTTP)+guardrailAGResponse, "", answer("x")); s == 200 || errCode(m) != "POLICY_NOT_FOUND" {
		t.Errorf("no policy for output: %d %v", s, m)
	}

	shut, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Shutdown(shut)
	recs := sink.Records()
	if len(recs) == 0 || recs[0].Interface != InterfaceGuardrail || recs[0].Input["stage"] != "input" || recs[0].Input["text"] != "what is the weather" {
		t.Errorf("decision records: %+v", recs)
	}

	off, _, _ := start(t)
	if s, _, _ := httpDo(t, "POST", "http://"+off.Addr(InterfaceHTTP)+guardrailAGRequest, "", prompt("x")); s != 404 {
		t.Errorf("flag off: %d", s)
	}
}

// FEAT-017.1: the layers of adapter behavior resolve platform over bundle
// over default, field by field, and empty means unset.
func TestAdapterBehaviorResolve(t *testing.T) {
	if got := Resolve(nil, nil); got != DefaultBehavior {
		t.Errorf("default: %+v", got)
	}
	platform := &AdapterBehavior{OnShadowOnly: BehaviorDeny}
	bundle := &AdapterBehavior{OnShadowOnly: BehaviorError, OnIndeterminate: BehaviorAllowWithWarning, ResultShape: ShapeBoolean}
	want := AdapterBehavior{OnShadowOnly: BehaviorDeny, OnIndeterminate: BehaviorAllowWithWarning, OnEscalate: BehaviorError, ResultShape: ShapeBoolean}
	if got := Resolve(platform, bundle); got != want {
		t.Errorf("platform over bundle over default: %+v", got)
	}
	if got := Resolve(nil, bundle); got.OnShadowOnly != BehaviorError {
		t.Errorf("bundle over default: %+v", got)
	}
	if got := ResolveOver(YesNoDefaults, &AdapterBehavior{}, nil); got != YesNoDefaults {
		t.Errorf("an empty layer is unset: %+v", got)
	}
	if err := (AdapterBehavior{OnEscalate: "allow"}).Validate(); err == nil {
		t.Error("allow is not an answer for ESCALATE")
	}
	if err := want.Validate(); err != nil {
		t.Error(err)
	}
}

// behaviorPolicy is a policy whose answer is the given status: a rule that
// cannot be evaluated, mapped by onIndeterminate.
func behaviorPolicy(t *testing.T, id, mode, onIndeterminate string) map[string]any {
	t.Helper()
	doc := adapterPolicy(t, id, mode, `    - {id: broken, when: 'input.nothing.here == 1', then: {outcome: ALLOW}}`)
	doc["onIndeterminate"] = onIndeterminate
	return doc
}

type answerKind string

const (
	said   answerKind = "yes"
	refuse answerKind = "no"
	failed answerKind = "error"
)

// Each setting value on each existing adapter. The policies are named by
// what they give: shadow-only, INDETERMINATE and ESCALATE.
func TestAdapterBehaviorSettings(t *testing.T) {
	const key = "behavior-key-0123456789abcdef"
	type want struct{ shadow, indeterminate, escalate answerKind }
	cases := []struct {
		name string
		env  []string
		want want
	}{
		{"defaults keep today's answers", nil, want{refuse, refuse, refuse}},
		{"allow, error", []string{"SHADOW_ONLY=allow", "INDETERMINATE=error", "ESCALATE=error"}, want{said, failed, failed}},
		{"deny, deny", []string{"SHADOW_ONLY=deny", "INDETERMINATE=deny", "ESCALATE=deny"}, want{refuse, refuse, refuse}},
		{"error, allow-with-warning", []string{"SHADOW_ONLY=error", "INDETERMINATE=allow-with-warning", "ESCALATE=allow-with-warning"}, want{failed, said, said}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := []string{"DASTUR_VERDICT_INTERFACES_HTTP_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true",
				"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true", "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true", "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true",
				"DASTUR_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICIES=shadow=only-shadow, indet=indeterminate, esc=escalated",
				"DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICIES=shadow=only-shadow, indet=indeterminate, esc=escalated",
				"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + key,
				"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY=" + key}
			for _, prefix := range []string{"HTTP_AUTHZEN", "HTTP_GUARDRAIL", "GRPC_EXT_AUTHZ"} {
				for _, e := range tc.env {
					name, value, _ := strings.Cut(e, "=")
					name = map[string]string{"SHADOW_ONLY": "ON_SHADOW_ONLY", "INDETERMINATE": "ON_INDETERMINATE", "ESCALATE": "ON_ESCALATE"}[name]
					env = append(env, "DASTUR_VERDICT_INTERFACES_"+prefix+"_BEHAVIOR_"+name+"="+value)
				}
			}
			rt, src, _ := start(t, env...)
			src.Set(buildBundle(t,
				behaviorPolicy(t, "only-shadow", "shadow", "error"),
				behaviorPolicy(t, "indeterminate", "enforce", "error"),
				behaviorPolicy(t, "escalated", "enforce", "escalate")))
			rt.SyncOnce(context.Background())

			http := func(path string, body any, yes func(map[string]any) bool) (answerKind, map[string]any) {
				t.Helper()
				s, m, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+path, key, body)
				switch {
				case s != 200:
					return failed, m
				case yes(m):
					return said, m
				}
				return refuse, m
			}
			conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+key)
			for i, s := range []struct {
				name, tag string
				want      answerKind
			}{{"shadow-only", "shadow", tc.want.shadow}, {"INDETERMINATE", "indet", tc.want.indeterminate}, {"ESCALATE", "esc", tc.want.escalate}} {
				got, m := http(authzenEvaluation, map[string]any{"subject": map[string]any{"type": "user", "id": "a"}, "resource": map[string]any{"type": s.tag, "id": "1"}, "action": map[string]any{"name": "read"}},
					func(m map[string]any) bool { return m["decision"] == true })
				if got != s.want {
					t.Errorf("authzen %s: %s, want %s: %v", s.name, got, s.want, m)
				}
				if got == said && s.want == said && i > 0 {
					if c, _ := m["context"].(map[string]any); c["warning"] == nil {
						t.Errorf("authzen %s: yes without the warning: %v", s.name, m)
					}
				}
				got, m = http(guardrailCheck, map[string]any{"stage": s.tag}, func(m map[string]any) bool { return m["action"] == "allow" })
				if got != s.want {
					t.Errorf("guardrail %s: %s, want %s: %v", s.name, got, s.want, m)
				}
				resp, err := authv3.NewAuthorizationClient(conn).Check(ctx, checkRequest("GET", "/x", nil, map[string]string{"policy": map[string]string{"shadow": "only-shadow", "indet": "indeterminate", "esc": "escalated"}[s.tag]}))
				if err != nil {
					t.Fatal(err)
				}
				got = refuse
				switch {
				case resp.GetOkResponse() != nil:
					got = said
				case resp.GetStatus().GetCode() == int32(codes.Unavailable):
					got = failed
				}
				if got != s.want {
					t.Errorf("ext_authz %s: %s, want %s: %v", s.name, got, s.want, resp)
				}
			}
		})
	}
}

// A value outside the closed set is refused when the configuration is read.
func TestAdapterBehaviorRefusesUnknownValue(t *testing.T) {
	_, err := config.Load(config.Verdict, config.Source{Env: []string{"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", allowUnsignedFixtures,
		"DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_BEHAVIOR_ON_ESCALATE=allow"}})
	if err == nil {
		t.Error("allow is not an answer for ESCALATE")
	}
}

// FEAT-017.2: the adapters member of the policy that answers is the bundle
// layer of each existing adapter, and platform configuration wins over it.
func TestAdapterBehaviorFromBundle(t *testing.T) {
	const key = "behavior-key-0123456789abcdef"
	for _, tc := range []struct {
		name     string
		platform []string
		want     answerKind
	}{
		{"the bundle layer applies", nil, said},
		{"platform configuration wins", []string{"DENY"}, refuse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := []string{"DASTUR_VERDICT_INTERFACES_HTTP_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true",
				"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true", "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true", "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true",
				"DASTUR_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICIES=indet=indeterminate",
				"DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICIES=indet=indeterminate",
				"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + key,
				"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY=" + key}
			for _, v := range tc.platform {
				for _, p := range []string{"HTTP_AUTHZEN", "HTTP_GUARDRAIL", "GRPC_EXT_AUTHZ"} {
					env = append(env, "DASTUR_VERDICT_INTERFACES_"+p+"_BEHAVIOR_ON_INDETERMINATE="+strings.ToLower(v))
				}
			}
			rt, src, _ := start(t, env...)
			doc := behaviorPolicy(t, "indeterminate", "enforce", "error")
			warn := map[string]any{"onIndeterminate": "allow-with-warning"}
			doc["adapters"] = map[string]any{"authzen": warn, "guardrail": warn, "extAuthz": warn}
			src.Set(buildBundle(t, doc))
			rt.SyncOnce(context.Background())

			s, m, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+authzenEvaluation, key, map[string]any{"subject": map[string]any{"type": "user", "id": "a"}, "resource": map[string]any{"type": "indet", "id": "1"}, "action": map[string]any{"name": "read"}})
			if got := map[bool]answerKind{true: said, false: refuse}[s == 200 && m["decision"] == true]; got != tc.want {
				t.Errorf("authzen: %s, want %s: %v", got, tc.want, m)
			}
			s, m, _ = httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+guardrailCheck, key, map[string]any{"stage": "indet"})
			if got := map[bool]answerKind{true: said, false: refuse}[s == 200 && m["action"] == "allow"]; got != tc.want {
				t.Errorf("guardrail: %s, want %s: %v", got, tc.want, m)
			}
			conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+key)
			resp, err := authv3.NewAuthorizationClient(conn).Check(ctx, checkRequest("GET", "/x", nil, map[string]string{"policy": "indeterminate"}))
			if err != nil {
				t.Fatal(err)
			}
			if got := map[bool]answerKind{true: said, false: refuse}[resp.GetOkResponse() != nil]; got != tc.want {
				t.Errorf("ext_authz: %s, want %s: %v", got, tc.want, resp)
			}
		})
	}
}
