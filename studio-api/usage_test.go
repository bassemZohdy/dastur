package studio

import (
	"fmt"
	"testing"
)

// ADR-028, TASK-024: before a shared type is changed, Studio lists the
// policies and versions that name it.
func TestOutcomeTypeUsage(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		decision := map[string]any{"kind": "enum", "values": []string{"ALLOW", "DENY", "MODIFY"}, "closed": "DENY", "open": "ALLOW"}
		if s, _, _, raw := c.do("PUT", "/v1/outcome-types/decision", decision); s != 200 {
			t.Fatalf("put: %d %s", s, raw)
		}
		usage := func(name string) (int, map[string]any, []byte) {
			s, m, _, raw := c.do("GET", "/v1/outcome-types/"+name+"/usage", nil)
			return s, m, raw
		}
		if s, m, raw := usage("decision"); s != 200 || len(m["policies"].([]any)) != 0 {
			t.Fatalf("unused: %d %s", s, raw)
		}
		if s, _, _ := usage("nothing"); s != 404 {
			t.Fatalf("unknown type: %d", s)
		}

		named := func(id string) map[string]any {
			return guard(t, id, func(doc map[string]any) { doc["outcomeType"] = map[string]any{"ref": "decision"} })
		}
		mustPublish(t, c, named("uses-a"))
		mustPublish(t, c, named("uses-a")) // version 2
		save(t, c, named("uses-b"))        // draft only
		mustPublish(t, c, guard(t, "inline", nil))

		s, m, raw := usage("decision")
		if s != 200 {
			t.Fatalf("usage: %d %s", s, raw)
		}
		conforms(t, "usage", "studio-api.openapi.yaml#/paths/~1v1~1outcome-types~1{id}~1usage/get/responses/200/content/application~1json/schema", raw)
		list := m["policies"].([]any)
		if len(list) != 2 {
			t.Fatalf("policies: %s", raw)
		}
		a, b := list[0].(map[string]any), list[1].(map[string]any)
		if a["id"] != "uses-a" || fmt.Sprint(a["versions"]) != "[2 1]" {
			t.Errorf("uses-a: %v", a)
		}
		if b["id"] != "uses-b" || len(b["versions"].([]any)) != 0 || b["draft"] != true {
			t.Errorf("uses-b: %v", b)
		}
	})
}
