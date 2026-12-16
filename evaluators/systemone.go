package evaluators

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// systemOne asks a System One model such as Jev of TypeSafe AI:
// POST {url}/v1/systemone with {model, state, questions} (the model
// management design, "Reaching a model"). It is a classifier. The labels of
// a leaf become questions of the declaration, and the answers become
// scores in 0 to 1:
//
//   - label id          a noul (yes-no) question: its probability;
//   - label id:option   a choice question: the probability of the option;
//   - label id:level    a score question: the probability of the level.
//
// The leaf's params is {state: [field, ...]}: only those fields of the
// input are sent, as the state object. The model sent is the pin of the
// declaration (or the definition's model), and the model a response names
// must be the same one, else MODEL_DRIFT. One request, no retry, redirects
// not followed. Errors are fixed texts: they carry neither the address nor
// anything of the body.
//
// Written from the official documentation and tested against a stand-in
// server; it has not been run against the real API.
type systemOne struct{ *client }

func (s *systemOne) CheckParams(params map[string]any) error {
	if err := known(params, "state"); err != nil {
		return err
	}
	fields, ok := params["state"].([]any)
	if !ok || len(fields) == 0 {
		return fmt.Errorf("params.state is required: the input fields to send")
	}
	for _, f := range fields {
		if name, ok := f.(string); !ok || name == "" {
			return fmt.Errorf("params.state must list field names")
		}
	}
	return nil
}

// Probe asks the light listing of the models an account can use.
func (s *systemOne) Probe(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/v1/models", nil)
	if err != nil {
		return fmt.Errorf("could not reach the model")
	}
	req.Header.Set("Accept", "application/json")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("could not reach the model")
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, MaxResponseBytes))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the model answered with HTTP status %d", resp.StatusCode)
	}
	return nil
}

type sysAnswer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul"`
	Choice        string             `json:"choice"`
	Score         *float64           `json:"score"`
	Probabilities map[string]float64 `json:"probabilities"`
}

func (s *systemOne) Evaluate(ctx context.Context, req evaluator.Request) (evaluator.Result, error) {
	if err := s.CheckParams(req.Params); err != nil {
		return evaluator.Result{}, err
	}
	if len(req.Labels) == 0 {
		return evaluator.Result{}, fmt.Errorf("a System One model is asked for labels")
	}
	pin, _ := req.Declaration["pinnedModel"].(string)
	if pin == "" {
		pin = s.def.Model
	}
	if pin == "" {
		return evaluator.Result{}, fmt.Errorf("the model has no pinned version")
	}
	if isAlias(pin) {
		return evaluator.Result{}, fmt.Errorf("the pinned model is an alias, not a versioned id")
	}
	declared := map[string]map[string]any{}
	if qs, ok := req.Declaration["questions"].([]any); ok {
		for _, q := range qs {
			if m, ok := q.(map[string]any); ok {
				id, _ := m["id"].(string)
				declared[id] = m
			}
		}
	}

	// Which questions the labels ask about, in a fixed order.
	asked := map[string]bool{}
	for _, l := range req.Labels {
		id, _, _ := strings.Cut(l, ":")
		if declared[id] == nil {
			return evaluator.Result{}, fmt.Errorf("a label names a question the model does not declare")
		}
		asked[id] = true
	}
	ids := make([]string, 0, len(asked))
	for id := range asked {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	questions := map[string]any{}
	for _, id := range ids {
		q, err := wireQuestion(declared[id])
		if err != nil {
			return evaluator.Result{}, err
		}
		questions[id] = q
	}

	state := map[string]any{}
	for _, f := range req.Params["state"].([]any) {
		name := f.(string)
		if v, ok := req.Input[name]; ok {
			state[name] = v
		}
	}

	var out struct {
		Model   string               `json:"model"`
		Answers map[string]sysAnswer `json:"answers"`
	}
	body := map[string]any{"model": pin, "state": state, "questions": questions}
	if err := s.post(ctx, s.base+"/v1/systemone", body, &out); err != nil {
		return evaluator.Result{}, err
	}
	if out.Model != pin {
		return evaluator.Result{}, fmt.Errorf("MODEL_DRIFT: the model that answered is not the pinned model")
	}

	scores := make(map[string]float64, len(req.Labels))
	for _, l := range req.Labels {
		id, option, hasOption := strings.Cut(l, ":")
		a, ok := out.Answers[id]
		if !ok {
			return evaluator.Result{}, fmt.Errorf("the model did not answer a question")
		}
		var p float64
		switch declaredType(declared[id]) {
		case "noul":
			if hasOption || a.Type != "noul" || a.Noul == nil {
				return evaluator.Result{}, fmt.Errorf("the model answered a question in a way that does not match it")
			}
			p = *a.Noul
		case "choice", "score":
			if !hasOption || a.Type != declaredType(declared[id]) {
				return evaluator.Result{}, fmt.Errorf("the model answered a question in a way that does not match it")
			}
			v, ok := a.Probabilities[option]
			if !ok {
				return evaluator.Result{}, fmt.Errorf("the model gave no probability for an option")
			}
			p = v
		}
		if !(p >= 0 && p <= 1) { // also refuses NaN
			return evaluator.Result{}, fmt.Errorf("the model gave a probability outside 0 to 1")
		}
		scores[l] = p
	}
	return evaluator.Result{Scores: scores, Model: out.Model}, nil
}

func isAlias(m string) bool { return m == "jev-latest" || m == "jev-preview" }

// declaredType maps the declaration's question type to the wire type.
func declaredType(q map[string]any) string {
	switch q["type"] {
	case "yes-no":
		return "noul"
	case "choice":
		return "choice"
	case "scale":
		return "score"
	}
	return ""
}

func wireQuestion(q map[string]any) (map[string]any, error) {
	instructions, _ := q["instructions"].(string)
	out := map[string]any{"type": declaredType(q), "instructions": instructions}
	switch out["type"] {
	case "noul":
	case "choice":
		options, _ := q["options"].([]any)
		criteria := make(map[string]string, len(options))
		for _, o := range options {
			if name, ok := o.(string); ok {
				criteria[name] = name
			}
		}
		out["criteria"] = criteria
	case "score":
		levels, _ := q["levels"].([]any)
		out["criteria"] = levels
	default:
		return nil, fmt.Errorf("a question of the declaration has a type this model cannot be asked")
	}
	return out, nil
}
