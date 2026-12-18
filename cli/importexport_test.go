package cli_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/cli"
	"github.com/bassemZohdy/dastur/config"
	studio "github.com/bassemZohdy/dastur/studio-api"
)

func newStudio(t *testing.T) map[string]string {
	t.Helper()
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"DASTUR_STUDIO_REGISTRY_STORE=memory", "DASTUR_STUDIO_AUTH_TOKEN=" + token, "DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rt.Handler())
	t.Cleanup(srv.Close)
	return map[string]string{cli.EnvStudioURL: srv.URL, cli.EnvStudioToken: token}
}

func readJSON(t *testing.T, file string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return m
}

func TestExportAndImport(t *testing.T) {
	from, to := newStudio(t), newStudio(t)
	dir := t.TempDir()
	policy := write(t, dir, "window.yaml", example(t, "valid/single-rule-no-default.yaml"))
	write(t, dir, "window.tests.yaml", tests)
	if code, out, errOut := run(t, from, "publish", policy); code != cli.ExitOK {
		t.Fatalf("publish: %d %s %s", code, out, errOut)
	}

	file := filepath.Join(dir, "all.json")
	if code, out, errOut := run(t, from, "export", "-o", file); code != cli.ExitOK || !strings.Contains(out, "Exported 1 policies") {
		t.Fatalf("export: %d %s %s", code, out, errOut)
	}
	env := readJSON(t, file)
	if env["format"] != "dastur.export/v1" || len(env["policies"].([]any)) != 1 {
		t.Fatalf("envelope: %v", env)
	}
	if code, out, _ := run(t, from, "export", "maintenance-window"); code != cli.ExitOK || !strings.Contains(out, `"format": "dastur.export/v1"`) {
		t.Errorf("export to standard output: %d %s", code, out)
	}
	if code, _, errOut := run(t, from, "export", "no-such-policy"); code != cli.ExitError || !strings.Contains(errOut, "NOT_FOUND") {
		t.Errorf("export of a missing policy: %d %s", code, errOut)
	}

	// Dry run, then the import itself, then the conflict.
	if code, out, errOut := run(t, to, "import", "--dry-run", file); code != cli.ExitOK || !strings.Contains(out, "maintenance-window: created, 3 test case(s)") || !strings.Contains(out, "Dry run") {
		t.Fatalf("dry run: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, to, "export"); code != cli.ExitOK || strings.Contains(out, "maintenance-window") {
		t.Fatalf("a dry run stored something: %d %s", code, out)
	}
	if code, out, errOut := run(t, to, "import", file); code != cli.ExitOK || !strings.Contains(out, "Imported 1 draft(s)") {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}
	copyFile := filepath.Join(dir, "copy.json")
	run(t, to, "export", "-o", copyFile)
	a, b := readJSON(t, file)["policies"].([]any)[0].(map[string]any), readJSON(t, copyFile)["policies"].([]any)[0].(map[string]any)
	if a["source"] != "version 1" || b["source"] != "draft" {
		t.Errorf("sources: %v %v", a["source"], b["source"])
	}
	ja, _ := json.Marshal(a["document"])
	jb, _ := json.Marshal(b["document"])
	ta, _ := json.Marshal(a["tests"])
	tb, _ := json.Marshal(b["tests"])
	if string(ja) != string(jb) || string(ta) != string(tb) {
		t.Errorf("the round trip changed the policy:\n%s\n%s", ja, jb)
	}
	if code, out, _ := run(t, to, "import", file); code != cli.ExitFailed || !strings.Contains(out, "maintenance-window: conflict") || !strings.Contains(out, "Nothing was imported") {
		t.Errorf("conflict: %d %s", code, out)
	}
	if code, out, _ := run(t, to, "import", "--on-existing", "skip", file); code != cli.ExitOK || !strings.Contains(out, "maintenance-window: skipped") {
		t.Errorf("skip: %d %s", code, out)
	}
	if code, out, _ := run(t, to, "import", "--on-existing=replace", "--json", file); code != cli.ExitOK || !strings.Contains(out, `"action": "replaced"`) {
		t.Errorf("replace: %d %s", code, out)
	}
	// An invalid policy is reported and fails.
	bad := write(t, dir, "bad.json", `{"id": "broken", "body": {}}`)
	if code, out, _ := run(t, to, "import", bad); code != cli.ExitFailed || !strings.Contains(out, "broken: invalid") {
		t.Errorf("invalid: %d %s", code, out)
	}
	// Usage.
	if code, _, errOut := run(t, to, "import", "--on-existing", "nonsense", file); code != cli.ExitError || !strings.Contains(errOut, "--on-existing") {
		t.Errorf("bad flag: %d %s", code, errOut)
	}
	if code, _, _ := run(t, to, "import"); code != cli.ExitError {
		t.Errorf("no file: %d", code)
	}
	if code, _, _ := run(t, to, "import", filepath.Join(dir, "missing.json")); code != cli.ExitError {
		t.Errorf("missing file: %d", code)
	}
	// A YAML policy file is a bare document.
	if code, out, errOut := run(t, newStudio(t), "import", policy); code != cli.ExitOK || !strings.Contains(out, "maintenance-window: created") {
		t.Errorf("yaml: %d %s %s", code, out, errOut)
	}
}

func TestRulesExportAndImport(t *testing.T) {
	env := newStudio(t)
	dir := t.TempDir()
	policy := write(t, dir, "window.yaml", example(t, "valid/single-rule-no-default.yaml"))
	// A rule set of two rules.
	rs := write(t, dir, "rs.yaml", `id: gate
scope: { kind: deployment }
inputSchema:
  type: object
  required: [hourUtc]
  properties:
    hourUtc: { type: integer }
language: cel@1
outcomeType: { kind: enum, values: [HOLD] }
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - { id: night, when: input.hourUtc >= 22, then: { outcome: HOLD } }
    - { id: early, when: input.hourUtc < 5, then: { outcome: HOLD } }
default: none
onIndeterminate: { outcome: HOLD, reason: "Cannot tell" }
mode: enforce
`)
	if code, out, errOut := run(t, env, "publish", rs); code != cli.ExitOK {
		t.Fatalf("publish: %d %s %s", code, out, errOut)
	}
	_ = policy

	file := filepath.Join(dir, "rules.json")
	// A published policy with no draft exports its latest version's rules.
	if code, out, errOut := run(t, env, "rules", "export", "-o", file, "gate"); code != cli.ExitOK || !strings.Contains(out, "Exported 2 rules") {
		t.Fatalf("rules export: %d %s %s", code, out, errOut)
	}
	rf := readJSON(t, file)
	if rf["format"] != "dastur.rules/v1" || rf["combinator"] != "first-match" || len(rf["rules"].([]any)) != 2 {
		t.Fatalf("rules file: %v", rf)
	}
	if code, _, errOut := run(t, env, "rules", "export", "nothing"); code != cli.ExitError || !strings.Contains(errOut, "NOT_FOUND") {
		t.Errorf("missing policy: %d %s", code, errOut)
	}

	// Adding them to the same policy renames the ids and starts a draft.
	code, out, errOut := run(t, env, "rules", "import", "gate", file)
	if code != cli.ExitOK || !strings.Contains(out, "2 rules added to the draft of gate (revision 1)") || !strings.Contains(out, "rule night was renamed night-2") || !strings.Contains(out, "rule early was renamed early-2") {
		t.Fatalf("rules import: %d %s %s", code, out, errOut)
	}
	out2 := filepath.Join(dir, "after.json")
	run(t, env, "rules", "export", "-o", out2, "gate")
	ids := []string{}
	for _, r := range readJSON(t, out2)["rules"].([]any) {
		ids = append(ids, r.(map[string]any)["id"].(string))
	}
	if strings.Join(ids, ",") != "night,early,night-2,early-2" {
		t.Errorf("ids after adding: %v", ids)
	}
	// Replacing takes the rules of the file, no renaming, and a second revision.
	if code, out, _ := run(t, env, "rules", "import", "--replace", "gate", file); code != cli.ExitOK || !strings.Contains(out, "replaced in the draft of gate (revision 2)") || strings.Contains(out, "renamed") {
		t.Errorf("replace: %d %s", code, out)
	}
	run(t, env, "rules", "export", "-o", out2, "gate")
	if n := len(readJSON(t, out2)["rules"].([]any)); n != 2 {
		t.Errorf("after replace: %d rules", n)
	}
	// Mistakes.
	for name, content := range map[string]string{
		"format":  `{"format":"other","rules":[{"id":"a"}]}`,
		"empty":   `{"format":"dastur.rules/v1","rules":[]}`,
		"no id":   `{"format":"dastur.rules/v1","rules":[{"when":"true"}]}`,
		"unknown": `{"format":"dastur.rules/v1","rules":[{"id":"a"}],"extra":1}`,
		"text":    `nonsense`,
	} {
		if code, _, errOut := run(t, env, "rules", "import", "gate", write(t, dir, "bad-"+strings.ReplaceAll(name, " ", "-")+".json", content)); code != cli.ExitError || errOut == "" {
			t.Errorf("%s: %d %s", name, code, errOut)
		}
	}
	// A rule that does not validate is saved into the draft and reported.
	broken := write(t, dir, "broken.json", `{"format":"dastur.rules/v1","rules":[{"id":"oops","when":"input.nothing >","then":{"outcome":"HOLD"}}]}`)
	if code, out, _ := run(t, env, "rules", "import", "gate", broken); code != cli.ExitOK || !strings.Contains(out, "draft error:") {
		t.Errorf("an invalid rule: %d %s", code, out)
	}
	if code, _, _ := run(t, env, "rules"); code != cli.ExitError {
		t.Errorf("no subcommand: %d", code)
	}
	if code, _, _ := run(t, env, "rules", "frobnicate"); code != cli.ExitError {
		t.Errorf("unknown subcommand: %d", code)
	}
}

// FEAT-013.1: custom profiles go with --profiles; namespaces and
// environments of the file are compared and warned about, never written.
func TestImportProfilesAndWarnings(t *testing.T) {
	to := newStudio(t)
	dir := t.TempDir()
	profile := map[string]any{
		"id": "routing", "name": "Routing rule", "description": "Chooses a queue.",
		"template": map[string]any{
			"scope": map[string]any{"kind": "business-rule"}, "language": "cel@1",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"outcomeType": map[string]any{"kind": "value", "schema": map[string]any{"type": "string"}},
			"body": map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{
				map[string]any{"id": "example-rule", "when": "false", "then": map[string]any{"outcome": "general"}}}},
			"onIndeterminate": "error", "mode": "enforce",
		},
		"authorMustSet": []any{map[string]any{"field": "default", "hint": "The queue.", "example": map[string]any{"outcome": "general"}}},
	}
	raw, _ := json.Marshal(map[string]any{"format": "dastur.export/v1", "policies": []any{}, "outcomeTypes": []any{},
		"profiles": []any{profile}, "namespaces": []any{map[string]any{"id": "pricing"}}, "environments": []any{"dev", "prod"}})
	file := filepath.Join(dir, "f.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, to, "import", file)
	if code != cli.ExitOK || !strings.Contains(out, "warning: namespace 'pricing' is in the file but not configured here") ||
		!strings.Contains(out, "warning: environment 'dev' is in the file") || !strings.Contains(out, "left alone") {
		t.Fatalf("without --profiles: %d %s %s", code, out, errOut)
	}
	if code, out, errOut := run(t, to, "import", "--profiles", file); code != cli.ExitOK || !strings.Contains(out, "profile routing: created") {
		t.Fatalf("with --profiles: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, to, "export", "--profiles", "nothing"); code == cli.ExitOK {
		t.Errorf("export of a missing policy: %d %s", code, out)
	}
}

// FEAT-013.2: the rows of a decision table go to CSV and come back.
func TestTableExportAndImport(t *testing.T) {
	env := newStudio(t)
	dir := t.TempDir()
	table := write(t, dir, "fee.yaml", example(t, "valid/business-rule-fee-table.yaml"))
	if code, out, errOut := run(t, env, "publish", table); code != cli.ExitOK {
		t.Fatalf("publish: %d %s %s", code, out, errOut)
	}
	file := filepath.Join(dir, "fee.csv")
	if code, out, errOut := run(t, env, "table", "export", "-o", file, "transfer-fee-table"); code != cli.ExitOK || !strings.Contains(out, "Exported 3 rows") {
		t.Fatalf("table export: %d %s %s", code, out, errOut)
	}
	first, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	want := "id,description,priority,when:tier,when:amount,outcome,outcomeExpr,reason,obligations\n" +
		"gold-any,,,\"input.tier == \"\"gold\"\"\",,0,,Gold customers pay no fee,\n"
	if !strings.HasPrefix(string(first), want) {
		t.Fatalf("the file:\n%s", first)
	}
	// Without -o the same text goes to standard output.
	if code, out, _ := run(t, env, "table", "export", "transfer-fee-table"); code != cli.ExitOK || out != string(first) {
		t.Errorf("to standard output: %d\n%s", code, out)
	}

	// Importing the file as it is starts a draft with the same rows.
	if code, out, errOut := run(t, env, "table", "import", "transfer-fee-table", file); code != cli.ExitOK || !strings.Contains(out, "3 rows replaced in the draft of transfer-fee-table (revision 1)") || strings.Contains(out, "draft error") {
		t.Fatalf("table import: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, env, "table", "export", "transfer-fee-table"); code != cli.ExitOK || out != string(first) {
		t.Errorf("the table changed on its way through CSV:\n%s", out)
	}
	// A row changed in the file is a row changed in the draft, and the draft publishes.
	edited := write(t, dir, "edited.csv", strings.Replace(string(first), ",1.5,", ",2.25,", 1)+"platinum,,,\"input.tier == \"\"platinum\"\"\",,0,,No such tier yet,\n")
	if code, out, _ := run(t, env, "table", "import", "transfer-fee-table", edited); code != cli.ExitOK || !strings.Contains(out, "4 rows replaced") || !strings.Contains(out, "(revision 2)") {
		t.Errorf("edited: %d %s", code, out)
	}
	exported := filepath.Join(dir, "all.json")
	run(t, env, "export", "-o", exported, "transfer-fee-table")
	raw, _ := os.ReadFile(exported)
	if !strings.Contains(string(raw), `"outcome": 2.25`) || !strings.Contains(string(raw), `"label": "Customer tier"`) || !strings.Contains(string(raw), `"hitPolicy": "unique"`) {
		t.Errorf("the draft after the import: %s", raw)
	}

	// A row that does not validate is saved into the draft and reported.
	broken := write(t, dir, "broken.csv", "id,when:tier,outcome\noops,input.nothing >,1\n")
	if code, out, _ := run(t, env, "table", "import", "transfer-fee-table", broken); code != cli.ExitOK || !strings.Contains(out, "draft error:") {
		t.Errorf("an invalid row: %d %s", code, out)
	}
	// Mistakes: a file that is not a table, a policy that is not one, no policy.
	if code, _, errOut := run(t, env, "table", "import", "transfer-fee-table", write(t, dir, "bad.csv", "id,outcome\nx,1\n")); code != cli.ExitError || !strings.Contains(errOut, "bad.csv") || !strings.Contains(errOut, "when:") {
		t.Errorf("a file without columns: %d %s", code, errOut)
	}
	rule := write(t, dir, "window.yaml", example(t, "valid/single-rule-no-default.yaml"))
	if code, out, errOut := run(t, env, "publish", rule); code != cli.ExitOK {
		t.Fatalf("publish: %d %s %s", code, out, errOut)
	}
	id := readPolicyID(t, rule)
	if code, _, errOut := run(t, env, "table", "export", id); code != cli.ExitError || !strings.Contains(errOut, "not a decision table") {
		t.Errorf("a policy that is not a table: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, env, "table", "import", id, file); code != cli.ExitError || !strings.Contains(errOut, "not a decision table") {
		t.Errorf("CSV into a policy that is not a table: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, env, "table", "export", "nothing"); code != cli.ExitError || !strings.Contains(errOut, "NOT_FOUND") {
		t.Errorf("missing policy: %d %s", code, errOut)
	}
	if code, _, _ := run(t, env, "table"); code != cli.ExitError {
		t.Errorf("no subcommand: %d", code)
	}
	if code, _, _ := run(t, env, "table", "frobnicate"); code != cli.ExitError {
		t.Errorf("unknown subcommand: %d", code)
	}
}

func readPolicyID(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if id, ok := strings.CutPrefix(line, "id: "); ok {
			return strings.TrimSpace(id)
		}
	}
	t.Fatalf("%s has no id", file)
	return ""
}
