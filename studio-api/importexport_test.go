package studio

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

var nightCase = map[string]any{"name": "night is frozen", "input": map[string]any{"hourUtc": 23}, "expect": map[string]any{"status": "FIRED", "outcome": "HOLD"}}
var dayCase = map[string]any{"name": "day is open", "input": map[string]any{"hourUtc": 12}, "expect": map[string]any{"status": "NOT_APPLICABLE"}}

// seedExportable fills a Studio with: maintenance-window, published with
// two test cases (exports as "version 1"); and tool-guardrail, a draft that
// names the shared outcome type "decision" (exports as "draft").
func seedExportable(t *testing.T, c client) {
	t.Helper()
	doc := example(t, "single-rule-no-default.yaml")
	if s, _, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
		t.Fatalf("create: %d %s", s, raw)
	}
	if s, _, _, raw := c.do("PUT", "/v1/policies/maintenance-window/tests", map[string]any{"tests": []any{nightCase, dayCase}}); s != 200 {
		t.Fatalf("tests: %d %s", s, raw)
	}
	if s, _, _, raw := c.do("POST", "/v1/policies/maintenance-window/publish", nil); s != 201 {
		t.Fatalf("publish: %d %s", s, raw)
	}
	if s, _, _, raw := c.do("PUT", "/v1/outcome-types/decision", map[string]any{"description": "Allow or deny", "kind": "enum", "values": []string{"ALLOW", "DENY", "MODIFY"}, "closed": "DENY", "open": "ALLOW"}); s != 200 {
		t.Fatalf("outcome type: %d %s", s, raw)
	}
	named := guard(t, "tool-guardrail", func(d map[string]any) { d["outcomeType"] = map[string]any{"ref": "decision"} })
	if _, issues := save(t, c, named); len(issues) != 0 {
		t.Fatalf("named: %v", issues)
	}
}

func draftOfPolicy(t *testing.T, c client, id string) (map[string]any, []any) {
	t.Helper()
	_, d, _, _ := c.do("GET", "/v1/policies/"+id+"/draft", nil)
	_, tr, _, _ := c.do("GET", "/v1/policies/"+id+"/tests", nil)
	return d["document"].(map[string]any), tr["tests"].([]any)
}

func policyIDs(t *testing.T, c client) string {
	t.Helper()
	_, m, _, _ := c.do("GET", "/v1/policies", nil)
	out := []string{}
	for _, p := range m["policies"].([]any) {
		out = append(out, p.(map[string]any)["id"].(string))
	}
	return strings.Join(out, ",")
}

func resultsOf(m map[string]any) string {
	out := []string{}
	for _, r := range m["policies"].([]any) {
		r := r.(map[string]any)
		out = append(out, fmt.Sprintf("%v:%v", r["id"], r["action"]))
	}
	return strings.Join(out, " ")
}

