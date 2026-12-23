package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bassemZohdy/dastur/cli"
	"github.com/bassemZohdy/dastur/config"
	studio "github.com/bassemZohdy/dastur/studio-api"
	"github.com/bassemZohdy/dastur/studioclient"
)

// expectedTools is the whole list of tools of ADR-050. A new tool must be added
// here on purpose, so that one cannot slip in unnoticed.
var expectedTools = []string{"check_policy", "get_policy", "list_policies", "policy_format", "run_tests", "save_draft"}

// rig is an in-process Studio behind a wrapper that can answer a request
// itself (to inject a failure) and records the requests it receives.
type rig struct {
	url    string
	mu     sync.Mutex
	hook   func(w http.ResponseWriter, r *http.Request) bool
	reqs   []string
	bodies map[string]string // the last body of each POST, by path
}

func newRig(t *testing.T) *rig {
	t.Helper()
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"DASTUR_STUDIO_REGISTRY_STORE=memory", "DASTUR_STUDIO_AUTH_TOKEN=" + token, "DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	handler := rt.Handler()
	rg := &rig{bodies: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Method == http.MethodPost {
			body, _ = io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		rg.mu.Lock()
		rg.reqs = append(rg.reqs, r.Method+" "+r.URL.RequestURI())
		if r.Method == http.MethodPost {
			rg.bodies[r.URL.Path] = string(body)
		}
		hook := rg.hook
		rg.mu.Unlock()
		if hook != nil && hook(w, r) {
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	rg.url = srv.URL
	return rg
}

func (rg *rig) setHook(h func(http.ResponseWriter, *http.Request) bool) {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	rg.hook = h
}

// lastBody is the body of the last POST to path.
func (rg *rig) lastBody(path string) string {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return rg.bodies[path]
}

func (rg *rig) requests() []string {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return slices.Clone(rg.reqs)
}

// client calls Studio directly, as another person would, with the same token.
func (rg *rig) client() *studioclient.Client {
	return &studioclient.Client{Base: rg.url, Token: token, HTTP: http.DefaultClient}
}

// syncBuffer is a buffer that the server goroutine and the test can share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// mcpProc is one dastur mcp process, served over pipes, with an SDK client on
// the other end.
type mcpProc struct {
	session *mcp.ClientSession
	done    chan int
	stderr  *syncBuffer
	// seen is every text the tools answered with, for the token check.
	seen []string
}

func lookup(env map[string]string) func(string) string {
	return func(k string) string { return env[k] }
}

// startMCP serves dastur mcp with env and connects the SDK client to it.
func startMCP(t *testing.T, env map[string]string) *mcpProc {
	t.Helper()
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	p := &mcpProc{done: make(chan int, 1), stderr: &syncBuffer{}}
	go func() {
		code := cli.RunWithStdin(serverIn, []string{"mcp", "--studio", env[cli.EnvStudioURL]}, serverOut, p.stderr, lookup(env))
		serverOut.Close()
		p.done <- code
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "dastur-test", Version: "0"}, nil)
	session, err := client.Connect(callCtx(t), &mcp.IOTransport{Reader: clientIn, Writer: clientOut}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	p.session = session
	return p
}

// finish ends the session and checks that dastur mcp exited with code 0 once
// its standard input closed.
func (p *mcpProc) finish(t *testing.T) {
	t.Helper()
	p.session.Close()
	select {
	case code := <-p.done:
		if code != cli.ExitOK {
			t.Errorf("dastur mcp exit code %d, want 0; stderr: %s", code, p.stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("dastur mcp did not exit after its standard input closed")
	}
	if strings.Contains(p.stderr.String(), token) {
		t.Errorf("the token appears in stderr")
	}
}

func callCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// answer is what a tool returned: the JSON object, or the text of a tool error.
type answer struct {
	ok  map[string]any
	err string
}

func resultText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// call runs a tool and fails the test on a protocol error, which a tool error
// is not.
func (p *mcpProc) call(t *testing.T, name string, args map[string]any) answer {
	t.Helper()
	res, err := p.session.CallTool(callCtx(t), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	text := resultText(res)
	p.seen = append(p.seen, text)
	if res.IsError {
		return answer{err: text}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatalf("%s: the answer is not a JSON object: %v\n%s", name, err, text)
	}
	return answer{ok: m}
}

// mustOK fails the test unless the tool answered, and returns the object.
func mustOK(t *testing.T, a answer) map[string]any {
	t.Helper()
	if a.ok == nil {
		t.Fatalf("tool error: %s", a.err)
	}
	return a.ok
}

// mustErr fails the test unless the tool answered with an error containing want.
func mustErr(t *testing.T, a answer, want string) {
	t.Helper()
	if a.ok != nil {
		t.Fatalf("want a tool error containing %q, got answer %v", want, a.ok)
	}
	if !strings.Contains(a.err, want) {
		t.Fatalf("tool error %q does not contain %q", a.err, want)
	}
}

// assertNoSecret fails if one of the secrets shows in anything the tools
// answered or in stderr.
func (p *mcpProc) assertNoSecret(t *testing.T, secrets ...string) {
	t.Helper()
	texts := append(slices.Clone(p.seen), p.stderr.String())
	for _, secret := range secrets {
		for _, text := range texts {
			if strings.Contains(text, secret) {
				t.Fatalf("a secret appears in the output: %s", text)
			}
		}
	}
}

// errorBody decodes the JSON object of a tool error.
func errorBody(t *testing.T, a answer) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(a.err), &m); err != nil {
		t.Fatalf("a tool error is not a JSON object: %v\n%s", err, a.err)
	}
	return m
}

// versionCount asks Studio directly how many versions a policy has.
func versionCount(t *testing.T, rg *rig, id string) int {
	t.Helper()
	var list struct {
		Versions []any `json:"versions"`
	}
	if _, err := rg.client().Call(http.MethodGet, "/v1/policies/"+id+"/versions", nil, &list); err != nil {
		t.Fatal(err)
	}
	return len(list.Versions)
}

// formatExample reads the example policy and its test cases from policy_format.
func formatExample(t *testing.T, p *mcpProc) (map[string]any, map[string]any) {
	t.Helper()
	ex := mustOK(t, p.call(t, "policy_format", nil))["example"].(map[string]any)
	return ex["policy"].(map[string]any), ex["tests"].(map[string]any)
}

func mcpEnv(rg *rig) map[string]string {
	return map[string]string{cli.EnvStudioURL: rg.url, cli.EnvStudioToken: token}
}

// writeToken writes a token file as an editor would, with a line ending.
func writeToken(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// policyDocument returns a copy of the example with the given description.
func policyDocument(t *testing.T, p *mcpProc, description string) map[string]any {
	t.Helper()
	doc, _ := formatExample(t, p)
	if description != "" {
		doc["description"] = description
	}
	return doc
}

func TestMCPServesExactlySixToolsWithHints(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	res, err := p.session.ListTools(callCtx(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	byName := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		byName[tool.Name] = tool
	}
	slices.Sort(names)
	if !slices.Equal(names, expectedTools) {
		t.Fatalf("tools = %v, want %v", names, expectedTools)
	}
	for _, name := range expectedTools {
		ann := byName[name].Annotations
		if ann == nil {
			t.Fatalf("%s has no annotations", name)
		}
		if name == "save_draft" {
			if ann.ReadOnlyHint || ann.DestructiveHint == nil || !*ann.DestructiveHint {
				t.Errorf("save_draft must not be read-only and must be destructive: %+v", ann)
			}
			continue
		}
		if !ann.ReadOnlyHint {
			t.Errorf("%s must be read-only", name)
		}
	}
	instructions := p.session.InitializeResult().Instructions
	if !strings.Contains(instructions, "policy_format") || !strings.Contains(instructions, "publish") {
		t.Errorf("instructions do not say how to work: %q", instructions)
	}
	p.finish(t)
}

func TestMCPFromNothingToATestedDraft(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	doc, tests := formatExample(t, p)

	check := mustOK(t, p.call(t, "check_policy", map[string]any{
		"document": doc,
		"inputs":   []any{map[string]any{"hourUtc": 23}, map[string]any{"hourUtc": 12}},
	}))
	decisions := check["decisions"].([]any)
	if len(decisions) != 2 {
		t.Fatalf("decisions = %v", decisions)
	}
	if st := decisions[0].(map[string]any)["output"].(map[string]any)["status"]; st != "FIRED" {
		t.Errorf("hour 23 status = %v, want FIRED", st)
	}
	if st := decisions[1].(map[string]any)["output"].(map[string]any)["status"]; st != "NOT_APPLICABLE" {
		t.Errorf("hour 12 status = %v, want NOT_APPLICABLE", st)
	}

	saved := mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests}))
	if saved["revision"] != float64(1) || saved["testsSaved"] != true {
		t.Fatalf("save_draft = %v", saved)
	}
	if !strings.Contains(saved["note"].(string), "publishes it in Studio") {
		t.Errorf("the answer does not say that a person publishes: %v", saved["note"])
	}

	report := mustOK(t, p.call(t, "run_tests", map[string]any{"id": "maintenance-window"}))
	if report["passed"] != true || report["total"] != float64(3) {
		t.Errorf("run_tests = %v", report)
	}
	if _, ok := report["coverage"]; !ok {
		t.Errorf("run_tests has no coverage: %v", report)
	}

	// Every tool has been used by now; none of them published.
	listed := mustOK(t, p.call(t, "list_policies", map[string]any{"q": "maintenance"}))
	if n := len(listed["policies"].([]any)); n != 1 {
		t.Fatalf("list_policies found %d policies, want 1", n)
	}
	mustOK(t, p.call(t, "get_policy", map[string]any{"id": "maintenance-window"}))
	if n := versionCount(t, rg, "maintenance-window"); n != 0 {
		t.Fatalf("a tool published a version: %d versions exist", n)
	}
	p.assertNoSecret(t, token)
	p.finish(t)
}

func TestMCPUpdatesAPublishedPolicyByRevision(t *testing.T) {
	rg := newRig(t)
	env := mcpEnv(rg)
	dir := t.TempDir()
	policy := write(t, dir, "window.yaml", example(t, "valid/single-rule-no-default.yaml"))
	write(t, dir, "window.tests.yaml", tests)
	if code, out, errOut := run(t, env, "publish", policy); code != cli.ExitOK {
		t.Fatalf("publish: %d %s %s", code, out, errOut)
	}

	if n := versionCount(t, rg, "maintenance-window"); n != 1 {
		t.Fatalf("the published policy has %d versions, want 1", n)
	}
	p := startMCP(t, env)
	got := mustOK(t, p.call(t, "get_policy", map[string]any{"id": "maintenance-window"}))
	if got["revisionToSave"] != float64(0) {
		t.Fatalf("a published policy with no draft needs revision 0, got %v", got["revisionToSave"])
	}
	ver := mustOK(t, p.call(t, "get_policy", map[string]any{"id": "maintenance-window", "version": 1}))
	if ver["version"].(map[string]any)["version"] != float64(1) || len(ver["tests"].(map[string]any)["tests"].([]any)) != 3 {
		t.Fatalf("get_policy of version 1 = %v", ver)
	}
	doc := policyDocument(t, p, "changed by the assistant")

	first := mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "revision": 0}))
	changes := first["changes"].([]any)
	if first["revision"] != float64(1) || len(changes) != 1 || changes[0].(map[string]any)["path"] != "/description" {
		t.Fatalf("the only change must be the description: %v", first)
	}
	// A second save by the same process needs no replace: it is its own draft.
	second := mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "revision": 1}))
	if second["revision"] != float64(2) || second["replaced"] != false {
		t.Fatalf("second save = %v", second)
	}
	// A revision that is stale is passed on as Studio's conflict.
	conflict := errorBody(t, p.call(t, "save_draft", map[string]any{"document": doc, "revision": 1}))
	if conflict["code"] != "CONFLICT" || conflict["status"] != float64(409) {
		t.Fatalf("a stale revision must be Studio's conflict: %v", conflict)
	}
	// A missing revision is refused before anything is sent.
	before := len(rg.requests())
	mustErr(t, p.call(t, "save_draft", map[string]any{"document": doc}), "pass revision")
	// Reads may come first (the stored draft is looked at); no write may.
	for _, req := range rg.requests()[before:] {
		if !strings.HasPrefix(req, "GET ") {
			t.Fatalf("a refused save wrote to Studio: %s", req)
		}
	}
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "revision": 2}))
	p.finish(t)
}

