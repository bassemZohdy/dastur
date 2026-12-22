package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/bundle"
	"github.com/bassemZohdy/dastur/core/conformance"
	"github.com/bassemZohdy/dastur/verdict"
)

// FEAT-031.3 (ADR-043): the OPA-compatible decision endpoint of Verdict,
// called by the client libraries that the Open Policy Agent project
// publishes for the OPA REST API: the TypeScript client (npm
// @open-policy-agent/opa) and the Java client (Maven Central
// io.github.open-policy-agent:opa). The drivers are in opa-clients/. The test
// is opt-in: DASTUR_TEST_OPA_CLIENTS=1 runs it, and then a missing toolchain
// is a failure. docs/opa-compatibility.md says what the results mean.

const (
	opaClientsKey = "opa-clients-key-0123456789ab" // a test key of this test only
	opaClientsBad = "opa-clients-wrong-0123456789"
)

// opaClientLib is one client library: the commands that install its pinned
// dependencies, the programs that must be on PATH, and the ways it is called.
type opaClientLib struct {
	name     string
	dir      string     // under e2e/, where the driver and the lockfile are
	setup    [][]string // run once in dir before the drivers
	needs    []string
	variants []opaVariant
}

// opaVariant is one driver of a library. Its run command reads the cases on
// stdin and writes one JSON line per case. expect, when set, gives the
// expectation of a case for this variant where the table does not hold.
type opaVariant struct {
	name   string
	run    []string
	expect func(c opaCase, want opaExpect) opaExpect
	calls  func(c opaCase) int // how many calls the case makes, when not one
}

var opaClientLibs = []opaClientLib{
	{
		name:  "typescript",
		dir:   filepath.Join("opa-clients", "typescript"),
		setup: [][]string{{"npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"}},
		needs: []string{"node", "npm"},
		variants: []opaVariant{
			{name: "opaclient", run: []string{"node", "check.mjs"}},
		},
	},
	{
		name: "java",
		dir:  filepath.Join("opa-clients", "java"),
		setup: [][]string{
			{"mvn", "-q", "-B", "-f", "pom.xml", "dependency:copy-dependencies", "-DoutputDirectory=target/lib"},
			{"javac", "-d", "target/classes", "-cp", "target/lib/*", "src/main/java/dev/dastur/opaclients/Check.java"},
		},
		needs: []string{"java", "javac", "mvn"},
		variants: []opaVariant{
			{name: "opaclient", run: javaRun(), expect: javaHighLevelExpect, calls: javaHighLevelCalls},
			{name: "openapi", run: append(javaRun(), "openapi")},
		},
	},
}

// javaHighLevelExpect: the two results of the high-level Java client that
// differ from the others (FEAT-031.3). Its batch call falls back to one call
// per input when the batch path answers 404, and those calls are answered
// now that explain=notes is served. An undefined answer, {}, is an error in
// this client ("OPA did not reply with a result"): OPA's own {} gives that too.
func javaHighLevelExpect(c opaCase, want opaExpect) opaExpect {
	if c.Auth != "good" {
		return want
	}
	switch c.Op {
	case "evaluateBatch":
		return opaExpect{outcome: "value", value: map[string]any{"one": true}, status: 200}
	}
	if want.outcome == "undefined" {
		return opaExpect{outcome: "error", status: 200}
	}
	return want
}

// javaHighLevelCalls: a batch the server does not serve falls back to one
// call per input, so the batch case makes a second call.
func javaHighLevelCalls(c opaCase) int {
	if c.Op == "evaluateBatch" {
		return 2
	}
	return 1
}

// javaRun is the command of the Java driver; its last argument picks the API.
func javaRun() []string {
	return []string{"java", "-cp", "target/classes" + string(os.PathListSeparator) + "target/lib/*", "dev.dastur.opaclients.Check"}
}

