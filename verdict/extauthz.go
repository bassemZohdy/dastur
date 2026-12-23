package verdict

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	rpcstatus "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/service"
)

// The Envoy external authorization adapter (FR-6.5, FR-8.14, ADR-034):
// the gRPC service envoy.service.auth.v3.Authorization on the gRPC
// decision listener. A check request becomes the input of a policy, and
// the policy's answer becomes OK or denied. spec/ext-authz.md says what
// the mapping keeps and what it loses.
const (
	InterfaceExtAuthz = "ext_authz"
	// extAuthzPolicyKey is the context extension an Envoy route sets to
	// name the policy that answers for it.
	extAuthzPolicyKey = "policy"
	// extAuthzNamespace is where the decision is put in the dynamic
	// metadata of the response.
	extAuthzNamespace = "dastur"
)

type extAuthz struct {
	authv3.UnimplementedAuthorizationServer
	r        *Runtime
	policy   string // answers when the route names none
	behavior adapterSetting
}

// Check answers one request Envoy asks about. It always answers with a
// response: a request that cannot be evaluated is denied, with the reason
// (NFR-12). The interceptor in newGRPCServer does the same when the
// credentials are refused or the request times out. The cases in which Envoy
// gets no answer, and so failure_mode_allow applies, are listed in
// spec/ext-authz.md under "When Envoy gets no answer".
func (a *extAuthz) Check(ctx context.Context, in *authv3.CheckRequest) (*authv3.CheckResponse, error) {
	attrs := in.GetAttributes()
	policy := attrs.GetContextExtensions()[extAuthzPolicyKey]
	if policy == "" {
		policy = a.policy
	}
	if policy == "" {
		a.r.requestError(InterfaceExtAuthz, service.PolicyNotFound)
		return extAuthzDenied(codes.NotFound, http.StatusForbidden, "no policy is mapped to this request: set the context extension 'policy' on the route, or verdict.interfaces.grpc.extAuthz.policy", nil), nil
	}
	d, perr := a.r.decideFull(InterfaceExtAuthz, callerOf(ctx), service.Request{Policy: policy, Input: extAuthzInput(attrs)})
	if perr != nil {
		code, status := codes.Unavailable, http.StatusServiceUnavailable
		if perr.Code == service.PolicyNotFound {
			code, status = codes.NotFound, http.StatusForbidden
		}
		return extAuthzDenied(code, status, perr.Message, nil), nil
	}
	out := d.Output
	ans := a.behavior.answer(d)
	if ans.err != nil {
		return extAuthzDenied(codes.Unavailable, http.StatusServiceUnavailable, ans.err.Message, nil), nil
	}
	binding, advice, advisory := ans.binding, ans.advice, ans.advisory
	fields := map[string]any{"policy": out.Trace.Policy, "version": float64(out.Trace.Version), "mode": out.Trace.Mode, "status": out.Status, "bundle": out.Trace.Bundle}
	if out.Status == core.Fired {
		fields["outcome"] = out.Outcome
	}
	if out.Reason != "" {
		fields["reason"] = out.Reason
	}
	if ans.warning != "" {
		fields["warning"] = ans.warning
		a.r.told(InterfaceExtAuthz, d, ans)
	}
	if advisory {
		fields["advisory"], fields["advice"] = true, map[bool]string{true: "allow", false: "deny"}[advice]
	}
	// The metadata is for Envoy's access log and later filters. An outcome
	// that has no plain form there is left out, not a reason to deny.
	meta, err := structpb.NewStruct(map[string]any{extAuthzNamespace: fields})
	if err != nil {
		delete(fields, "outcome")
		meta, _ = structpb.NewStruct(map[string]any{extAuthzNamespace: fields})
	}
	if binding {
		return &authv3.CheckResponse{Status: &rpcstatus.Status{Code: int32(codes.OK)}, HttpResponse: &authv3.CheckResponse_OkResponse{OkResponse: &authv3.OkHttpResponse{}}, DynamicMetadata: meta}, nil
	}
	reason := out.Reason
	if reason == "" {
		reason = "The request is not allowed"
	}
	return extAuthzDenied(codes.PermissionDenied, http.StatusForbidden, reason, meta), nil
}

func extAuthzDenied(code codes.Code, status int, message string, meta *structpb.Struct) *authv3.CheckResponse {
	return &authv3.CheckResponse{
		Status: &rpcstatus.Status{Code: int32(code), Message: message},
		HttpResponse: &authv3.CheckResponse_DeniedResponse{DeniedResponse: &authv3.DeniedHttpResponse{
			Status:  &typev3.HttpStatus{Code: typev3.StatusCode(status)},
			Body:    message + "\n",
			Headers: []*corev3.HeaderValueOption{{Header: &corev3.HeaderValue{Key: "content-type", Value: "text/plain; charset=utf-8"}}},
		}},
		DynamicMetadata: meta,
	}
}

// extAuthzLimited answers a check that the rate limit refuses (ADR-049): a
// denied response of status 429 with the seconds in a retry-after header. It
// is a response and not a gRPC error, so that failure_mode_allow cannot let
// the request through.
func extAuthzLimited(e *service.Error) *authv3.CheckResponse {
	resp := extAuthzDenied(codes.ResourceExhausted, http.StatusTooManyRequests, e.Message, nil)
	if secs, ok := retryAfter(e); ok {
		denied := resp.GetDeniedResponse()
		denied.Headers = append(denied.Headers, &corev3.HeaderValueOption{Header: &corev3.HeaderValue{Key: "retry-after", Value: strconv.Itoa(secs)}})
	}
	return resp
}

// extAuthzRefusedCredentials answers a check whose credentials Verdict
// refuses. The fault is the proxy's credentials, which the end user cannot
// fix by signing in, so the status is 503 and not 401. The end user gets a
// neutral body; the detail stays in the status message for the logs.
func extAuthzRefusedCredentials(detail string) *authv3.CheckResponse {
	resp := extAuthzDenied(codes.Unauthenticated, http.StatusServiceUnavailable, detail, nil)
	resp.GetDeniedResponse().Body = "The request could not be checked\n"
	return resp
}

// extAuthzInput is the input of the policy: what Envoy says about the
// request, its source and its destination, as plain values.
func extAuthzInput(a *authv3.AttributeContext) map[string]any {
	h := a.GetRequest().GetHttp()
	headers := map[string]any{}
	for k, v := range h.GetHeaders() {
		headers[strings.ToLower(k)] = v
	}
	request := map[string]any{
		"id": h.GetId(), "method": h.GetMethod(), "path": h.GetPath(), "host": h.GetHost(), "scheme": h.GetScheme(),
		"query": h.GetQuery(), "protocol": h.GetProtocol(), "size": float64(h.GetSize()), "headers": headers,
	}
	if body := h.GetBody(); body != "" {
		request["body"] = body
	}
	extensions := map[string]any{}
	for k, v := range a.GetContextExtensions() {
		extensions[k] = v
	}
	return map[string]any{"request": request, "source": extAuthzPeer(a.GetSource()), "destination": extAuthzPeer(a.GetDestination()), "context": extensions}
}

func extAuthzPeer(p *authv3.AttributeContext_Peer) map[string]any {
	out := map[string]any{"principal": p.GetPrincipal(), "service": p.GetService()}
	if sa := p.GetAddress().GetSocketAddress(); sa != nil {
		out["address"], out["port"] = sa.GetAddress(), float64(sa.GetPortValue())
	}
	if c := p.GetCertificate(); c != "" {
		out["certificate"] = c
	}
	return out
}
