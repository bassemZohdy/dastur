package studio

import (
	"strings"
	"testing"
)

// FEAT-027: a leaf that uses a declared llm must name the input fields it is
// sent. Studio refuses the draft, and a declaration that would leave a policy
// without send is refused too, so no publish is refused later for it.
func TestDeclaredLLMWithoutSendIsRefusedByStudio(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		d := agentPolicy(t, "advisory")
		d["id"] = "llm-draft"
		if got := strings.Join(issuesOf(t, c, d), "\n"); strings.Contains(got, "MODEL_SEND_REQUIRED") {
			t.Fatalf("an undeclared evaluator needs no send: %s", got)
		}
		llm := map[string]any{"kind": "llm", "locality": "internal", "pinnedModel": "m-1"}
		if s, _, _, raw := c.do("PUT", "/v1/models/scripted-agent", llm); s != 200 {
			t.Fatalf("declare: %d %s", s, raw)
		}
		if got := strings.Join(issuesOf(t, c, d), "\n"); !strings.Contains(got, "MODEL_SEND_REQUIRED /body/rules/1/evaluator") {
			t.Fatalf("a declared llm without send must be refused: %s", got)
		}
		d["body"].(map[string]any)["rules"].([]any)[1].(map[string]any)["send"] = []any{"tool"}
		if got := strings.Join(issuesOf(t, c, d), "\n"); strings.Contains(got, "MODEL_SEND_REQUIRED") {
			t.Fatalf("with send it is fine: %s", got)
		}
	})
}

func TestDeclaringAnLLMRefusedWhilePolicyLacksSend(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		d := agentPolicy(t, "advisory")
		d["id"] = "llm-user"
		if s, _, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": d}); s != 201 {
			t.Fatalf("draft: %d %s", s, raw)
		}
		llm := map[string]any{"kind": "llm", "locality": "internal", "pinnedModel": "m-1"}
		s, _, _, raw := c.do("PUT", "/v1/models/scripted-agent", llm)
		if s != 422 || !strings.Contains(string(raw), "MODEL_SEND_REQUIRED") || !strings.Contains(string(raw), "llm-user") {
			t.Fatalf("the declaration must be refused: %d %s", s, raw)
		}
	})
}