func TestMCPRefusesADraftThisSessionDidNotSave(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	other := policyDocument(t, p, "saved by somebody else")
	if _, err := rg.client().Call(http.MethodPost, "/v1/policies", map[string]any{"document": other}, nil); err != nil {
		t.Fatal(err)
	}

	got := mustOK(t, p.call(t, "get_policy", map[string]any{"id": "maintenance-window"}))
	if got["revisionToSave"] != float64(1) {
		t.Fatalf("revision to save = %v, want 1", got["revisionToSave"])
	}
	mine := policyDocument(t, p, "")
	refused := p.call(t, "save_draft", map[string]any{"document": mine, "revision": 1})
	mustErr(t, refused, "not saved by this session")
	if !strings.Contains(refused.err, "description") || !strings.Contains(refused.err, "replace true") {
		t.Fatalf("the refusal does not list the change: %s", refused.err)
	}
	var draft struct {
		Document map[string]any `json:"document"`
	}
	if _, err := rg.client().Call(http.MethodGet, "/v1/policies/maintenance-window/draft", nil, &draft); err != nil {
		t.Fatal(err)
	}
	if draft.Document["description"] != "saved by somebody else" {
		t.Fatalf("the refused save changed the draft: %v", draft.Document)
	}

	replaced := mustOK(t, p.call(t, "save_draft", map[string]any{"document": mine, "revision": 1, "replace": true}))
	if replaced["replaced"] != true || replaced["revision"] != float64(2) {
		t.Fatalf("replace = %v", replaced)
	}
	p.finish(t)
}

