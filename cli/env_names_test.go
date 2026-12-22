package cli_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bassemZohdy/dastur/cli"
)

// The command line reads DASTUR_CLI_STUDIO_URL and DASTUR_CLI_STUDIO_TOKEN (the
// token sits next to Studio's DASTUR_STUDIO_AUTH_TOKEN, so the CLI_ infix keeps
// them apart). The older POLICY_STUDIO_* names and the DASTUR_STUDIO_URL and
// DASTUR_STUDIO_TOKEN names were renamed without a fallback (ADR-045, ADR-041).
func TestStudioVariableNames(t *testing.T) {
	if cli.EnvStudioURL != "DASTUR_CLI_STUDIO_URL" || cli.EnvStudioToken != "DASTUR_CLI_STUDIO_TOKEN" {
		t.Fatalf("names: %s %s", cli.EnvStudioURL, cli.EnvStudioToken)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "down for the test", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	oldOnly := map[string]string{
		"POLICY_STUDIO_URL":   srv.URL,
		"POLICY_STUDIO_TOKEN": token,
	}
	code, _, errOut := run(t, oldOnly, "export")
	if code != cli.ExitError || !strings.Contains(errOut, "no Studio") || hits.Load() != 0 {
		t.Errorf("POLICY_STUDIO_* must not be read: code %d hits %d err %s", code, hits.Load(), errOut)
	}

	// The unprefixed DASTUR_STUDIO_* names are not read either, and the error
	// points at the new name.
	previous := map[string]string{
		"DASTUR_STUDIO_URL":   srv.URL,
		"DASTUR_STUDIO_TOKEN": token,
	}
	code, _, errOut = run(t, previous, "export")
	if code != cli.ExitError || !strings.Contains(errOut, "no Studio") || hits.Load() != 0 {
		t.Errorf("DASTUR_STUDIO_* must not be read: code %d hits %d err %s", code, hits.Load(), errOut)
	}
	if !strings.Contains(errOut, cli.EnvStudioURL) {
		t.Errorf("the error must name %s: %s", cli.EnvStudioURL, errOut)
	}

	newNames := map[string]string{
		cli.EnvStudioURL:   srv.URL,
		cli.EnvStudioToken: token,
	}
	code, _, errOut = run(t, newNames, "export")
	if strings.Contains(errOut, "no Studio") || hits.Load() == 0 {
		t.Errorf("new names must reach Studio: code %d hits %d err %s", code, hits.Load(), errOut)
	}
}
