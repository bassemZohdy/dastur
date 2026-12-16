package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/cli"
)

const fraudModel = `name: fraud-signal
version: 9
kind: system-one
locality: internal
pinnedModel: jev-1.14.0
questions:
  - id: is-fraud
    type: yes-no
defaults:
  timeout: 800ms
`

// sync reads models/*.yaml next to the policies, creates the model, and
// changes nothing when it is run again; a change is the next version.
func TestSyncCreatesModels(t *testing.T) {
	env := newStudio(t)
	dir := t.TempDir()
	write(t, dir, "window.yaml", example(t, "valid/single-rule-no-default.yaml"))
	if err := os.Mkdir(filepath.Join(dir, "models"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "models"), "fraud-signal.yaml", fraudModel)

	code, out, errOut := run(t, env, "sync", dir)
	if code != cli.ExitOK || !strings.Contains(out, "model fraud-signal is stored as version 1") {
		t.Fatalf("sync: %d %s %s", code, out, errOut)
	}
	code, out, _ = run(t, env, "models", "get", "fraud-signal")
	if code != cli.ExitOK || !strings.Contains(out, `"pinnedModel": "jev-1.14.0"`) || !strings.Contains(out, `"version": 1`) {
		t.Errorf("get: %d %s", code, out)
	}
	if code, out, _ = run(t, env, "sync", dir); code != cli.ExitOK || !strings.Contains(out, "model fraud-signal is unchanged at version 1") {
		t.Errorf("a second sync: %d %s", code, out)
	}
	write(t, filepath.Join(dir, "models"), "fraud-signal.yaml", strings.Replace(fraudModel, "jev-1.14.0", "jev-1.15.0", 1))
	if code, out, _ = run(t, env, "sync", "--dry-run", dir); code != cli.ExitOK || !strings.Contains(out, "would be updated") {
		t.Errorf("dry run: %d %s", code, out)
	}
	if code, out, _ = run(t, env, "models", "get", "fraud-signal"); !strings.Contains(out, "jev-1.14.0") {
		t.Errorf("a dry run stores nothing: %s", out)
	}
	if code, out, _ = run(t, env, "sync", dir); code != cli.ExitOK || !strings.Contains(out, "stored as version 2") {
		t.Errorf("a change is version 2: %d %s", code, out)
	}
	code, out, _ = run(t, env, "models", "list")
	if code != cli.ExitOK || !strings.Contains(out, "fraud-signal@2") {
		t.Errorf("list: %d %s", code, out)
	}

	// A declaration that is not valid stops the run before anything is sent.
	write(t, filepath.Join(dir, "models"), "bad.yaml", strings.Replace(fraudModel, "fraud-signal", "bad-one", 1)+"address: http://x\n")
	if code, _, errOut := run(t, env, "sync", dir); code != cli.ExitError || !strings.Contains(errOut, "bad.yaml") {
		t.Errorf("an invalid declaration: %d %s", code, errOut)
	}
}

func TestModelsPut(t *testing.T) {
	env := newStudio(t)
	file := write(t, t.TempDir(), "fraud.yaml", fraudModel)
	if code, out, errOut := run(t, env, "models", "put", file); code != cli.ExitOK || !strings.Contains(out, "stored as version 1") {
		t.Fatalf("put: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, env, "models", "put", file); code != cli.ExitOK || !strings.Contains(out, "unchanged at version 1") {
		t.Errorf("put again: %d %s", code, out)
	}
	alias := write(t, t.TempDir(), "alias.yaml", strings.Replace(fraudModel, "jev-1.14.0", "jev-latest", 1))
	if code, _, errOut := run(t, env, "models", "put", alias); code != cli.ExitError || !strings.Contains(errOut, "MODEL_ALIAS_PIN") {
		t.Errorf("an alias: %d %s", code, errOut)
	}
}
