package core_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/evaluators"
)

// wireStandIn is an HTTP evaluator that keeps the raw bodies it is sent.
func wireStandIn(t *testing.T, answer string) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return srv, &bodies
}

// The bytes a declared llm receives carry the named fields and nothing else:
// the secret field of the input never leaves the policy (ADR-046).
func TestSendOnTheWireCarriesOnlyTheNamedFields(t *testing.T) {
	for _, c := range []struct {
		name, protocol, params, answer string
	}{
		{"plain", "http", "", `{"status":"NOT_APPLICABLE"}`},
		{"opa", "opa", "\n      params: {path: risk/allow}", `{}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, bodies := wireStandIn(t, c.answer)
			reg, err := evaluators.Build([]evaluators.Definition{{Name: "jev", Type: evaluator.TypeAgent, Protocol: c.protocol, URL: srv.URL}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			leaf := modelLeaf("jev", "agent", llmSend+c.params)
			doc := leafPolicy(leaf, "advisory")
			p, issues := core.Compile(doc, cel, core.Options{Models: decls(llmDecl("jev")), Evaluators: reg})
			if p == nil {
				t.Fatal(issues)
			}
			p.Evaluate(sendInput())
			if len(*bodies) != 1 {
				t.Fatalf("%d calls", len(*bodies))
			}
			body := (*bodies)[0]
			for _, secret := range []string{"s3cret", "T0KEN", `"note"`, `"score"`} {
				if strings.Contains(body, secret) {
					t.Errorf("the body carries %s: %s", secret, body)
				}
			}
			if !strings.Contains(body, `"message":{"text":"hi"}`) {
				t.Errorf("the body lacks the named field: %s", body)
			}
		})
	}
}

// A leaf of an undeclared evaluator with send is sent the same limited input,
// and the trace does not repeat it.
func TestSendTraceDoesNotCarryTheInput(t *testing.T) {
	srv, bodies := wireStandIn(t, `{"status":"NOT_APPLICABLE"}`)
	reg, err := evaluators.Build([]evaluators.Definition{{Name: "risk-agent", Type: evaluator.TypeAgent, Protocol: "http", URL: srv.URL}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, issues := core.Compile(leafPolicy(agentLeaf("risk-agent", "\n      send: [message.text]"), "advisory"), cel, core.Options{Evaluators: reg})
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(sendInput())
	if len(*bodies) != 1 || strings.Contains((*bodies)[0], "s3cret") {
		t.Fatalf("bodies %v", *bodies)
	}
	for _, n := range out.Trace.Evaluated {
		if strings.Contains(n.Error, "s3cret") {
			t.Errorf("the trace carries the input: %+v", n)
		}
	}
}
