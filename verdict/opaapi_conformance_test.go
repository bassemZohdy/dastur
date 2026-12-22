package verdict

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// FEAT-012.3: the vectors of the OPA-compatible endpoint (ADR-043), asked
// through the endpoint, and a real opa binary as the client.

const opaEnv = "DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_"

// opaConformanceBundle holds the policies of the authzen tests and two more:
// an advisory one and a shadow-only one.
func opaConformanceBundle(t *testing.T) []byte {
	rules := `    - {id: one, when: 'has(input.x) && input.x == 1', then: {outcome: ALLOW}}`
	return buildBundle(t, append(authzenPolicies(),
		adapterPolicy(t, "advisory-check", "advisory", rules),
		adapterPolicy(t, "shadow-check", "shadow", rules))...)
}

func opaConformanceStart(t *testing.T, env ...string) string {
	t.Helper()
	env = append([]string{"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=acct/decision=account-access, doc/allow=document-access, adv/check=advisory-check, shd/check=shadow-check",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + opaKey}, env...)
	rt, src, _ := start(t, env...)
	src.Set(opaConformanceBundle(t))
	rt.SyncOnce(context.Background())
	return "http://" + rt.Addr(InterfaceHTTP) + "/v1/data/"
}

// The input of each policy, and the ones that make it say what the vectors need.
var (
	opaAllow  = func() any { return opaInput("alice", "x", "read") }
	opaNone   = func() any { return opaInput("alice", "x", "write") } // document-access: no rule applies
	opaStepUp = func() any {
		in := opaInput("bob", "alice", "can_read")
		in["input"].(map[string]any)["context"] = map[string]any{"night": true}
		return in
	}
	opaBroken = func() any {
		return map[string]any{"input": map[string]any{"subject": map[string]any{}, "resource": map[string]any{}, "action": map[string]any{"name": "read"}}}
	}
	opaEscalate  = func() any { return opaInput("bob", "alice", "break") }
	opaX         = func(x int) func() any { return func() any { return map[string]any{"input": map[string]any{"x": x}} } }
	opaPathShape = "DASTUR_VERDICT_INTERFACES_HTTP_OPA_RESULT_SHAPES="
)