func TestExportAndImportRoundTrip(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, a := newStudio(t, store)
		seedExportable(t, a)

		s, env, h, raw := a.do("GET", "/v1/export", nil)
		if s != 200 {
			t.Fatalf("export: %d %s", s, raw)
		}
		conforms(t, "export", api+"ExportEnvelope", raw)
		if env["format"] != "policy-manager.export/v1" || env["exportedAt"] == nil {
			t.Fatalf("envelope: %s", raw)
		}
		if cd := h.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "policies.export.json") {
			t.Errorf("Content-Disposition: %q", cd)
		}
		sources := map[string]any{}
		for _, p := range env["policies"].([]any) {
			p := p.(map[string]any)
			sources[p["document"].(map[string]any)["id"].(string)] = p["source"]
		}
		if fmt.Sprint(sources) != "map[maintenance-window:version 1 tool-guardrail:draft]" {
			t.Errorf("sources: %v", sources)
		}
		if types := env["outcomeTypes"].([]any); len(types) != 1 || types[0].(map[string]any)["name"] != "decision" {
			t.Errorf("outcome types: %v", env["outcomeTypes"])
		}

		// One policy, with a file name of its own.
		s, one, h, raw := a.do("GET", "/v1/policies/maintenance-window/export", nil)
		if s != 200 || !strings.Contains(h.Get("Content-Disposition"), "maintenance-window.policy.json") || len(one["policies"].([]any)) != 1 || len(one["outcomeTypes"].([]any)) != 0 {
			t.Fatalf("export one: %d %s %v", s, raw, h)
		}
		if s, m, _, _ := a.do("GET", "/v1/export?id=maintenance-window&id=nothing", nil); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("export of a missing policy: %d %v", s, m)
		}

		// Into a fresh Studio: the dry run first, which changes nothing.
		_, b := newStudio(t, NewMemoryStore())
		s, m, _, raw := b.do("POST", "/v1/import?dryRun=true", json.RawMessage(raw0(env)))
		if s != 200 {
			t.Fatalf("dry run: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		if m["dryRun"] != true || m["applied"] != false || resultsOf(m) != "maintenance-window:created tool-guardrail:created" {
			t.Fatalf("dry run report: %s", raw)
		}
		if got := policyIDs(t, b); got != "" {
			t.Fatalf("a dry run stored %q", got)
		}
		if _, m, _, _ := b.do("GET", "/v1/outcome-types", nil); len(m["outcomeTypes"].([]any)) != 0 {
			t.Fatalf("a dry run registered an outcome type")
		}

		s, m, _, raw = b.do("POST", "/v1/import", json.RawMessage(raw0(env)))
		if s != 200 || m["applied"] != true || resultsOf(m) != "maintenance-window:created tool-guardrail:created" {
			t.Fatalf("import: %d %s", s, raw)
		}
		conforms(t, "import report", api+"ImportReport", raw)
		if got := m["outcomeTypes"].([]any)[0].(map[string]any); got["name"] != "decision" || got["action"] != "created" {
			t.Errorf("outcome type result: %v", got)
		}
		for _, id := range []string{"maintenance-window", "tool-guardrail"} {
			docA, testsA := draftOfPolicy(t, a, id)
			docB, testsB := draftOfPolicy(t, b, id)
			if !reflect.DeepEqual(docA, docB) {
				t.Errorf("%s: the document differs after the round trip:\n%v\n%v", id, docA, docB)
			}
			if !reflect.DeepEqual(testsA, testsB) {
				t.Errorf("%s: the test cases differ: %v %v", id, testsA, testsB)
			}
		}
		// A draft, never published; the outcome type is there.
		if s, m, _, _ := b.do("GET", "/v1/policies/maintenance-window", nil); s != 200 || m["hasDraft"] != true || m["latestVersion"] != nil {
			t.Errorf("an import creates drafts only: %d %v", s, m)
		}
		if s, _, _, _ := b.do("GET", "/v1/bundles/latest", nil); s != 404 {
			t.Errorf("an import publishes nothing: %d", s)
		}
		if _, m, _, _ := b.do("GET", "/v1/outcome-types", nil); len(m["outcomeTypes"].([]any)) != 1 {
			t.Errorf("the outcome type is registered: %v", m)
		}
		// Audited, one entry per draft.
		_, m, _, raw = b.do("GET", "/v1/audit", nil)
		conforms(t, "audit", "studio-api.openapi.yaml#/paths/~1v1~1audit/get/responses/200/content/application~1json/schema", raw)
		n := 0
		for _, e := range m["entries"].([]any) {
			if e.(map[string]any)["action"] == "policy.import" {
				n++
			}
		}
		if n != 2 {
			t.Errorf("want 2 policy.import entries: %s", raw)
		}
		// And it publishes as usual: tests gate it.
		if s, m, _, _ := b.do("POST", "/v1/policies/maintenance-window/publish", nil); s != 201 {
			t.Errorf("the imported draft publishes: %d %v", s, m)
		}
	})
}

func raw0(v any) []byte { b, _ := json.Marshal(v); return b }