func TestMCPAnswersInvalidDocumentsAsFindings(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	bad := map[string]any{"id": "broken-draft"}

	check := mustOK(t, p.call(t, "check_policy", map[string]any{"document": bad, "inputs": []any{map[string]any{"hourUtc": 1}}}))
	if check["valid"] != false || len(check["issues"].([]any)) == 0 || len(check["decisions"].([]any)) != 0 {
		t.Fatalf("an invalid document must answer with its findings and no decisions: %v", check)
	}

	// A draft may be incomplete: Studio keeps it with its findings, and nothing is live.
	saved := mustOK(t, p.call(t, "save_draft", map[string]any{"document": bad}))
	validation := saved["validation"].(map[string]any)
	if saved["revision"] != float64(1) || validation["valid"] != false {
		t.Fatalf("save_draft of an incomplete document = %v", saved)
	}
	mustErr(t, p.call(t, "run_tests", map[string]any{"id": "broken-draft"}), "the draft has")
	p.finish(t)
}

func TestMCPCheckInputsFireAndLimit(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	doc, _ := formatExample(t, p)

	// No inputs: the document is checked and nothing is evaluated.
	none := mustOK(t, p.call(t, "check_policy", map[string]any{"document": doc}))
	if none["valid"] != true || len(none["decisions"].([]any)) != 0 {
		t.Fatalf("no inputs = %v", none)
	}

	var many []any
	for i := 0; i < 21; i++ {
		many = append(many, map[string]any{"hourUtc": i})
	}
	mustErr(t, p.call(t, "check_policy", map[string]any{"document": doc, "inputs": many}), "at most 20")
	p.finish(t)
}