func TestOPAConformanceVectors(t *testing.T) {
	type vector struct {
		name   string
		env    []string
		path   string
		body   func() any
		status int
		want   map[string]any // nil: an error envelope with the code below
		code   string
	}
	errBody := map[string]any(nil)
	vectors := []vector{
		// A boolean outcome is the boolean, under either shape.
		{"boolean true", nil, "doc/allow", opaAllow, 200, map[string]any{"result": true}, ""},
		{"boolean true, shape boolean", []string{opaEnv + "RESULT_SHAPE=boolean"}, "doc/allow", opaAllow, 200, map[string]any{"result": true}, ""},
		{"undefined", nil, "doc/allow", opaNone, 200, map[string]any{}, ""},
		// A non-boolean outcome: the value by default, a boolean by shape or by path.
		{"value", nil, "acct/decision", opaStepUp, 200, map[string]any{"result": "STEP_UP"}, ""},
		{"shape boolean", []string{opaEnv + "RESULT_SHAPE=boolean"}, "acct/decision", opaStepUp, 200, map[string]any{"result": false}, ""},
		{"shape boolean for the path", []string{opaPathShape + "acct/decision=boolean"}, "acct/decision", opaStepUp, 200, map[string]any{"result": false}, ""},
		{"shape boolean for another path", []string{opaPathShape + "doc/allow=boolean"}, "acct/decision", opaStepUp, 200, map[string]any{"result": "STEP_UP"}, ""},
		{"path value over global boolean", []string{opaEnv + "RESULT_SHAPE=boolean", opaPathShape + "acct/decision=value"}, "acct/decision", opaStepUp, 200, map[string]any{"result": "STEP_UP"}, ""},
		{"shape boolean, permit is true", []string{opaEnv + "RESULT_SHAPE=boolean"}, "acct/decision", func() any { return opaInput("alice", "alice", "can_read") }, 200, map[string]any{"result": true}, ""},
		// An advisory policy answers yes, with what it would have said as advice.
		{"advisory, would allow", nil, "adv/check", opaX(1), 200, map[string]any{"result": true, "advice": map[string]any{"result": "ALLOW"}}, ""},
		{"advisory, would deny", nil, "adv/check", opaX(2), 200, map[string]any{"result": true, "advice": map[string]any{"result": "DENY"}}, ""},
		{"advisory, absent input", nil, "adv/check", func() any { return map[string]any{} }, 200, map[string]any{"result": true, "advice": map[string]any{"result": "DENY"}}, ""},
		// A shadow-only policy: no by default, and as the setting says.
		{"shadow only, default", nil, "shd/check", opaX(1), 200, map[string]any{"result": false}, ""},
		{"shadow only, deny", []string{opaEnv + "ON_SHADOW_ONLY=deny"}, "shd/check", opaX(1), 200, map[string]any{"result": false}, ""},
		{"shadow only, allow", []string{opaEnv + "ON_SHADOW_ONLY=allow"}, "shd/check", opaX(2), 200, map[string]any{"result": true}, ""},
		{"shadow only, error", []string{opaEnv + "ON_SHADOW_ONLY=error"}, "shd/check", opaX(1), 500, errBody, "internal_error"},
		// INDETERMINATE and ESCALATE under each value.
		{"indeterminate, default", nil, "doc/allow", opaBroken, 500, errBody, "internal_error"},
		{"indeterminate, error", []string{opaEnv + "ON_INDETERMINATE=error"}, "doc/allow", opaBroken, 500, errBody, "internal_error"},
		{"indeterminate, undefined", []string{opaEnv + "ON_INDETERMINATE=undefined"}, "doc/allow", opaBroken, 200, map[string]any{}, ""},
		{"indeterminate, false", []string{opaEnv + "ON_INDETERMINATE=false"}, "doc/allow", opaBroken, 200, map[string]any{"result": false}, ""},
		{"escalate, default", nil, "acct/decision", opaEscalate, 503, errBody, "unavailable"},
		{"escalate, error", []string{opaEnv + "ON_ESCALATE=error"}, "acct/decision", opaEscalate, 503, errBody, "unavailable"},
		{"escalate, undefined", []string{opaEnv + "ON_ESCALATE=undefined"}, "acct/decision", opaEscalate, 200, map[string]any{}, ""},
		{"escalate, false", []string{opaEnv + "ON_ESCALATE=false"}, "acct/decision", opaEscalate, 200, map[string]any{"result": false}, ""},
		// Requests that are refused.
		{"absent input", nil, "doc/allow", func() any { return map[string]any{} }, 500, errBody, "internal_error"},
		{"no body", nil, "doc/allow", func() any { return nil }, 500, errBody, "internal_error"},
		{"malformed body", nil, "doc/allow", func() any { return []byte(`{"input":`) }, 400, errBody, "invalid_argument"},
		{"body not an object", nil, "doc/allow", func() any { return []byte(`[1]`) }, 400, errBody, "invalid_argument"},
		{"input is an array", nil, "doc/allow", func() any { return map[string]any{"input": []any{1}} }, 400, errBody, "invalid_argument"},
		{"input is a string", nil, "doc/allow", func() any { return map[string]any{"input": "x"} }, 400, errBody, "invalid_argument"},
		{"input is null", nil, "doc/allow", func() any { return map[string]any{"input": nil} }, 400, errBody, "invalid_argument"},
		{"another member", nil, "doc/allow", func() any { return map[string]any{"input": map[string]any{}, "x": 1} }, 400, errBody, "invalid_argument"},
		{"unknown path", nil, "no/such", opaAllow, 404, errBody, "not_found"},
		{"a prefix of a path", nil, "doc", opaAllow, 404, errBody, "not_found"},
	}
	// explain=notes is answered with an empty explanation, as OPA 1.23.2 does
	// for a policy with no trace() notes (ADR-043). Other values are refused.
	for _, flag := range []string{"explain=full", "explain=debug", "explain=fails", "explain=", "explain=true", "provenance=true", "metrics=true", "instrument=true", "strict-builtin-errors=true"} {
		vectors = append(vectors, vector{"refused " + flag, nil, "doc/allow?" + flag, opaAllow, 400, errBody, "invalid_argument"})
	}
	vectors = append(vectors,
		vector{"explain notes, boolean", nil, "doc/allow?explain=notes", opaAllow, 200, map[string]any{"result": true, "explanation": []any{}}, ""},
		vector{"explain notes, value", nil, "acct/decision?explain=notes", opaStepUp, 200, map[string]any{"result": "STEP_UP", "explanation": []any{}}, ""},
		vector{"explain notes, undefined has no explanation as in OPA", nil, "doc/allow?explain=notes", opaNone, 200, map[string]any{}, ""},
		vector{"explain notes, advisory", nil, "adv/check?explain=notes", opaX(2), 200, map[string]any{"result": true, "advice": map[string]any{"result": "DENY"}, "explanation": []any{}}, ""},
		vector{"explain notes, shadow only", nil, "shd/check?explain=notes", opaX(1), 200, map[string]any{"result": false, "explanation": []any{}}, ""},
		vector{"explain notes, error envelope unchanged", nil, "doc/allow?explain=notes", opaBroken, 500, errBody, "internal_error"},
		vector{"explain notes, not found unchanged", nil, "no/such?explain=notes", opaAllow, 404, errBody, "not_found"},
		vector{"explain off", nil, "doc/allow?explain=off", opaAllow, 200, map[string]any{"result": true}, ""},
	)
	// pretty and the flags set to false are served.
	vectors = append(vectors,
		vector{"pretty", nil, "doc/allow?pretty=true", opaAllow, 200, map[string]any{"result": true}, ""},
		vector{"explain false", nil, "doc/allow?explain=false", opaAllow, 200, map[string]any{"result": true}, ""},
		vector{"unknown parameter", nil, "doc/allow?x=1", opaAllow, 200, map[string]any{"result": true}, ""})
	for _, v := range vectors {
		t.Run(v.name, func(t *testing.T) {
			base := opaConformanceStart(t, v.env...)
			if strings.HasPrefix(v.name, "refused explain") {
				_, m, _ := httpDo(t, "POST", base+v.path, opaKey, v.body())
				if msg, _ := m["message"].(string); !strings.Contains(msg, "notes") || !strings.Contains(msg, "off") {
					t.Errorf("the message does not name the accepted values: %q", msg)
				}
			}
			s, m, h := httpDo(t, "POST", base+v.path, opaKey, v.body())
			if s != v.status {
				t.Fatalf("status %d, want %d: %v", s, v.status, m)
			}
			if h.Get("Content-Type") != "application/json" {
				t.Errorf("content type %q", h.Get("Content-Type"))
			}
			if v.want == nil {
				if m["code"] != v.code || m["message"] == nil || m["message"] == "" || len(m) != 2 {
					t.Errorf("not OPA's envelope for %s: %v", v.code, m)
				}
				return
			}
			if !reflect.DeepEqual(m, v.want) {
				t.Errorf("got %v, want %v", m, v.want)
			}
		})
	}
}