// opaPolicies are the Verdict policies behind the paths of the table. They
// are the policies of verdict/authzen_test.go and verdict/adapters_test.go,
// written here because those helpers are not visible outside package verdict.
var opaPolicies = []string{`
id: account-access
version: 4
scope: {kind: api-access}
inputSchema: {type: object, required: [subject, resource, action]}
language: cel@1
mode: enforce
outcomeType: {kind: enum, values: [PERMIT, DENY, STEP_UP], closed: DENY, open: PERMIT}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - {id: owner, when: 'has(input.resource.properties) && input.resource.properties.owner == input.subject.id', then: {outcome: PERMIT, reason: The owner may}}
    - {id: night, when: 'has(input.context) && input.context.night', then: {outcome: STEP_UP, reason: Confirm it is you}}
    - {id: broken, when: 'input.action.name == "break" && input.action.properties.missing == 1', then: {outcome: PERMIT}}
default: {outcome: DENY, reason: Not the owner}
onIndeterminate: escalate
`, `
id: document-access
version: 1
scope: {kind: api-access}
inputSchema: {type: object, required: [subject, resource, action]}
language: cel@1
mode: enforce
outcomeType: {kind: value, schema: {type: boolean}}
body: {id: readers, when: 'input.action.name == "read"', then: {outcomeExpr: 'input.subject.type == "user"'}}
default: none
onIndeterminate: error
`, `
id: profile-view
version: 1
scope: {kind: api-access}
inputSchema: {type: object, required: [subject, resource, action]}
language: cel@1
mode: enforce
outcomeType: {kind: value, schema: {type: object}}
body: {id: profile, when: 'input.action.name == "read"', then: {outcomeExpr: '{"owner": input.resource.id, "reader": input.subject.id}'}}
default: none
onIndeterminate: error
`, `
id: advisory-check
version: 2
scope: {kind: api-access}
inputSchema: {type: object}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - {id: one, when: 'has(input.x) && input.x == 1', then: {outcome: ALLOW}}
default: {outcome: DENY, reason: Nothing allows this}
onIndeterminate: fail-closed
mode: advisory
`, `
id: shadow-check
version: 2
scope: {kind: api-access}
inputSchema: {type: object}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - {id: one, when: 'has(input.x) && input.x == 1', then: {outcome: ALLOW}}
default: {outcome: DENY, reason: Nothing allows this}
onIndeterminate: fail-closed
mode: shadow
`}

// opaRequest is one call that reached Verdict, as the recording proxy saw it.
type opaRequest struct {
	Method, Path, Query string
	Headers             map[string]string // every header but Authorization, whose presence is kept
	Body                string
	Status              int
	Response            string
}

// opaRecorder sits in front of Verdict and records every call. It forwards
// the call unchanged, so the answer is Verdict's own.
type opaRecorder struct {
	proxy *httputil.ReverseProxy
	mu    sync.Mutex
	calls []opaRequest
}

func (r *opaRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	req.Body = io.NopCloser(bytes.NewReader(body))
	headers := map[string]string{}
	for k, v := range req.Header {
		if strings.EqualFold(k, "Authorization") {
			headers[k] = "(present)"
		} else {
			headers[k] = strings.Join(v, ", ")
		}
	}
	cw := &opaCapture{ResponseWriter: w, status: http.StatusOK}
	r.proxy.ServeHTTP(cw, req)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, opaRequest{Method: req.Method, Path: req.URL.Path, Query: req.URL.RawQuery,
		Headers: headers, Body: string(body), Status: cw.status, Response: cw.body.String()})
}

// take returns the calls recorded since the last take.
func (r *opaRecorder) take() []opaRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.calls
	r.calls = nil
	return out
}

type opaCapture struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (c *opaCapture) WriteHeader(code int) {
	c.status = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *opaCapture) Write(p []byte) (int, error) {
	c.body.Write(p)
	return c.ResponseWriter.Write(p)
}