func TestMCPRefusesBadIDsBeforeAnyRequest(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	for _, id := range []string{"..", "../x", "A b", "", "Upper"} {
		before := len(rg.requests())
		mustErr(t, p.call(t, "get_policy", map[string]any{"id": id}), "not a policy id")
		mustErr(t, p.call(t, "run_tests", map[string]any{"id": id}), "not a policy id")
		bad := map[string]any{"id": id, "scope": map[string]any{"kind": "x"}}
		mustErr(t, p.call(t, "save_draft", map[string]any{"document": bad}), "not a policy id")
		if got := rg.requests()[before:]; len(got) != 0 {
			t.Fatalf("id %q reached Studio: %v", id, got)
		}
	}
	mustErr(t, p.call(t, "get_policy", map[string]any{"id": "maintenance-window", "version": 0}), "version must be 1 or more")
	p.finish(t)
}

func TestMCPRefusesUnknownArguments(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	res, err := p.session.CallTool(callCtx(t), &mcp.CallToolParams{Name: "get_policy", Arguments: map[string]any{"id": "maintenance-window", "publish": true}})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("an unknown argument was accepted: %v", res)
	}
	p.finish(t)
}

func TestMCPPassesStudioErrorsOn(t *testing.T) {
	rg := newRig(t)
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	wrong := "a-wrong-token-0123456789abcdef"
	writeToken(t, tokenFile, wrong)
	p := startMCP(t, map[string]string{cli.EnvStudioURL: rg.url, cli.EnvStudioTokenFile: tokenFile})
	denied := errorBody(t, p.call(t, "list_policies", nil))
	if denied["status"] != float64(401) || denied["code"] != "UNAUTHENTICATED" {
		t.Fatalf("a wrong token must answer 401 UNAUTHENTICATED: %v", denied)
	}
	p.assertNoSecret(t, token, wrong)
	p.finish(t)

	// A token that may not write: the write is refused as a tool error.
	rg2 := newRig(t)
	rg2.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet && (r.URL.Path == "/v1/policies" || strings.HasSuffix(r.URL.Path, "/draft")) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":{"code":"FORBIDDEN","message":"this token may not write"}}`)
			return true
		}
		return false
	})
	p2 := startMCP(t, mcpEnv(rg2))
	forbidden := errorBody(t, p2.call(t, "save_draft", map[string]any{"document": policyDocument(t, p2, "")}))
	if forbidden["status"] != float64(403) || forbidden["code"] != "FORBIDDEN" {
		t.Fatalf("a refused write must answer 403 FORBIDDEN: %v", forbidden)
	}
	p2.assertNoSecret(t, token)
	p2.finish(t)
}

