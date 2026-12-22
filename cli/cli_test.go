package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/cli"
	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core/sign"
	"github.com/bassemZohdy/dastur/spec"
	studio "github.com/bassemZohdy/dastur/studio-api"
)

const token = "cli-test-token-0123456789abcdef"

func run(t *testing.T, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := cli.Run(args, &out, &errOut, func(k string) string { return env[k] })
	return code, out.String(), errOut.String()
}

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func example(t *testing.T, name string) string {
	t.Helper()
	raw, err := spec.Files.ReadFile("examples/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

const tests = `tests:
- name: night is frozen
  input: { hourUtc: 23 }
  expect: { status: FIRED, outcome: HOLD, rule: night-freeze }
- name: day is open
  input: { hourUtc: 12 }
  expect: { status: NOT_APPLICABLE }
- name: a bad hour holds
  input: { hourUtc: 99 }
  expect: { outcome: HOLD, onIndeterminateApplied: true }
`

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	good := write(t, dir, "good.yaml", example(t, "valid/single-rule-no-default.yaml"))
	bad := write(t, dir, "bad.yaml", example(t, "invalid/duplicate-rule-ids.yaml"))

	if code, out, _ := run(t, nil, "validate", good); code != cli.ExitOK || !strings.Contains(out, "good.yaml: valid") {
		t.Errorf("a valid file: %d %s", code, out)
	}
	code, out, _ := run(t, nil, "validate", good, bad)
	if code != cli.ExitFailed || !strings.Contains(out, "error DUPLICATE_RULE_ID") || !strings.Contains(out, "bad.yaml: invalid") || !strings.Contains(out, "good.yaml: valid") {
		t.Errorf("one invalid file fails the run and every file is reported: %d %s", code, out)
	}
	code, out, _ = run(t, nil, "validate", "--json", bad)
	var res struct {
		Valid bool
		Files []struct {
			Valid  bool
			Issues []struct{ Code, Path string }
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != cli.ExitFailed || res.Valid || len(res.Files) != 1 || res.Files[0].Issues[0].Code != "DUPLICATE_RULE_ID" {
		t.Errorf("json: %d %v %s", code, err, out)
	}
	for what, args := range map[string][]string{
		"no file":         {"validate"},
		"missing file":    {"validate", filepath.Join(dir, "nope.yaml")},
		"not a document":  {"validate", write(t, dir, "list.yaml", "- a\n")},
		"unknown command": {"frobnicate"},
		"unknown flag":    {"validate", "--frob", good},
		"no command":      {},
	} {
		if code, _, _ := run(t, nil, args...); code != cli.ExitError {
			t.Errorf("%s: exit %d, want %d", what, code, cli.ExitError)
		}
	}
	if code, out, _ := run(t, nil, "help"); code != cli.ExitOK || !strings.Contains(out, "Exit codes") {
		t.Errorf("help: %d", code)
	}
}

func TestTest(t *testing.T) {
	dir := t.TempDir()
	policy := write(t, dir, "window.yaml", example(t, "valid/single-rule-no-default.yaml"))

	// No test cases is not a failure: there is nothing to fail.
	if code, out, _ := run(t, nil, "test", policy); code != cli.ExitOK || !strings.Contains(out, "0 test cases") {
		t.Errorf("no cases: %d %s", code, out)
	}
	write(t, dir, "window.tests.yaml", tests)
	if code, out, _ := run(t, nil, "test", policy); code != cli.ExitOK || strings.Count(out, "PASS ") != 3 || !strings.Contains(out, "3 test cases, 0 failed") {
		t.Errorf("passing cases found beside the policy: %d %s", code, out)
	}
	failing := write(t, dir, "other.yaml", strings.Replace(tests, "outcome: HOLD, rule", "outcome: GO, rule", 1))
	code, out, _ := run(t, nil, "test", "--tests", failing, policy)
	if code != cli.ExitFailed || !strings.Contains(out, "FAIL night is frozen") || !strings.Contains(out, `outcome: expected "GO", got "HOLD"`) || !strings.Contains(out, "1 failed") {
		t.Errorf("a failing case: %d %s", code, out)
	}
	code, out, _ = run(t, nil, "test", "--json", "--tests", failing, policy)
	var res struct {
		Valid  bool
		Report struct {
			Passed bool
			Failed int
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != cli.ExitFailed || !res.Valid || res.Report.Passed || res.Report.Failed != 1 {
		t.Errorf("json: %d %v %s", code, err, out)
	}
	// An invalid policy fails before any case runs.
	bad := write(t, dir, "bad.yaml", example(t, "invalid/duplicate-rule-ids.yaml"))
	if code, out, _ := run(t, nil, "test", "--tests", failing, bad); code != cli.ExitFailed || !strings.Contains(out, "invalid") {
		t.Errorf("invalid policy: %d %s", code, out)
	}
	// A test file that is wrong is an error of the run, not a failing test.
	for what, content := range map[string]string{
		"unknown expectation": "tests:\n- name: x\n  input: {}\n  expect: { colour: red }\n",
		"duplicate names":     "tests:\n- {name: x, input: {}, expect: {status: FIRED}}\n- {name: x, input: {}, expect: {status: FIRED}}\n",
	} {
		if code, _, errOut := run(t, nil, "test", "--tests", write(t, dir, "broken.yaml", content), policy); code != cli.ExitError || errOut == "" {
			t.Errorf("%s: %d %s", what, code, errOut)
		}
	}
	if code, _, _ := run(t, nil, "test", "--tests", filepath.Join(dir, "nope.yaml"), policy); code != cli.ExitError {
		t.Errorf("a named test file that is missing: %d", code)
	}
}

// Three rules in a first-match rule set: a case that fires r1 never reaches
// r2 or r3.
const coverageSet = `id: coverage-set
scope: { kind: deployment }
inputSchema: { type: object, properties: { a: { type: integer } } }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  rules:
  - { id: r1, when: input.a == 1, then: { outcome: DENY } }
  - { id: r2, when: input.a == 2, then: { outcome: DENY } }
  - { id: r3, when: input.a == 3, then: { outcome: ALLOW } }
default: { outcome: ALLOW }
onIndeterminate: fail-closed
mode: enforce
`

// dastur test says which rules the saved cases reach, after the summary.
func TestTestReportsRuleCoverage(t *testing.T) {
	dir := t.TempDir()
	policy := write(t, dir, "set.yaml", coverageSet)

	// Only one rule is reached: the others are named.
	write(t, dir, "set.tests.yaml", "tests:\n- {name: one, input: {a: 1}, expect: {outcome: DENY}}\n")
	code, out, _ := run(t, nil, "test", policy)
	if code != cli.ExitOK || !strings.Contains(out, "1 test cases, 0 failed\nrules reached: 1 of 3; never fired: r2, r3\n") {
		t.Errorf("partial coverage: %d %s", code, out)
	}
	code, out, _ = run(t, nil, "test", "--json", policy)
	var res struct {
		Report struct {
			Coverage struct {
				Rules     int
				Covered   int
				Uncovered []string
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != cli.ExitOK || res.Report.Coverage.Rules != 3 || res.Report.Coverage.Covered != 1 || strings.Join(res.Report.Coverage.Uncovered, ",") != "r2,r3" {
		t.Errorf("json coverage: %d %v %s", code, err, out)
	}

	// Every rule reached: no list of names.
	write(t, dir, "set.tests.yaml", `tests:
- {name: one, input: {a: 1}, expect: {outcome: DENY}}
- {name: two, input: {a: 2}, expect: {outcome: DENY}}
- {name: three, input: {a: 3}, expect: {outcome: ALLOW}}
`)
	if code, out, _ := run(t, nil, "test", policy); code != cli.ExitOK || !strings.Contains(out, "rules reached: 3 of 3\n") || strings.Contains(out, "never fired") {
		t.Errorf("full coverage: %d %s", code, out)
	}

	// No cases: nothing to say about coverage.
	write(t, dir, "set.tests.yaml", "tests: []\n")
	if code, out, _ := run(t, nil, "test", policy); code != cli.ExitOK || strings.Contains(out, "rules reached") {
		t.Errorf("no cases: %d %s", code, out)
	}
}

func TestDiffFiles(t *testing.T) {
	dir := t.TempDir()
	doc := example(t, "valid/authorization-records-access.yaml")
	a := write(t, dir, "a.yaml", doc)
	if code, out, _ := run(t, nil, "diff", a, a); code != cli.ExitOK || out != "" {
		t.Errorf("no difference: %d %q", code, out)
	}
	// The same policy as JSON is the same policy.
	parsed, _ := spec.Decode("a.yaml", []byte(doc))
	asJSON, _ := json.Marshal(parsed)
	if code, out, _ := run(t, nil, "diff", a, write(t, dir, "a.json", string(asJSON))); code != cli.ExitOK {
		t.Errorf("format does not count: %d %s", code, out)
	}
	b := write(t, dir, "b.yaml", strings.Replace(doc, "onIndeterminate: fail-closed", "onIndeterminate: error", 1))
	code, out, _ := run(t, nil, "diff", a, b)
	if code != cli.ExitFailed || !strings.Contains(out, `~ /onIndeterminate: "fail-closed" -> "error"`) {
		t.Errorf("a change: %d %s", code, out)
	}
	code, out, _ = run(t, nil, "diff", "--json", a, b)
	var res struct{ Changes []struct{ Path, Op string } }
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != cli.ExitFailed || len(res.Changes) != 1 || res.Changes[0].Op != "changed" {
		t.Errorf("json: %d %v %s", code, err, out)
	}
	if code, _, _ := run(t, nil, "diff", a); code != cli.ExitError {
		t.Errorf("one argument: %d", code)
	}
	if code, _, errOut := run(t, nil, "diff", a, "studio:records-access@1"); code != cli.ExitError || !strings.Contains(errOut, cli.EnvStudioURL) {
		t.Errorf("studio reference without a Studio: %d %s", code, errOut)
	}
}

func TestPublish(t *testing.T) {
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"DASTUR_STUDIO_REGISTRY_STORE=memory", "DASTUR_STUDIO_AUTH_TOKEN=" + token, "DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()
	env := map[string]string{cli.EnvStudioURL: srv.URL, cli.EnvStudioToken: token}

	dir := t.TempDir()
	doc := example(t, "valid/single-rule-no-default.yaml")
	policy := write(t, dir, "window.yaml", doc)
	write(t, dir, "window.tests.yaml", tests)

	if code, _, errOut := run(t, nil, "publish", policy); code != cli.ExitError || !strings.Contains(errOut, cli.EnvStudioURL) {
		t.Errorf("no Studio: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, map[string]string{cli.EnvStudioURL: srv.URL, cli.EnvStudioToken: "wrong"}, "publish", policy); code != cli.ExitError || !strings.Contains(errOut, "UNAUTHENTICATED") {
		t.Errorf("wrong token: %d %s", code, errOut)
	}
	code, out, errOut := run(t, env, "publish", policy)
	if code != cli.ExitOK || !strings.Contains(out, "published maintenance-window version 1") {
		t.Fatalf("first publish: %d %s %s", code, out, errOut)
	}
	// Publishing the same file again changes nothing: safe to run on every CI build.
	if code, out, _ := run(t, env, "publish", "--studio", srv.URL+"/", policy); code != cli.ExitOK || !strings.Contains(out, "unchanged, maintenance-window is at version 1") {
		t.Errorf("unchanged: %d %s", code, out)
	}
	// What is in Studio is what is in the file.
	if code, out, errOut := run(t, env, "diff", policy, "studio:maintenance-window@1"); code != cli.ExitOK {
		t.Errorf("file against the published version: %d %s %s", code, out, errOut)
	}

	// A change that breaks a saved case fails locally and nothing is sent.
	changed := write(t, dir, "window.yaml", strings.Replace(doc, "input.hourUtc >= 22 || ", "", 1))
	code, out, _ = run(t, env, "publish", changed)
	if code != cli.ExitFailed || !strings.Contains(out, "FAIL night is frozen") {
		t.Fatalf("a failing case blocks the publish: %d %s", code, out)
	}
	if code, _, errOut := run(t, env, "diff", "studio:maintenance-window@draft", "studio:maintenance-window@1"); code != cli.ExitOK {
		t.Errorf("no draft may have been stored: %d %s", code, errOut)
	}
	// Studio holds the saved cases too: a draft saved another way is still refused there.
	if code, out, _ := run(t, env, "publish", "--tests", write(t, dir, "none.yaml", "tests: []\n"), changed); code != cli.ExitOK || !strings.Contains(out, "version 2") {
		t.Errorf("with the cases replaced the change goes through: %d %s", code, out)
	}
	code, out, _ = run(t, env, "diff", "studio:maintenance-window@1", "studio:maintenance-window@2")
	if code != cli.ExitFailed || !strings.Contains(out, "~ /body/when:") {
		t.Errorf("diff of two published versions: %d %s", code, out)
	}
	if code, _, errOut := run(t, env, "diff", "studio:maintenance-window@1", "studio:maintenance-window@9"); code != cli.ExitError || !strings.Contains(errOut, "NOT_FOUND") {
		t.Errorf("a version that does not exist: %d %s", code, errOut)
	}
	// An invalid file is never sent.
	bad := write(t, dir, "bad.yaml", example(t, "invalid/duplicate-rule-ids.yaml"))
	if code, out, _ := run(t, env, "publish", bad); code != cli.ExitFailed || !strings.Contains(out, "invalid") {
		t.Errorf("invalid policy: %d %s", code, out)
	}
}

// The stand-in answers of a saved case reach Studio: publish sends them, and
// a later sync of the same files finds nothing to change.
func TestPublishKeepsStandIns(t *testing.T) {
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"DASTUR_STUDIO_REGISTRY_STORE=memory", "DASTUR_STUDIO_AUTH_TOKEN=" + token, "DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()
	env := map[string]string{cli.EnvStudioURL: srv.URL, cli.EnvStudioToken: token}

	dir := t.TempDir()
	doc := example(t, "valid/guardrail-with-evaluator.yaml")
	parsed, err := spec.Decode("guard.yaml", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	id := parsed.(map[string]any)["id"].(string)
	policy := write(t, dir, "guard.yaml", doc)
	write(t, dir, "guard.tests.yaml", `tests:
- name: engine denies
  input: { tool: browser }
  standIns: { risk-check: { status: FIRED, outcome: DENY, reason: no } }
  expect: { outcome: DENY }
`)
	if code, out, errOut := run(t, env, "publish", policy); code != cli.ExitOK {
		t.Fatalf("publish: %d %s %s", code, out, errOut)
	}
	// The same files again: sync finds the policy and its cases unchanged.
	if code, out, errOut := run(t, env, "sync", dir); code != cli.ExitOK || !strings.Contains(out, id+" is unchanged at version 1") || strings.Contains(out, "differ") {
		t.Errorf("sync of the same files: %d %s %s", code, out, errOut)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/v1/policies/"+id+"/tests", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var saved struct {
		Tests []map[string]any `json:"tests"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil || len(saved.Tests) != 1 {
		t.Fatalf("saved cases: %v %+v", err, saved)
	}
	got, _ := json.Marshal(saved.Tests[0]["standIns"])
	if string(got) != `{"risk-check":{"outcome":"DENY","reason":"no","status":"FIRED"}}` {
		t.Errorf("Studio has the stand-ins: %s", got)
	}
}

func TestKeygen(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "signing.pem")
	code, out, errOut := run(t, nil, "keygen", "--out", file)
	if code != cli.ExitOK || !strings.Contains(out, "DASTUR_VERDICT_SYNC_TRUSTED_KEYS=ed25519:") {
		t.Fatalf("keygen: %d %s %s", code, out, errOut)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(file)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the private key must be readable by its owner only: %v", info.Mode().Perm())
	}
	if strings.Contains(out, strings.Split(string(raw), "\n")[1]) {
		t.Error("the private key must not be printed")
	}
	// The pair works: what the private key signs, the printed public key verifies.
	signer, err := sign.ParsePrivateKey(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	public := strings.TrimSpace(out[strings.Index(out, "DASTUR_VERDICT_SYNC_TRUSTED_KEYS=")+len("DASTUR_VERDICT_SYNC_TRUSTED_KEYS="):])
	verifier, err := sign.ParseTrustedKeys(public)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.Verify([]byte("bundle"), signer.Sign([]byte("bundle"))); err != nil {
		t.Error(err)
	}
	// An existing key is never overwritten.
	if code, _, _ := run(t, nil, "keygen", "--out", file); code != cli.ExitError {
		t.Errorf("an existing file: %d", code)
	}
	if code, _, _ := run(t, nil, "keygen"); code != cli.ExitError {
		t.Errorf("no file: %d", code)
	}
}

func TestPromote(t *testing.T) {
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"DASTUR_STUDIO_REGISTRY_STORE=memory", "DASTUR_STUDIO_AUTH_TOKEN=" + token, "DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:0", "DASTUR_STUDIO_ENVIRONMENTS=dev,staging,prod"}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()
	env := map[string]string{cli.EnvStudioURL: srv.URL, cli.EnvStudioToken: token}
	policy := write(t, t.TempDir(), "window.yaml", example(t, "valid/single-rule-no-default.yaml"))
	if code, out, errOut := run(t, env, "publish", policy); code != cli.ExitOK {
		t.Fatalf("publish: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, env, "promote", "--policy", "maintenance-window", "--version", "1", "--to", "prod"); code != cli.ExitFailed || !strings.Contains(out, "never active in staging") {
		t.Errorf("skipping an environment is a failure, not an error: %d %s", code, out)
	}
	if code, out, errOut := run(t, env, "promote", "--policy", "maintenance-window", "--version", "1", "--to", "staging"); code != cli.ExitOK || !strings.Contains(out, "version 1 is active in staging, bundle sha256:") {
		t.Errorf("promote: %d %s %s", code, out, errOut)
	}
	if code, _, errOut := run(t, env, "promote", "--policy", "maintenance-window", "--version", "1", "--to", "qa"); code != cli.ExitError || !strings.Contains(errOut, "not an environment") {
		t.Errorf("unknown environment: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, env, "promote", "--policy", "maintenance-window", "--to", "staging"); code != cli.ExitError || !strings.Contains(errOut, "--version") {
		t.Errorf("usage: %d %s", code, errOut)
	}
}

// FR-1.10: a reference to another policy is looked up among the policy
// files in the same directory.
func TestValidateReferences(t *testing.T) {
	const other = `id: %s
scope: { kind: agent-action }
language: cel@1
inputSchema: { type: object, properties: { tool: { type: string } } }
outcomeType: { ref: decision, kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: deny-overrides
  rules:
  - { id: no-shell, when: 'input.tool == "shell"', then: { outcome: DENY } }
%s
default: { outcome: ALLOW }
onIndeterminate: escalate
mode: enforce
`
	ref := func(to string) string { return "  - { kind: policy, id: ask, policy: " + to + ", use: rules }" }
	dir := t.TempDir()
	write(t, dir, "company.yaml", fmt.Sprintf(other, "company", ""))
	team := write(t, dir, "team.yaml", fmt.Sprintf(other, "team", ref("company")))
	if code, out, _ := run(t, nil, "validate", team); code != cli.ExitOK {
		t.Errorf("a reference to a file next to it: %d %s", code, out)
	}
	alone := write(t, t.TempDir(), "team.yaml", fmt.Sprintf(other, "team", ref("company")))
	if code, out, _ := run(t, nil, "validate", alone); code != cli.ExitFailed || !strings.Contains(out, "REFERENCE_NOT_FOUND") {
		t.Errorf("a reference to a policy that is not there: %d %s", code, out)
	}
	write(t, dir, "company.yaml", fmt.Sprintf(other, "company", ref("team")))
	if code, out, _ := run(t, nil, "validate", team); code != cli.ExitFailed || !strings.Contains(out, "REFERENCE_CYCLE") {
		t.Errorf("a cycle: %d %s", code, out)
	}
}

// FEAT-030.3: a promotion that Studio refuses with FORBIDDEN, because the
// caller lacks the permission release, prints the message and fails as
// a refused promotion does.
func TestPromoteRefusedForbiddenPrintsTheMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":{"code":"FORBIDDEN","message":"this changes the protected environment 'prod' and needs the permission 'release' without a namespace limit, besides the one the operation needs; none of your roles has it"}}`)
	}))
	defer srv.Close()
	env := map[string]string{cli.EnvStudioURL: srv.URL, cli.EnvStudioToken: token}
	code, out, errOut := run(t, env, "promote", "--policy", "maintenance-window", "--version", "1", "--to", "prod")
	if code != cli.ExitFailed || !strings.Contains(out, "not promoted") || !strings.Contains(out, "'release'") {
		t.Errorf("a FORBIDDEN promotion must print why: %d %q %q", code, out, errOut)
	}
}
