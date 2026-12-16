package studio

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// FEAT-022.2: a node's report is a claim by a holder of the bundle key.
func TestParseModelsHeaderDropsHostileInput(t *testing.T) {
	if got := parseModelsHeader(`{"m":[{"n":"jev","s":"healthy","c":10,"f":1,"l":40,"i":"jev-1.14.0","p":"ok"}],"more":3}`); len(got) != 1 ||
		got[0].Name != "jev" || got[0].State != "healthy" || got[0].Calls != 10 || got[0].Failures != 1 || got[0].LatencyMs != 40 || got[0].Identity != "jev-1.14.0" || got[0].Probe != "ok" {
		t.Errorf("a good report: %+v", got)
	}
	var many []string
	for i := 0; i < 10000; i++ {
		many = append(many, fmt.Sprintf(`{"n":"m%d","s":"healthy"}`, i))
	}
	for name, header := range map[string]string{
		"not json":   "this is not json",
		"empty":      "",
		"a megabyte": `{"m":[{"n":"` + strings.Repeat("x", 1<<20) + `","s":"healthy"}]}`,
		"an array":   `[1,2,3]`,
		"no m":       `{"more":4}`,
		"10000":      `{"m":[` + strings.Join(many, ",") + `]}`,
	} {
		got := parseModelsHeader(header)
		if name == "10000" {
			// Too large for a header: nothing is kept, and certainly not 10,000 entries.
			if len(got) > maxModelsPerInstance {
				t.Errorf("%s: %d entries kept", name, len(got))
			}
			continue
		}
		if len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// Entries over the cap, within the size of a header, are cut to the cap.
	var small []string
	for i := 0; i < 100; i++ {
		small = append(small, fmt.Sprintf(`{"n":"m%d","s":"healthy"}`, i))
	}
	if got := parseModelsHeader(`{"m":[` + strings.Join(small[:60], ",") + `]}`); len(got) != maxModelsPerInstance {
		t.Errorf("cap: %d", len(got))
	}
	// Malformed entries go; the rest stays. Names are cleaned, bounded and
	// listed once; states are one of the six.
	got := parseModelsHeader(`{"m":[
		{"n":"a\u0000b\u001b[31m\r\n","s":"healthy"},
		{"n":"dup","s":"healthy"},
		{"n":"dup","s":"unreachable"},
		{"n":"badstate","s":"on-fire"},
		{"n":"","s":"healthy"},
		{"n":7,"s":"healthy"},
		{"n":"neg","s":"healthy","c":-1},
		{"n":"` + strings.Repeat("n", 500) + `","s":"degraded","i":"` + strings.Repeat("i", 500) + `","p":"bogus","l":-5},
		"nope", null, 4
	]}`)
	byName := map[string]ModelReport{}
	for _, r := range got {
		byName[r.Name] = r
		for _, c := range r.Name + r.Identity {
			if c < 0x20 || c == 0x7f {
				t.Errorf("a control character in %q", r.Name)
			}
		}
		if len(r.Name) > maxModelText || len(r.Identity) > maxModelText {
			t.Errorf("unbounded: %d %d", len(r.Name), len(r.Identity))
		}
	}
	if _, ok := byName["badstate"]; ok {
		t.Error("a state outside the six is dropped")
	}
	if byName["dup"].State != "healthy" {
		t.Errorf("the first of duplicates stays: %+v", byName["dup"])
	}
	if _, ok := byName["neg"]; ok {
		t.Error("a negative count is malformed")
	}
	if len(got) != 2 {
		t.Errorf("kept (a name that cleaning changes is dropped): %+v", got)
	}
	for _, r := range got {
		if r.State == "degraded" && (r.Probe != "none" || r.LatencyMs != 0) {
			t.Errorf("a bad probe or latency falls back: %+v", r)
		}
	}
}

func rm(instance, env string, at time.Time, models ...ModelReport) runtimeModels {
	return runtimeModels{Instance: instance, Environment: env, Reported: at, PollSeconds: 60, Models: models}
}

func rep(name, state string) ModelReport { return ModelReport{Name: name, State: state, Probe: "none"} }

func find(t *testing.T, list []ModelHealth, name, env string) ModelHealth {
	t.Helper()
	for _, h := range list {
		if h.Name == name && h.Environment == env {
			return h
		}
	}
	t.Fatalf("no %s in %s: %+v", name, env, list)
	return ModelHealth{}
}

func TestAggregateWorstStateWins(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	at := now.Add(-10 * time.Second)
	got := aggregate([]runtimeModels{
		rm("a", "prod", at, rep("jev", "healthy")),
		rm("b", "prod", at, rep("jev", "degraded")),
		rm("c", "prod", at, rep("jev", "unreachable")),
		rm("d", "prod", at, rep("jev", "healthy")),
		rm("e", "prod", at, rep("other", "healthy")),
		rm("f", "prod", at, rep("drifty", "healthy")),
		rm("g", "prod", at, rep("drifty", "drifted")),
	}, now, 60)
	h := find(t, got, "jev", "prod")
	if h.State != "unreachable" || h.Nodes["healthy"] != 2 || h.Nodes["degraded"] != 1 || h.Nodes["unreachable"] != 1 {
		t.Errorf("jev: %+v", h)
	}
	if o := find(t, got, "other", "prod"); o.State != "healthy" || o.Nodes["healthy"] != 1 {
		t.Errorf("other: %+v", o)
	}
	if d := find(t, got, "drifty", "prod"); d.State != "drifted" || fmt.Sprint(d.Drift) != "[g]" {
		t.Errorf("drift lists the instances: %+v", d)
	}
	if !h.Reported.Equal(at) {
		t.Errorf("reported: %v", h.Reported)
	}
	for _, order := range [][2]string{{"healthy", "degraded"}, {"degraded", "unreachable"}, {"unreachable", "unbound"}, {"healthy", "unknown"}} {
		g := aggregate([]runtimeModels{rm("a", "e", at, rep("m", order[1])), rm("b", "e", at, rep("m", order[0]))}, now, 60)
		if s := find(t, g, "m", "e").State; s != order[1] {
			t.Errorf("%v: %s", order, s)
		}
	}
}

func TestStaleReportIsUnknown(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	fresh, old := now.Add(-2*time.Minute), now.Add(-4*time.Minute) // three intervals of 60 s is 3 minutes
	got := aggregate([]runtimeModels{
		rm("fresh", "prod", fresh, rep("jev", "healthy")),
		rm("old", "prod", old, rep("jev", "unreachable")),
		rm("older", "prod", old, rep("only-old", "drifted")),
	}, now, 60)
	h := find(t, got, "jev", "prod")
	if h.Nodes["unknown"] != 1 || h.Nodes["healthy"] != 1 || h.Nodes["unreachable"] != 0 || h.State != "unknown" {
		t.Errorf("a stale report counts as unknown, whatever it said: %+v", h)
	}
	if o := find(t, got, "only-old", "prod"); o.State != "unknown" || len(o.Drift) != 0 {
		t.Errorf("stale drift is not listed: %+v", o)
	}
	// An instance that does not say its interval gets the default one.
	r := rm("x", "prod", old, rep("m", "healthy"))
	r.PollSeconds = 0
	if find(t, aggregate([]runtimeModels{r}, now, 600), "m", "prod").State != "healthy" {
		t.Error("the default interval is used")
	}
}

func TestEnvironmentsAreNotMixed(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	at := now.Add(-time.Second)
	got := aggregate([]runtimeModels{
		rm("a", "dev", at, rep("jev", "unreachable")),
		rm("b", "prod", at, rep("jev", "healthy")),
	}, now, 60)
	if len(got) != 2 {
		t.Fatalf("one entry for each environment: %+v", got)
	}
	if d, p := find(t, got, "jev", "dev"), find(t, got, "jev", "prod"); d.State != "unreachable" || p.State != "healthy" || p.Nodes["unreachable"] != 0 {
		t.Errorf("dev %+v prod %+v", d, p)
	}
}

func TestHealthEndpointsNeedReadPermission(t *testing.T) {
	const key = "bundle-key-0123456789abcdef"
	iss, c := newOIDCStudio(t, withNamespaces(t), "DASTUR_STUDIO_ENVIRONMENTS=dev,prod", "DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY="+key)
	admin := c.as(iss, "ada", "admin")
	if s, m, _, _ := admin.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil)); s != 200 {
		t.Fatalf("model: %d %v", s, m)
	}
	if s, m, _, _ := admin.do("PUT", "/v1/models/unused-one", screenerModel(nil)); s != 200 {
		t.Fatalf("model: %d %v", s, m)
	}
	doc := screener(t, "price-screen", "toxicity")
	doc["namespace"] = "pricing"
	if s, m, _, _ := admin.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
		t.Fatalf("policy: %d %v", s, m)
	}
	node := client{t: t, h: c.h, token: key}
	report := func(env, id, body string) {
		node.do("GET", "/v1/bundles/latest?environment="+env, nil, HeaderInstance, id, HeaderInterval, "600", HeaderModels, body)
	}
	report("dev", "n1", `{"m":[{"n":"scripted-classifier","s":"unreachable","p":"fail"},{"n":"unused-one","s":"healthy"}]}`)
	report("prod", "n2", `{"m":[{"n":"scripted-classifier","s":"healthy","c":5,"f":0,"l":12,"i":"screen-2026-01","p":"ok"}]}`)
	// A bad header never fails the poll.
	if s, _, _, _ := node.do("GET", "/v1/bundles/latest?environment=dev", nil, HeaderInstance, "n3", HeaderModels, "{{{ not json"); s >= 500 {
		t.Errorf("the poll with a bad header: %d", s)
	}

	// No credentials, and a role without read, are refused.
	if s, _, _, _ := (client{t: t, h: c.h}).do("GET", "/v1/models/scripted-classifier/health", nil); s != 401 {
		t.Errorf("anonymous: %d", s)
	}
	if s, _, _, _ := c.as(iss, "nobody", "nothing").do("GET", "/v1/environments/dev/models", nil); s != 401 && s != 403 {
		t.Errorf("no role: %d", s)
	}

	s, m, _, raw := admin.do("GET", "/v1/models/scripted-classifier/health", nil)
	if s != 200 {
		t.Fatalf("health: %d %s", s, raw)
	}
	envs := m["environments"].([]any)
	if len(envs) != 2 || envs[0].(map[string]any)["environment"] != "dev" || envs[0].(map[string]any)["state"] != "unreachable" || envs[1].(map[string]any)["state"] != "healthy" {
		t.Errorf("per environment: %s", raw)
	}
	for _, e := range envs {
		b := mustJSONBytes(e)
		conforms(t, "model health", api+"ModelHealth", b)
	}
	s, m, _, raw = admin.do("GET", "/v1/environments/dev/models", nil)
	if s != 200 || len(m["models"].([]any)) != 2 {
		t.Fatalf("an environment: %d %s", s, raw)
	}
	if s, _, _, _ := admin.do("GET", "/v1/environments/nowhere/models", nil); s != 404 {
		t.Errorf("an unknown environment: %d", s)
	}
	if s, _, _, _ := admin.do("GET", "/v1/models/never-heard-of/health", nil); s != 404 {
		t.Errorf("an unknown model: %d", s)
	}

	// A role limited to a namespace sees the models the policies of that
	// namespace use, and no other.
	pricing := c.as(iss, "pat", "viewer@pricing")
	s, m, _, raw = pricing.do("GET", "/v1/environments/dev/models", nil)
	if s != 200 || len(m["models"].([]any)) != 1 || m["models"].([]any)[0].(map[string]any)["name"] != "scripted-classifier" {
		t.Errorf("pricing sees what its policies use: %d %s", s, raw)
	}
	if s, _, _, _ := pricing.do("GET", "/v1/models/scripted-classifier/health", nil); s != 200 {
		t.Errorf("a model its policies use: %d", s)
	}
	if s, _, _, _ := pricing.do("GET", "/v1/models/unused-one/health", nil); s != 404 {
		t.Errorf("a model no policy of its namespace uses: %d", s)
	}
	security := c.as(iss, "sam", "viewer@security")
	if s, m, _, raw := security.do("GET", "/v1/environments/dev/models", nil); s != 200 || len(m["models"].([]any)) != 0 {
		t.Errorf("security uses none: %d %s", s, raw)
	}
	if s, _, _, _ := security.do("GET", "/v1/models/scripted-classifier/health", nil); s != 404 {
		t.Errorf("not visible: %d", s)
	}
}