func TestMCPReportsAPartialSave(t *testing.T) {
	rg := newRig(t)
	var failed atomic.Bool
	rg.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/tests") && failed.CompareAndSwap(false, true) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":{"code":"INTERNAL","message":"the store is down"}}`)
			return true
		}
		return false
	})
	p := startMCP(t, mcpEnv(rg))
	doc, tests := formatExample(t, p)
	partial := p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests})
	mustErr(t, partial, "saved as revision 1, but its test cases were not saved")

	got := mustOK(t, p.call(t, "get_policy", map[string]any{"id": "maintenance-window"}))
	if got["revisionToSave"] != float64(1) {
		t.Fatalf("the draft was not kept: %v", got)
	}
	// The retry is this process's own draft, so it needs no replace.
	retry := mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 1}))
	if retry["testsSaved"] != true || retry["revision"] != float64(2) {
		t.Fatalf("retry = %v", retry)
	}
	p.finish(t)
}

func TestMCPListsByNamespaceAsGiven(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	mustOK(t, p.call(t, "list_policies", nil))
	mustOK(t, p.call(t, "list_policies", map[string]any{"namespace": ""}))
	mustOK(t, p.call(t, "list_policies", map[string]any{"q": "window", "namespace": "ops"}))
	reqs := rg.requests()
	want := []string{"GET /v1/policies", "GET /v1/policies?namespace=", "GET /v1/policies?namespace=ops&q=window"}
	for _, w := range want {
		if !slices.Contains(reqs, w) {
			t.Errorf("request %q not sent; got %v", w, reqs)
		}
	}
	p.finish(t)
}

func TestMCPReadsTheTokenFileOnEveryCall(t *testing.T) {
	rg := newRig(t)
	tokenFile := filepath.Join(t.TempDir(), "token")
	writeToken(t, tokenFile, token)
	p := startMCP(t, map[string]string{cli.EnvStudioURL: rg.url, cli.EnvStudioTokenFile: tokenFile})
	mustOK(t, p.call(t, "list_policies", nil))

	writeToken(t, tokenFile, "rotated-out-0123456789abcdef")
	mustErr(t, p.call(t, "list_policies", nil), "401")

	writeToken(t, tokenFile, token)
	mustOK(t, p.call(t, "list_policies", nil))

	if err := os.Remove(tokenFile); err != nil {
		t.Fatal(err)
	}
	missing := p.call(t, "list_policies", nil)
	mustErr(t, missing, cli.EnvStudioTokenFile)
	if !strings.Contains(missing.err, tokenFile) {
		t.Errorf("the error does not name the file: %s", missing.err)
	}

	if err := os.WriteFile(tokenFile, []byte("\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustErr(t, p.call(t, "list_policies", nil), "is empty")
	p.assertNoSecret(t, token)
	p.finish(t)
}

func TestMCPRefusesBothTokenFormsAtStart(t *testing.T) {
	rg := newRig(t)
	tokenFile := filepath.Join(t.TempDir(), "token")
	writeToken(t, tokenFile, token)
	env := map[string]string{cli.EnvStudioURL: rg.url, cli.EnvStudioToken: token, cli.EnvStudioTokenFile: tokenFile}
	var out, errOut bytes.Buffer
	code := cli.RunWithStdin(strings.NewReader(""), []string{"mcp"}, &out, &errOut, lookup(env))
	if code != cli.ExitError || !strings.Contains(errOut.String(), "both set") {
		t.Fatalf("code %d, stderr %q", code, errOut.String())
	}
	if out.Len() != 0 {
		t.Fatalf("stdout must stay empty when refused: %q", out.String())
	}
	if strings.Contains(errOut.String(), token) {
		t.Fatal("the token appears in the error")
	}
}

func TestMCPNeedsAStudioURL(t *testing.T) {
	var out, errOut bytes.Buffer
	code := cli.RunWithStdin(strings.NewReader(""), []string{"mcp"}, &out, &errOut, lookup(map[string]string{cli.EnvStudioToken: token}))
	if code != cli.ExitError || !strings.Contains(errOut.String(), "no Studio") || out.Len() != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestMCPRejectsArguments(t *testing.T) {
	var out, errOut bytes.Buffer
	env := map[string]string{cli.EnvStudioURL: "http://127.0.0.1:1", cli.EnvStudioToken: token}
	code := cli.RunWithStdin(strings.NewReader(""), []string{"mcp", "extra"}, &out, &errOut, lookup(env))
	if code != cli.ExitError || out.Len() != 0 {
		t.Fatalf("code %d, stderr %q", code, errOut.String())
	}
}

// rawSession sends JSON lines to dastur mcp and reads its answers, to check
// the protocol without the SDK client.
type rawSession struct {
	in    io.WriteCloser
	lines *bufio.Scanner
	done  chan int
}

func startRaw(t *testing.T, env map[string]string) *rawSession {
	t.Helper()
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	done := make(chan int, 1)
	go func() {
		code := cli.RunWithStdin(serverIn, []string{"mcp"}, serverOut, io.Discard, lookup(env))
		serverOut.Close()
		done <- code
	}()
	sc := bufio.NewScanner(clientIn)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	return &rawSession{in: clientOut, lines: sc, done: done}
}

func (r *rawSession) send(t *testing.T, line string) {
	t.Helper()
	if _, err := fmt.Fprintln(r.in, line); err != nil {
		t.Fatal(err)
	}
}

// read returns the answer with the given id, decoded.
func (r *rawSession) read(t *testing.T, id float64) map[string]any {
	t.Helper()
	for r.lines.Scan() {
		var m map[string]any
		if err := json.Unmarshal(r.lines.Bytes(), &m); err != nil {
			t.Fatalf("stdout carries something that is not JSON: %q", r.lines.Text())
		}
		if m["id"] == id {
			return m
		}
	}
	t.Fatalf("no answer to id %v: %v", id, r.lines.Err())
	return nil
}

func TestMCPOldProtocolHandshake(t *testing.T) {
	rg := newRig(t)
	r := startRaw(t, mcpEnv(rg))
	r.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`)
	init := r.read(t, 1)
	if got := init["result"].(map[string]any)["protocolVersion"]; got != "2025-06-18" {
		t.Fatalf("negotiated %v, want 2025-06-18", got)
	}
	if caps := init["result"].(map[string]any)["capabilities"].(map[string]any); caps["logging"] != nil {
		t.Fatalf("the server announces logging: %v", caps)
	}
	r.send(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	r.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	list := r.read(t, 2)
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != len(expectedTools) {
		t.Fatalf("tools/list returned %d tools", len(tools))
	}
	r.in.Close()
	if code := <-r.done; code != cli.ExitOK {
		t.Fatalf("exit code %d, want 0 when standard input closes", code)
	}
}

