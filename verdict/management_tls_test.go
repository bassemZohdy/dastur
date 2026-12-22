package verdict

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/config"
)

// mgmtTLSEnv turns TLS on for the operations interface, with a server
// certificate of ca for 127.0.0.1.
func mgmtTLSEnv(ca *testCA) []string {
	cert, key, _ := ca.issue("verdict-ops", true)
	return []string{
		"DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_ENABLED=true",
		"DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_CERT_FILE=" + cert,
		"DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_KEY_FILE=" + key,
	}
}

// getBody returns the status and the body of a GET, or the error of the
// request, which is what a client sees when the server refuses it.
func getBody(client *http.Client, url string) (int, string, error) {
	resp, err := client.Get(url)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

// The operations endpoints answer over TLS when the listener has it, and
// /healthz, /readyz and /metrics keep their answers (FR-8.5, FR-8.7).
func TestManagementTLSServesOperationsEndpoints(t *testing.T) {
	ca := newCA(t, "ca")
	rt, _, _ := start(t, mgmtTLSEnv(ca)...)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsClient(ca)}, Timeout: 5 * time.Second}
	base := "https://" + rt.Addr(InterfaceManagement)
	for path, want := range map[string]int{"/healthz": http.StatusOK, "/readyz": http.StatusServiceUnavailable, "/metrics": http.StatusOK} {
		status, body, err := getBody(client, base+path)
		if err != nil {
			t.Fatalf("GET %s over TLS: %v", path, err)
		}
		if status != want {
			t.Errorf("GET %s over TLS: status %d, want %d", path, status, want)
		}
		if body == "" {
			t.Errorf("GET %s over TLS: empty body", path)
		}
	}
}

// A client that does not trust the certificate is refused.
func TestManagementTLSRequiresTrustedCertificate(t *testing.T) {
	ca := newCA(t, "ca")
	rt, _, _ := start(t, mgmtTLSEnv(ca)...)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}, Timeout: 5 * time.Second}
	if _, _, err := getBody(client, "https://"+rt.Addr(InterfaceManagement)+"/healthz"); err == nil {
		t.Error("a certificate from an untrusted authority was accepted")
	}
}

// Plain HTTP to a TLS operations port gets no answer with data.
func TestManagementTLSRefusesPlainHTTP(t *testing.T) {
	ca := newCA(t, "ca")
	rt, _, _ := start(t, mgmtTLSEnv(ca)...)
	client := &http.Client{Timeout: 3 * time.Second}
	status, body, err := getBody(client, "http://"+rt.Addr(InterfaceManagement)+"/healthz")
	if err == nil && (status == http.StatusOK || strings.Contains(body, `"status"`)) {
		t.Errorf("plain HTTP to a TLS operations port got status %d and body %q", status, body)
	}
}

// The operations listener uses the same TLS floor as the decision
// listeners: TLS 1.2 or later.
func TestManagementTLSMinimumVersion(t *testing.T) {
	ca := newCA(t, "ca")
	rt, _, _ := start(t, mgmtTLSEnv(ca)...)
	old := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca.pool(), MaxVersion: tls.VersionTLS11}}, Timeout: 5 * time.Second}
	if _, _, err := getBody(old, "https://"+rt.Addr(InterfaceManagement)+"/healthz"); err == nil {
		t.Error("the operations listener negotiated a TLS version below 1.2")
	}
	cfg, err := rt.tlsConfig("interfaces.management")
	if err != nil || cfg == nil || cfg.MinVersion != tls.VersionTLS12 {
		t.Errorf("operations TLS config: %+v, %v; want MinVersion TLS 1.2", cfg, err)
	}
}

// TLS is off by default: a fresh operations interface answers plain HTTP.
func TestManagementIsPlainHTTPByDefault(t *testing.T) {
	rt, _, _ := start(t)
	status, _, err := getBody(&http.Client{Timeout: 5 * time.Second}, "http://"+rt.Addr(InterfaceManagement)+"/healthz")
	if err != nil || status != http.StatusOK {
		t.Errorf("plain HTTP by default: status %d, %v", status, err)
	}
}

// Certificate and key files that cannot be read stop the start with the
// option named, as they do on the decision listeners.
func TestManagementTLSUnreadableFilesStopStart(t *testing.T) {
	ca := newCA(t, "ca")
	cert, key, _ := ca.issue("verdict-ops", true)
	bad := filepath.Join(t.TempDir(), "bad.pem")
	os.WriteFile(bad, []byte("not a certificate"), 0o600)
	for name, env := range map[string][]string{
		"missing certificate":       {"DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_CERT_FILE=" + filepath.Join(t.TempDir(), "missing.pem"), "DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_KEY_FILE=" + key},
		"certificate is not a pair": {"DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_CERT_FILE=" + cert, "DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_KEY_FILE=" + bad},
	} {
		env = append(env, "DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_ENABLED=true")
		err := startErr(t, env...)
		if err == nil || !strings.Contains(err.Error(), "interfaces.management.tls") {
			t.Errorf("%s: start must fail naming interfaces.management.tls, got %v", name, err)
		}
	}
}

// startErr runs the startup of a Verdict and returns its error, for the
// cases where the start must fail.
func startErr(t *testing.T, env ...string) error {
	t.Helper()
	base := []string{
		"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest",
		allowUnsignedFixtures,
		"DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0",
		"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
		"DASTUR_VERDICT_SYNC_INTERVAL=1h",
	}
	cfg, err := config.Load(config.Verdict, config.Source{Env: append(base, env...)})
	if err != nil {
		return err
	}
	rt, err := New(cfg, Options{Source: &MemorySource{}, Decisions: Discard{}, Log: io.Discard})
	if err != nil {
		return err
	}
	defer rt.Shutdown(context.Background())
	return rt.Start(context.Background())
}