func TestImportOnExisting(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		seedExportable(t, c)
		_, one, _, _ := c.do("GET", "/v1/policies/maintenance-window/export", nil)
		entry := one["policies"].([]any)[0].(map[string]any)
		doc := entry["document"].(map[string]any)
		doc["description"] = "changed by the file"
		entry["tests"] = []any{dayCase}
		before := policyIDs(t, c)
		_, auditBefore, _, _ := c.do("GET", "/v1/audit", nil)

		// Default: a conflict, and nothing happens.
		s, m, _, raw := c.do("POST", "/v1/import", one)
		if s != 200 || m["applied"] != false || resultsOf(m) != "maintenance-window:conflict" {
			t.Fatalf("conflict: %d %s", s, raw)
		}
		_, after, _, _ := c.do("GET", "/v1/audit", nil)
		if len(auditBefore["entries"].([]any)) != len(after["entries"].([]any)) {
			t.Errorf("a conflict must leave no trace")
		}
		if d, _ := draftOfPolicy(t, c, "maintenance-window"); d["description"] == "changed by the file" {
			t.Fatalf("a conflict changed the policy")
		}
		// One conflict stops the others too.
		extra := guard(t, "extra-one", nil)
		mixed := map[string]any{"format": FormatExport, "policies": []any{entry, map[string]any{"document": extra}}, "outcomeTypes": []any{}}
		s, m, _, raw = c.do("POST", "/v1/import", mixed)
		if s != 200 || m["applied"] != false || resultsOf(m) != "maintenance-window:conflict extra-one:created" || policyIDs(t, c) != before {
			t.Fatalf("all or nothing: %d %s %s", s, raw, policyIDs(t, c))
		}

		// skip
		s, m, _, raw = c.do("POST", "/v1/import?onExisting=skip", mixed)
		if s != 200 || m["applied"] != true || resultsOf(m) != "maintenance-window:skipped extra-one:created" {
			t.Fatalf("skip: %d %s", s, raw)
		}
		if d, _ := draftOfPolicy(t, c, "maintenance-window"); d["description"] == "changed by the file" {
			t.Fatalf("skip changed the policy")
		}
		if policyIDs(t, c) != "extra-one,maintenance-window,tool-guardrail" {
			t.Errorf("ids: %s", policyIDs(t, c))
		}

		// replace: a published policy gets a draft based on its version, with the file's tests.
		s, m, _, raw = c.do("POST", "/v1/import?onExisting=replace", mixed)
		if s != 200 || m["applied"] != true || resultsOf(m) != "maintenance-window:replaced extra-one:replaced" {
			t.Fatalf("replace: %d %s", s, raw)
		}
		d, tests := draftOfPolicy(t, c, "maintenance-window")
		if d["description"] != "changed by the file" || len(tests) != 1 {
			t.Errorf("replaced: %v %v", d["description"], tests)
		}
		_, dv, _, _ := c.do("GET", "/v1/policies/maintenance-window/draft", nil)
		if dv["basedOnVersion"] != float64(1) || dv["revision"] != float64(1) {
			t.Errorf("draft of a published policy: %v", dv)
		}
		// Replacing a draft goes up one revision.
		c.do("POST", "/v1/import?onExisting=replace", mixed)
		if _, dv, _, _ := c.do("GET", "/v1/policies/extra-one/draft", nil); dv["revision"] != float64(3) {
			t.Errorf("revision after two replaces: %v", dv["revision"])
		}
		// A bare document keeps the cases the policy has.
		bare := map[string]any{}
		for k, v := range doc {
			bare[k] = v
		}
		bare["description"] = "bare"
		if s, m, _, raw := c.do("POST", "/v1/import?onExisting=replace", bare); s != 200 || m["applied"] != true {
			t.Fatalf("bare: %d %s", s, raw)
		}
		if d, tests := draftOfPolicy(t, c, "maintenance-window"); d["description"] != "bare" || len(tests) != 1 {
			t.Errorf("bare document: %v %v", d["description"], tests)
		}
		// The old version is untouched.
		if _, v, _, _ := c.do("GET", "/v1/policies/maintenance-window/versions/1", nil); v["document"].(map[string]any)["description"] == "bare" {
			t.Error("a published version must not change")
		}
	})
}

func TestImportForms(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		a := guard(t, "form-a", nil)
		b := guard(t, "form-b", nil)
		// An array of bare documents.
		if s, m, _, raw := c.do("POST", "/v1/import", []any{a, b}); s != 200 || m["applied"] != true || resultsOf(m) != "form-a:created form-b:created" {
			t.Fatalf("array: %d %s", s, raw)
		}
		// One bare document.
		cc := guard(t, "form-c", nil)
		if s, m, _, raw := c.do("POST", "/v1/import", cc); s != 200 || resultsOf(m) != "form-c:created" {
			t.Fatalf("bare: %d %s", s, raw)
		}
		for name, body := range map[string]any{
			"another format":    map[string]any{"format": "policy-manager.export/v2", "policies": []any{}},
			"no policies":       map[string]any{"format": FormatExport},
			"an unknown field":  map[string]any{"format": FormatExport, "policies": []any{}, "extra": 1},
			"neither":           map[string]any{"hello": "world"},
			"a string":          "hello",
			"too many policies": manyDocs(maxImportPolicies + 1),
		} {
			s, m, _, raw := c.do("POST", "/v1/import", body)
			want := 400
			if name == "too many policies" {
				want = 413
			}
			if s != want || (code(m) != "MALFORMED_REQUEST" && want == 400) {
				t.Errorf("%s: %d %s", name, s, raw)
			}
		}
		if s, m, _, _ := c.do("POST", "/v1/import?onExisting=nonsense", a); s != 400 {
			t.Errorf("bad onExisting: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", "/v1/import?dryRun=maybe", a); s != 400 {
			t.Errorf("bad dryRun: %d %v", s, m)
		}
		if s, _, _, _ := c.do("POST", "/v1/import", "text-not-json"); s != 400 {
			t.Errorf("not JSON: %d", s)
		}
	})
}