func TestMCPCurrentProtocolRequests(t *testing.T) {
	rg := newRig(t)
	r := startRaw(t, mcpEnv(rg))
	meta := `{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"raw","version":"0"},"io.modelcontextprotocol/clientCapabilities":{}}`
	r.send(t, `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":`+meta+`}}`)
	disc := r.read(t, 1)
	versions := disc["result"].(map[string]any)["supportedVersions"].([]any)
	if !slices.Contains(versions, "2026-07-28") {
		t.Fatalf("server/discover does not offer 2026-07-28: %v", versions)
	}
	r.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"policy_format","arguments":{},"_meta":`+meta+`}}`)
	call := r.read(t, 2)
	if call["result"].(map[string]any)["isError"] == true {
		t.Fatalf("policy_format failed for 2026-07-28: %v", call)
	}
	r.in.Close()
	<-r.done
}

// TestOnlyTheCommandLinePullsInTheSDK checks that no library package depends on
// the MCP SDK (ADR-050), and that the command line does, so that the check
// cannot pass by looking at the wrong packages.
func TestOnlyTheCommandLinePullsInTheSDK(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	const sdk = "github.com/modelcontextprotocol/go-sdk"
	deps := func(pkgs ...string) string {
		t.Helper()
		cmd := exec.Command(goBin, append([]string{"list", "-deps", "-f", "{{.ImportPath}}"}, pkgs...)...)
		cmd.Dir = ".."
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list: %v\n%s", err, out)
		}
		return string(out)
	}
	library := deps("./verdict/...", "./studio-api/...", "./core/...", "./mirror/...", "./operator/...", "./embedded/...")
	if strings.Contains(library, sdk) {
		t.Errorf("a library package depends on the MCP SDK (ADR-050)")
	}
	if !strings.Contains(deps("./cli"), sdk) {
		t.Errorf("the command line does not reach the SDK: the check would pass for the wrong reason")
	}
}

// A person publishes the assistant's draft and then starts a draft of their own,
// which Studio numbers 1 again. The assistant must not overwrite it.
func TestMCPRefusesADraftStartedAfterAPublish(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	doc, tests := formatExample(t, p)
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests}))
	if _, err := rg.client().Call(http.MethodPost, "/v1/policies/maintenance-window/publish", map[string]any{"revision": 1, "comment": "a person"}, nil); err != nil {
		t.Fatal(err)
	}
	person := policyDocument(t, p, "written by a person")
	if _, err := rg.client().Call(http.MethodPut, "/v1/policies/maintenance-window/draft", map[string]any{"document": person, "revision": 0}, nil); err != nil {
		t.Fatal(err)
	}
	got := mustOK(t, p.call(t, "get_policy", map[string]any{"id": "maintenance-window"}))
	if got["revisionToSave"] != float64(1) {
		t.Fatalf("the person's draft should be revision 1, got %v", got["revisionToSave"])
	}
	mine := policyDocument(t, p, "")
	mustErr(t, p.call(t, "save_draft", map[string]any{"document": mine, "revision": 1}), "not saved by this session")
	var draft struct {
		Document map[string]any `json:"document"`
	}
	if _, err := rg.client().Call(http.MethodGet, "/v1/policies/maintenance-window/draft", nil, &draft); err != nil {
		t.Fatal(err)
	}
	if draft.Document["description"] != "written by a person" {
		t.Fatalf("the person's draft was overwritten: %v", draft.Document)
	}
	p.finish(t)
}

// The test cases of a draft can be edited without a new revision. A change
// the person made to them must not be overwritten silently.
func TestMCPRefusesTestCasesChangedByAPerson(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	doc, tests := formatExample(t, p)
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests}))
	personTests := map[string]any{"tests": []any{map[string]any{"name": "only mine", "input": map[string]any{"hourUtc": 5}, "expect": map[string]any{"status": "NOT_APPLICABLE"}}}}
	if _, err := rg.client().Call(http.MethodPut, "/v1/policies/maintenance-window/tests", personTests, nil); err != nil {
		t.Fatal(err)
	}
	refused := p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 1})
	mustErr(t, refused, "the stored test cases were not saved by this session")
	var stored struct {
		Tests []map[string]any `json:"tests"`
	}
	if _, err := rg.client().Call(http.MethodGet, "/v1/policies/maintenance-window/tests", nil, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Tests) != 1 || stored.Tests[0]["name"] != "only mine" {
		t.Fatalf("the refused save changed the test cases: %v", stored.Tests)
	}
	// Saving without tests leaves them alone, so nothing is refused.
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "revision": 1}))
	// The test cases of a draft this session saved can be replaced with replace.
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 2, "replace": true}))
	p.finish(t)
}

// Test cases that the assistant saved without tests have a base too: a change
// made by a person after that save is not overwritten.
func TestMCPRefusesTestCasesChangedAfterASaveWithoutTests(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	doc, tests := formatExample(t, p)
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc}))
	personTests := map[string]any{"tests": []any{map[string]any{"name": "a person's case", "input": map[string]any{"hourUtc": 7}, "expect": map[string]any{"status": "NOT_APPLICABLE"}}}}
	if _, err := rg.client().Call(http.MethodPut, "/v1/policies/maintenance-window/tests", personTests, nil); err != nil {
		t.Fatal(err)
	}
	mustErr(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 1}), "the stored test cases were not saved by this session")
	p.finish(t)
}

const bigDocument = `{"id":"big-numbers","scope":{"kind":"deployment"},"inputSchema":{"type":"object","required":["hourUtc"],"properties":{"hourUtc":{"type":"integer","minimum":0,"maximum":9007199254740993}}},"language":"cel@1","outcomeType":{"kind":"enum","values":["HOLD"]},"body":{"kind":"rule","id":"night-freeze","when":"input.hourUtc >= 22","then":{"outcome":"HOLD"}},"default":"none","onIndeterminate":"error","mode":"enforce"}`

// initRaw completes the protocol 2025-06-18 handshake on a raw session.
func initRaw(t *testing.T, r *rawSession) {
	t.Helper()
	r.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`)
	r.read(t, 1)
	r.send(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

// toolText is the text of a raw tools/call answer.
func toolText(t *testing.T, m map[string]any) string {
	t.Helper()
	res := m["result"].(map[string]any)
	content := res["content"].([]any)
	return content[0].(map[string]any)["text"].(string)
}

// A number above 2^53 is not changed on its way through the tools: it reaches
// Studio, and comes back from get_policy and check_policy as it was written.
func TestMCPKeepsLargeNumbersExact(t *testing.T) {
	rg := newRig(t)
	r := startRaw(t, mcpEnv(rg))
	initRaw(t, r)
	const big, rounded = "9007199254740993", "9007199254740992"
	tests := `{"tests":[{"name":"big input","input":{"hourUtc":` + big + `},"expect":{"status":"NOT_APPLICABLE"}}]}`
	r.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"save_draft","arguments":{"document":`+bigDocument+`,"tests":`+tests+`}}}`)
	saved := toolText(t, r.read(t, 2))
	if strings.Contains(saved, `"error"`) {
		t.Fatalf("save_draft failed: %s", saved)
	}
	if body := rg.lastBody("/v1/policies"); !strings.Contains(body, big) || strings.Contains(body, rounded) {
		t.Fatalf("the document reached Studio rounded: %s", body)
	}
	r.send(t, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_policy","arguments":{"id":"big-numbers"}}}`)
	got := toolText(t, r.read(t, 3))
	if !strings.Contains(got, big) || strings.Contains(got, rounded) {
		t.Fatalf("get_policy changed the numbers: %s", got)
	}
	r.send(t, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"check_policy","arguments":{"document":`+bigDocument+`,"inputs":[{"hourUtc":`+big+`}]}}}`)
	checked := toolText(t, r.read(t, 4))
	if strings.Contains(checked, `"error"`) {
		t.Fatalf("check_policy failed: %s", checked)
	}
	if body := rg.lastBody("/v1/test-run"); !strings.Contains(body, big) || strings.Contains(body, rounded) {
		t.Fatalf("the input reached Studio rounded: %s", body)
	}
	r.in.Close()
	<-r.done
}

// A number in what Studio answers to run_tests is passed on as Studio wrote it.
func TestMCPPassesLargeNumbersFromStudioUnchanged(t *testing.T) {
	rg := newRig(t)
	rg.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/tests/run") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"passed":false,"total":1,"failed":1,"results":[{"name":"big","passed":false,"failures":["x"],"output":{"status":"FIRED","trace":{"n":9007199254740993}}}],"coverage":{"rules":1,"covered":1,"uncovered":[]}}`)
			return true
		}
		return false
	})
	p := startMCP(t, mcpEnv(rg))
	res, err := p.session.CallTool(callCtx(t), &mcp.CallToolParams{Name: "run_tests", Arguments: map[string]any{"id": "big-numbers"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := resultText(res); !strings.Contains(text, "9007199254740993") {
		t.Fatalf("run_tests changed a number: %s", text)
	}
	p.finish(t)
}

// The base for the test cases moves only when this session saves them, or when
// it replaces a draft that is not its own. A save of the document alone keeps
// the cases this session last saw, so a change a person made to them is still
// refused later.
func TestMCPKeepsTheBaseAcrossASaveWithoutTests(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	doc, tests := formatExample(t, p)
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests}))
	personB := map[string]any{"tests": []any{map[string]any{"name": "person B", "input": map[string]any{"hourUtc": 7}, "expect": map[string]any{"status": "NOT_APPLICABLE"}}}}
	if _, err := rg.client().Call(http.MethodPut, "/v1/policies/maintenance-window/tests", personB, nil); err != nil {
		t.Fatal(err)
	}
	// The document alone is saved: allowed, and B stays as it is.
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "revision": 1}))
	// Saving cases the assistant never saw is refused, and B is still stored.
	refused := p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 2})
	mustErr(t, refused, "the stored test cases were not saved by this session")
	var stored struct {
		Tests []map[string]any `json:"tests"`
	}
	if _, err := rg.client().Call(http.MethodGet, "/v1/policies/maintenance-window/tests", nil, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Tests) != 1 || stored.Tests[0]["name"] != "person B" {
		t.Fatalf("the refused save changed the test cases: %v", stored.Tests)
	}
	p.finish(t)
}

