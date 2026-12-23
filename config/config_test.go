package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testKey = "0123456789abcdef0123"

func TestEnvNameDerivation(t *testing.T) {
	for path, want := range map[string]string{
		"verdict.sync.interval":                       "DASTUR_VERDICT_SYNC_INTERVAL", // the ADR-007 example
		"verdict.interfaces.http.maxRequestBytes":     "DASTUR_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES",
		"verdict.interfaces.http.auth.apiKey":         "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY",
		"verdict.interfaces.grpc.adapters.extAuthz":   "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ",
		"studio.registry.databaseUrl":                 "DASTUR_STUDIO_REGISTRY_DATABASE_URL",
		"studio.auth.allowUnauthenticatedNonLoopback": "DASTUR_STUDIO_AUTH_ALLOW_UNAUTHENTICATED_NON_LOOPBACK",
	} {
		if got := EnvName(path); got != want {
			t.Errorf("EnvName(%s) = %s, want %s", path, got, want)
		}
	}
	opts, err := Options()
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) < 40 {
		t.Fatalf("expected the full option list, found %d options", len(opts))
	}
	for _, o := range opts {
		if o.Description == "" {
			t.Errorf("%s has no description", o.Path)
		}
		if !o.HasDefault && !o.Required {
			t.Errorf("%s has neither a default nor x-required", o.Path)
		}
		if o.Type == "" {
			t.Errorf("%s has no type", o.Path)
		}
	}
}

func TestInterfaceFlagDefaults(t *testing.T) {
	// ADR-016: only the reference HTTP interface and the operations
	// interface are on by default.
	cfg, err := Load(Verdict, Source{Env: []string{"DASTUR_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest"}})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"interfaces.http.enabled": true, "interfaces.http.endpoints.decide": true, "interfaces.http.endpoints.batch": false,
		"interfaces.http.adapters.authzen": false, "interfaces.grpc.enabled": false, "interfaces.grpc.adapters.extAuthz": false,
		"interfaces.management.enabled": true, "sync.push.enabled": false,
	} {
		if cfg.Bool(path) != want {
			t.Errorf("default of verdict.%s = %v, want %v", path, cfg.Bool(path), want)
		}
	}
	scfg, err := Load(Studio, Source{Env: []string{"DASTUR_STUDIO_REGISTRY_STORE=memory", "DASTUR_STUDIO_AUTH_TOKEN=" + testKey}})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"interfaces.api.enabled": true, "interfaces.ui.enabled": true, "interfaces.bundles.enabled": true, "distribution.push.sse.enabled": false,
	} {
		if scfg.Bool(path) != want {
			t.Errorf("default of studio.%s = %v, want %v", path, scfg.Bool(path), want)
		}
	}
}

// exampleCase is one file under examples/ with the environment it needs to load.
type exampleCase struct {
	file, component string
	env             []string
}

