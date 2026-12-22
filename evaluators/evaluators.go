// Package evaluators builds the evaluators of a runtime from its
// evaluators file (spec/evaluators.schema.json) and asks them over HTTP
// (FR-6.2, ADR-031). The protocols spoken are the evaluator protocol of
// spec/evaluator-protocol.md, the Data API of Open Policy Agent, the
// decision evaluation of a Camunda 7 compatible DMN REST API, and three for
// models (docs/models.md): systemone, openai (chat completions) and kserve
// (the Open Inference Protocol).
//
// The file is operational configuration: it says where an evaluator is.
// What is asked, and how long a decision waits for the answer, is in the
// policy (ADR-030).
package evaluators

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/spec"
)

// Schema is the schema of the evaluators file.
const Schema = "evaluators.schema.json"

// MaxResponseBytes limits what is read of an evaluator's answer.
const MaxResponseBytes = 1 << 20

// Definition is one entry of the evaluators file.
type Definition struct {
	Name            string `json:"name"`
	Type            string `json:"type"`
	Protocol        string `json:"protocol"`
	URL             string `json:"url"`
	BearerTokenEnv  string `json:"bearerTokenEnv,omitempty"`
	BearerTokenFile string `json:"bearerTokenFile,omitempty"`
	Deterministic   bool   `json:"deterministic,omitempty"`
	Version         string `json:"version,omitempty"`
	// Model is the versioned model id a systemone or openai evaluator is
	// pinned to, or the name of a kserve model, when the bundle has no
	// declaration that pins it.
	Model string `json:"model,omitempty"`
	// For kserve: the input tensor that gets the text, the output tensor
	// of the scores, and the label of each of its values, in order.
	InputTensor  string   `json:"inputTensor,omitempty"`
	OutputTensor string   `json:"outputTensor,omitempty"`
	Labels       []string `json:"labels,omitempty"`
}

// Load reads the evaluators file and returns its evaluators. An empty
// path is a registry with no evaluators. getenv reads the environment for
// bearerTokenEnv; nil means os.Getenv.
func Load(path string, getenv func(string) string) (*evaluator.Registry, error) {
	if path == "" {
		return evaluator.NewRegistry(), nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	defs, err := Parse(path, raw)
	if err != nil {
		return nil, err
	}
	return Build(defs, getenv)
}

// Parse checks an evaluators document (YAML or JSON, by the extension of
// name) against its schema.
func Parse(name string, raw []byte) ([]Definition, error) {
	doc, err := spec.Decode(name, raw)
	if err != nil {
		return nil, err
	}
	schema, err := spec.Schema(Schema)
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(doc); err != nil {
		return nil, fmt.Errorf("%s does not match spec/%s: %s", name, Schema, strings.Join(strings.Fields(err.Error()), " "))
	}
	plain, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var file struct {
		Evaluators []Definition `json:"evaluators"`
	}
	if err := json.Unmarshal(plain, &file); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, d := range file.Evaluators {
		if seen[d.Name] {
			return nil, fmt.Errorf("%s: evaluator %s is listed twice", name, d.Name)
		}
		seen[d.Name] = true
		u, err := url.Parse(d.URL)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("%s: evaluator %s: url must be an http or https address without credentials, query or fragment", name, d.Name)
		}
	}
	return file.Evaluators, nil
}

// Build makes the evaluators of the definitions.
func Build(defs []Definition, getenv func(string) string) (*evaluator.Registry, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	reg := evaluator.NewRegistry()
	for _, d := range defs {
		token := ""
		switch {
		case d.BearerTokenEnv != "":
			if token = getenv(d.BearerTokenEnv); token == "" {
				return nil, fmt.Errorf("evaluator %s: the environment variable %s is not set", d.Name, d.BearerTokenEnv)
			}
		case d.BearerTokenFile != "":
			raw, err := os.ReadFile(d.BearerTokenFile)
			if err != nil {
				return nil, fmt.Errorf("evaluator %s: %w", d.Name, err)
			}
			if token = strings.TrimSpace(string(raw)); token == "" {
				return nil, fmt.Errorf("evaluator %s: %s is empty", d.Name, d.BearerTokenFile)
			}
		}
		c := &client{def: d, token: token, base: strings.TrimRight(d.URL, "/"), http: &http.Client{
			// The deadline of a call is the leaf's timeout, which arrives
			// in the context. This one only bounds a call made without it.
			Timeout: 60 * time.Second,
			// An evaluator answers itself. Following a redirect would send
			// the input of a decision, and the token, somewhere else.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport:     newTransport(),
		}}
		switch d.Protocol {
		case "http":
			reg.Register(&plain{c})
		case "opa":
			reg.Register(&opa{client: c})
		case "dmn":
			reg.Register(&dmn{c})
		case "systemone":
			if d.Type != evaluator.TypeClassifier {
				return nil, fmt.Errorf("evaluator %s: a systemone evaluator is a classifier", d.Name)
			}
			if isAlias(d.Model) {
				return nil, fmt.Errorf("evaluator %s: model must be a versioned id, not an alias", d.Name)
			}
			reg.Register(&systemOne{c})
		case "openai":
			if d.Type != evaluator.TypeClassifier {
				return nil, fmt.Errorf("evaluator %s: an openai evaluator is a classifier", d.Name)
			}
			reg.Register(&openAI{c})
		case "kserve":
			if d.Type != evaluator.TypeClassifier {
				return nil, fmt.Errorf("evaluator %s: a kserve evaluator is a classifier", d.Name)
			}
			if d.InputTensor == "" || d.OutputTensor == "" || len(d.Labels) == 0 {
				return nil, fmt.Errorf("evaluator %s: a kserve evaluator names inputTensor, outputTensor and labels", d.Name)
			}
			seen := map[string]bool{}
			for _, l := range d.Labels {
				if l == "" || seen[l] {
					return nil, fmt.Errorf("evaluator %s: labels must be names, each once", d.Name)
				}
				seen[l] = true
			}
			reg.Register(&kserve{c})
		default:
			return nil, fmt.Errorf("evaluator %s: unknown protocol %s", d.Name, d.Protocol)
		}
	}
	return reg, nil
}

func newTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = 16
	t.ResponseHeaderTimeout = 0
	return t
}

// client is what the three protocols share: one evaluator's address,
// token and connection pool.
type client struct {
	def   Definition
	token string
	base  string
	http  *http.Client
}

func (c *client) Capabilities() evaluator.Capabilities {
	return evaluator.Capabilities{InterfaceVersion: evaluator.InterfaceVersion, Name: c.def.Name, Type: c.def.Type, Deterministic: c.def.Deterministic, Version: c.def.Version}
}

// get is a light probe: a GET that must answer 200. Its errors are fixed
// texts, as those of post.
func (c *client) get(ctx context.Context, address string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fmt.Errorf("could not reach the model")
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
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

// post sends body as JSON and decodes a 200 answer into out. Any other
// status is an error that names the status and nothing of the body: the
// error ends up in the trace of a decision.
func (c *client) post(ctx context.Context, address string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Not the error itself: it carries the address, and this text
		// ends up in the trace of a decision.
		if errors.Is(err, syscall.ECONNREFUSED) {
			return fmt.Errorf("could not reach the evaluator: connection refused")
		}
		return fmt.Errorf("could not reach the evaluator")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, MaxResponseBytes))
		return &statusError{Status: resp.StatusCode}
	}
	answer, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("the answer of the evaluator could not be read")
	}
	if len(answer) > MaxResponseBytes {
		return fmt.Errorf("the answer of the evaluator is larger than %d bytes", MaxResponseBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(answer))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("the answer of the evaluator is not JSON")
	}
	return nil
}

// A path a policy gives is put into the address of a request. It names a
// place below a fixed prefix and nothing else.
var pathPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)

func pathParam(params map[string]any, key string) (string, error) {
	v, _ := params[key].(string)
	if v == "" {
		return "", fmt.Errorf("params.%s is required", key)
	}
	if !pathPattern.MatchString(v) || strings.Contains(v, "..") {
		return "", fmt.Errorf("params.%s must be names separated by /", key)
	}
	return v, nil
}

func known(params map[string]any, keys ...string) error {
	for k := range params {
		ok := false
		for _, want := range keys {
			ok = ok || k == want
		}
		if !ok {
			return fmt.Errorf("params.%s is not known; known are %s", k, strings.Join(keys, ", "))
		}
	}
	return nil
}

// plain speaks the evaluator protocol.
type plain struct{ *client }

// wireResult is the answer of the evaluator protocol. Version is optional
// and read leniently: a member that is not a text is no version, and it
// never fails the answer (spec/evaluator-protocol.md).
type wireResult struct {
	Scores      map[string]*float64 `json:"scores"`
	Status      string              `json:"status"`
	Outcome     any                 `json:"outcome"`
	Reason      string              `json:"reason"`
	Obligations []map[string]any    `json:"obligations"`
	Version     any                 `json:"version"`
}

// reportedVersion is the version member of an answer, when it is a text.
func reportedVersion(v any) string {
	s, _ := v.(string)
	return s
}

func (p *plain) Evaluate(ctx context.Context, req evaluator.Request) (evaluator.Result, error) {
	body := map[string]any{"policy": req.Policy, "version": req.Version, "node": req.Node}
	if req.Params != nil {
		body["params"] = req.Params
	}
	// A classifier that the policy asks for scores gets the text and the
	// labels, and nothing else of the input.
	classify := req.Labels != nil
	if classify {
		body["text"], body["labels"] = req.Text, req.Labels
	} else {
		body["input"] = req.Input
	}
	var out wireResult
	if err := p.post(ctx, p.base, body, &out); err != nil {
		return evaluator.Result{}, err
	}
	if classify {
		if out.Scores == nil {
			return evaluator.Result{}, fmt.Errorf("the classifier answered without scores")
		}
		scores := make(map[string]float64, len(out.Scores))
		for label, score := range out.Scores {
			if score != nil { // a null score is no score
				scores[label] = *score
			}
		}
		return evaluator.Result{Scores: scores, Version: reportedVersion(out.Version)}, nil
	}
	switch out.Status {
	case evaluator.Fired:
		if out.Outcome == nil {
			return evaluator.Result{}, fmt.Errorf("the evaluator answered FIRED without an outcome")
		}
		return evaluator.Result{Status: evaluator.Fired, Outcome: out.Outcome, Reason: out.Reason, Obligations: out.Obligations, Version: reportedVersion(out.Version)}, nil
	case evaluator.NotApplicable:
		return evaluator.Result{Status: evaluator.NotApplicable, Version: reportedVersion(out.Version)}, nil
	}
	return evaluator.Result{}, fmt.Errorf("the evaluator answered with a status that is not FIRED or NOT_APPLICABLE")
}

// statusError is an answer of an evaluator with a status other than 200. Its
// text names the status and nothing else, as the trace of a decision is.
type statusError struct{ Status int }

func (e *statusError) Error() string {
	return fmt.Sprintf("the evaluator answered with HTTP status %d", e.Status)
}
