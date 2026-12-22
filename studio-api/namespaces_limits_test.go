package studio

import (
	"fmt"
	"github.com/bassemZohdy/dastur/core/authn/authntest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-024 (TASK-023): a namespace can limit the evaluators its policies
// name and forbid enforcing agents; a draft that breaks either is invalid.
func TestNamespaceLimitsEvaluatorsAndAgents(t *testing.T) {
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(`
namespaces:
  - id: limited
    constraints:
      allowedEvaluators: [other-evaluator]
  - id: noagents
    constraints:
      forbidAgentEnforcement: true
  - id: open
`), 0o600); err != nil {
		t.Fatal(err)
	}
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		with := func(ns, mode string) map[string]any {
			d := agentPolicy(t, mode)
			d["namespace"] = ns
			return d
		}
		for name, tc := range map[string]struct {
			ns, mode, want string
		}{
			"an evaluator that is not allowed":      {"limited", "advisory", "[NAMESPACE_CONSTRAINT /body/rules/1/evaluator]"},
			"an agent that enforces is forbidden":   {"noagents", "enforce", "[NAMESPACE_CONSTRAINT /mode]"},
			"an agent in advisory mode is fine":     {"noagents", "advisory", "[]"},
			"a namespace without these constraints": {"open", "advisory", "[]"},
		} {
			if got := fmt.Sprint(issuesOf(t, c, with(tc.ns, tc.mode))); got != tc.want {
				t.Errorf("%s: %s, want %s", name, got, tc.want)
			}
		}
		s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": with("limited", "advisory")})
		if s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		s, m, _, _ = c.do("POST", "/v1/policies/support-reply/publish", nil)
		if s != 422 || !strings.Contains(fmt.Sprint(m), "scripted-agent") {
			t.Errorf("publishing must be refused and name the evaluator: %d %v", s, m)
		}
	})
}

// A policy cannot get around its namespace by referring to a policy that
// holds the evaluator it may not name (ADR-024): the referenced leaves are
// judged as if they were its own, to any depth, with the referencing mode.
func TestNamespaceLimitsFollowReferences(t *testing.T) {
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(`
namespaces:
  - id: limited
    constraints:
      allowedEvaluators: [other-evaluator]
  - id: noagents
    constraints:
      forbidAgentEnforcement: true
`), 0o600); err != nil {
		t.Fatal(err)
	}
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		// The policy that holds the agent leaf belongs to no namespace.
		holder := agentPolicy(t, "advisory")
		holder["id"] = "holder"
		mustPublish(t, c, holder)
		middle := agentPolicy(t, "advisory")
		middle["id"] = "middle"
		middle["body"] = map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{refTo("r", "holder")}}
		mustPublish(t, c, middle)

		referrer := func(ns, mode, target string) map[string]any {
			d := agentPolicy(t, mode)
			d["id"] = "referrer"
			d["namespace"] = ns
			d["body"] = map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{refTo("r", target)}}
			return d
		}
		for name, tc := range map[string]struct {
			ns, mode, target string
			bad              bool
		}{
			"a referenced evaluator that is not allowed":         {"limited", "advisory", "holder", true},
			"the same, two references down":                      {"limited", "advisory", "middle", true},
			"a referenced agent that the referrer would enforce": {"noagents", "enforce", "holder", true},
			"the referrer in advisory mode enforces nothing":     {"noagents", "advisory", "holder", false},
		} {
			got := fmt.Sprint(issuesOf(t, c, referrer(tc.ns, tc.mode, tc.target)))
			if has := strings.Contains(got, "NAMESPACE_CONSTRAINT"); has != tc.bad {
				t.Errorf("%s: %s", name, got)
			}
		}
	})
}

