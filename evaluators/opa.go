package evaluators

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"fmt"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// opa asks an Open Policy Agent server through its Data API:
// POST {url}/v1/data/{params.path} with {"input": <the input>}.
//
// The answer {"result": R} is read like this:
//   - no result: the document is undefined, NOT_APPLICABLE;
//   - with params.outcomes, a map from R to an outcome: the outcome for R,
//     or NOT_APPLICABLE when R is not in the map. R is looked up as it is
//     when it is a string, and as its JSON text otherwise (true, false, 3);
//   - R is an object with an "outcome" member: that outcome, with its
//     "reason" and "obligations" when present;
//   - anything else: R is the outcome.
type opa struct {
	*client
	// refused is set once a server answered 400 to a request with the
	// provenance parameter and answered the same request without it. The
	// client does not send the parameter after that. A reload makes a new
	// client, so the refusal is forgotten there.
	refused atomic.Bool
}

// opaAnswer is the answer of the Data API: the result, and the provenance
// when the server gives it.
type opaAnswer struct {
	Result     json.RawMessage `json:"result"`
	Provenance json.RawMessage `json:"provenance"`
}

// askData posts a Data API request for path. It asks for provenance, which
// is what a server such as OPA answers with the revisions of its bundles.
// Verdict's own OPA endpoint refuses that parameter with 400 (ADR-043): a
// 400 is asked once more without it, inside the same context and deadline,
// and when that answers the refusal is remembered. A 400 that the request
// without provenance gets too is not the parameter's, and it is returned
// with nothing remembered. One call is one request to the caller's breaker
// and metrics, however many requests it takes here.
func (o *opa) askData(ctx context.Context, path string, body map[string]any, out *opaAnswer) error {
	plain := o.base + "/v1/data/" + path
	if o.refused.Load() {
		return o.post(ctx, plain, body, out)
	}
	err := o.post(ctx, plain+"?provenance=true", body, out)
	var se *statusError
	if !errors.As(err, &se) || se.Status != http.StatusBadRequest {
		return err
	}
	*out = opaAnswer{}
	if err := o.post(ctx, plain, body, out); err != nil {
		return err
	}
	o.refused.Store(true)
	return nil
}

func (o *opa) CheckParams(params map[string]any) error {
	if err := known(params, "path", "outcomes"); err != nil {
		return err
	}
	if _, err := pathParam(params, "path"); err != nil {
		return err
	}
	if v, ok := params["outcomes"]; ok {
		if _, ok := v.(map[string]any); !ok {
			return fmt.Errorf("params.outcomes must be a map from a result to an outcome")
		}
	}
	return nil
}

func (o *opa) Evaluate(ctx context.Context, req evaluator.Request) (evaluator.Result, error) {
	if err := o.CheckParams(req.Params); err != nil {
		return evaluator.Result{}, err
	}
	path, _ := pathParam(req.Params, "path")
	var out opaAnswer
	if err := o.askData(ctx, path, map[string]any{"input": req.Input}, &out); err != nil {
		return evaluator.Result{}, err
	}
	res, err := answer(req.Params, out.Result)
	if err != nil {
		return res, err
	}
	res.Version = opaRevision(out.Provenance)
	return res, nil
}

// opaRevision is the revision of the bundle that answered, from the
// provenance member of an OPA answer, when there is exactly one bundle and
// it has a text revision. OPA does not say which bundle answered a path
// when there are more, so that is no version. Anything else is no version.
func opaRevision(raw json.RawMessage) string {
	var p struct {
		Bundles map[string]json.RawMessage `json:"bundles"`
	}
	if json.Unmarshal(raw, &p) != nil || len(p.Bundles) != 1 {
		return ""
	}
	for _, b := range p.Bundles {
		var bundle struct {
			Revision any `json:"revision"`
		}
		if json.Unmarshal(b, &bundle) != nil {
			return ""
		}
		s, _ := bundle.Revision.(string)
		return s
	}
	return ""
}

// answer is what the result of a Data API answer says, read as the comment
// of opa says. Without a result the document is undefined: NOT_APPLICABLE.
func answer(params map[string]any, raw json.RawMessage) (evaluator.Result, error) {
	if len(raw) == 0 {
		return evaluator.Result{Status: evaluator.NotApplicable}, nil
	}
	result, err := decode(raw)
	if err != nil {
		return evaluator.Result{}, fmt.Errorf("the answer of the evaluator is not JSON")
	}
	if outcomes, ok := params["outcomes"].(map[string]any); ok {
		key, isText := result.(string)
		if !isText {
			key = string(raw)
		}
		outcome, found := outcomes[key]
		if !found {
			return evaluator.Result{Status: evaluator.NotApplicable}, nil
		}
		return evaluator.Result{Status: evaluator.Fired, Outcome: outcome}, nil
	}
	if m, ok := result.(map[string]any); ok {
		if outcome, ok := m["outcome"]; ok {
			return structured(outcome, m["reason"], m["obligations"])
		}
	}
	return evaluator.Result{Status: evaluator.Fired, Outcome: result}, nil
}

func decode(raw json.RawMessage) (any, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	err := dec.Decode(&v)
	return v, err
}

// structured builds a FIRED result from parts an engine returned.
func structured(outcome, reason, obligations any) (evaluator.Result, error) {
	if outcome == nil {
		return evaluator.Result{Status: evaluator.NotApplicable}, nil
	}
	res := evaluator.Result{Status: evaluator.Fired, Outcome: outcome}
	if reason != nil {
		text, ok := reason.(string)
		if !ok {
			return evaluator.Result{}, fmt.Errorf("the reason the evaluator returned is not a text")
		}
		res.Reason = text
	}
	if obligations != nil {
		list, ok := obligations.([]any)
		if !ok {
			return evaluator.Result{}, fmt.Errorf("the obligations the evaluator returned are not a list")
		}
		for _, o := range list {
			m, ok := o.(map[string]any)
			if !ok {
				return evaluator.Result{}, fmt.Errorf("an obligation the evaluator returned is not an object")
			}
			res.Obligations = append(res.Obligations, m)
		}
	}
	return res, nil
}
