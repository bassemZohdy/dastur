package evaluators

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// FEAT-043: the openai and kserve adapters against real model servers, the
// ones deploy/ci/model-servers.sh starts: llama.cpp's server with a small
// GGUF instruct model (openai), and Seldon MLServer with a text classifier
// that the script trains (kserve). Opt-in: a test skips unless its address
// is set, and fails when the address is set and the server is not ready.
//
//	DASTUR_TEST_OPENAI_URL    base of the server, ending in /v1
//	DASTUR_TEST_OPENAI_MODEL  the pin: the model name the server answers with
//	DASTUR_TEST_KSERVE_URL    base of the server, without a path
//	DASTUR_TEST_KSERVE_MODEL  the model name of the classifier
//	DASTUR_TEST_KSERVE_OUTPUT the output tensor of the scores (default predict_proba)
//
// The classifier's labels are billing and technical, in that order, as
// scikit-learn sorts them. The small LLM is not asked for quality: its
// answers are only checked for shape and for the model that answered.

// liveAddress returns the address and the model of a real server, or skips
// the test when the address is not set.
func liveAddress(t *testing.T, urlVar, modelVar string) (string, string) {
	t.Helper()
	address, model := os.Getenv(urlVar), os.Getenv(modelVar)
	if address == "" {
		t.Skipf("set %s and %s to run this against a real model server", urlVar, modelVar)
	}
	if model == "" {
		t.Fatalf("%s is set, so %s must be too: it is the model the server answers with", urlVar, modelVar)
	}
	return address, model
}

// probeLive asks the server whether it is ready, and fails the test when it
// is not: a set address that does not answer is a failure, not a skip.
func probeLive(t *testing.T, ev evaluator.Evaluator) {
	t.Helper()
	p, ok := ev.(interface{ Probe(context.Context) error })
	if !ok {
		t.Fatal("the evaluator has no Probe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := p.Probe(ctx); err != nil {
		t.Fatalf("the server is not ready: %v", err)
	}
}

// checkScores asks that every label has a score from 0 to 1, and no other.
func checkScores(t *testing.T, res evaluator.Result, labels ...string) {
	t.Helper()
	if len(res.Scores) != len(labels) {
		t.Fatalf("scores %v, want one for each of %v", res.Scores, labels)
	}
	for _, l := range labels {
		if s, ok := res.Scores[l]; !ok || s < 0 || s > 1 {
			t.Fatalf("label %s: score %v (ok %v), want 0 to 1", l, s, ok)
		}
	}
}

func TestLiveOpenAI(t *testing.T) {
	address, pin := liveAddress(t, "DASTUR_TEST_OPENAI_URL", "DASTUR_TEST_OPENAI_MODEL")
	ev := one(t, "openai", address, func(d *Definition) { d.Type = "classifier"; d.Model = pin })
	probeLive(t, ev)

	declaration := map[string]any{"questions": []any{
		map[string]any{"id": "is-urgent", "type": "yes-no", "instructions": "The message says that something is broken now and customers are affected"},
		map[string]any{"id": "department", "type": "choice", "instructions": "Which team should handle the message", "options": []any{"billing", "technical"}},
	}}
	labels := []string{"is-urgent", "department:billing", "department:technical"}
	request := evaluator.Request{
		Input:       map[string]any{"secret": "never sent"},
		Text:        "Our production database is down and customers cannot check out.",
		Params:      map[string]any{"instructions": "Support messages of an online shop."},
		Labels:      labels,
		Declaration: declaration,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	first, err := ev.Evaluate(ctx, request)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	checkScores(t, first, labels...)
	if first.Model != pin {
		t.Fatalf("the model that answered is %q, want the pin %q", first.Model, pin)
	}
	t.Logf("scores %v model %q", first.Scores, first.Model)

	// The same request at temperature 0 gives the same scores.
	second, err := ev.Evaluate(ctx, request)
	if err != nil {
		t.Fatalf("second evaluate: %v", err)
	}
	for _, l := range labels {
		if first.Scores[l] != second.Scores[l] {
			t.Fatalf("label %s changed between two runs: %v and %v", l, first.Scores[l], second.Scores[l])
		}
	}

	// A pin the server does not have: the server answers with its own
	// model name, and the adapter refuses the answer.
	drift := one(t, "openai", address, func(d *Definition) { d.Type = "classifier"; d.Model = pin + "-other" })
	if _, err := drift.Evaluate(ctx, request); err == nil || !strings.Contains(err.Error(), "MODEL_DRIFT") {
		t.Fatalf("a pin the server does not have should be MODEL_DRIFT, got %v", err)
	}
}

func TestLiveKServe(t *testing.T) {
	address, name := liveAddress(t, "DASTUR_TEST_KSERVE_URL", "DASTUR_TEST_KSERVE_MODEL")
	output := os.Getenv("DASTUR_TEST_KSERVE_OUTPUT")
	if output == "" {
		output = "predict_proba"
	}
	define := func(d *Definition) {
		d.Type = "classifier"
		d.Model = name
		d.InputTensor, d.OutputTensor = "text", output
		d.Labels = []string{"billing", "technical"}
	}
	ev := one(t, "kserve", address, define)
	probeLive(t, ev)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for text, top := range map[string]string{
		"The API returns a 500 error on every request": "technical",
		"I was charged twice on my invoice this month": "billing",
	} {
		res, err := ev.Evaluate(ctx, evaluator.Request{Input: map[string]any{"secret": "never sent"}, Text: text, Labels: []string{"billing", "technical"}})
		if err != nil {
			t.Fatalf("evaluate %q: %v", text, err)
		}
		checkScores(t, res, "billing", "technical")
		if res.Model != name {
			t.Fatalf("the model that answered is %q, want %q", res.Model, name)
		}
		other := "billing"
		if top == "billing" {
			other = "technical"
		}
		if res.Scores[top] <= res.Scores[other] {
			t.Errorf("%q should rank %s above %s: %v", text, top, other, res.Scores)
		}
		t.Logf("%q: %v", text, res.Scores)
	}

	// A name the server does not serve: the server answers 404, which the
	// adapter reports as an error (the MODEL_DRIFT check needs an answer).
	missing := one(t, "kserve", address, func(d *Definition) { define(d); d.Model = name + "-v2" })
	if _, err := missing.Evaluate(ctx, evaluator.Request{Text: "x", Labels: []string{"billing"}}); err == nil || !strings.Contains(err.Error(), "HTTP status 404") {
		t.Fatalf("a model the server does not serve should be HTTP status 404, got %v", err)
	}
}