// startOPAEndpoint starts Verdict in this process with the OPA adapter on, a
// bundle of the policies above, and the API key as the only bearer token. It
// returns the URL the clients call, which is the recording proxy's.
func startOPAEndpoint(t *testing.T) (string, *opaRecorder) {
	t.Helper()
	cfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "DASTUR_VERDICT_SYNC_INTERVAL=1h",
		"DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
		"DASTUR_VERDICT_DECISION_LOG_SINK=discard",
		"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=acct/decision=account-access, doc/allow=document-access, profile/view=profile-view, adv/check=advisory-check, shd/check=shadow-check",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + opaClientsKey,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var policies []map[string]any
	for i, y := range opaPolicies {
		doc, err := core.ParseDocument(fmt.Sprintf("opa-policy-%d.yaml", i), []byte(y))
		if err != nil {
			t.Fatal(err)
		}
		policies = append(policies, doc)
	}
	raw, _, err := bundle.Build("conformance", policies)
	if err != nil {
		t.Fatal(err)
	}
	src := &verdict.MemorySource{}
	src.Set(raw)
	rt, err := verdict.New(cfg, verdict.Options{Source: src, Log: io.Discard, Evaluators: conformance.Evaluators()})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rt.Shutdown(ctx)
	})
	if result, err := rt.SyncOnce(context.Background()); err != nil || result != "updated" {
		t.Fatalf("loading the bundle: %s %v", result, err)
	}
	target, err := url.Parse("http://" + rt.Addr(verdict.InterfaceHTTP))
	if err != nil {
		t.Fatal(err)
	}
	rec := &opaRecorder{proxy: httputil.NewSingleHostReverseProxy(target)}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: rec}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String(), rec
}

// opaCase is one call. Op is what each driver maps to its library:
// check (a boolean), evaluate (any result), evaluateDefault (the path with no
// name), evaluateBatch (Input is the map of inputs) and get (GET, no input).
// Auth is good, bad or none.
type opaCase struct {
	Name  string `json:"name"`
	Op    string `json:"op"`
	Path  string `json:"path"`
	Input any    `json:"input"`
	Auth  string `json:"auth"`
}

// opaOutcome is what a driver reports for one case.
type opaOutcome struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"` // value, undefined or error
	Value   any    `json:"value"`
	Error   string `json:"error"`
}

// opaExpect is what the case must give: the library's outcome, and the answer
// Verdict gave on the wire (status and code of the error envelope).
type opaExpect struct {
	outcome string
	value   any
	status  int
	code    string
}

func opaIn(subject map[string]any, resourceOwner, action string) map[string]any {
	return map[string]any{
		"subject":  subject,
		"resource": map[string]any{"type": "account", "id": "123", "properties": map[string]any{"owner": resourceOwner}},
		"action":   map[string]any{"name": action},
	}
}

var (
	opaUser = map[string]any{"type": "user", "id": "alice"}
	opaBob  = map[string]any{"type": "user", "id": "bob"}
)

