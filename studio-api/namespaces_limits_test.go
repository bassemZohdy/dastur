package studio

import (
	"fmt"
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
