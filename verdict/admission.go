package verdict

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/service"
)

// The Kubernetes validating admission webhook adapter (FEAT-011, ADR-042):
// one route the API server calls before it stores an object. The request
// is the AdmissionRequest, the policy of its resource answers, and the
// answer is an AdmissionReview. spec/admission.md is the contract.
const (
	InterfaceAdmission = "admission"
	admissionReview    = "/admission/v1/review"
	admissionVersion   = "admission.k8s.io/v1"
)

// Error codes of the admission adapter (spec/error-model.yaml): the answer
// of a policy that has none, when its behavior says error.
const (
	codeIndeterminate = "INDETERMINATE"
	codeEscalate      = "ESCALATE"
)

// The AdmissionRequest fields that become the input of the policy. uid is
// not one of them: the adapter keeps it and writes it back.
var admissionFields = []string{"kind", "resource", "subResource", "name", "namespace", "operation", "userInfo", "object", "oldObject", "dryRun", "options"}

type admission struct {
	behavior AdapterBehavior
	policy   string            // answers when the resource is not listed
	byKey    map[string]string // resource or resource/subresource -> policy
}

func newAdmission(policy, policies string, behavior AdapterBehavior) *admission {
	a := &admission{policy: policy, byKey: map[string]string{}, behavior: behavior}
	for _, entry := range strings.Split(policies, ",") {
		if k, v, ok := strings.Cut(entry, "="); ok {
			a.byKey[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return a
}

// policyFor is the policy of a resource: its resource/subresource key, then
// its resource key, then the default.
func (a *admission) policyFor(group, resource, sub string) string {
	key := resource
	if group != "" {
		key += "." + group
	}
	if sub != "" {
		if p, ok := a.byKey[key+"/"+sub]; ok {
			return p
		}
	}
	if p, ok := a.byKey[key]; ok {
		return p
	}
	return a.policy
}

// serve answers the body of an AdmissionReview. A request that cannot be
// answered is an error and not an AdmissionReview, so that the webhook's
// failurePolicy decides.
func (a *admission) serve(r *Runtime, caller string, body []byte) (any, *service.Error) {
	fail := func(e *service.Error) (any, *service.Error) {
		r.requestError(InterfaceAdmission, e.Code)
		return nil, e
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fail(malformed("the request body is not valid JSON"))
	}
	top, ok := v.(map[string]any)
	if !ok {
		return fail(malformed("the request must be a JSON object"))
	}
	if top["apiVersion"] != admissionVersion || top["kind"] != "AdmissionReview" {
		return fail(malformed("only %s AdmissionReview is served; set admissionReviewVersions: [\"v1\"] in the webhook configuration", admissionVersion))
	}
	req, ok := top["request"].(map[string]any)
	if !ok {
		return fail(malformed("request is required and must be an object"))
	}
	uid, _ := req["uid"].(string)
	if uid == "" {
		return fail(malformed("request.uid is required and must be a string"))
	}
	input := map[string]any{}
	for _, f := range admissionFields {
		if x, has := req[f]; has && x != nil {
			input[f] = x
		}
	}
	if s, _ := input["subResource"].(string); s == "" {
		delete(input, "subResource")
	}
	if s, _ := input["namespace"].(string); s == "" {
		delete(input, "namespace")
	}
	res, _ := input["resource"].(map[string]any)
	resource, _ := res["resource"].(string)
	if resource == "" {
		return fail(malformed("request.resource.resource is required and must be a string"))
	}
	if s, _ := input["operation"].(string); s == "" {
		return fail(malformed("request.operation is required and must be a string"))
	}
	group, _ := res["group"].(string)
	sub, _ := input["subResource"].(string)
	policy := a.policyFor(group, resource, sub)
	if policy == "" {
		return fail(&service.Error{Code: service.PolicyNotFound, Message: fmt.Sprintf("no policy is mapped to the resource '%s'", resource)})
	}
	dryRun, _ := req["dryRun"].(bool)
	input["dryRun"] = dryRun

	d, perr := r.decideFullDry(InterfaceAdmission, caller, service.Request{Policy: policy, Input: input}, dryRun)
	if perr != nil {
		return nil, perr
	}
	out := d.Output
	ans := a.behavior.answer(d)
	if ans.err != nil {
		switch {
		case d.NoVerdict:
		case out.Status == core.Indeterminate:
			ans.err = &service.Error{Code: codeIndeterminate, Message: "The policy could not decide this request"}
		case out.Status == core.Escalate:
			ans.err = &service.Error{Code: codeEscalate, Message: "The policy asks for this decision to be escalated"}
		}
		return fail(ans.err)
	}
	response := map[string]any{"uid": uid, "allowed": ans.binding}
	var warnings []string
	if ans.advisory {
		reason := out.Reason
		if reason == "" {
			reason = "the policy would have refused this request"
			if ans.advice {
				reason = "the policy would have allowed this request"
			}
		}
		warnings = append(warnings, "advice: "+reason)
	}
	if ans.warning != "" {
		r.told(InterfaceAdmission, d, ans)
		// A shadow-only policy that is allowed is in the record, not in the
		// answer (spec/admission.md).
		if !d.NoVerdict {
			warnings = append(warnings, "warning: "+ans.warning)
		}
	}
	if len(warnings) > 0 {
		response["warnings"] = warnings
	}
	if !ans.binding {
		message := out.Reason
		switch {
		case d.NoVerdict:
			message = "The policy has only a shadow version"
		case out.Status == core.NotApplicable:
			message = "No rule of the policy applies"
		case message == "" && out.Status == core.Indeterminate:
			message = "The policy could not decide this request"
		case message == "" && out.Status == core.Escalate:
			message = "The policy asks for this decision to be escalated"
		case message == "":
			message = "The policy refused this request"
		}
		response["status"] = map[string]any{"status": "Failure", "code": 403, "message": message}
	}
	return map[string]any{"apiVersion": admissionVersion, "kind": "AdmissionReview", "response": response}, nil
}