// Names, identities and the token keep visible ASCII only. An entry whose
// name cleaning would change is dropped, not renamed into another model.
func TestParseModelsHeaderKeepsVisibleASCIIOnly(t *testing.T) {
	tok := strings.Repeat("ab", 16)
	got := parseModelsHeader(`{"t":"` + tok + `","m":[
		{"n":"jev","s":"healthy","i":"id\u202e-1\u200b","p":"ok"},
		{"n":"bidi\u202eevil","s":"healthy"},
		{"n":"zero\u200bwidth","s":"healthy"},
		{"n":"j\u0435v","s":"healthy"},
		{"n":"\u0435\u0435","s":"healthy"},
		{"n":"has space","s":"healthy"},
		{"n":"\u00e9","s":"healthy"}
	]}`)
	if len(got) != 1 || got[0].Name != "jev" || got[0].Identity != "id-1" {
		t.Fatalf("only the clean name stays, with a clean identity: %+v", got)
	}
}

// An entry that carries no probe result (p none) has not answered a check,
// whatever token the report holds.
func TestCheckedNeedsAProbeResult(t *testing.T) {
	tok := strings.Repeat("cd", 16)
	got := parseModelsHeader(`{"t":"` + tok + `","m":[{"n":"agent","s":"unknown","p":"none"},{"n":"jev","s":"healthy","p":"ok"},{"n":"bad","s":"unreachable","p":"fail"}]}`)
	by := map[string]ModelReport{}
	for _, r := range got {
		by[r.Name] = r
	}
	if by["agent"].Token != "" || by["jev"].Token != tok || by["bad"].Token != tok {
		t.Fatalf("tokens: %+v", got)
	}
	now := time.Now()
	h := aggregate([]runtimeModels{rm("n1", "dev", now, got...)}, now, 60)
	if find(t, h, "agent", "dev").tokens[tok] != 0 || find(t, h, "jev", "dev").tokens[tok] != 1 {
		t.Errorf("only models with a probe result count as checked: %+v", h)
	}
}