// A namespace that says what an undecidable policy answers is not undone by
// a rule set that answers otherwise for a child that cannot decide.
func TestNamespaceIndeterminateOutcomeCoversChildOutcomes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(`
namespaces:
  - id: failclosed
    constraints:
      indeterminateOutcome: [DENY]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		with := func(child any) map[string]any {
			d := agentPolicy(t, "advisory")
			d["namespace"] = "failclosed"
			d["onIndeterminate"] = map[string]any{"outcome": "DENY"}
			d["body"].(map[string]any)["onChildIndeterminate"] = child
			return d
		}
		for name, tc := range map[string]struct {
			child any
			bad   bool
		}{
			"an outcome that is not accepted":   {map[string]any{"outcome": "ALLOW"}, true},
			"an outcome that is accepted":       {map[string]any{"outcome": "DENY"}, false},
			"propagate leaves it INDETERMINATE": {"propagate", false},
		} {
			got := fmt.Sprint(issuesOf(t, c, with(tc.child)))
			if has := strings.Contains(got, "NAMESPACE_CONSTRAINT"); has != tc.bad {
				t.Errorf("%s: %s", name, got)
			}
		}
	})
}

// The same through a policy that is referenced.
func TestNamespaceIndeterminateOutcomeFollowsReferences(t *testing.T) {
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(`
namespaces:
  - id: failclosed
    constraints:
      indeterminateOutcome: [DENY]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		holder := agentPolicy(t, "advisory")
		holder["id"] = "holder"
		holder["body"].(map[string]any)["onChildIndeterminate"] = map[string]any{"outcome": "ALLOW"}
		mustPublish(t, c, holder)
		d := agentPolicy(t, "advisory")
		d["id"] = "referrer"
		d["namespace"] = "failclosed"
		d["onIndeterminate"] = map[string]any{"outcome": "DENY"}
		d["body"] = map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{refTo("r", "holder")}}
		if got := fmt.Sprint(issuesOf(t, c, d)); !strings.Contains(got, "NAMESPACE_CONSTRAINT") {
			t.Errorf("a referenced policy that answers ALLOW for a child that cannot decide: %s", got)
		}
	})
}

// onUnavailable can name a fallback evaluator, and that one is asked when
// the first does not answer: the allowlist of the namespace covers it, in
// the policy and in the policies it refers to.
func TestNamespaceAllowlistSeesTheFallbackEvaluator(t *testing.T) {
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(`
namespaces:
  - id: limited
    constraints:
      allowedEvaluators: [scripted-agent]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		withFallback := func(name string) map[string]any {
			d := agentPolicy(t, "advisory")
			d["namespace"] = "limited"
			rules := d["body"].(map[string]any)["rules"].([]any)
			rules[1].(map[string]any)["onUnavailable"] = map[string]any{"mode": "fallback", "fallback": name}
			return d
		}
		got := fmt.Sprint(issuesOf(t, c, withFallback("sneaky-agent")))
		if !strings.Contains(got, "NAMESPACE_CONSTRAINT /body/rules/1/onUnavailable/fallback") {
			t.Errorf("a fallback that is not allowed: %s", got)
		}
		if got := fmt.Sprint(issuesOf(t, c, withFallback("scripted-agent"))); strings.Contains(got, "NAMESPACE_CONSTRAINT") {
			t.Errorf("an allowed fallback: %s", got)
		}
	})
}

// A namespace that says what an undecidable policy answers is not undone by
// onUnavailable: skip hides the failure, and fixed answers by itself.
func TestNamespaceIndeterminateOutcomeCoversOnUnavailable(t *testing.T) {
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(`
namespaces:
  - id: failclosed
    constraints:
      indeterminateOutcome: [DENY]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		with := func(u map[string]any) map[string]any {
			d := agentPolicy(t, "advisory")
			d["namespace"] = "failclosed"
			d["onIndeterminate"] = map[string]any{"outcome": "DENY"}
			d["body"].(map[string]any)["rules"].([]any)[1].(map[string]any)["onUnavailable"] = u
			return d
		}
		for name, tc := range map[string]struct {
			u   map[string]any
			bad bool
		}{
			"skip is refused":                 {map[string]any{"mode": "skip"}, true},
			"fixed with another outcome":      {map[string]any{"mode": "fixed", "outcome": "ALLOW"}, true},
			"fixed with the accepted one":     {map[string]any{"mode": "fixed", "outcome": "DENY"}, false},
			"indeterminate":                   {map[string]any{"mode": "indeterminate"}, false},
			"fallback keeps it INDETERMINATE": {map[string]any{"mode": "fallback", "fallback": "scripted-agent"}, false},
		} {
			got := fmt.Sprint(issuesOf(t, c, with(tc.u)))
			if has := strings.Contains(got, "NAMESPACE_CONSTRAINT"); has != tc.bad {
				t.Errorf("%s: %s", name, got)
			}
		}
		holder := with(map[string]any{"mode": "skip"})
		holder["id"] = "holder"
		delete(holder, "namespace")
		mustPublish(t, c, holder)
		d := agentPolicy(t, "advisory")
		d["id"] = "referrer"
		d["namespace"] = "failclosed"
		d["onIndeterminate"] = map[string]any{"outcome": "DENY"}
		d["body"] = map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{refTo("r", "holder")}}
		if got := fmt.Sprint(issuesOf(t, c, d)); !strings.Contains(got, "NAMESPACE_CONSTRAINT") {
			t.Errorf("a referenced policy that skips an unavailable leaf: %s", got)
		}
	})
}

