package evaluators

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// FEAT-023: the openai and kserve protocols, against stand-in servers that
// answer as the OpenAI chat completions API and the Open Inference
// Protocol describe.

// stand is a stand-in server: it records the last request and answers with
// what reply returns.
type stand struct {
	*httptest.Server
	path, auth string
	body       map[string]any
	calls      int
	status     int
	reply      string
}

func newStand(t *testing.T, reply string) *stand {
	s := &stand{status: 200, reply: reply}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls++
		s.path, s.auth = r.Method+" "+r.URL.Path, r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		s.body = nil
		json.Unmarshal(raw, &s.body)
		w.WriteHeader(s.status)
		io.WriteString(w, s.reply)
	}))
	t.Cleanup(s.Close)
	return s
}

const gpt = "gpt-4o-2024-08-06"

func chatReply(model, content, finish string) string {
	c, _ := json.Marshal(content)
	return `{"id":"chatcmpl-1","object":"chat.completion","model":"` + model + `","choices":[{"index":0,"message":{"role":"assistant","content":` + string(c) + `,"refusal":null},"finish_reason":"` + finish + `"}],"usage":{"prompt_tokens":50}}`
}

func openAIEval(t *testing.T, s *stand, params map[string]any, labels ...string) (evaluator.Result, error) {
	t.Helper()
	ev := one(t, "openai", s.URL+"/v1", func(d *Definition) { d.Type = "classifier"; d.BearerTokenEnv = "OPENAI_KEY" })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ev.Evaluate(ctx, evaluator.Request{
		Input: map[string]any{"secret": "never sent"}, Text: "Refund me now or I go to the press",
		Params: params, Labels: labels, Declaration: map[string]any{"pinnedModel": gpt, "questions": decl["questions"]},
	})
}

func TestOpenAIScores(t *testing.T) {
	s := newStand(t, chatReply(gpt, `{"department:billing":0.8,"is-urgent":0.95,"toxic":0}`, "stop"))
	res, err := openAIEval(t, s, map[string]any{"instructions": "Support tickets of a bank."}, "is-urgent", "department:billing", "toxic")
	if err != nil {
		t.Fatal(err)
	}
	if res.Scores["is-urgent"] != 0.95 || res.Scores["department:billing"] != 0.8 || res.Scores["toxic"] != 0 || len(res.Scores) != 3 || res.Model != gpt {
		t.Fatalf("%+v", res)
	}
	if s.path != "POST /v1/chat/completions" || s.auth != "Bearer s3cret" {
		t.Fatalf("%s %q", s.path, s.auth)
	}
	b := s.body
	if b["model"] != gpt || b["temperature"] != float64(0) {
		t.Fatalf("body: %v", b)
	}
	raw, _ := json.Marshal(b)
	if strings.Contains(string(raw), "never sent") {
		t.Fatal("the input of the decision was sent")
	}
	msgs := b["messages"].([]any)
	system := msgs[0].(map[string]any)["content"].(string)
	user := msgs[1].(map[string]any)
	if user["role"] != "user" || user["content"] != "Refund me now or I go to the press" {
		t.Fatalf("user message: %v", user)
	}
	for _, want := range []string{"The task: Support tickets of a bank.", "- department:billing: Which? The answer is \"billing\".", "- is-urgent: Is it urgent?", "- toxic: toxic"} {
		if !strings.Contains(system, want) {
			t.Errorf("the system message should have %q:\n%s", want, system)
		}
	}
	rf := b["response_format"].(map[string]any)["json_schema"].(map[string]any)
	schema := rf["schema"].(map[string]any)
	if rf["strict"] != true || schema["additionalProperties"] != false || len(schema["required"].([]any)) != 3 {
		t.Fatalf("response_format: %v", rf)
	}
}

func TestOpenAIRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ reply, want string }{
		"drift":         {chatReply("gpt-4o-2024-11-20", `{"is-urgent":0.5}`, "stop"), "MODEL_DRIFT"},
		"cut off":       {chatReply(gpt, `{"is-urgent":0.`, "length"), "cut off"},
		"not JSON":      {chatReply(gpt, `sure! 0.5`, "stop"), "not the JSON object"},
		"missing label": {chatReply(gpt, `{"other":0.5}`, "stop"), "no probability for a label"},
		"above one":     {chatReply(gpt, `{"is-urgent":1.5}`, "stop"), "outside 0 to 1"},
		"below zero":    {chatReply(gpt, `{"is-urgent":-0.1}`, "stop"), "outside 0 to 1"},
		"text value":    {chatReply(gpt, `{"is-urgent":"high"}`, "stop"), "not the JSON object"},
		"refusal":       {`{"model":"` + gpt + `","choices":[{"message":{"content":null,"refusal":"I can't help"},"finish_reason":"stop"}]}`, "refused"},
		"no choices":    {`{"model":"` + gpt + `","choices":[]}`, "one answer"},
		"null content":  {`{"model":"` + gpt + `","choices":[{"message":{"content":null},"finish_reason":"stop"}]}`, "empty"},
	} {
		_, err := openAIEval(t, newStand(t, tc.reply), nil, "is-urgent")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	s := newStand(t, `{"error":{"message":"SECRETBODY"}}`)
	s.status = 429
	_, err := openAIEval(t, s, nil, "is-urgent")
	failure(t, err, "429")
	if s.calls != 1 {
		t.Errorf("no retry, got %d calls", s.calls)
	}
	ok := newStand(t, chatReply(gpt, `{"is-urgent":0.5}`, "stop"))
	for name, params := range map[string]map[string]any{
		"unknown param":      {"state": []any{"x"}},
		"empty instructions": {"instructions": ""},
		"not text":           {"instructions": 3},
	} {
		if _, err := openAIEval(t, ok, params, "is-urgent"); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	if _, err := openAIEval(t, ok, nil); err == nil {
		t.Error("no labels should be refused")
	}
	ev := one(t, "openai", ok.URL+"/v1", func(d *Definition) { d.Type = "classifier" })
	if _, err := ev.Evaluate(context.Background(), evaluator.Request{Text: "x", Labels: []string{"a"}}); err == nil || !strings.Contains(err.Error(), "no pinned version") {
		t.Errorf("no pin: %v", err)
	}
}

func TestOpenAIModelFromDefinitionAndProbe(t *testing.T) {
	s := newStand(t, chatReply("llama-3.1-8b-instruct", `{"spam":0.25}`, "stop"))
	ev := one(t, "openai", s.URL+"/v1/", func(d *Definition) { d.Type = "classifier"; d.Model = "llama-3.1-8b-instruct" })
	res, err := ev.Evaluate(context.Background(), evaluator.Request{Text: "Win a prize", Labels: []string{"spam"}})
	if err != nil || res.Scores["spam"] != 0.25 || s.body["model"] != "llama-3.1-8b-instruct" {
		t.Fatalf("%v %+v %v", err, res, s.body)
	}
	if err := ev.(interface{ Probe(context.Context) error }).Probe(context.Background()); err != nil || s.path != "GET /v1/models" {
		t.Fatalf("probe: %v %s", err, s.path)
	}
	s.status = 401
	failure(t, ev.(interface{ Probe(context.Context) error }).Probe(context.Background()), "401")
}

func inferReply(model, tensor, datatype string, shape string, data string) string {
	return `{"model_name":"` + model + `","model_version":"1","id":"r1","outputs":[{"name":"other","shape":[1],"datatype":"INT64","data":[7]},{"name":"` + tensor + `","shape":` + shape + `,"datatype":"` + datatype + `","data":` + data + `}]}`
}

func kserveDef(d *Definition) {
	d.Type = "classifier"
	d.Model = "toxicity-v3"
	d.InputTensor, d.OutputTensor = "text", "probabilities"
	d.Labels = []string{"clean", "toxic", "threat"}
}

func kserveEval(t *testing.T, s *stand, labels ...string) (evaluator.Result, error) {
	t.Helper()
	ev := one(t, "kserve", s.URL, kserveDef)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ev.Evaluate(ctx, evaluator.Request{Input: map[string]any{"secret": "never sent"}, Text: "you are an idiot", Labels: labels})
}

func TestKServeScores(t *testing.T) {
	s := newStand(t, inferReply("toxicity-v3", "probabilities", "FP32", "[1,3]", "[0.1,0.85,0.05]"))
	res, err := kserveEval(t, s, "toxic", "threat")
	if err != nil {
		t.Fatal(err)
	}
	if res.Scores["toxic"] != 0.85 || res.Scores["threat"] != 0.05 || len(res.Scores) != 2 || res.Model != "toxicity-v3" {
		t.Fatalf("%+v", res)
	}
	if s.path != "POST /v2/models/toxicity-v3/infer" {
		t.Fatal(s.path)
	}
	want := `{"inputs":[{"data":["you are an idiot"],"datatype":"BYTES","name":"text","shape":[1]}],"outputs":[{"name":"probabilities"}]}`
	if raw, _ := json.Marshal(s.body); string(raw) != want {
		t.Fatalf("body %s", raw)
	}
	// A flat shape, FP64.
	s = newStand(t, inferReply("toxicity-v3", "probabilities", "FP64", "[3]", "[0.1,0.85,0.05]"))
	if res, err := kserveEval(t, s, "clean"); err != nil || res.Scores["clean"] != 0.1 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestKServeRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ reply, want string }{
		"drift":         {inferReply("toxicity-v2", "probabilities", "FP32", "[1,3]", "[0.1,0.8,0.1]"), "MODEL_DRIFT"},
		"no tensor":     {inferReply("toxicity-v3", "logits", "FP32", "[1,3]", "[0.1,0.8,0.1]"), "no output tensor"},
		"integers":      {inferReply("toxicity-v3", "probabilities", "INT64", "[1,3]", "[0,1,0]"), "floating point"},
		"too few":       {inferReply("toxicity-v3", "probabilities", "FP32", "[1,2]", "[0.1,0.9]"), "one value per label"},
		"shape lies":    {inferReply("toxicity-v3", "probabilities", "FP32", "[1,4]", "[0.1,0.8,0.1]"), "one value per label"},
		"a logit":       {inferReply("toxicity-v3", "probabilities", "FP32", "[1,3]", "[0.1,2.3,0.1]"), "outside 0 to 1"},
		"a text":        {inferReply("toxicity-v3", "probabilities", "FP32", "[1,3]", `[0.1,"x",0.1]`), "outside 0 to 1"},
		"not an answer": {`{"error":"model not ready"}`, "MODEL_DRIFT"},
	} {
		_, err := kserveEval(t, newStand(t, tc.reply), "toxic")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	ok := newStand(t, inferReply("toxicity-v3", "probabilities", "FP32", "[1,3]", "[0.1,0.8,0.1]"))
	if _, err := kserveEval(t, ok, "insult"); err == nil || !strings.Contains(err.Error(), "not one of the model's labels") {
		t.Errorf("unknown label: %v", err)
	}
	s := newStand(t, `{"error":"SECRETBODY"}`)
	s.status = 503
	_, err := kserveEval(t, s, "toxic")
	failure(t, err, "503")
	ev := one(t, "kserve", ok.URL, kserveDef)
	if err := ev.(evaluator.ParamChecker).CheckParams(map[string]any{"state": []any{"x"}}); err == nil {
		t.Error("kserve takes no params")
	}
	// The declaration's pin names the model.
	res, err := ev.Evaluate(context.Background(), evaluator.Request{Text: "x", Labels: []string{"toxic"}, Declaration: map[string]any{"pinnedModel": "toxicity-v4"}})
	if err == nil || ok.path != "POST /v2/models/toxicity-v4/infer" {
		t.Errorf("the pin is the model asked: %v %+v %s", err, res, ok.path)
	}
}

func TestKServeProbe(t *testing.T) {
	s := newStand(t, `{}`)
	ev := one(t, "kserve", s.URL, kserveDef)
	p := ev.(interface{ Probe(context.Context) error })
	if err := p.Probe(context.Background()); err != nil || s.path != "GET /v2/models/toxicity-v3/ready" {
		t.Fatalf("%v %s", err, s.path)
	}
	s.status = 400
	failure(t, p.Probe(context.Background()), "400")
	noModel := one(t, "kserve", s.URL, func(d *Definition) { kserveDef(d); d.Model = "" })
	s.status = 200
	if err := noModel.(interface{ Probe(context.Context) error }).Probe(context.Background()); err != nil || s.path != "GET /v2/health/ready" {
		t.Fatalf("%v %s", err, s.path)
	}
}

func TestModelProtocolsBuild(t *testing.T) {
	good := `{"evaluators":[
	  {"name":"o","type":"classifier","protocol":"openai","url":"https://api.openai.example/v1","bearerTokenEnv":"K","model":"gpt-4o-2024-08-06"},
	  {"name":"k","type":"classifier","protocol":"kserve","url":"http://kserve.local","model":"toxicity-v3","inputTensor":"text","outputTensor":"probabilities","labels":["clean","toxic"]}]}`
	if _, err := Parse("e.json", []byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{
		`{"evaluators":[{"name":"x","type":"engine","protocol":"openai","url":"http://h"}]}`,
		`{"evaluators":[{"name":"x","type":"agent","protocol":"kserve","url":"http://h","inputTensor":"a","outputTensor":"b","labels":["c"]}]}`,
		`{"evaluators":[{"name":"x","type":"classifier","protocol":"kserve","url":"http://h","inputTensor":"a","labels":["c"]}]}`,
		`{"evaluators":[{"name":"x","type":"classifier","protocol":"kserve","url":"http://h","inputTensor":"a","outputTensor":"b","labels":["c","c"]}]}`,
		`{"evaluators":[{"name":"x","type":"classifier","protocol":"openai","url":"http://h","labels":["c"]}]}`,
		`{"evaluators":[{"name":"x","type":"engine","protocol":"http","url":"http://h","inputTensor":"a"}]}`,
	} {
		if _, err := Parse("e.json", []byte(doc)); err == nil {
			t.Errorf("schema should refuse %s", doc)
		}
	}
	for name, d := range map[string]Definition{
		"openai engine":   {Name: "x", Type: "engine", Protocol: "openai", URL: "http://h"},
		"kserve agent":    {Name: "x", Type: "agent", Protocol: "kserve", URL: "http://h", InputTensor: "a", OutputTensor: "b", Labels: []string{"c"}},
		"kserve no out":   {Name: "x", Type: "classifier", Protocol: "kserve", URL: "http://h", InputTensor: "a", Labels: []string{"c"}},
		"kserve no label": {Name: "x", Type: "classifier", Protocol: "kserve", URL: "http://h", InputTensor: "a", OutputTensor: "b"},
		"kserve twice":    {Name: "x", Type: "classifier", Protocol: "kserve", URL: "http://h", InputTensor: "a", OutputTensor: "b", Labels: []string{"c", "c"}},
	} {
		if _, err := Build([]Definition{d}, nil); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
}
