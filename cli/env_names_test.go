package cli_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// DASTUR_CLI_STUDIO_TOKEN_FILE names a file with the token. Every command reads
// it, the file is read again on each request, and setting it together with the
// token is an error that never shows the token.
func TestStudioTokenFileForEveryCommand(t *testing.T) {
	env := newStudio(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	if err := os.WriteFile(file, []byte(token+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile := map[string]string{cli.EnvStudioURL: env[cli.EnvStudioURL], cli.EnvStudioTokenFile: file}
	if code, _, errOut := run(t, fromFile, "export"); code != cli.ExitOK {
		t.Fatalf("export with a token file: %d %s", code, errOut)
	}

	if err := os.WriteFile(file, []byte("wrong-token-0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run(t, fromFile, "export"); code != cli.ExitError || !strings.Contains(errOut, "401") {
		t.Fatalf("a rotated token must be used at once: %d %s", code, errOut)
	}

	both := map[string]string{cli.EnvStudioURL: env[cli.EnvStudioURL], cli.EnvStudioToken: token, cli.EnvStudioTokenFile: file}
	code, _, errOut := run(t, both, "export")
	if code != cli.ExitError || !strings.Contains(errOut, "both set") || strings.Contains(errOut, token) {
		t.Fatalf("both forms must be refused without the token: %d %s", code, errOut)
	}

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = run(t, fromFile, "export")
	if code != cli.ExitError || !strings.Contains(errOut, cli.EnvStudioTokenFile) || !strings.Contains(errOut, "empty") {
		t.Fatalf("an empty token file must name the variable: %d %s", code, errOut)
	}
}
