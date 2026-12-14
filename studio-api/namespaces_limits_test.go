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
		_, c := newStudio(t, store, "PM_STUDIO_NAMESPACES_FILE="+file)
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
