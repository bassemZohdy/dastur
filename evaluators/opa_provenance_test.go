package evaluators

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// strictOPA is an OPA-compatible server that refuses the provenance
// parameter with 400, as Verdict's own OPA endpoint does (ADR-043). With
// refuseAll it refuses every request with 400. It counts the requests.
func strictOPA(t *testing.T, refuseAll bool) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/data/tools/risk/decision" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if refuseAll || r.URL.Query().Has("provenance") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"code":"invalid_argument","message":"the query parameter 'provenance' is not supported"}`)
			return
		}
		io.WriteString(w, `{"result":{"outcome":"DENY","reason":"Too risky"}}`)
	}))
	t.Cleanup(s.Close)
	return s, &calls
}

var riskParams = map[string]any{"path": "tools/risk/decision"}

// A server that refuses provenance is asked once more without it: the first
// decision is two requests, and the ones after it are one each, because the
// refusal is remembered for the client.
func TestOPARetriesWithoutProvenanceAndRemembersIt(t *testing.T) {
	s, calls := strictOPA(t, false)
	ev := one(t, "opa", s.URL)
	res, err := ask(t, ev, map[string]any{"tool": "shell"}, riskParams)
	if err != nil || res.Status != evaluator.Fired || res.Outcome != "DENY" {
		t.Fatalf("the first decision: %+v %v", res, err)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("the first decision made %d requests, want 2", n)
	}
	calls.Store(0)
	if res, err := ask(t, ev, map[string]any{"tool": "shell"}, riskParams); err != nil || res.Outcome != "DENY" {
		t.Fatalf("the next decision: %+v %v", res, err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("the next decision made %d requests, want 1", n)
	}
}

// A 400 that the request without provenance gets too is not the parameter's
// doing: the error is returned, and nothing is remembered, so the next call
// tries with provenance again.
func TestOPAWhenTheRetryAlsoFailsRemembersNothing(t *testing.T) {
	s, calls := strictOPA(t, true)
	ev := one(t, "opa", s.URL)
	for i := 1; i <= 2; i++ {
		calls.Store(0)
		_, err := ask(t, ev, map[string]any{"tool": "shell"}, riskParams)
		if err == nil || !strings.Contains(err.Error(), "400") {
			t.Fatalf("call %d: want the 400 error, got %v", i, err)
		}
		if n := calls.Load(); n != 2 {
			t.Errorf("call %d made %d requests, want 2 (with and without provenance)", i, n)
		}
	}
}

// Calls at the same time share the remembered refusal safely (run with
// -race): every answer is right, and once the refusal is known each call is
// one request.
func TestOPAProvenanceRefusalIsSafeForConcurrentCalls(t *testing.T) {
	s, calls := strictOPA(t, false)
	ev := one(t, "opa", s.URL)
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := ask(t, ev, map[string]any{"tool": "shell"}, riskParams)
			if err == nil && res.Outcome != "DENY" {
				err = io.ErrUnexpectedEOF
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent call failed: %v", err)
		}
	}
	calls.Store(0)
	var again sync.WaitGroup
	for i := 0; i < 20; i++ {
		again.Add(1)
		go func() {
			defer again.Done()
			ask(t, ev, map[string]any{"tool": "shell"}, riskParams)
		}()
	}
	again.Wait()
	if n := calls.Load(); n != 20 {
		t.Errorf("20 calls after the refusal is known made %d requests", n)
	}
}

// A reload builds the client again, and the refusal is forgotten with the
// old client: the first call of the new one asks with provenance once more.
func TestOPARefusalIsForgottenByAReload(t *testing.T) {
	s, calls := strictOPA(t, false)
	ask(t, one(t, "opa", s.URL), map[string]any{"tool": "shell"}, riskParams)
	calls.Store(0)
	fresh := one(t, "opa", s.URL)
	if _, err := ask(t, fresh, map[string]any{"tool": "shell"}, riskParams); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("after a reload the first call made %d requests, want 2", n)
	}
}

