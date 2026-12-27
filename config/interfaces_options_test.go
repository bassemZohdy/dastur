package config

import (
	"strings"
	"testing"
	"time"
)

// The request timeouts of the operations, operator and mirror listeners
// default to the limits they had before they were options (FR-8.5).
func TestRequestTimeoutDefaults(t *testing.T) {
	for _, tc := range []struct {
		component string
		env       []string
		path      string
		want      string
	}{
		{Verdict, []string{"DASTUR_VERDICT_SYNC_URL=http://s/b"}, "interfaces.management.requestTimeout", "10s"},
		{Operator, []string{"DASTUR_OPERATOR_STUDIO_URL=http://s"}, "interfaces.requestTimeout", "10s"},
		{Mirror, []string{"DASTUR_MIRROR_UPSTREAM_URL=http://s"}, "interfaces.requestTimeout", "30s"},
	} {
		cfg, err := Load(tc.component, Source{Env: tc.env})
		if err != nil {
			t.Fatalf("%s: %v", tc.component, err)
		}
		if got := cfg.String(tc.path); got != tc.want {
			t.Errorf("%s.%s defaults to %q, want %q", tc.component, tc.path, got, tc.want)
		}
	}
}

// A request timeout of zero would remove the bound altogether, so the
// minimum is enforced, as the other durations are.
func TestRequestTimeoutMinimum(t *testing.T) {
	for _, tc := range []struct {
		component string
		env       []string
		want      string
	}{
		{Verdict, []string{"DASTUR_VERDICT_SYNC_URL=http://s/b", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_REQUEST_TIMEOUT=50ms"}, "verdict.interfaces.management.requestTimeout must be at least 100ms"},
		{Operator, []string{"DASTUR_OPERATOR_STUDIO_URL=http://s", "DASTUR_OPERATOR_INTERFACES_REQUEST_TIMEOUT=0s"}, "operator.interfaces.requestTimeout must be at least 100ms"},
		{Mirror, []string{"DASTUR_MIRROR_UPSTREAM_URL=http://s", "DASTUR_MIRROR_INTERFACES_REQUEST_TIMEOUT=10ms"}, "mirror.interfaces.requestTimeout must be at least 100ms"},
	} {
		_, err := Load(tc.component, Source{Env: tc.env})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", tc.component, tc.want, err)
		}
	}
}

// The operator's health listener takes the same TLS options as the other
// listeners: off by default, and a certificate and key when on.
func TestOperatorHealthTLSOptions(t *testing.T) {
	base := []string{"DASTUR_OPERATOR_STUDIO_URL=http://s"}
	cfg, err := Load(Operator, Source{Env: base})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bool("interfaces.tls.enabled") {
		t.Error("TLS on the health port must be off by default")
	}
	if _, err := Load(Operator, Source{Env: append(append([]string{}, base...), "DASTUR_OPERATOR_INTERFACES_TLS_ENABLED=true")}); err == nil || !strings.Contains(err.Error(), "operator.interfaces.tls.certFile is required") {
		t.Errorf("TLS without a certificate: got %v", err)
	}
	on := append(append([]string{}, base...), "DASTUR_OPERATOR_INTERFACES_TLS_ENABLED=true",
		"DASTUR_OPERATOR_INTERFACES_TLS_CERT_FILE=/run/c.pem", "DASTUR_OPERATOR_INTERFACES_TLS_KEY_FILE=/run/k.pem")
	if _, err := Load(Operator, Source{Env: on}); err != nil {
		t.Errorf("TLS with a certificate and a key must load: %v", err)
	}
}

// The admission adapter answers the API server, which calls HTTPS only. Without
// TLS on the http listener it warns (it is not refused), and TLS silences it.
func TestAdmissionWithoutTLSWarns(t *testing.T) {
	base := []string{"DASTUR_VERDICT_SYNC_URL=http://s/b", "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_ADMISSION=true", "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=p"}
	warned := func(env []string) bool {
		cfg, err := Load(Verdict, Source{Env: env})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range cfg.Warnings() {
			if strings.Contains(w, "interfaces.http.adapters.admission") && strings.Contains(w, "TLS") {
				return true
			}
		}
		return false
	}
	if !warned(base) {
		t.Error("the admission adapter without TLS on the http listener must warn")
	}
	tls := append(append([]string{}, base...), "DASTUR_VERDICT_INTERFACES_HTTP_TLS_ENABLED=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_TLS_CERT_FILE=/run/c.pem", "DASTUR_VERDICT_INTERFACES_HTTP_TLS_KEY_FILE=/run/k.pem")
	if warned(tls) {
		t.Error("the admission adapter with TLS must not warn")
	}
	if warned(append(append([]string{}, base...), "DASTUR_VERDICT_INTERFACES_HTTP_ENABLED=false", "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true")) {
		t.Error("a disabled http listener serves no admission adapter and must not warn")
	}
}

// The decision interface keeps answering for a while after SIGTERM, so a
// client moves to a new connection before the listener closes (FEAT-045).
// The drain defaults to 5s and zero turns it off.
func TestDrainTimeoutOption(t *testing.T) {
	base := []string{"DASTUR_VERDICT_SYNC_URL=http://s/b"}
	cfg, err := Load(Verdict, Source{Env: base})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Duration("interfaces.http.drainTimeout"); got != 5*time.Second {
		t.Errorf("drainTimeout defaults to %s, want 5s", got)
	}
	cfg, err = Load(Verdict, Source{Env: append(append([]string{}, base...), "DASTUR_VERDICT_INTERFACES_HTTP_DRAIN_TIMEOUT=0s")})
	if err != nil {
		t.Fatalf("a drain timeout of zero must load: %v", err)
	}
	if got := cfg.Duration("interfaces.http.drainTimeout"); got != 0 {
		t.Errorf("drainTimeout is %s, want 0", got)
	}
	if _, err := Load(Verdict, Source{Env: append(append([]string{}, base...), "DASTUR_VERDICT_INTERFACES_HTTP_DRAIN_TIMEOUT=-1s")}); err == nil {
		t.Error("a negative drain timeout must be refused")
	}
}