// A draft of somebody else replaced without test cases leaves its cases unagreed:
// a save with test cases is refused until it is replaced with them.
func TestMCPRequiresReplaceForCasesAfterAReplaceWithoutTests(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	doc, tests := formatExample(t, p)
	other := policyDocument(t, p, "someone else's")
	if _, err := rg.client().Call(http.MethodPost, "/v1/policies", map[string]any{"document": other}, nil); err != nil {
		t.Fatal(err)
	}
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "revision": 1, "replace": true}))
	refused := p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 2})
	mustErr(t, refused, "the stored test cases were not saved by this session")
	var stored struct {
		Tests []map[string]any `json:"tests"`
	}
	if _, err := rg.client().Call(http.MethodGet, "/v1/policies/maintenance-window/tests", nil, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Tests) != 0 {
		t.Fatalf("the refused save wrote test cases: %v", stored.Tests)
	}
	mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 2, "replace": true}))
	p.finish(t)
}

// After a replace with test cases, a partial save is retried without a second
// replace: the cases read before the failed write are the base.
func TestMCPRetriesAPartialSaveAfterReplaceWithoutSecondReplace(t *testing.T) {
	rg := newRig(t)
	p := startMCP(t, mcpEnv(rg))
	doc, tests := formatExample(t, p)
	other := policyDocument(t, p, "someone else's")
	if _, err := rg.client().Call(http.MethodPost, "/v1/policies", map[string]any{"document": other}, nil); err != nil {
		t.Fatal(err)
	}
	var failed atomic.Bool
	rg.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/tests") && failed.CompareAndSwap(false, true) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":{"code":"INTERNAL","message":"the store is down"}}`)
			return true
		}
		return false
	})
	mustErr(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 1, "replace": true}), "saved as revision 2, but its test cases were not saved")
	retry := mustOK(t, p.call(t, "save_draft", map[string]any{"document": doc, "tests": tests, "revision": 2}))
	if retry["testsSaved"] != true || retry["revision"] != float64(3) {
		t.Fatalf("retry = %v", retry)
	}
	p.finish(t)
}
