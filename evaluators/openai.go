package evaluators

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// openAI asks a model behind an OpenAI-compatible chat completions API
// (OpenAI, Azure OpenAI's v1 API, vLLM, llama.cpp server and others): POST
// {url}/chat/completions, url being the base that ends in /v1. It is a
// classifier. The model is asked, with a strict JSON schema, for one number
// from 0 to 1 per label: the probability that the label applies to the
// leaf's text. Only the text is sent, never the input of the decision.
//
// The numbers are what the model states, not calibrated probabilities:
// set the thresholds of the leaf from samples, and run it in shadow first.
//
// The message to the model says what each label means: the instructions of
// the declaration's question for the label (for a label question:option,
// the question and the option), or else the label itself; params.instructions
// adds a sentence about the task. The model sent is the declaration's pin
// (or the definition's model), and the model a response names must be the
// same one, else MODEL_DRIFT. Temperature 0, one request, no retry.
type openAI struct{ *client }

func (o *openAI) CheckParams(params map[string]any) error {
	if err := known(params, "instructions"); err != nil {
		return err
	}
	if v, has := params["instructions"]; has {
		s, ok := v.(string)
		if !ok || s == "" || len(s) > 2000 {
			return fmt.Errorf("params.instructions must be text of at most 2000 characters")
		}
	}
	return nil
}

// Probe lists the models the server serves.
func (o *openAI) Probe(ctx context.Context) error { return o.get(ctx, o.base+"/models") }

// openAIPrompt is the fixed part of the message; the labels follow it.
const openAIPrompt = "You label a text. For each label below, give the probability, a number from 0 to 1, that the label applies to the text. Answer with the JSON object only, one number per label."

func (o *openAI) Evaluate(ctx context.Context, req evaluator.Request) (evaluator.Result, error) {
	if err := o.CheckParams(req.Params); err != nil {
		return evaluator.Result{}, err
	}
	if len(req.Labels) == 0 {
		return evaluator.Result{}, fmt.Errorf("an openai model is asked for labels")
	}
	pin := pinOf(req, o.def)
	if pin == "" {
		return evaluator.Result{}, fmt.Errorf("the model has no pinned version")
	}
	labels := append([]string{}, req.Labels...)
	sort.Strings(labels)

	var system strings.Builder
	system.WriteString(openAIPrompt)
	if s, _ := req.Params["instructions"].(string); s != "" {
		system.WriteString("\n\nThe task: " + s)
	}
	system.WriteString("\n\nLabels:")
	properties := make(map[string]any, len(labels))
	for _, l := range labels {
		system.WriteString("\n- " + l + ": " + labelMeaning(req.Declaration, l))
		properties[l] = map[string]any{"type": "number"}
	}
	body := map[string]any{
		"model": pin,
		"messages": []any{
			map[string]any{"role": "system", "content": system.String()},
			map[string]any{"role": "user", "content": req.Text},
		},
		"temperature": 0,
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   "label_probabilities",
				"strict": true,
				"schema": map[string]any{"type": "object", "additionalProperties": false, "required": labels, "properties": properties},
			},
		},
	}
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content *string `json:"content"`
				Refusal *string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := o.post(ctx, o.base+"/chat/completions", body, &out); err != nil {
		return evaluator.Result{}, err
	}
	if out.Model != pin {
		return evaluator.Result{}, fmt.Errorf("MODEL_DRIFT: the model that answered is not the pinned model")
	}
	if len(out.Choices) != 1 {
		return evaluator.Result{}, fmt.Errorf("the model did not give one answer")
	}
	c := out.Choices[0]
	switch {
	case c.Message.Refusal != nil && *c.Message.Refusal != "":
		return evaluator.Result{}, fmt.Errorf("the model refused to answer")
	case c.FinishReason != "stop":
		return evaluator.Result{}, fmt.Errorf("the model's answer was cut off")
	case c.Message.Content == nil:
		return evaluator.Result{}, fmt.Errorf("the model's answer is empty")
	}
	var numbers map[string]json.Number
	dec := json.NewDecoder(strings.NewReader(*c.Message.Content))
	dec.UseNumber()
	if err := dec.Decode(&numbers); err != nil {
		return evaluator.Result{}, fmt.Errorf("the model's answer is not the JSON object asked for")
	}
	scores := make(map[string]float64, len(labels))
	for _, l := range labels {
		n, ok := numbers[l]
		if !ok {
			return evaluator.Result{}, fmt.Errorf("the model gave no probability for a label")
		}
		p, err := n.Float64()
		if err != nil || !inUnit(p) {
			return evaluator.Result{}, fmt.Errorf("the model gave a probability outside 0 to 1")
		}
		scores[l] = p
	}
	return evaluator.Result{Scores: scores, Model: out.Model, Version: out.Model}, nil
}

// pinOf is the model a leaf asks: the declaration's pin, or the binding's.
func pinOf(req evaluator.Request, def Definition) string {
	if pin, _ := req.Declaration["pinnedModel"].(string); pin != "" {
		return pin
	}
	return def.Model
}

func inUnit(p float64) bool { return p >= 0 && p <= 1 && !math.IsNaN(p) }

// labelMeaning says what a label asks, from the declaration's question of
// that id when there is one.
func labelMeaning(decl map[string]any, label string) string {
	id, option, hasOption := strings.Cut(label, ":")
	qs, _ := decl["questions"].([]any)
	for _, q := range qs {
		m, _ := q.(map[string]any)
		if m["id"] != id {
			continue
		}
		text, _ := m["instructions"].(string)
		if text == "" {
			text = id
		}
		if hasOption {
			return fmt.Sprintf("%s The answer is %q.", text, option)
		}
		return text
	}
	return label
}
