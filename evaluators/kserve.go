package evaluators

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// kserve asks a classifier served with the Open Inference Protocol (the V2
// inference protocol of KServe, Triton, Seldon MLServer and others): POST
// {url}/v2/models/{model}/infer. The leaf's text is the one element of the
// BYTES input tensor the binding names; the output tensor the binding names
// holds one score from 0 to 1 per label, in the order of the binding's
// labels (a softmax or sigmoid output). Only the text is sent.
//
// The model is the declaration's pin or the binding's model, a model name
// of the server; the model_name of the response must be the same, else
// MODEL_DRIFT. Use a name that changes with the model, for example
// toxicity-v3. One request, no retry.
type kserve struct{ *client }

func (k *kserve) CheckParams(params map[string]any) error { return known(params) }

// Probe asks whether the model is ready.
func (k *kserve) Probe(ctx context.Context) error {
	name := k.def.Model
	if name == "" {
		return k.get(ctx, k.base+"/v2/health/ready")
	}
	return k.get(ctx, k.base+"/v2/models/"+url.PathEscape(name)+"/ready")
}

type tensor struct {
	Name     string            `json:"name"`
	Shape    []int64           `json:"shape"`
	Datatype string            `json:"datatype"`
	Data     []json.RawMessage `json:"data"`
}

func (k *kserve) Evaluate(ctx context.Context, req evaluator.Request) (evaluator.Result, error) {
	if err := k.CheckParams(req.Params); err != nil {
		return evaluator.Result{}, err
	}
	if len(req.Labels) == 0 {
		return evaluator.Result{}, fmt.Errorf("a kserve model is asked for labels")
	}
	name := pinOf(req, k.def)
	if name == "" {
		return evaluator.Result{}, fmt.Errorf("the model has no name")
	}
	at := make(map[string]int, len(k.def.Labels))
	for i, l := range k.def.Labels {
		at[l] = i
	}
	for _, l := range req.Labels {
		if _, ok := at[l]; !ok {
			return evaluator.Result{}, fmt.Errorf("a label is not one of the model's labels")
		}
	}
	body := map[string]any{
		"inputs":  []any{map[string]any{"name": k.def.InputTensor, "shape": []int{1}, "datatype": "BYTES", "data": []string{req.Text}}},
		"outputs": []any{map[string]any{"name": k.def.OutputTensor}},
	}
	var out struct {
		ModelName string   `json:"model_name"`
		Outputs   []tensor `json:"outputs"`
	}
	if err := k.post(ctx, k.base+"/v2/models/"+url.PathEscape(name)+"/infer", body, &out); err != nil {
		return evaluator.Result{}, err
	}
	if out.ModelName != name {
		return evaluator.Result{}, fmt.Errorf("MODEL_DRIFT: the model that answered is not the pinned model")
	}
	var t *tensor
	for i := range out.Outputs {
		if out.Outputs[i].Name == k.def.OutputTensor {
			t = &out.Outputs[i]
		}
	}
	if t == nil {
		return evaluator.Result{}, fmt.Errorf("the model's answer has no output tensor of that name")
	}
	switch t.Datatype {
	case "FP16", "FP32", "FP64":
	default:
		return evaluator.Result{}, fmt.Errorf("the output tensor does not hold floating point numbers")
	}
	size := int64(1)
	for _, d := range t.Shape {
		size *= d
	}
	if size != int64(len(k.def.Labels)) || len(t.Data) != len(k.def.Labels) {
		return evaluator.Result{}, fmt.Errorf("the output tensor does not have one value per label")
	}
	scores := make(map[string]float64, len(req.Labels))
	for _, l := range req.Labels {
		var p float64
		if err := json.Unmarshal(t.Data[at[l]], &p); err != nil || !inUnit(p) {
			return evaluator.Result{}, fmt.Errorf("the model gave a probability outside 0 to 1")
		}
		scores[l] = p
	}
	return evaluator.Result{Scores: scores, Model: out.ModelName, Version: out.ModelName}, nil
}
