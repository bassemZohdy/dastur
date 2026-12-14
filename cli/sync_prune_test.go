package cli_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/cli"
	"github.com/bassemZohdy/policy-manager/config"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
)

// ADR-038: --prune retires what the directory no longer has; a policy that
// comes back to the directory is published again.
func TestSyncPrune(t *testing.T) {
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token, "PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}})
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
	get := func(path string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&m); err != nil || resp.StatusCode != 200 {
			t.Fatalf("GET %s: %d %v", path, resp.StatusCode, err)
		}
		return m
	}
	dir := t.TempDir()
	write(t, dir, "window.yaml", example(t, "valid/single-rule-no-default.yaml"))
	write(t, dir, "window.tests.yaml", tests)
	gate := write(t, dir, "release.yaml", releaseGate)
	if code, out, errOut := run(t, env, "sync", dir); code != cli.ExitOK {
		t.Fatalf("sync: %d %s %s", code, out, errOut)
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}

	code, out, _ := run(t, env, "sync", "--prune", "--dry-run", dir)
	if code != cli.ExitOK || !strings.Contains(out, "release-gate is in Studio and not in") || !strings.Contains(out, "would be retired") {
		t.Fatalf("dry run: %d %s", code, out)
	}
	if get("/v1/policies/release-gate")["retired"] == true {
		t.Fatal("a dry run must retire nothing")
	}
	code, out, _ = run(t, env, "sync", "--prune", dir)
	if code != cli.ExitOK || !strings.Contains(out, "release-gate is in Studio and not in") || !strings.Contains(out, "1 retired") {
		t.Fatalf("prune: %d %s", code, out)
	}
	p := get("/v1/policies/release-gate")
	if p["retired"] != true || p["deployed"] != nil || p["latestVersion"] != float64(1) {
		t.Fatalf("after prune: %v", p)
	}
	if v := get("/v1/policies/release-gate/versions")["versions"].([]any); len(v) != 1 {
		t.Errorf("the history stays: %v", v)
	}
	if get("/v1/policies/maintenance-window")["retired"] == true {
		t.Error("a policy that is in the directory was retired")
	}
	// Nothing left to do, and a plain sync does not mention it any more.
	code, out, _ = run(t, env, "sync", "--prune", dir)
	if code != cli.ExitOK || !strings.Contains(out, "1 policies, nothing to do") {
		t.Fatalf("second prune: %d %s", code, out)
	}
	if code, out, _ = run(t, env, "sync", dir); code != cli.ExitOK || strings.Contains(out, "release-gate") {
		t.Fatalf("plain sync: %d %s", code, out)
	}
	// Back in the directory: published again, as a new version.
	write(t, dir, "release.yaml", releaseGate)
	code, out, _ = run(t, env, "sync", dir)
	if code != cli.ExitOK || !strings.Contains(out, "1 brought into Studio") {
		t.Fatalf("restore: %d %s", code, out)
	}
	if p := get("/v1/policies/release-gate"); p["retired"] == true || p["deployed"] == nil {
		t.Errorf("after the restore: %v", p)
	}
}