// opaCases is the table: the calls each library makes, with what Verdict
// must answer. The last three are calls the OPA Data API has that Verdict
// does not serve, so the table says what happens today.
var opaCases = []struct {
	c    opaCase
	want opaExpect
}{
	{opaCase{Name: "allow: boolean true", Op: "check", Path: "doc/allow", Input: opaIn(opaUser, "alice", "read"), Auth: "good"},
		opaExpect{outcome: "value", value: true, status: 200}},
	{opaCase{Name: "deny: boolean false", Op: "check", Path: "doc/allow", Input: opaIn(map[string]any{"type": "service", "id": "svc"}, "alice", "read"), Auth: "good"},
		opaExpect{outcome: "value", value: false, status: 200}},
	{opaCase{Name: "string result", Op: "evaluate", Path: "acct/decision", Input: opaIn(opaUser, "alice", "can_read"), Auth: "good"},
		opaExpect{outcome: "value", value: "PERMIT", status: 200}},
	{opaCase{Name: "object result", Op: "evaluate", Path: "profile/view", Input: opaIn(opaUser, "alice", "read"), Auth: "good"},
		opaExpect{outcome: "value", value: map[string]any{"owner": "123", "reader": "alice"}, status: 200}},
	{opaCase{Name: "undefined: no rule applies", Op: "evaluate", Path: "doc/allow", Input: opaIn(opaUser, "alice", "write"), Auth: "good"},
		opaExpect{outcome: "undefined", status: 200}},
	{opaCase{Name: "advisory answer with advice (x=2)", Op: "check", Path: "adv/check", Input: map[string]any{"x": 2}, Auth: "good"},
		opaExpect{outcome: "value", value: true, status: 200}},
	{opaCase{Name: "advisory answer with advice (x=1)", Op: "check", Path: "adv/check", Input: map[string]any{"x": 1}, Auth: "good"},
		opaExpect{outcome: "value", value: true, status: 200}},
	{opaCase{Name: "shadow-only policy", Op: "check", Path: "shd/check", Input: map[string]any{"x": 1}, Auth: "good"},
		opaExpect{outcome: "value", value: false, status: 200}},
	{opaCase{Name: "INDETERMINATE: error envelope 500", Op: "evaluate", Path: "doc/allow", Input: map[string]any{
		"subject": map[string]any{}, "resource": map[string]any{}, "action": map[string]any{"name": "read"}}, Auth: "good"},
		opaExpect{outcome: "error", status: 500, code: "internal_error"}},
	{opaCase{Name: "ESCALATE: error envelope 503", Op: "evaluate", Path: "acct/decision", Input: opaIn(opaBob, "alice", "break"), Auth: "good"},
		opaExpect{outcome: "error", status: 503, code: "unavailable"}},
	{opaCase{Name: "unknown path: 404", Op: "evaluate", Path: "nope/missing", Input: opaIn(opaUser, "alice", "read"), Auth: "good"},
		opaExpect{outcome: "error", status: 404, code: "not_found"}},
	{opaCase{Name: "bearer token refused", Op: "check", Path: "doc/allow", Input: opaIn(opaUser, "alice", "read"), Auth: "bad"},
		opaExpect{outcome: "error", status: 401, code: "unauthorized"}},
	{opaCase{Name: "no token refused", Op: "check", Path: "doc/allow", Input: opaIn(opaUser, "alice", "read"), Auth: "none"},
		opaExpect{outcome: "error", status: 401, code: "unauthorized"}},
	{opaCase{Name: "not served: default path POST /v1/data", Op: "evaluateDefault", Input: map[string]any{"x": 1}, Auth: "good"},
		opaExpect{outcome: "error", status: 404, code: "NOT_FOUND"}},
	{opaCase{Name: "not served: batch POST /v1/batch/data", Op: "evaluateBatch", Path: "doc/allow",
		Input: map[string]any{"one": opaIn(opaUser, "alice", "read")}, Auth: "good"},
		opaExpect{outcome: "error", status: 404, code: "NOT_FOUND"}},
	{opaCase{Name: "not served: GET /v1/data/{path}", Op: "get", Path: "doc/allow", Auth: "good"},
		opaExpect{outcome: "error", status: 405, code: "METHOD_NOT_ALLOWED"}},
}

// opaDriverInput is what the driver reads on stdin.
type opaDriverInput struct {
	URL    string    `json:"url"`
	Key    string    `json:"key"`
	BadKey string    `json:"badKey"`
	Cases  []opaCase `json:"cases"`
}

