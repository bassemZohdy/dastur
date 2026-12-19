package verdict

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/service"
)

// The guardrail webhook adapter (FR-6.5, ADR-034): one route an agent
// gateway calls before it passes on a prompt, an answer or a tool call.
// The request is the input of the policy mapped to its stage, and the
// answer is allow or block. spec/guardrail-webhook.md is the contract.
const (
	InterfaceGuardrail = "guardrail"
	guardrailCheck     = "/guardrail/v1/check"

	// agentgateway's prompt guard webhook (ADR-034, amendment 1): its
	// request hook is stage input and its response hook stage output. The
	// gateway's webhook sets these paths with a `:path` header expression.
	guardrailAGRequest  = "/guardrail/agentgateway/request"
	guardrailAGResponse = "/guardrail/agentgateway/response"

	// agBlocked is the body of a reject. It reaches the end user, so the
	// policy's reason stays in the reject's reason.
	agBlocked = "Blocked by policy"
)

type guardrail struct {
	behavior adapterSetting
	policy   string            // answers when the stage is not listed
	byStage  map[string]string // stage -> policy
}

func newGuardrail(policy, policies string, behavior adapterSetting) *guardrail {
	g := &guardrail{policy: policy, byStage: map[string]string{}, behavior: behavior}
	for _, entry := range strings.Split(policies, ",") {
		if k, v, ok := strings.Cut(entry, "="); ok {
			g.byStage[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return g
}

// serve answers the body of a check. A check that cannot be answered, for
// example because no policy is mapped to its stage, is an error and not an
// action: a gateway must not read a wrong mapping as allow.
func (g *guardrail) serve(r *Runtime, caller string, body []byte) (any, *service.Error) {
	fail := func(e *service.Error) (any, *service.Error) {
		r.requestError(InterfaceGuardrail, e.Code)
		return nil, e
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fail(malformed("the request body is not valid JSON"))
	}
	input, ok := v.(map[string]any)
	if !ok {
		return fail(malformed("the request must be a JSON object"))
	}
	stage, _ := input["stage"].(string)
	if stage == "" {
		return fail(malformed("stage is required and must be a string, for example input, output or tool_call"))
	}
	d, ans, perr := g.decide(r, caller, stage, input)
	if perr != nil {
		return nil, perr
	}
	out := d.Output
	action := func(yes bool) string {
		if yes {
			return "allow"
		}
		return "block"
	}
	binding, advice, advisory := ans.binding, ans.advice, ans.advisory
	decision := map[string]any{"status": out.Status, "policy": out.Trace.Policy, "version": out.Trace.Version, "mode": out.Trace.Mode}
	if out.Status == core.Fired {
		decision["outcome"] = out.Outcome
	}
	res := map[string]any{"action": action(binding), "decision": decision}
	if ans.warning != "" {
		res["warning"] = ans.warning
	}
	told := res
	if advisory {
		// The policy's word is advice: it is passed on, and does not block.
		told = map[string]any{"action": action(advice)}
		res["advice"] = told
	}
	if out.Reason != "" {
		told["reason"] = out.Reason
	}
	if len(out.Obligations) > 0 {
		told["obligations"] = out.Obligations
	}
	return res, nil
}

// decide answers one check: the policy mapped to the stage decides on the
// input, and the adapter's behavior turns the decision into yes or no.
func (g *guardrail) decide(r *Runtime, caller, stage string, input map[string]any) (service.Decision, yesNo, *service.Error) {
	fail := func(e *service.Error) (service.Decision, yesNo, *service.Error) {
		r.requestError(InterfaceGuardrail, e.Code)
		return service.Decision{}, yesNo{}, e
	}
	policy, listed := g.byStage[stage]
	if !listed {
		policy = g.policy
	}
	if policy == "" {
		return fail(&service.Error{Code: service.PolicyNotFound, Message: fmt.Sprintf("no policy is mapped to the stage '%s'", stage)})
	}
	d, perr := r.decideFull(InterfaceGuardrail, caller, service.Request{Policy: policy, Input: input})
	if perr != nil {
		return d, yesNo{}, perr
	}
	ans := g.behavior.answer(d)
	if ans.err != nil {
		return fail(ans.err)
	}
	if ans.warning != "" {
		r.told(InterfaceGuardrail, d, ans)
	}
	return d, ans, nil
}

// serveAgentgateway answers agentgateway's prompt guard webhook (ADR-034,
// amendment 1, spec/guardrail-webhook.md). Yes is a pass, an empty action;
// no is a reject with status 403. An advisory policy passes. What cannot be
// answered is an error, so the gateway's failureMode applies.
func (g *guardrail) serveAgentgateway(r *Runtime, caller, path string, body []byte) (any, *service.Error) {
	fail := func(e *service.Error) (any, *service.Error) {
		r.requestError(InterfaceGuardrail, e.Code)
		return nil, e
	}
	stage, member := "input", "messages"
	if path == guardrailAGResponse {
		stage, member = "output", "choices"
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fail(malformed("the request body is not valid JSON"))
	}
	hook, _ := v.(map[string]any)
	inner, _ := hook["body"].(map[string]any)
	items, ok := inner[member].([]any)
	if !ok {
		return fail(malformed("the request must be agentgateway's webhook body, with body.%s a list", member))
	}
	var texts []string
	for _, it := range items {
		m, _ := it.(map[string]any)
		if stage == "output" {
			m, _ = m["message"].(map[string]any)
		}
		texts = append(texts, contentText(m["content"])...)
	}
	input := map[string]any{"stage": stage, member: items, "text": strings.Join(texts, "\n")}
	d, ans, perr := g.decide(r, caller, stage, input)
	if perr != nil {
		return nil, perr
	}
	if ans.binding {
		return map[string]any{"action": map[string]any{}}, nil
	}
	reason := d.Output.Reason
	if reason == "" {
		reason = "blocked by policy " + d.Output.Trace.Policy
	}
	return map[string]any{"action": map[string]any{"body": agBlocked, "status_code": 403, "reason": reason}}, nil
}

// contentText is the text of one message's content: a string, or the text
// parts of a list of parts.
func contentText(c any) []string {
	switch c := c.(type) {
	case string:
		return []string{c}
	case []any:
		var out []string
		for _, p := range c {
			if m, ok := p.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					out = append(out, t)
				}
			}
		}
		return out
	}
	return nil
}
