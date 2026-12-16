package studio

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FEAT-017.2: adapter behavior is stored in the policy document, checked
// against the closed sets, published with the version, carried in the bundle
// and the export; a namespace holds defaults that the policy overrides.
func TestAdapterSettingsStoredWithPolicyAndNamespace(t *testing.T) {
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(`
namespaces:
  - id: sec
    adapters:
      guardrail: { onIndeterminate: deny, onEscalate: deny }
      authzen: { onShadowOnly: allow }
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseNamespaces("n.yaml", []byte("namespaces:\n  - id: a\n    adapters:\n      guardrail: { onEscalate: allow }\n")); err == nil {
		t.Error("allow is not an answer for ESCALATE: the namespaces file must be refused")
	}
	if _, err := ParseNamespaces("n.yaml", []byte("namespaces:\n  - id: a\n    adapters:\n      graphql: {}\n")); err == nil {
		t.Error("an unknown adapter name must be refused")
	}
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file)
		doc := example(t, "guardrail-adapter-settings.yaml")
		delete(doc, "version")
		doc["namespace"] = "sec"

		// Validation: unknown names and values are errors, in the SCHEMA style.
		for name, change := range map[string]func(a map[string]any){
			"unknown adapter": func(a map[string]any) { a["graphql"] = map[string]any{} },
			"unknown value":   func(a map[string]any) { a["guardrail"].(map[string]any)["onIndeterminate"] = "maybe" },
			"unknown setting": func(a map[string]any) { a["guardrail"].(map[string]any)["onFire"] = "deny" },
		} {
			bad := example(t, "guardrail-adapter-settings.yaml")
			delete(bad, "version")
			change(bad["adapters"].(map[string]any))
			if got := fmt.Sprint(issuesOf(t, c, bad)); !strings.Contains(got, "SCHEMA /adapters") {
				t.Errorf("%s: %s", name, got)
			}
		}
		if got := issuesOf(t, c, doc); len(got) != 0 {
			t.Fatalf("valid: %v", got)
		}

		// Round trip of the draft, then the version, then the bundle.
		if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		id := doc["id"].(string)
		_, m, _, _ := c.do("GET", "/v1/policies/"+id+"/draft", nil)
		if got := fmt.Sprint(m["document"].(map[string]any)["adapters"]); got != fmt.Sprint(doc["adapters"]) {
			t.Errorf("the draft returns %s, want %v", got, doc["adapters"])
		}
		if s, m := publishIt(t, c, id); s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		}
		_, m, _, _ = c.do("GET", "/v1/policies/"+id+"/versions/1", nil)
		got := m["document"].(map[string]any)["adapters"].(map[string]any)
		g := got["guardrail"].(map[string]any)
		// The policy wins over the namespace; the namespace fills what the
		// policy leaves unset (authzen) and fields it does not set.
		if g["onIndeterminate"] != "deny" || g["onEscalate"] != "allow-with-warning" {
			t.Errorf("the policy's own guardrail settings win: %v", g)
		}
		if a, _ := got["authzen"].(map[string]any); a["onShadowOnly"] != "allow" {
			t.Errorf("the namespace default is copied into the version: %v", got)
		}
		if e, _ := got["extAuthz"].(map[string]any); e["onShadowOnly"] != "allow" {
			t.Errorf("an own setting that the namespace does not touch stays: %v", got)
		}

		// The bundle and the export carry the member.
		s, _, _, raw := c.do("GET", "/v1/bundles/latest", nil)
		if s != 200 || !strings.Contains(string(raw), "onShadowOnly") || !strings.Contains(string(raw), "allow-with-warning") {
			t.Errorf("the bundle must carry the adapters member: %d", s)
		}
		_, _, _, exp := c.do("GET", "/v1/policies/"+id+"/export", nil)
		if !strings.Contains(string(exp), `"adapters"`) {
			t.Errorf("the export must carry the adapters member: %s", exp)
		}
	})
}
