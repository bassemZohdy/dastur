package verdict

import (
	"context"
	"reflect"
	"testing"
)

const opaKey = "opa-key-0123456789"

// opaStart runs Verdict with the OPA endpoint on, the paths of the test
// and any more settings.
func opaStart(t *testing.T, env ...string) string {
	t.Helper()
	env = append([]string{"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=acct/decision=account-access, doc/allow=document-access",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + opaKey}, env...)
	rt, src, _ := start(t, env...)
	src.Set(buildBundle(t, authzenPolicies()...))
	rt.SyncOnce(context.Background())
	return "http://" + rt.Addr(InterfaceHTTP) + "/v1/data/"
}

func opaInput(subject, owner, action string) map[string]any {
	r := authzenRequest(subject, "account", owner, action)
	return map[string]any{"input": r}
}

// ADR-043: a client of OPA reads {"result": ...} and {} for no value, and
// OPA's envelope for what failed.
func TestOPAEndpoint(t *testing.T) {
	base := opaStart(t)
	ask := func(path string, body any) (int, map[string]any) {
		t.Helper()
		s, m, _ := httpDo(t, "POST", base+path, opaKey, body)
		return s, m
	}
	// A boolean outcome is true or false, a value is the outcome as it is.
	if s, m := ask("doc/allow", opaInput("alice", "x", "read")); s != 200 || !reflect.DeepEqual(m, map[string]any{"result": true}) {
		t.Errorf("boolean: %d %v", s, m)
	}
	if s, m := ask("acct/decision", opaInput("alice", "alice", "can_read")); s != 200 || !reflect.DeepEqual(m, map[string]any{"result": "PERMIT"}) {
		t.Errorf("value: %d %v", s, m)
	}
	// No policy applied: undefined.
	if s, m := ask("doc/allow", opaInput("alice", "x", "write")); s != 200 || len(m) != 0 {
		t.Errorf("undefined: %d %v", s, m)
	}
	// INDETERMINATE and ESCALATE are errors in OPA's envelope.
	broken := map[string]any{"input": map[string]any{"subject": map[string]any{"type": "user", "id": "a"}, "resource": map[string]any{}, "action": map[string]any{"name": "read"}}}
	broken["input"].(map[string]any)["subject"] = map[string]any{}
	if s, m := ask("doc/allow", broken); s != 500 || m["code"] != "internal_error" || m["message"] == "" {
		t.Errorf("INDETERMINATE: %d %v", s, m)
	}
	if s, m := ask("acct/decision", opaInput("bob", "alice", "break")); s != 503 || m["code"] != "unavailable" {
		t.Errorf("ESCALATE: %d %v", s, m)
	}
	// Failures of the request.
	for name, c := range map[string]struct {
		path   string
		body   any
		key    string
		status int
		code   string
	}{
		"not in the table": {"other/path", opaInput("a", "a", "read"), opaKey, 404, "not_found"},
		"wrong input":      {"doc/allow", map[string]any{"input": []any{1}}, opaKey, 400, "invalid_argument"},
		"other member":     {"doc/allow", map[string]any{"input": map[string]any{}, "x": 1}, opaKey, 400, "invalid_argument"},
		"not JSON":         {"doc/allow", []byte(`{"input":`), opaKey, 400, "invalid_argument"},
		"explain":          {"doc/allow?explain=full", opaInput("a", "a", "read"), opaKey, 400, "invalid_argument"},
		"no key":           {"doc/allow", opaInput("a", "a", "read"), "wrong-key-0123456789", 401, "unauthorized"},
		// An absent input is {}, which the policy's input schema refuses: an
		// error and not an undefined document (ADR-043).
		"absent input": {"doc/allow", map[string]any{}, opaKey, 500, "internal_error"},
	} {
		if s, m, _ := httpDo(t, "POST", base+c.path, c.key, c.body); s != c.status || m["code"] != c.code {
			t.Errorf("%s: %d %v", name, s, m)
		}
	}
	if s, _, h := httpDo(t, "GET", base+"doc/allow", opaKey, nil); s != 405 || h.Get("Allow") != "POST" {
		t.Errorf("GET: %d", s)
	}
}