func TestOPAConformanceTransport(t *testing.T) {
	base := opaConformanceStart(t)
	for _, method := range []string{"GET", "PUT", "PATCH", "DELETE"} {
		s, m, h := httpDo(t, method, base+"doc/allow", opaKey, nil)
		if s != 405 || h.Get("Allow") != "POST" || m["code"] != "METHOD_NOT_ALLOWED" {
			t.Errorf("%s: %d %v", method, s, m)
		}
	}
	// Authentication is the listener's, answered in OPA's envelope.
	for name, key := range map[string]string{"no key": "", "wrong key": "wrong-key-0123456789"} {
		s, m, h := httpDo(t, "POST", base+"doc/allow", key, opaAllow())
		if s != 401 || m["code"] != "unauthorized" || h.Get("WWW-Authenticate") == "" {
			t.Errorf("%s: %d %v", name, s, m)
		}
	}
	// pretty indents the body and changes nothing else.
	post := func(q string) string {
		req, _ := http.NewRequest("POST", base+"doc/allow"+q, strings.NewReader(`{"input":{"subject":{"type":"user","id":"a"},"resource":{},"action":{"name":"read"}}}`))
		req.Header.Set("Authorization", "Bearer "+opaKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b := new(strings.Builder)
		buf := make([]byte, 512)
		for {
			n, err := resp.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return b.String()
	}
	if plain := post(""); plain != "{\"result\":true}\n" {
		t.Errorf("plain: %q", plain)
	}
	if pretty := post("?pretty=true"); pretty != "{\n  \"result\": true\n}\n" {
		t.Errorf("pretty: %q", pretty)
	}
}

// opa has no client for a remote Data API (`opa eval` evaluates locally), so
// the real binary is the client through http.send, which sends the request of
// OPA's SDKs and parses the answer the way a Rego policy does.
const opaClientRego = `package client

resp := http.send({
	"method": "POST",
	"url": input.url,
	"headers": {"Authorization": concat(" ", ["Bearer", input.key]), "Content-Type": "application/json"},
	"body": {"input": input.body},
	"force_json_decode": true,
	"raise_error": false,
})
`

// A real Open Policy Agent as the client of the endpoint, when there is one:
// `opa` on the PATH or the binary DASTUR_TEST_OPA names. Skipped otherwise.
func TestAgainstOPAClient(t *testing.T) {
	bin := os.Getenv("DASTUR_TEST_OPA")
	if bin == "" {
		found, err := exec.LookPath("opa")
		if err != nil {
			t.Skip("no opa binary: set DASTUR_TEST_OPA or put opa on the PATH")
		}
		bin = found
	}
	dir := t.TempDir()
	policy := filepath.Join(dir, "client.rego")
	if err := os.WriteFile(policy, []byte(opaClientRego), 0o600); err != nil {
		t.Fatal(err)
	}
	base := opaConformanceStart(t)
	call := func(path string, body any, key string) (status float64, answer map[string]any) {
		t.Helper()
		in, _ := json.Marshal(map[string]any{"url": base + path, "key": key, "body": body})
		inFile := filepath.Join(dir, "input.json")
		if err := os.WriteFile(inFile, in, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(bin, "eval", "--format", "json", "--data", policy, "--input", inFile, "data.client.resp").CombinedOutput()
		if err != nil {
			t.Fatalf("opa eval: %v\n%s", err, out)
		}
		var res struct {
			Result []struct {
				Expressions []struct {
					Value struct {
						StatusCode float64        `json:"status_code"`
						Body       map[string]any `json:"body"`
						Error      map[string]any `json:"error"`
					} `json:"value"`
				} `json:"expressions"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out, &res); err != nil || len(res.Result) != 1 || len(res.Result[0].Expressions) != 1 {
			t.Fatalf("opa eval output: %v\n%s", err, out)
		}
		v := res.Result[0].Expressions[0].Value
		if v.Error != nil {
			t.Fatalf("http.send: %v", v.Error)
		}
		return v.StatusCode, v.Body
	}
	// An allow, a deny and an error, as an OPA client reads them.
	if s, m := call("doc/allow", opaInput("alice", "x", "read")["input"], opaKey); s != 200 || m["result"] != true {
		t.Errorf("allow: %v %v", s, m)
	}
	if s, m := call("acct/decision", opaInput("bob", "alice", "can_read")["input"], opaKey); s != 200 || m["result"] != "DENY" {
		t.Errorf("deny: %v %v", s, m)
	}
	if s, m := call("doc/allow", map[string]any{"subject": map[string]any{}, "resource": map[string]any{}, "action": map[string]any{"name": "read"}}, opaKey); s != 500 || m["code"] != "internal_error" || m["message"] == nil {
		t.Errorf("error: %v %v", s, m)
	}
	if s, m := call("doc/allow", opaInput("alice", "x", "write")["input"], opaKey); s != 200 || len(m) != 0 {
		t.Errorf("undefined: %v %v", s, m)
	}
	if s, m := call("doc/allow", opaInput("alice", "x", "read")["input"], "wrong-key-0123456789"); s != 401 || m["code"] != "unauthorized" {
		t.Errorf("unauthorized: %v %v", s, m)
	}
	// ADR-043 open point: the top-level advice member does not disturb a client
	// that reads result.
	if s, m := call("adv/check", map[string]any{"x": 2}, opaKey); s != 200 || m["result"] != true || m["advice"] == nil {
		t.Errorf("advisory: %v %v", s, m)
	}
}
