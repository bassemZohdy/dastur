package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ratePrefix is the environment every rate limit test starts from: the
// sync URL is required by a Verdict configuration.
var ratePrefix = []string{"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest"}

func rateEnv(extra ...string) Source {
	return Source{Env: append(append([]string{}, ratePrefix...), extra...)}
}

// ADR-049: both settings of the rate limit change in a running process.
func TestRateLimitOptionsAreReloadable(t *testing.T) {
	opts, err := Options()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]Option{}
	for _, o := range opts {
		found[o.Path] = o
	}
	for path, env := range map[string]string{
		"verdict.limits.rate.requestsPerSecond": "DASTUR_VERDICT_LIMITS_RATE_REQUESTS_PER_SECOND",
		"verdict.limits.rate.burst":             "DASTUR_VERDICT_LIMITS_RATE_BURST",
	} {
		o, ok := found[path]
		if !ok {
			t.Fatalf("%s is not an option", path)
		}
		if !o.Reloadable {
			t.Errorf("%s must change in a running process (x-reloadable)", path)
		}
		if o.Env() != env {
			t.Errorf("%s: environment name %s, want %s", path, o.Env(), env)
		}
	}
}

// The schema bounds the settings: a negative number and one above the
// limit are refused, and zero is the value that switches the limit off.
func TestRateLimitBounds(t *testing.T) {
	for _, v := range []string{"-1", "1000001"} {
		if _, err := Load(Verdict, rateEnv("DASTUR_VERDICT_LIMITS_RATE_REQUESTS_PER_SECOND="+v)); err == nil {
			t.Errorf("requestsPerSecond %s is out of range", v)
		}
		if _, err := Load(Verdict, rateEnv("DASTUR_VERDICT_LIMITS_RATE_BURST="+v)); err == nil {
			t.Errorf("burst %s is out of range", v)
		}
	}
	if _, err := Load(Verdict, rateEnv("DASTUR_VERDICT_LIMITS_RATE_REQUESTS_PER_SECOND=1000000", "DASTUR_VERDICT_LIMITS_RATE_BURST=0")); err != nil {
		t.Errorf("the largest rate and a burst of zero are valid: %v", err)
	}
}

func hasWarning(warnings []string, part string) bool {
	for _, w := range warnings {
		if strings.Contains(w, part) {
			return true
		}
	}
	return false
}

// A burst without a rate does nothing, which the startup log says; it is
// not an error.
func TestBurstWithoutRateIsAWarning(t *testing.T) {
	cfg, err := Load(Verdict, rateEnv("DASTUR_VERDICT_LIMITS_RATE_BURST=5"))
	if err != nil {
		t.Fatalf("a burst without a rate is valid: %v", err)
	}
	if !hasWarning(cfg.Warnings(), "limits.rate.burst is set but limits.rate.requestsPerSecond is 0") {
		t.Errorf("the warning is missing: %v", cfg.Warnings())
	}
	cfg, err = Load(Verdict, rateEnv("DASTUR_VERDICT_LIMITS_RATE_REQUESTS_PER_SECOND=2", "DASTUR_VERDICT_LIMITS_RATE_BURST=5"))
	if err != nil {
		t.Fatal(err)
	}
	if hasWarning(cfg.Warnings(), "limits.rate") {
		t.Errorf("a rate with a burst needs no warning: %v", cfg.Warnings())
	}
}

// OnReload hands the valid configuration to the owner of a setting, and a
// change the owner applied is not reported as "nothing changed".
func TestOnReloadHookSeesTheValidConfiguration(t *testing.T) {
	cfg, file, log, out := reloadable(t, reloadFile("10s", "warn"))
	calls := 0
	var seen *Config
	cfg.OnReload(func(next *Config) bool {
		calls++
		seen = next
		return true
	})
	if err := os.WriteFile(file, []byte(reloadFile("10s", "warn")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Reload(Source{File: file}, log); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || seen == nil || seen.String("log.level") != "warn" {
		t.Fatalf("the hook is called once with the new configuration: calls %d", calls)
	}
	if strings.Contains(out.String(), "nothing changed") {
		t.Errorf("a hook that applied a change is not reported as nothing changed: %s", out)
	}
}

func TestOnReloadHookIsNotCalledForAnInvalidFile(t *testing.T) {
	cfg, file, log, _ := reloadable(t, reloadFile("10s", "warn"))
	calls := 0
	cfg.OnReload(func(*Config) bool { calls++; return false })
	bad := filepath.Clean(file)
	if err := os.WriteFile(bad, []byte("verdict:\n  limits: { rate: { requestsPerSecond: -1 } }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Reload(Source{File: bad}, log); err == nil {
		t.Fatal("an invalid file is an error")
	}
	if calls != 0 {
		t.Errorf("an invalid file changes nothing, so no owner is asked: %d calls", calls)
	}
}