// validExampleCases lists every example configuration and its secrets.
func validExampleCases(t *testing.T) []exampleCase {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte(testKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []exampleCase{
		{"examples/verdict.yaml", Verdict, []string{"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY_FILE=" + keyFile}},
		{"examples/verdict-sidecar.json", Verdict, nil},
		{"examples/verdict-offline.yaml", Verdict, nil},
		{"examples/studio.yaml", Studio, []string{"DASTUR_STUDIO_REGISTRY_DATABASE_URL=postgres://u:p@db:5432/dastur", "DASTUR_STUDIO_AUTH_TOKEN_FILE=" + keyFile, "DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY_FILE=" + keyFile}},
		{"examples/mirror.yaml", Mirror, []string{"DASTUR_MIRROR_UPSTREAM_API_KEY_FILE=" + keyFile, "DASTUR_MIRROR_INTERFACES_API_KEY_FILE=" + keyFile}},
		{"examples/operator.yaml", Operator, []string{"DASTUR_OPERATOR_STUDIO_TOKEN_FILE=" + keyFile}},
	}
}

func TestValidExamples(t *testing.T) {
	cases := validExampleCases(t)
	for _, c := range cases {
		cfg, err := Load(c.component, Source{File: c.file, Env: c.env})
		if err != nil {
			t.Errorf("%s should be valid: %v", c.file, err)
			continue
		}
		if strings.Contains(cfg.MaskedJSON(), testKey) || strings.Contains(cfg.MaskedJSON(), "u:p@db") {
			t.Errorf("%s: a secret appears in the masked configuration: %s", c.file, cfg.MaskedJSON())
		}
	}
	found, _ := filepath.Glob("examples/*.*")
	if len(found) != len(cases) {
		t.Errorf("examples/ has %d files, the test covers %d", len(found), len(cases))
	}
}

// The command line reads DASTUR_CLI_STUDIO_URL, DASTUR_CLI_STUDIO_TOKEN and
// DASTUR_CLI_STUDIO_TOKEN_FILE. Every component, Studio included, must ignore
// them, and must not show them as options or leak the token into the effective
// configuration. The token file is not even opened: it does not exist here.
func TestCLIVariablesAreIgnoredByEveryComponent(t *testing.T) {
	const cliToken = "cli-only-token-0123456789"
	cliEnv := []string{
		"DASTUR_CLI_STUDIO_URL=http://127.0.0.1:18400",
		"DASTUR_CLI_STUDIO_TOKEN=" + cliToken,
		"DASTUR_CLI_STUDIO_TOKEN_FILE=" + filepath.Join(t.TempDir(), "no-such-token"),
	}
	opts, err := Options()
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range opts {
		if strings.HasPrefix(o.Env(), "DASTUR_CLI_") {
			t.Errorf("%s must not be a component option", o.Env())
		}
	}
	for _, c := range validExampleCases(t) {
		env := append(append([]string{}, c.env...), cliEnv...)
		cfg, err := Load(c.component, Source{File: c.file, Env: env})
		if err != nil {
			t.Errorf("%s with the command-line variables set: %v", c.file, err)
			continue
		}
		if strings.Contains(cfg.MaskedJSON(), cliToken) {
			t.Errorf("%s: the CLI token appears in the effective configuration", c.file)
		}
	}
}

// Only the three exact command-line names are known. Other names that carry a
// component's prefix or the DASTUR_ prefix are still refused, the old
// DASTUR_STUDIO_URL and DASTUR_STUDIO_TOKEN included, and so are near misses
// of the command-line names such as a plural token file. The value of a refused
// name never appears in the error.
func TestOnlyTheCLINamesAreKnown(t *testing.T) {
	const secret = "must-not-leak-0123456789"
	refused := []string{
		"DASTUR_STUDIO_URL",
		"DASTUR_STUDIO_TOKEN",
		"DASTUR_STUDIO_NONSENSE",
		"DASTUR_STUDIO_URL_FILE",
		"DASTUR_STUDIO_TOKENS",
		"DASTUR_STUDIO_TOKEN_FILE",
		"DASTUR_CLI_STUDIO_TOKEN_FILES",
		"DASTUR_CLI_STUDIO_TOKENFILE",
		"DASTUR_LOG_LEVEL",
	}
	for _, component := range []string{Verdict, Studio, Mirror, Operator} {
		for _, name := range refused {
			_, err := Load(component, Source{Env: []string{name + "=" + secret}})
			if err == nil || !strings.Contains(err.Error(), "unknown environment variable "+name) {
				t.Errorf("%s: %s must be refused, got %v", component, name, err)
			}
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("%s: the value of %s appears in the error: %v", component, name, err)
			}
		}
	}
}