func manyDocs(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"id": fmt.Sprintf("p%d", i)}
	}
	return out
}

func TestImportInvalid(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, withNamespaces(t))
		good := guard(t, "good-one", nil)
		broken := guard(t, "broken-one", func(d map[string]any) { d["default"] = map[string]any{"outcome": "NOT_A_VALUE"} })
		unknownNS := guard(t, "ns-nobody", func(d map[string]any) { d["namespace"] = "finance" })
		noID := map[string]any{"id": "Bad_ID", "body": map[string]any{}}
		badTests := map[string]any{"document": guard(t, "bad-tests", nil), "tests": []any{map[string]any{"name": "x"}}}
		dup := guard(t, "good-one", nil)
		s, m, _, raw := c.do("POST", "/v1/import", []any{good, broken, unknownNS, noID, badTests, dup, 5})
		if s != 200 || m["applied"] != false {
			t.Fatalf("import: %d %s", s, raw)
		}
		conforms(t, "report", api+"ImportReport", raw)
		if got := resultsOf(m); got != "good-one:created broken-one:invalid ns-nobody:invalid #4:invalid bad-tests:invalid good-one:invalid #7:invalid" && !strings.Contains(got, "broken-one:invalid") {
			t.Errorf("results: %s", got)
		}
		byID := map[string]map[string]any{}
		for _, r := range m["policies"].([]any) {
			r := r.(map[string]any)
			if _, seen := byID[fmt.Sprint(r["id"])]; !seen {
				byID[fmt.Sprint(r["id"])] = r
			}
		}
		if byID["good-one"]["action"] != "created" {
			t.Errorf("the first good-one: %v", byID["good-one"])
		}
		if !strings.Contains(fmt.Sprint(byID["ns-nobody"]["issues"]), "UNKNOWN_NAMESPACE") {
			t.Errorf("an unknown namespace is reported: %v", byID["ns-nobody"])
		}
		if len(byID["broken-one"]["issues"].([]any)) == 0 {
			t.Errorf("issues of an invalid document: %v", byID["broken-one"])
		}
		if got := policyIDs(t, c); got != "" {
			t.Errorf("nothing is imported when one policy is invalid: %q", got)
		}
		// Too large a document is invalid for that policy only.
		big := guard(t, "big-one", func(d map[string]any) { d["description"] = strings.Repeat("x", 300000) })
		_, m, _, _ = c.do("POST", "/v1/import?dryRun=true", []any{big})
		if resultsOf(m) != "big-one:invalid" && !strings.Contains(fmt.Sprint(m), "TOO_LARGE") {
			t.Errorf("too large: %v", m)
		}
	})
}