// FEAT-022.4: models constraints. The test Studio's evaluators are
// scripted-agent and scripted-classifier; the declaration decides locality.
func modelNamespaces(t *testing.T) string {
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(`
namespaces:
  - id: internal-only
    constraints:
      models: {forbidExternal: true}
  - id: failsafe
    constraints:
      models: {requireOnUnavailable: [indeterminate, fixed]}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func modelLeafPolicy(t *testing.T, ns string, u map[string]any) map[string]any {
	d := agentPolicy(t, "advisory")
	d["namespace"] = ns
	leaf := d["body"].(map[string]any)["rules"].([]any)[1].(map[string]any)
	// A declared llm is never sent the whole input (FEAT-027).
	leaf["send"] = []any{"tool"}
	if u != nil {
		leaf["onUnavailable"] = u
	}
	return d
}

func TestNamespaceForbidsExternalModels(t *testing.T) {
	file := modelNamespaces(t)
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		decl := func(locality string) map[string]any {
			return map[string]any{"kind": "llm", "locality": locality, "pinnedModel": "m-1"}
		}
		if s, m, _, raw := c.do("PUT", "/v1/models/scripted-agent", decl("external")); s != 200 {
			t.Fatalf("declare: %d %v %s", s, m, raw)
		}
		got := fmt.Sprint(issuesOf(t, c, modelLeafPolicy(t, "internal-only", nil)))
		if !strings.Contains(got, "NAMESPACE_MODEL_EXTERNAL /body/rules/1") {
			t.Errorf("an external model must be refused: %s", got)
		}
		// A fallback that is external is refused too.
		fb := modelLeafPolicy(t, "internal-only", map[string]any{"mode": "fallback", "fallback": "scripted-agent"})
		fb["body"].(map[string]any)["rules"].([]any)[1].(map[string]any)["evaluator"] = "other-agent"
		if got := fmt.Sprint(issuesOf(t, c, fb)); !strings.Contains(got, "NAMESPACE_MODEL_EXTERNAL /body/rules/1/onUnavailable/fallback") {
			t.Errorf("an external fallback must be refused: %s", got)
		}
		if got := fmt.Sprint(issuesOf(t, c, modelLeafPolicy(t, "failsafe", nil))); strings.Contains(got, "NAMESPACE_MODEL_EXTERNAL") {
			t.Errorf("a namespace without the constraint: %s", got)
		}
		if s, _, _, _ := c.do("PUT", "/v1/models/scripted-agent", decl("internal")); s != 200 {
			t.Fatalf("declare internal: %d", s)
		}
		if got := fmt.Sprint(issuesOf(t, c, modelLeafPolicy(t, "internal-only", nil))); strings.Contains(got, "NAMESPACE_MODEL_EXTERNAL") {
			t.Errorf("an internal model is accepted: %s", got)
		}
	})
}

func TestNamespaceRequiresOnUnavailableModes(t *testing.T) {
	file := modelNamespaces(t)
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		for name, tc := range map[string]struct {
			u   map[string]any
			bad bool
		}{
			"absent means indeterminate, which is allowed": {nil, false},
			"fixed is allowed":                      {map[string]any{"mode": "fixed", "outcome": "DENY"}, false},
			"skip is refused":                       {map[string]any{"mode": "skip"}, true},
			"fallback is refused, it is not listed": {map[string]any{"mode": "fallback", "fallback": "scripted-agent"}, true},
		} {
			got := fmt.Sprint(issuesOf(t, c, modelLeafPolicy(t, "failsafe", tc.u)))
			if has := strings.Contains(got, "NAMESPACE_ON_UNAVAILABLE"); has != tc.bad {
				t.Errorf("%s: %s", name, got)
			}
		}
		// Absent is refused where indeterminate is not listed.
		other := filepath.Join(t.TempDir(), "n2.yaml")
		_ = os.WriteFile(other, []byte("namespaces:\n  - id: strict\n    constraints:\n      models: {requireOnUnavailable: [skip]}\n"), 0o600)
		_, c2 := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+other)
		if got := fmt.Sprint(issuesOf(t, c2, modelLeafPolicy(t, "strict", nil))); !strings.Contains(got, "NAMESPACE_ON_UNAVAILABLE") {
			t.Errorf("absent counts as indeterminate: %s", got)
		}
	})
}

func TestConstraintAppliesToReferencedPolicies(t *testing.T) {
	file := modelNamespaces(t)
	eachStore(t, func(t *testing.T, store Store) {
		iss := authntest.New(oidcAudience)
		t.Cleanup(iss.Close)
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file, "DASTUR_STUDIO_AUTH_MODE=oidc", "DASTUR_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "DASTUR_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience)
		c.token = ""
		dana, rae := c.as(iss, "dana", "author", "publisher"), c.as(iss, "rae", "reviewer")
		if s, _, _, raw := dana.do("PUT", "/v1/models/scripted-agent", map[string]any{"kind": "llm", "locality": "external", "pinnedModel": "m-1"}); s != 200 {
			t.Fatalf("declare: %d %s", s, raw)
		}
		if s, _, _, raw := rae.do("POST", "/v1/models/scripted-agent/approve-external", approveVersion(1)); s != 200 {
			t.Fatalf("approve: %d %s", s, raw)
		}
		// The policy that holds the leaf belongs to no namespace.
		holder := modelLeafPolicy(t, "", map[string]any{"mode": "skip"})
		delete(holder, "namespace")
		holder["id"] = "holder"
		if s, _, _, raw := dana.do("POST", "/v1/policies", map[string]any{"document": holder}); s != 201 {
			t.Fatalf("create holder: %d %s", s, raw)
		}
		if s, _, _, raw := dana.do("POST", "/v1/policies/holder/publish", nil); s != 201 {
			t.Fatalf("publish holder: %d %s", s, raw)
		}
		for ns, want := range map[string]string{"internal-only": "NAMESPACE_MODEL_EXTERNAL", "failsafe": "NAMESPACE_ON_UNAVAILABLE"} {
			d := agentPolicy(t, "advisory")
			d["id"] = "referrer"
			d["namespace"] = ns
			d["body"] = map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{refTo("r", "holder")}}
			if got := fmt.Sprint(issuesOf(t, dana, d)); !strings.Contains(got, want) {
				t.Errorf("%s: want %s in %s", ns, want, got)
			}
		}
	})
}