func TestInvalidExamples(t *testing.T) {
	want := map[string]struct{ component, message string }{
		"unknown-flag":                         {Verdict, "unknown option verdict.interfaces.websocket.enabled"},
		"no-decision-interface":                {Verdict, "no decision interface is enabled"},
		"missing-sync-url":                     {Verdict, "verdict.sync.url is required"},
		"save-bundle-without-file":             {Verdict, "verdict.sync.saveBundle needs both"},
		"wrong-type":                           {Verdict, "verdict.interfaces.http.maxRequestBytes: expected an integer"},
		"bad-duration":                         {Verdict, "verdict.sync.interval"},
		"guardrail-without-policy":             {Verdict, "adapters.guardrail needs a policy"},
		"authzen-without-policy":               {Verdict, "verdict.interfaces.http.adapters.authzen needs a policy to answer with"},
		"opa-without-policies":                 {Verdict, "verdict.interfaces.http.adapters.opa needs a path table"},
		"push-without-stream-url":              {Verdict, "verdict.sync.push.url is required"},
		"studio-push-without-bundles":          {Studio, "studio.distribution.push.sse.enabled needs studio.interfaces.bundles.enabled"},
		"jwt-without-issuer":                   {Verdict, "verdict.interfaces.http.auth.jwt.issuer is required when the authentication mode is jwt"},
		"mtls-without-tls":                     {Verdict, "mtls needs TLS on this listener"},
		"studio-oidc-without-audience":         {Studio, "studio.auth.oidc.audience is required when the authentication mode is oidc"},
		"unauthenticated-non-loopback":         {Verdict, "needs an explicit acknowledgment"},
		"management-non-loopback":              {Verdict, "verdict.interfaces.management.allowUnauthenticatedNonLoopback: true"},
		"api-key-missing":                      {Verdict, "needs a key of at least 16 characters"},
		"tls-without-certificate":              {Verdict, "required when TLS is enabled"},
		"mgmt-tls-without-certificate":         {Verdict, "verdict.interfaces.management.tls.certFile is required when TLS is enabled"},
		"studio-postgres-without-url":          {Studio, "studio.registry.databaseUrl is required when studio.registry.store is postgres"},
		"studio-token-missing":                 {Studio, "needs a token of at least 16 characters"},
		"studio-review-without-people":         {Studio, "studio.review.required needs studio.auth.mode oidc"},
		"studio-review-unknown-environment":    {Studio, "'prd' is not an environment of this Studio"},
		"studio-protected-unknown-environment": {Studio, "studio.protectedEnvironments: 'prd' is not an environment of this Studio"},
		"studio-nothing-served":                {Studio, "all disabled"},
		"ship-without-store-url":               {Verdict, "verdict.decisionLog.ship.url is required"},
		"studio-decisions-without-bundles":     {Studio, "studio.decisions.enabled needs studio.interfaces.bundles.enabled"},
		"unknown-top-level-key":                {Verdict, `unknown top-level key "gateway"`},
		"unknown-empty-section":                {Verdict, "unknown option verdict.interfaces.grcp"},
		"unknown-key-other-component":          {Verdict, "unknown option studio.nonsense"},
		"decide-endpoint-off":                  {Verdict, "no decision interface is enabled"},
		"port-out-of-range":                    {Verdict, "port between 0 and 65535"},
		"same-listen-address":                  {Verdict, "both listen on 127.0.0.1:8080"},
		"studio-open-bundle-endpoint":          {Studio, "the bundle endpoint is open"},
		"open-socket":                          {Verdict, "a Unix socket that every local user can open"},
		"studio-short-bundle-key":              {Studio, "studio.interfaces.bundles.apiKey needs at least 16 characters"},
		"mirror-without-upstream":              {Mirror, "mirror.upstream.url is required"},
		"operator-without-studio":              {Operator, "operator.studio.url is required"},
	}
	files, _ := filepath.Glob("examples/invalid/*.yaml")
	if len(files) != len(want) {
		t.Errorf("examples/invalid has %d files, the test expects %d", len(files), len(want))
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".yaml")
		w, ok := want[name]
		if !ok {
			t.Errorf("%s has no expectation", f)
			continue
		}
		_, err := Load(w.component, Source{File: f})
		if err == nil {
			t.Errorf("%s must stop startup", f)
			continue
		}
		if !strings.Contains(err.Error(), w.message) {
			t.Errorf("%s: message should contain %q, got:\n%v", f, w.message, err)
		}
	}
}