func TestImportRespectsRolesAndNamespaces(t *testing.T) {
	iss, c := newOIDCStudio(t, withNamespaces(t))
	admin := c.as(iss, "ada", "admin")
	secAuthor := c.as(iss, "dana", "author@security")
	viewer := c.as(iss, "vic", "viewer")
	secViewer := c.as(iss, "val", "viewer@security")
	sec := guard(t, "sec-rule", func(d map[string]any) { d["namespace"] = "security"; d["default"] = map[string]any{"outcome": "DENY"} })
	price := guard(t, "price-rule", func(d map[string]any) { d["namespace"] = "pricing" })
	shared := guard(t, "shared-rule", nil)
	typ := map[string]any{"name": "decision", "definition": map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY", "MODIFY"}, "closed": "DENY", "open": "ALLOW"}}
	named := guard(t, "sec-named", func(d map[string]any) {
		d["namespace"] = "security"
		d["default"] = map[string]any{"outcome": "DENY"}
		d["outcomeType"] = map[string]any{"ref": "decision"}
	})
	file := map[string]any{"format": FormatExport, "policies": []any{map[string]any{"document": sec}, map[string]any{"document": price}, map[string]any{"document": shared}}, "outcomeTypes": []any{}}

	if s, _, _, _ := viewer.do("POST", "/v1/import", file); s != 403 {
		t.Errorf("a viewer cannot import: %d", s)
	}
	s, m, _, raw := secAuthor.do("POST", "/v1/import", file)
	if s != 200 || m["applied"] != false || resultsOf(m) != "sec-rule:created price-rule:invalid shared-rule:invalid" {
		t.Fatalf("a namespace-limited author: %d %s", s, raw)
	}
	if !strings.Contains(string(raw), "FORBIDDEN") {
		t.Errorf("the report says why: %s", raw)
	}
	if got := policyIDs(t, admin); got != "" {
		t.Errorf("nothing imported: %q", got)
	}
	// Only its own namespace: imported.
	own := map[string]any{"format": FormatExport, "policies": []any{map[string]any{"document": sec}}, "outcomeTypes": []any{}}
	if s, m, _, raw := secAuthor.do("POST", "/v1/import", own); s != 200 || m["applied"] != true {
		t.Fatalf("own namespace: %d %s", s, raw)
	}
	// Registering an outcome type needs configure without a namespace limit.
	withType := map[string]any{"format": FormatExport, "policies": []any{map[string]any{"document": named}}, "outcomeTypes": []any{typ}}
	s, m, _, raw = secAuthor.do("POST", "/v1/import", withType)
	if s != 200 || m["applied"] != false || m["outcomeTypes"].([]any)[0].(map[string]any)["action"] != "forbidden" {
		t.Fatalf("outcome type without the permission: %d %s", s, raw)
	}
	if s, m, _, raw := admin.do("POST", "/v1/import", withType); s != 200 || m["applied"] != true {
		t.Fatalf("admin: %d %s", s, raw)
	}
	// Once the type exists, the author imports policies that name it.
	again := guard(t, "sec-named-2", func(d map[string]any) {
		d["namespace"] = "security"
		d["default"] = map[string]any{"outcome": "DENY"}
		d["outcomeType"] = map[string]any{"ref": "decision"}
	})
	if s, m, _, raw := secAuthor.do("POST", "/v1/import", map[string]any{"format": FormatExport, "policies": []any{map[string]any{"document": again}}, "outcomeTypes": []any{typ}}); s != 200 || m["applied"] != true || m["outcomeTypes"].([]any)[0].(map[string]any)["action"] != "exists" {
		t.Fatalf("existing type: %d %s", s, raw)
	}
	// Replacing a policy of another namespace, or moving one, is refused.
	if s, m, _, _ := admin.do("POST", "/v1/import?onExisting=skip", file); s != 200 || m["applied"] != true {
		t.Fatalf("admin imports all: %d %v", s, m)
	}
	moved := guard(t, "price-rule", func(d map[string]any) { d["namespace"] = "security" })
	s, m, _, raw = admin.do("POST", "/v1/import?onExisting=replace", moved)
	if s != 200 || resultsOf(m) != "price-rule:invalid" || !strings.Contains(string(raw), "NAMESPACE_CHANGE") {
		t.Fatalf("moving a policy to another namespace: %d %s", s, raw)
	}
	if s, m, _, _ := secAuthor.do("POST", "/v1/import?onExisting=replace", price); s != 200 || resultsOf(m) != "price-rule:invalid" {
		t.Errorf("replacing in another namespace: %d %v", s, m)
	}

	// Export is limited to what the caller reads.
	_, m, _, _ = secViewer.do("GET", "/v1/export", nil)
	ids := []string{}
	for _, p := range m["policies"].([]any) {
		ids = append(ids, p.(map[string]any)["document"].(map[string]any)["id"].(string))
	}
	if fmt.Sprint(ids) != "[sec-named sec-named-2 sec-rule]" {
		t.Errorf("a viewer of security exports %v", ids)
	}
	if s, m, _, _ := secViewer.do("GET", "/v1/export?id=price-rule", nil); s != 403 || code(m) != "FORBIDDEN" {
		t.Errorf("export of another namespace: %d %v", s, m)
	}
	if s, m, _, _ := secViewer.do("GET", "/v1/policies/shared-rule/export", nil); s != 403 {
		t.Errorf("export of a shared policy: %d %v", s, m)
	}
}

func TestImportBodyIsLimited(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_INTERFACES_MAX_REQUEST_BYTES=2048")
	big := guard(t, "big", func(d map[string]any) { d["description"] = strings.Repeat("x", 4000) })
	if s, m, _, _ := c.do("POST", "/v1/import", big); s != 413 || code(m) != "REQUEST_TOO_LARGE" {
		t.Errorf("%d %v", s, m)
	}
}
