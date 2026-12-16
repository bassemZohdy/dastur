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

const pin = "jev-1.14.0"

// jev is a stand-in for the API as documented by TypeSafe AI.
type jev struct {
	*httptest.Server
	auth    string
	body    map[string]any
	calls   int
	status  int
	model   string
	answers string
	models  int
}

func newJev(t *testing.T, answers string) *jev {
	j := &jev{status: 200, model: pin, answers: answers}
	j.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		j.auth = r.Header.Get("Authorization")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			j.models++
			io.WriteString(w, `{"data":[{"id":"jev-1.14.0"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/systemone":
			j.calls++
			raw, _ := io.ReadAll(r.Body)
			j.body = nil
			json.Unmarshal(raw, &j.body)
			w.WriteHeader(j.status)
			io.WriteString(w, `{"model":"`+j.model+`","answers":`+j.answers+`,"usage":{"input_tokens":10}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(j.Close)
	return j
}

var decl = map[string]any{
	"pinnedModel": pin,
	"questions": []any{
		map[string]any{"id": "is-urgent", "type": "yes-no", "instructions": "Is it urgent?"},
		map[string]any{"id": "department", "type": "choice", "instructions": "Which?", "options": []any{"billing", "tech"}},
		map[string]any{"id": "frustration", "type": "scale", "instructions": "How?", "levels": []any{"calm", "annoyed", "angry"}},
	},
}

func jevEval(t *testing.T, j *jev, labels ...string) (evaluator.Result, error) {
	t.Helper()
	ev := one(t, "systemone", j.URL, func(d *Definition) { d.Type = "classifier"; d.BearerTokenEnv = "JEV_KEY" })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ev.Evaluate(ctx, evaluator.Request{
		Input:       map[string]any{"message": "hi", "secret": "no", "n": 3},
		Params:      map[string]any{"state": []any{"message", "n"}},
		Labels:      labels,
		Declaration: decl,
	})
}

const allAnswers = `{
 "is-urgent":{"type":"noul","noul":0.99},
 "department":{"type":"choice","choice":"billing","confidence":0.9,"probabilities":{"billing":0.8,"tech":0.2}},
 "frustration":{"type":"score","score":0.59,"confidence":0.7,"legend":{"0":"calm"},"probabilities":{"0":0.1,"1":0.6,"2":0.3}}}`

func TestSystemOneChoice(t *testing.T) {
	j := newJev(t, allAnswers)
	res, err := jevEval(t, j, "department:billing", "department:tech")
	if err != nil {
		t.Fatal(err)
	}
	if res.Scores["department:billing"] != 0.8 || res.Scores["department:tech"] != 0.2 || len(res.Scores) != 2 {
		t.Fatalf("%v", res.Scores)
	}
	q := j.body["questions"].(map[string]any)["department"].(map[string]any)
	if q["type"] != "choice" || q["instructions"] != "Which?" || len(q["criteria"].(map[string]any)) != 2 {
		t.Fatalf("%v", q)
	}
	if j.body["model"] != pin || j.auth != "Bearer s3cret" {
		t.Fatalf("%v %q", j.body["model"], j.auth)
	}
	if len(j.body["questions"].(map[string]any)) != 1 {
		t.Fatal("only the asked question is sent")
	}
}

func TestSystemOneNoul(t *testing.T) {
	j := newJev(t, allAnswers)
	res, err := jevEval(t, j, "is-urgent")
	if err != nil || res.Scores["is-urgent"] != 0.99 {
		t.Fatalf("%v %v", res, err)
	}
	if j.body["questions"].(map[string]any)["is-urgent"].(map[string]any)["type"] != "noul" {
		t.Fatal("yes-no is noul")
	}
}

func TestSystemOneScore(t *testing.T) {
	j := newJev(t, allAnswers)
	res, err := jevEval(t, j, "frustration:1", "frustration:2")
	if err != nil || res.Scores["frustration:1"] != 0.6 || res.Scores["frustration:2"] != 0.3 {
		t.Fatalf("%v %v", res, err)
	}
	q := j.body["questions"].(map[string]any)["frustration"].(map[string]any)
	if q["type"] != "score" || len(q["criteria"].([]any)) != 3 {
		t.Fatalf("%v", q)
	}
}

func TestSystemOneSendsOnlyNamedFields(t *testing.T) {
	j := newJev(t, allAnswers)
	if _, err := jevEval(t, j, "is-urgent"); err != nil {
		t.Fatal(err)
	}
	state := j.body["state"].(map[string]any)
	if len(state) != 2 || state["message"] != "hi" || state["n"] != float64(3) {
		t.Fatalf("%v", state)
	}
}

// failure checks an error whose text has neither the address nor the body.
func failure(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, leak := range []string{"127.0.0.1", "http", "SECRETBODY", "s3cret"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("the error leaks %q: %v", leak, err)
		}
	}
	if want != "" && !strings.Contains(err.Error(), want) {
		t.Fatalf("%q does not contain %q", err, want)
	}
}

func TestSystemOneRefusesDrift(t *testing.T) {
	j := newJev(t, allAnswers)
	j.model = "jev-1.15.0"
	_, err := jevEval(t, j, "is-urgent")
	failure(t, err, "MODEL_DRIFT")
}

func TestSystemOne429(t *testing.T) {
	j := newJev(t, `"SECRETBODY"`)
	j.status = 429
	_, err := jevEval(t, j, "is-urgent")
	failure(t, err, "429")
	if j.calls != 1 {
		t.Fatalf("no retry, got %d calls", j.calls)
	}
}

func TestSystemOneBodyTooLarge(t *testing.T) {
	j := newJev(t, `{"is-urgent":{"type":"noul","noul":0.5,"pad":"`+strings.Repeat("a", MaxResponseBytes)+`"}}`)
	_, err := jevEval(t, j, "is-urgent")
	failure(t, err, "larger")
}

func TestSystemOneProbabilityOutOfRange(t *testing.T) {
	for _, a := range []string{
		`{"is-urgent":{"type":"noul","noul":1.5}}`,
		`{"is-urgent":{"type":"noul","noul":-0.1}}`,
	} {
		_, err := jevEval(t, newJev(t, a), "is-urgent")
		failure(t, err, "outside 0 to 1")
	}
	_, err := jevEval(t, newJev(t, `{"department":{"type":"choice","probabilities":{"billing":2,"tech":0}}}`), "department:billing")
	failure(t, err, "outside 0 to 1")
}

func TestSystemOneMissingOption(t *testing.T) {
	_, err := jevEval(t, newJev(t, `{"department":{"type":"choice","probabilities":{"tech":1}}}`), "department:billing")
	failure(t, err, "no probability")
	_, err = jevEval(t, newJev(t, `{}`), "is-urgent")
	failure(t, err, "did not answer")
	_, err = jevEval(t, newJev(t, allAnswers), "nope")
	failure(t, err, "does not declare")
}

func TestSystemOneProbe(t *testing.T) {
	j := newJev(t, allAnswers)
	ev := one(t, "systemone", j.URL, func(d *Definition) { d.Type = "classifier"; d.BearerTokenEnv = "JEV_KEY" })
	p := ev.(interface{ Probe(context.Context) error })
	if err := p.Probe(context.Background()); err != nil || j.models != 1 || j.auth != "Bearer s3cret" {
		t.Fatalf("%v %d %q", err, j.models, j.auth)
	}
	j.Close()
	failure(t, p.Probe(context.Background()), "")
}

func TestSystemOneBuild(t *testing.T) {
	for name, d := range map[string]Definition{
		"engine": {Name: "x", Type: "engine", Protocol: "systemone", URL: "http://h"},
		"alias":  {Name: "x", Type: "classifier", Protocol: "systemone", URL: "http://h", Model: "jev-latest"},
	} {
		if _, err := Build([]Definition{d}, nil); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	for _, doc := range []string{
		`{"evaluators":[{"name":"x","type":"engine","protocol":"systemone","url":"http://h"}]}`,
		`{"evaluators":[{"name":"x","type":"classifier","protocol":"systemone","url":"http://h","model":"jev-preview"}]}`,
	} {
		if _, err := Parse("e.json", []byte(doc)); err == nil {
			t.Errorf("schema should refuse %s", doc)
		}
	}
	if _, err := Parse("e.json", []byte(`{"evaluators":[{"name":"x","type":"classifier","protocol":"systemone","url":"http://h","model":"jev-1.14.0"}]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestSystemOneModelFromDefinition(t *testing.T) {
	j := newJev(t, allAnswers)
	ev := one(t, "systemone", j.URL, func(d *Definition) { d.Type = "classifier"; d.Model = pin })
	_, err := ev.Evaluate(context.Background(), evaluator.Request{
		Input: map[string]any{"message": "x"}, Params: map[string]any{"state": []any{"message"}},
		Labels: []string{"is-urgent"}, Declaration: map[string]any{"questions": decl["questions"]},
	})
	if err != nil || j.body["model"] != pin {
		t.Fatalf("%v", err)
	}
}