func TestPrecedence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.yaml")
	os.WriteFile(file, []byte("verdict:\n  sync: { url: http://file/b, interval: 20s, timeout: 7s }\n  log: { level: warn }\n"), 0o600)
	cfg, err := Load(Verdict, Source{
		Env:  []string{"DASTUR_CONFIG_FILE=" + file, "DASTUR_VERDICT_SYNC_INTERVAL=30s", "DASTUR_VERDICT_LOG_LEVEL=error", "UNRELATED=1", "DASTUR_STUDIO_AUTH_TOKEN=x"},
		Args: []string{"--verdict.log.level=debug"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"decisionLog.sink": "stdout", // default
		"sync.timeout":     "7s",     // file over default
		"sync.interval":    "30s",    // env over file
		"log.level":        "debug",  // flag over env
	} {
		if got := cfg.String(path); got != want {
			t.Errorf("verdict.%s = %q, want %q", path, got, want)
		}
	}
	if cfg.Sources["verdict.log.level"] != "flag" || cfg.Sources["verdict.sync.timeout"] != "file" || cfg.Sources["verdict.sync.interval"] != "env" {
		t.Errorf("sources not recorded: %v", cfg.Sources)
	}
	if cfg.Duration("sync.interval").Seconds() != 30 {
		t.Errorf("duration not parsed")
	}
}

func TestNothingIsIgnoredSilently(t *testing.T) {
	base := "DASTUR_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest"
	for name, src := range map[string]Source{
		"unknown environment variable DASTUR_VERDICT_INTERFACES_WEBSOCKET_ENABLED": {Env: []string{base, "DASTUR_VERDICT_INTERFACES_WEBSOCKET_ENABLED=true"}},
		"unknown flag --verdict.interfaces.websocket.enabled":                      {Env: []string{base}, Args: []string{"--verdict.interfaces.websocket.enabled=true"}},
		"expected true or false":                                    {Env: []string{base, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=yes"}},
		"adapters.guardrail needs a policy":                         {Env: []string{base, "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true"}},
		"no decision interface is enabled":                          {Env: []string{base, "DASTUR_VERDICT_INTERFACES_HTTP_ENABLED=false"}},
		"unknown environment variable DASTUR_VERDICT_SYNC_URL_FILE": {Env: []string{base, "DASTUR_VERDICT_SYNC_URL_FILE=/x"}},
		"unknown environment variable DASTUR_VERDIKT_LOG_LEVEL":     {Env: []string{base, "DASTUR_VERDIKT_LOG_LEVEL=debug"}},
		"unknown environment variable DASTUR_LOG_LEVEL":             {Env: []string{base, "DASTUR_LOG_LEVEL=debug"}},
		"unknown environment variable DASTUR_STUDIO_NONSENSE":       {Env: []string{base, "DASTUR_STUDIO_NONSENSE=1"}},
	} {
		_, err := Load(Verdict, src)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("want an error containing %q, got %v", name, err)
		}
	}
}

func TestOtherComponentAndEmptySectionsAreAccepted(t *testing.T) {
	f := filepath.Join(t.TempDir(), "c.yaml")
	os.WriteFile(f, []byte("verdict:\n  log:\n  sync: { url: http://s/v1/bundles/latest }\nstudio:\n  log: { level: debug }\n"), 0o600)
	c, err := Load(Verdict, Source{File: f, Env: []string{"DASTUR_STUDIO_LOG_LEVEL=warn"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.String("log.level") != "info" {
		t.Errorf("an empty section must leave defaults: %s", c.String("log.level"))
	}
	var managementWarned bool
	c, err = Load(Verdict, Source{Env: []string{"DASTUR_VERDICT_SYNC_URL=http://s/b", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=0.0.0.0:9090", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_ALLOW_UNAUTHENTICATED_NON_LOOPBACK=true"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range c.Warnings() {
		managementWarned = managementWarned || strings.Contains(w, "interfaces.management.listen")
	}
	if !managementWarned {
		t.Error("a non-loopback operations listener must warn")
	}
}

func TestGrpcOnlyIsAllowed(t *testing.T) {
	_, err := Load(Verdict, Source{Env: []string{"DASTUR_VERDICT_SYNC_URL=http://s/b", "DASTUR_VERDICT_INTERFACES_HTTP_ENABLED=false", "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true"}})
	if err != nil {
		t.Fatalf("gRPC as the only decision interface is valid: %v", err)
	}
}

func TestAcknowledgedUnauthenticatedAccessWarns(t *testing.T) {
	cfg, err := Load(Verdict, Source{Env: []string{"DASTUR_VERDICT_SYNC_URL=http://s/b", "DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=0.0.0.0:8080", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_ALLOW_UNAUTHENTICATED_NON_LOOPBACK=true"}})
	if err != nil {
		t.Fatal(err)
	}
	if w := cfg.Warnings(); len(w) != 1 || !strings.Contains(w[0], "allowUnauthenticatedNonLoopback is true") {
		t.Errorf("expected the acknowledgment to be warned about, got %v", w)
	}
}

// A bundle address without TLS is allowed and warned about: without
// trusted keys whoever answers for it decides the policies, and a key sent
// to it travels in the clear. Loopback and https addresses are quiet.
func TestPlainHTTPBundleAddressWarns(t *testing.T) {
	for _, tc := range []struct {
		env  []string
		want []string
	}{
		{[]string{"DASTUR_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest"}, nil},
		{[]string{"DASTUR_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest", "DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true"}, []string{"sync.trustedKeys is empty"}},
		{[]string{"DASTUR_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest", "DASTUR_VERDICT_SYNC_API_KEY=0123456789abcdef0123"}, []string{"sent to it unencrypted"}},
		{[]string{"DASTUR_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest", "DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true", "DASTUR_VERDICT_SYNC_API_KEY=0123456789abcdef0123"}, []string{"sync.trustedKeys is empty", "sent to it unencrypted"}},
		{[]string{"DASTUR_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest", "DASTUR_VERDICT_SYNC_TRUSTED_KEYS=ed25519:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}, nil},
		{[]string{"DASTUR_VERDICT_SYNC_URL=https://studio.example.com/v1/bundles/latest", "DASTUR_VERDICT_SYNC_API_KEY=0123456789abcdef0123"}, nil},
		{[]string{"DASTUR_VERDICT_SYNC_URL=http://127.0.0.1:8081/v1/bundles/latest", "DASTUR_VERDICT_SYNC_API_KEY=0123456789abcdef0123"}, nil},
	} {
		cfg, err := Load(Verdict, Source{Env: tc.env})
		if err != nil {
			t.Fatal(err)
		}
		got := cfg.Warnings()
		if len(got) != len(tc.want) {
			t.Errorf("%v: warnings %v, want %d", tc.env, got, len(tc.want))
			continue
		}
		for i, w := range tc.want {
			if !strings.Contains(got[i], w) {
				t.Errorf("%v: warning %q should contain %q", tc.env, got[i], w)
			}
		}
	}
}

func TestReferenceIsCurrent(t *testing.T) {
	want, err := Reference()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../docs/configuration.md")
	if err != nil {
		t.Fatalf("docs/configuration.md is missing; run `go run ./config/cmd/configdoc`: %v", err)
	}
	if string(got) != want {
		t.Fatal("docs/configuration.md is stale; run `go run ./config/cmd/configdoc` from the repository root")
	}
	opts, _ := Options()
	for _, o := range opts {
		if !strings.Contains(want, "| `"+o.Path+"` | `"+o.Env()+"` |") {
			t.Errorf("the reference does not list %s", o.Path)
		}
	}
}

func TestBuiltInProfiles(t *testing.T) {
	profiles, err := LoadProfiles("")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Profile{}
	for _, p := range profiles {
		byID[p.ID] = p
	}
	if len(profiles) != 3 || byID["guardrail"].ID == "" || byID["authorization"].ID == "" || byID["business-rule"].ID == "" {
		t.Fatalf("expected the three built-in profiles, got %v", profiles)
	}
	outcome := func(id string) any { return byID[id].Template["default"].(map[string]any)["outcome"] }
	if outcome("guardrail") != "ALLOW" || outcome("authorization") != "DENY" {
		t.Errorf("defaults: guardrail %v (want ALLOW), authorization %v (want DENY)", outcome("guardrail"), outcome("authorization"))
	}
	br := byID["business-rule"]
	if _, set := br.Template["default"]; set || len(br.AuthorMustSet) != 1 || br.AuthorMustSet[0]["field"] != "default" {
		t.Errorf("the business-rule profile must leave the default to the author")
	}
}

// TestFourthProfileNeedsNoCodeChange drops a new profile file into a
// directory and expects it to be served next to the built-in ones.
func TestFourthProfileNeedsNoCodeChange(t *testing.T) {
	dir := t.TempDir()
	routing := `id: routing
name: Routing
description: Picks a queue or a route.
template:
  scope: { kind: routing }
  inputSchema: { type: object }
  language: cel@1
  outcomeType: { kind: value, schema: { type: string } }
  body:
    kind: ruleSet
    combinator: first-match
    rules:
      - id: example-rule
        when: 'false'
        then: { outcome: general }
  default: { outcome: general }
  onIndeterminate: error
  mode: enforce
`
	if err := os.WriteFile(filepath.Join(dir, "routing.yaml"), []byte(routing), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles, err := LoadProfiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 4 || profiles[3].ID != "routing" || profiles[3].BuiltIn {
		t.Fatalf("expected four profiles with routing last, got %+v", profiles)
	}
	// A broken profile is refused, with the file named.
	os.WriteFile(filepath.Join(dir, "broken.yaml"), []byte(strings.Replace(routing, "id: routing", "id: broken", 1)+"  extra: true\n"), 0o600)
	if _, err := LoadProfiles(dir); err == nil || !strings.Contains(err.Error(), "broken.yaml") {
		t.Fatalf("a profile whose template is not a valid policy must be refused, got %v", err)
	}
}

// NFR-4: with the defaults, a Verdict that only polls asks for the bundle
// often enough that a new one is active within 30 s, with the time one poll
// may take included.
func TestDefaultPollingMeetsThePropagationTarget(t *testing.T) {
	cfg, err := Load(Verdict, Source{Env: []string{"DASTUR_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest"}})
	if err != nil {
		t.Fatal(err)
	}
	if worst := cfg.Duration("sync.interval") + cfg.Duration("sync.timeout"); worst <= 0 || worst > 30*time.Second {
		t.Errorf("default sync.interval + sync.timeout = %s, NFR-4 allows 30s", worst)
	}
}

// The operations interface takes the same TLS options as the decision
// listeners (FR-8.5): off by default, and a certificate and key when on.
func TestManagementTLSOptions(t *testing.T) {
	base := []string{"DASTUR_VERDICT_SYNC_URL=http://s/b", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_ALLOW_UNAUTHENTICATED_NON_LOOPBACK=true"}
	cfg, err := Load(Verdict, Source{Env: base})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bool("interfaces.management.tls.enabled") {
		t.Error("TLS on the operations interface must be off by default")
	}
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{"enabled without certificate and key", []string{"DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_ENABLED=true"}, "verdict.interfaces.management.tls.certFile is required"},
		{"enabled without key", []string{"DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_ENABLED=true", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_CERT_FILE=/run/c.pem"}, "verdict.interfaces.management.tls.keyFile is required"},
	} {
		_, err := Load(Verdict, Source{Env: append(append([]string{}, base...), tc.env...)})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", tc.name, tc.want, err)
		}
	}
	on := append(append([]string{}, base...), "DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_ENABLED=true",
		"DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_CERT_FILE=/run/c.pem", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_KEY_FILE=/run/k.pem")
	if _, err := Load(Verdict, Source{Env: on}); err != nil {
		t.Errorf("TLS with a certificate and a key must load: %v", err)
	}
}

// The operations interface has no authentication, so a non-loopback
// address (or a Unix socket every local user can open) needs the
// acknowledgment (ADR-041); a disabled interface and loopback do not.
func TestManagementNonLoopbackNeedsAcknowledgment(t *testing.T) {
	base := []string{"DASTUR_VERDICT_SYNC_URL=http://s/b"}
	ack := "DASTUR_VERDICT_INTERFACES_MANAGEMENT_ALLOW_UNAUTHENTICATED_NON_LOOPBACK=true"
	for _, tc := range []struct {
		name string
		env  []string
		ok   bool
	}{
		{"loopback", nil, true},
		{"non-loopback", []string{"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=0.0.0.0:9090"}, false},
		{"non-loopback acknowledged", []string{"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=0.0.0.0:9090", ack}, true},
		{"non-loopback disabled", []string{"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=0.0.0.0:9090", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_ENABLED=false"}, true},
		{"open socket", []string{"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=unix:/tmp/m.sock", "DASTUR_VERDICT_INTERFACES_SOCKET_MODE=0666"}, false},
		{"open socket acknowledged", []string{"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=unix:/tmp/m.sock", "DASTUR_VERDICT_INTERFACES_SOCKET_MODE=0666", ack}, true},
		{"private socket", []string{"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=unix:/tmp/m.sock", "DASTUR_VERDICT_INTERFACES_SOCKET_MODE=0660"}, true},
	} {
		_, err := Load(Verdict, Source{Env: append(append([]string{}, base...), tc.env...)})
		if tc.ok && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.ok && (err == nil || !strings.Contains(err.Error(), "verdict.interfaces.management.allowUnauthenticatedNonLoopback: true")) {
			t.Errorf("%s: want the acknowledgment error, got %v", tc.name, err)
		}
	}
}