// The result of an outcome that is not a boolean is a setting, for all
// paths and for one path.
func TestOPAResultShape(t *testing.T) {
	for name, c := range map[string]struct {
		env  []string
		want map[string]any
	}{
		"value by default":  {nil, map[string]any{"result": "STEP_UP"}},
		"boolean":           {[]string{"DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_RESULT_SHAPE=boolean"}, map[string]any{"result": false}},
		"boolean for path":  {[]string{"DASTUR_VERDICT_INTERFACES_HTTP_OPA_RESULT_SHAPES=acct/decision=boolean"}, map[string]any{"result": false}},
		"path beats global": {[]string{"DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_RESULT_SHAPE=boolean", "DASTUR_VERDICT_INTERFACES_HTTP_OPA_RESULT_SHAPES=acct/decision=value"}, map[string]any{"result": "STEP_UP"}},
	} {
		base := opaStart(t, c.env...)
		in := opaInput("bob", "alice", "can_read")
		in["input"].(map[string]any)["context"] = map[string]any{"night": true}
		if s, m, _ := httpDo(t, "POST", base+"acct/decision", opaKey, in); s != 200 || !reflect.DeepEqual(m, c.want) {
			t.Errorf("%s: %d %v", name, s, m)
		}
		// A boolean outcome stays as it is under either shape.
		if s, m, _ := httpDo(t, "POST", base+"doc/allow", opaKey, opaInput("alice", "x", "read")); s != 200 || m["result"] != true {
			t.Errorf("%s: boolean outcome: %d %v", name, s, m)
		}
	}
}

// INDETERMINATE and ESCALATE answer as the settings say.
func TestOPAFailureSettings(t *testing.T) {
	broken := map[string]any{"input": map[string]any{"subject": map[string]any{}, "resource": map[string]any{}, "action": map[string]any{"name": "read"}}}
	escalate := opaInput("bob", "alice", "break")
	const env = "DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_"
	for _, c := range []struct {
		setting, value string
		status         int
		want           map[string]any // nil: an error envelope
	}{
		{"ON_INDETERMINATE", "error", 500, nil},
		{"ON_INDETERMINATE", "undefined", 200, map[string]any{}},
		{"ON_INDETERMINATE", "false", 200, map[string]any{"result": false}},
		{"ON_ESCALATE", "error", 503, nil},
		{"ON_ESCALATE", "undefined", 200, map[string]any{}},
		{"ON_ESCALATE", "false", 200, map[string]any{"result": false}},
	} {
		base := opaStart(t, env+c.setting+"="+c.value)
		path, body := "doc/allow", any(broken)
		if c.setting == "ON_ESCALATE" {
			path, body = "acct/decision", escalate
		}
		s, m, _ := httpDo(t, "POST", base+path, opaKey, body)
		if s != c.status || (c.want != nil && !reflect.DeepEqual(m, c.want)) || (c.want == nil && m["code"] == nil) {
			t.Errorf("%s=%s: %d %v", c.setting, c.value, s, m)
		}
	}
}

func TestOPAValidate(t *testing.T) {
	if err := (AdapterBehavior{OnIndeterminate: BehaviorUndefined, OnEscalate: BehaviorFalse, ResultShape: ShapeBoolean}).ValidateOPA(); err != nil {
		t.Error(err)
	}
	if err := (AdapterBehavior{OnEscalate: BehaviorDeny}).ValidateOPA(); err == nil {
		t.Error("deny is not a value of this endpoint")
	}
	if err := (AdapterBehavior{OnEscalate: BehaviorUndefined}).Validate(); err == nil {
		t.Error("undefined is not a value of the yes/no adapters")
	}
}

// The bundle layer (FEAT-017.2) reaches the OPA endpoint: the `adapters.opa`
// member of the policy that answered sets the answer for a shadow-only
// policy, and platform configuration wins over it.
func TestOPABundleLayer(t *testing.T) {
	for _, c := range []struct {
		name     string
		member   map[string]any
		platform []string
		want     any
	}{
		{"default is no", nil, nil, false},
		{"the bundle allows", map[string]any{"opa": map[string]any{"onShadowOnly": "allow"}}, nil, true},
		{"platform overrides the bundle", map[string]any{"opa": map[string]any{"onShadowOnly": "allow"}}, []string{"DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_ON_SHADOW_ONLY=deny"}, false},
		{"another adapter's member is not used", map[string]any{"guardrail": map[string]any{"onShadowOnly": "allow"}}, nil, false},
	} {
		env := append([]string{"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA=true",
			"DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=shadow/x=only-shadow",
			"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + opaKey}, c.platform...)
		rt, src, _ := start(t, env...)
		doc := behaviorPolicy(t, "only-shadow", "shadow", "error")
		if c.member != nil {
			doc["adapters"] = c.member
		}
		src.Set(buildBundle(t, doc))
		rt.SyncOnce(context.Background())
		s, m, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/data/shadow/x", opaKey, opaInput("bob", "alice", "read"))
		if s != 200 || m["result"] != c.want {
			t.Errorf("%s: %d %v, want result %v", c.name, s, m, c.want)
		}
	}
}