func TestOPAClients(t *testing.T) {
	if os.Getenv("DASTUR_TEST_OPA_CLIENTS") != "1" {
		t.Skip("set DASTUR_TEST_OPA_CLIENTS=1 to run OPA's client libraries against Verdict (needs node, npm, java, javac and mvn)")
	}
	endpoint, rec := startOPAEndpoint(t)
	var cases []opaCase
	for _, tc := range opaCases {
		cases = append(cases, tc.c)
	}
	input := opaDriverInput{URL: endpoint, Key: opaClientsKey, BadKey: opaClientsBad, Cases: cases}
	for _, lib := range opaClientLibs {
		t.Run(lib.name, func(t *testing.T) {
			for _, p := range lib.needs {
				if _, err := exec.LookPath(p); err != nil {
					t.Fatalf("%s must be installed when DASTUR_TEST_OPA_CLIENTS=1: %v", p, err)
				}
			}
			for _, c := range lib.setup {
				runOPAClientCmd(t, lib.dir, c, nil)
			}
			for _, v := range lib.variants {
				t.Run(v.name, func(t *testing.T) {
					rec.take()
					outcomes := runOPAClientCmd(t, lib.dir, v.run, input)
					calls := rec.take()
					checkOPAClient(t, outcomes, calls, v)
				})
			}
		})
	}
}

// runOPAClientCmd runs a command in dir (under e2e/) and returns the driver's
// outcomes when stdin is given.
func runOPAClientCmd(t *testing.T, dir string, argv []string, stdin any) []opaOutcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	if stdin != nil {
		body, _ := json.Marshal(stdin)
		cmd.Stdin = bytes.NewReader(body)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s in %s: %v\n%s", strings.Join(argv, " "), dir, err, out.String())
	}
	if stdin == nil {
		return nil
	}
	var outcomes []opaOutcome
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var o opaOutcome
		if err := json.Unmarshal([]byte(line), &o); err != nil {
			t.Fatalf("the driver wrote a line that is not JSON: %q", line)
		}
		outcomes = append(outcomes, o)
	}
	return outcomes
}

// checkOPAClient compares each case's outcome and the wire answer with the
// table. The driver and the proxy both see the calls in the order they were
// made, so the calls of each case follow those of the case before it. The
// wire answer checked is the last call of the case, the one the library
// reports, and every call is logged.
func checkOPAClient(t *testing.T, outcomes []opaOutcome, calls []opaRequest, v opaVariant) {
	t.Helper()
	if len(outcomes) != len(opaCases) {
		t.Fatalf("the driver reported %d outcomes for %d cases", len(outcomes), len(opaCases))
	}
	next := 0
	for i, tc := range opaCases {
		want := tc.want
		if v.expect != nil {
			want = v.expect(tc.c, want)
		}
		n := 1
		if v.calls != nil {
			n = v.calls(tc.c)
		}
		var mine []opaRequest
		if next+n <= len(calls) {
			mine = calls[next : next+n]
		}
		next += n
		o := outcomes[i]
		if o.Name != tc.c.Name {
			t.Fatalf("outcome %d is %q, want %q", i, o.Name, tc.c.Name)
		}
		t.Run(tc.c.Name, func(t *testing.T) {
			if len(mine) == 0 {
				t.Errorf("no call reached Verdict for this case")
			}
			for _, c := range mine {
				t.Logf("wire: %s %s?%s status=%d headers=%v body=%s response=%s", c.Method, c.Path, c.Query, c.Status, c.Headers, c.Body, c.Response)
			}
			if len(mine) > 0 {
				last := mine[len(mine)-1]
				if want.status != 0 && last.Status != want.status {
					t.Errorf("wire status %d, want %d", last.Status, want.status)
				}
				if want.code != "" && !strings.Contains(last.Response, "\"code\":\""+want.code+"\"") {
					t.Errorf("wire answer %s has no code %q", last.Response, want.code)
				}
			}
			t.Logf("library: outcome=%s value=%v error=%q", o.Outcome, o.Value, o.Error)
			if o.Outcome != want.outcome {
				t.Errorf("library outcome %q, want %q (error %q)", o.Outcome, want.outcome, o.Error)
			}
			if want.outcome == "value" && !reflect.DeepEqual(o.Value, want.value) {
				t.Errorf("library value %#v, want %#v", o.Value, want.value)
			}
		})
	}
	if next != len(calls) {
		t.Errorf("%d calls reached Verdict, the cases account for %d", len(calls), next)
	}
}
