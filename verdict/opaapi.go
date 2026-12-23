package verdict

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/service"
)

// The OPA-compatible decision endpoint (FEAT-012, ADR-043): the read path
// of OPA's Data API, POST /v1/data/{path}, so that a client written for
// OPA can ask Verdict. A path is mapped to a policy by a configured table;
// the answer is OPA's {"result": ...}, {} for an undefined document, or
// OPA's error envelope {"code", "message"}.
const (
	InterfaceOPA = "opa"
	opaData      = "/v1/data"
)

type opa struct {
	behavior adapterSetting
	byPath   map[string]string // path -> policy
	shapes   map[string]string // path -> resultShape
}

func newOPA(policies, shapes string, behavior adapterSetting) *opa {
	return &opa{behavior: behavior, byPath: pairs(policies), shapes: pairs(shapes)}
}

// pairs reads the key=value entries of an OPA setting, separated by commas.
// An entry without '=' is left out.
func pairs(list string) map[string]string {
	out := map[string]string{}
	for _, entry := range strings.Split(list, ",") {
		if k, v, ok := strings.Cut(entry, "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// behaviorOfOPA reads the platform layer of the adapter and resolves it
// over DefaultBehavior, the owner's defaults (docs/adapter-behavior.md).
func (r *Runtime) behaviorOfOPA(prefix string) AdapterBehavior {
	// A shadow-only policy answers no unless the platform says otherwise: an
	// OPA caller reads {"result": true} as a grant, so allowing is an opt-in
	// (owner's allow default covers the admission webhook, ADR-042).
	return r.opaSetting(prefix).effective()
}

// opaError is OPA's error envelope.
func opaError(code, message string) map[string]any {
	return map[string]any{"code": code, "message": message}
}

// opaStatus maps an error of the service to the status and code of OPA
// (ADR-043).
func opaStatus(code string) (int, string) {
	switch code {
	case service.MalformedRequest:
		return http.StatusBadRequest, "invalid_argument"
	case codeUnauthenticated:
		return http.StatusUnauthorized, "unauthorized"
	case "FORBIDDEN":
		return http.StatusForbidden, "forbidden"
	case service.PolicyNotFound, codeNotFound:
		return http.StatusNotFound, "not_found"
	case codeTooLarge:
		return http.StatusRequestEntityTooLarge, "invalid_argument"
	case service.NoBundle, codeTimeout, "OVERLOADED":
		return http.StatusServiceUnavailable, "unavailable"
	case codeRateLimited:
		return http.StatusTooManyRequests, "unavailable"
	}
	return http.StatusInternalServerError, "internal_error"
}

func writeOPA(w http.ResponseWriter, req *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	if p := req.URL.Query().Get("pretty"); p == "true" {
		enc.SetIndent("", "  ")
	}
	enc.Encode(v)
}

// opaRefused are the query parameters of OPA that Verdict does not honor
// and so refuses rather than answers without. explain is refused too, except
// for the values in explainValues.
var opaRefused = []string{"explain", "provenance", "metrics", "instrument", "strict-builtin-errors"}

// explainValues are the values of explain that Verdict answers (ADR-043).
// notes gets an empty explanation on a defined answer, which is what OPA 1.23.2
// gives for a policy with no trace() notes; off is the same as no explain.
const explainValues = "notes and off"

// refused tells whether a refused query parameter has a value Verdict cannot
// answer without. Only false is the same as absent, and for explain notes and off.
func refused(name string, values []string) bool {
	if len(values) != 1 {
		return true
	}
	switch v := values[0]; {
	case v == "false":
		return false
	case name == "explain" && (v == "notes" || v == "off"):
		return false
	}
	return true
}

// handle serves one request on /v1/data/{path}. Errors, also those of
// authentication, are in OPA's envelope.
func (o *opa) handle(r *Runtime, w http.ResponseWriter, req *http.Request, auth *authenticator, maxBytes int64, timeout time.Duration) {
	fail := func(code, msg string) {
		r.requestError(InterfaceOPA, code)
		status, ocode := opaStatus(code)
		writeOPA(w, req, status, opaError(ocode, msg))
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		r.requestError(InterfaceOPA, codeMethodNotAllowed)
		writeOPA(w, req, http.StatusMethodNotAllowed, opaError("METHOD_NOT_ALLOWED", "use POST"))
		return
	}
	var certs []*x509.Certificate
	if req.TLS != nil {
		certs = verifiedLeaf(*req.TLS)
	}
	caller, err := auth.check(req.Context(), req.Header.Values("Authorization"), certs)
	if err != nil {
		if errors.Is(err, errKeysUnavailable) {
			r.log.Warn("authentication is failing", "interface", InterfaceHTTP, "error", err.Error())
			err = errKeysUnavailable
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="verdict"`)
		fail(codeUnauthenticated, err.Error())
		return
	}
	// The limit comes after authentication and before the body is read
	// (ADR-049). The refusal is counted by fail, under the name of OPA.
	if perr := r.admit(InterfaceHTTP, caller); perr != nil {
		setRetryAfter(w, perr)
		fail(perr.Code, perr.Message)
		return
	}
	query := req.URL.Query()
	for _, q := range opaRefused {
		v, has := query[q]
		if !has || !refused(q, v) {
			continue
		}
		msg := "the query parameter '" + q + "' is not supported"
		if q == "explain" {
			msg += "; the values accepted are " + explainValues
		}
		fail(service.MalformedRequest, msg)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(codeTooLarge, "the request body is larger than the limit of this interface")
			return
		}
		fail(service.MalformedRequest, "the request body could not be read")
		return
	}
	path := strings.TrimPrefix(strings.TrimPrefix(req.URL.Path, opaData), "/")
	policy, ok := o.byPath[path]
	if !ok {
		fail(service.PolicyNotFound, "no policy is mapped to this path")
		return
	}
	input := map[string]any{}
	if len(bytes.TrimSpace(body)) > 0 {
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
		if err != nil {
			fail(service.MalformedRequest, "the request body is not valid JSON")
			return
		}
		top, isObject := v.(map[string]any)
		if !isObject {
			fail(service.MalformedRequest, "the request must be a JSON object")
			return
		}
		for k := range top {
			if k != "input" {
				fail(service.MalformedRequest, "the request may only have the member input")
				return
			}
		}
		if in, has := top["input"]; has {
			if input, isObject = in.(map[string]any); !isObject {
				fail(service.MalformedRequest, "input must be a JSON object")
				return
			}
		}
	}
	type result struct {
		d    service.Decision
		perr *service.Error
	}
	got, finished := withTimeout(req.Context(), timeout, func() result {
		d, perr := r.decideFull(InterfaceOPA, caller, service.Request{Policy: policy, Input: input})
		return result{d, perr}
	})
	if !finished {
		fail(codeTimeout, "the request did not finish within the request timeout")
		return
	}
	if got.perr != nil {
		status, ocode := opaStatus(got.perr.Code)
		writeOPA(w, req, status, opaError(ocode, got.perr.Message))
		return
	}
	shape := o.behavior.forPolicy(got.d.Policy).ResultShape
	if s := o.shapes[path]; s != "" {
		shape = s
	}
	status, answer, warning := o.answer(shape, got.d)
	if query.Get("explain") == "notes" && status == http.StatusOK {
		// OPA adds an explanation to a defined answer and none to undefined.
		if _, defined := answer["result"]; defined {
			answer["explanation"] = []any{}
		}
	}
	if warning != "" {
		r.told(InterfaceOPA, got.d, yesNo{warning: warning})
	}
	if status != http.StatusOK {
		r.requestError(InterfaceOPA, string(got.d.Output.Status))
	}
	writeOPA(w, req, status, answer)
}

// answer reads a decision under the behavior and the shape of the path.
// An undefined document is {}. The warning is set when the answer is yes
// although the policy did not say yes.
func (o *opa) answer(shape string, d service.Decision) (status int, body map[string]any, warning string) {
	b := o.behavior.forPolicy(d.Policy)
	// What a setting answers for a decision that has no value.
	unanswered := func(setting string, errStatus int, code, msg string) (int, map[string]any) {
		switch setting {
		case BehaviorUndefined:
			return http.StatusOK, map[string]any{}
		case BehaviorFalse:
			return http.StatusOK, map[string]any{"result": false}
		}
		return errStatus, opaError(code, msg)
	}
	plain := func(out core.Output) (int, map[string]any) {
		switch out.Status {
		case core.Fired:
			if _, isBool := out.Outcome.(bool); !isBool && shape == ShapeBoolean {
				return http.StatusOK, map[string]any{"result": service.Permits(d.Policy, out)}
			}
			return http.StatusOK, map[string]any{"result": out.Outcome}
		case core.NotApplicable:
			return http.StatusOK, map[string]any{}
		case core.Escalate:
			return unanswered(b.OnEscalate, http.StatusServiceUnavailable, "unavailable", "the decision is escalated and has no answer (ESCALATE)")
		}
		return unanswered(b.OnIndeterminate, http.StatusInternalServerError, "internal_error", "the policy could not be evaluated (INDETERMINATE)")
	}
	switch {
	case d.NoVerdict:
		const what = "the policy has only a shadow version"
		switch b.OnShadowOnly {
		case BehaviorAllow:
			return http.StatusOK, map[string]any{"result": true}, what
		case BehaviorDeny:
			return http.StatusOK, map[string]any{"result": false}, ""
		}
		return http.StatusInternalServerError, opaError("internal_error", "no answer: "+what), ""
	case d.Output.Trace.Mode == core.ModeAdvisory && d.Output.Status != core.Indeterminate:
		// An advisory policy never blocks (ADR-034): the answer is yes and
		// what the policy said goes beside it.
		_, advice := plain(d.Output)
		return http.StatusOK, map[string]any{"result": true, "advice": advice}, ""
	}
	status, body = plain(d.Output)
	return status, body, ""
}

// ValidateOPA is Validate for the OPA-style endpoint, which also accepts
// undefined and false for INDETERMINATE and ESCALATE, and not the values
// the yes/no adapters have.
func (b AdapterBehavior) ValidateOPA() error {
	if b.OnShadowOnly != "" && b.OnShadowOnly != BehaviorAllow && b.OnShadowOnly != BehaviorDeny && b.OnShadowOnly != BehaviorError {
		return fmt.Errorf("onShadowOnly: '%s' is not one of [allow deny error]", b.OnShadowOnly)
	}
	for name, v := range map[string]string{"onIndeterminate": b.OnIndeterminate, "onEscalate": b.OnEscalate} {
		if v != "" && v != BehaviorError && v != BehaviorUndefined && v != BehaviorFalse {
			return fmt.Errorf("%s: '%s' is not one of [error undefined false]", name, v)
		}
	}
	return AdapterBehavior{ResultShape: b.ResultShape}.Validate()
}
