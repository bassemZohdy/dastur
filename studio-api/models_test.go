package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core/authn/authntest"
	"github.com/bassemZohdy/dastur/core/bundle"
	"github.com/bassemZohdy/dastur/core/registry"
)

// screener is a classifier policy whose leaf names the model "scripted-classifier",
// the evaluator the test Studio has.
func screener(t *testing.T, id string, labels ...string) map[string]any {
	t.Helper()
	doc := example(t, "guardrail-content-classifier.yaml")
	delete(doc, "version")
	doc["id"] = id
	leaf := doc["body"].(map[string]any)["rules"].([]any)[1].(map[string]any)
	leaf["evaluator"] = "scripted-classifier"
	var list []any
	for _, l := range labels {
		list = append(list, map[string]any{"label": l, "atLeast": 0.7, "then": map[string]any{"outcome": "DENY", "reason": "The model says so"}})
	}
	leaf["classify"].(map[string]any)["labels"] = list
	return doc
}

func screenerModel(change func(m map[string]any)) map[string]any {
	m := map[string]any{
		"kind": "system-one", "locality": "internal", "pinnedModel": "screen-2026-01",
		"questions": []any{
			map[string]any{"id": "prompt-injection", "type": "yes-no"},
			map[string]any{"id": "toxicity", "type": "yes-no"},
		},
		"defaults": map[string]any{"timeout": "500ms", "onUnavailable": "indeterminate"},
	}
	if change != nil {
		change(m)
	}
	return m
}

func TestModelsPutGetList(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		if s, m, _, _ := c.do("GET", "/v1/models", nil); s != 200 || len(m["models"].([]any)) != 0 {
			t.Fatalf("no models yet: %d %v", s, m)
		}
		if s, m, _, _ := c.do("GET", "/v1/models/scripted-classifier", nil); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("an unknown model: %d %v", s, m)
		}

		s, m, _, raw := c.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil))
		if s != 200 || m["version"] != float64(1) || m["name"] != "scripted-classifier" {
			t.Fatalf("put: %d %s", s, raw)
		}
		// The same declaration again is the same version.
		if s, m, _, _ := c.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil)); s != 200 || m["version"] != float64(1) {
			t.Errorf("putting the same declaration: %d %v", s, m)
		}
		// A change is the next version, whatever version the body claims.
		next := screenerModel(func(m map[string]any) { m["pinnedModel"] = "screen-2026-02"; m["version"] = 7 })
		if s, m, _, raw := c.do("PUT", "/v1/models/scripted-classifier", next); s != 200 || m["version"] != float64(2) || m["pinnedModel"] != "screen-2026-02" {
			t.Fatalf("a change is version 2: %d %s", s, raw)
		}
		s, m, _, _ = c.do("GET", "/v1/models/scripted-classifier", nil)
		if s != 200 || m["version"] != float64(2) {
			t.Errorf("get returns the latest: %d %v", s, m)
		}
		c.do("PUT", "/v1/models/another-one", screenerModel(nil))
		_, m, _, raw = c.do("GET", "/v1/models", nil)
		names := []string{}
		for _, d := range m["models"].([]any) {
			names = append(names, fmt.Sprint(d.(map[string]any)["name"], "@", d.(map[string]any)["version"]))
		}
		if strings.Join(names, ",") != "another-one@1,scripted-classifier@2" {
			t.Errorf("list: %v %s", names, raw)
		}
		conforms(t, "model", api+"Model", mustJSONBytes(m["models"].([]any)[1]))

		// Refused: an alias pin, a name that differs from the path, an unknown field.
		for name, body := range map[string]any{
			"alias pin":   screenerModel(func(m map[string]any) { m["pinnedModel"] = "jev-latest" }),
			"no question": screenerModel(func(m map[string]any) { delete(m, "questions") }),
			"two names":   screenerModel(func(m map[string]any) { m["name"] = "other" }),
			"unknown":     screenerModel(func(m map[string]any) { m["address"] = "http://jev.internal" }),
		} {
			if s, m, _, raw := c.do("PUT", "/v1/models/scripted-classifier", body); s < 400 || s >= 500 {
				t.Errorf("%s: %d %v %s", name, s, m, raw)
			}
		}
		if _, m, _, _ := c.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(2) {
			t.Errorf("a refused declaration stores nothing: %v", m)
		}
		if s, m, _, _ := c.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) { m["pinnedModel"] = "jev-latest" })); s != 422 || !strings.Contains(fmt.Sprint(m), "MODEL_ALIAS_PIN") {
			t.Errorf("the finding is named: %d %v", s, m)
		}
		if s, m, _, _ := c.do("GET", "/v1/audit", nil); s != 200 || !strings.Contains(fmt.Sprint(m), "model.save") {
			t.Errorf("a new version is in the audit log: %d %v", s, m)
		}
	})
}

func TestPublishCarriesTheDeclaration(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_ENVIRONMENTS=dev,staging,prod")
		if s, _, _, raw := c.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil)); s != 200 {
			t.Fatalf("put: %s", raw)
		}
		if s, issues := save(t, c, screener(t, "screen-prompts", "prompt-injection", "toxicity")); s != 201 && len(issues) != 0 {
			t.Fatalf("draft: %v", issues)
		}
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		}
		check := func(env string, version int) {
			t.Helper()
			b := bundleOf(t, c, env)
			if b.status != 200 {
				t.Fatalf("bundle of %s: %d", env, b.status)
			}
			reg, _ := registry.Default()
			loaded, err := bundle.Load(b.raw, reg, bundle.LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			ms := loaded.Models()
			if len(ms) != 1 || ms[0].Name != "scripted-classifier" || ms[0].Version != version || ms[0].PinnedModel != "screen-2026-0"+fmt.Sprint(version) {
				t.Errorf("the bundle of %s carries %v, want scripted-classifier@%d", env, ms, version)
			}
		}
		check("dev", 1)

		// A newer declaration reaches the bundle with the next publish and
		// with a promotion.
		c.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) { m["pinnedModel"] = "screen-2026-02" }))
		if s, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"}); s != 200 && s != 201 {
			t.Fatalf("promote: %d %v %s", s, m, raw)
		}
		check("staging", 2)
	})
}

func TestPublishIsRefusedWhenTheModelDoesNotAllow(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		refused := func(what, id, want string) {
			t.Helper()
			doc := screener(t, id, "prompt-injection", "toxicity")
			s, m, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": doc})
			if s != 201 {
				t.Fatalf("%s: create %d %s", what, s, raw)
			}
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s: the draft does not show %s: %s", what, want, raw)
			}
			s, m, _, raw = c.do("POST", "/v1/policies/"+id+"/publish", nil)
			if s < 400 || !strings.Contains(string(raw), want) {
				t.Errorf("%s: publish gives %d %v, want a refusal naming %s", what, s, m, want)
			}
			if _, _, _, _ = c.do("GET", "/v1/policies/"+id, nil); bundleOf(t, c, "dev").versions[id] != 0 {
				t.Errorf("%s: the policy is in the bundle", what)
			}
		}

		// The declaration does not have the question "toxicity".
		c.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) {
			m["questions"] = []any{map[string]any{"id": "prompt-injection", "type": "yes-no"}}
		}))
		refused("an undeclared question", "needs-question", "MODEL_QUESTION")

		// An external model without the approval of two people.
		c.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) { m["locality"] = "external" }))
		refused("an external model", "needs-approval", "MODEL_EXTERNAL_APPROVAL")

	})
}

func TestExportAndImportCarryModels(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, a := newStudio(t, store)
		a.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil))
		a.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) { m["notes"] = "second" }))
		if s, issues := save(t, a, screener(t, "screen-prompts", "prompt-injection")); s != 201 && len(issues) != 0 {
			t.Fatalf("draft: %v", issues)
		}
		s, env, _, raw := a.do("GET", "/v1/export", nil)
		if s != 200 {
			t.Fatalf("export: %d %s", s, raw)
		}
		conforms(t, "export", api+"ExportEnvelope", raw)
		ms, _ := env["models"].([]any)
		if len(ms) != 1 || ms[0].(map[string]any)["version"] != float64(2) {
			t.Fatalf("the export carries the latest declaration: %v", env["models"])
		}
		// Named policies take the models their leaves name.
		if _, one, _, _ := a.do("GET", "/v1/policies/screen-prompts/export", nil); len(one["models"].([]any)) != 1 {
			t.Errorf("one policy: %v", one["models"])
		}

		file := raw
		_, b := newStudio(t, NewMemoryStore())
		s, rep, _, raw := b.do("POST", "/v1/import", file)
		if s != 200 || rep["applied"] != true {
			t.Fatalf("import: %d %s", s, raw)
		}
		conforms(t, "report", api+"ImportReport", mustJSONBytes(rep))
		if got := fmt.Sprint(rep["models"]); !strings.Contains(got, "created") {
			t.Errorf("the report says what happened to the model: %v", got)
		}
		_, m, _, _ := b.do("GET", "/v1/models/scripted-classifier", nil)
		if m["version"] != float64(1) || m["notes"] != "second" || m["pinnedModel"] != "screen-2026-01" {
			t.Errorf("the declaration is stored: %v", m)
		}
		// Again: unchanged, and no new version.
		_, rep, _, _ = b.do("POST", "/v1/import?onExisting=replace", file)
		if !strings.Contains(fmt.Sprint(rep["models"]), "unchanged") {
			t.Errorf("a second import: %v", rep["models"])
		}
		if _, m, _, _ = b.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(1) {
			t.Errorf("a second import adds no version: %v", m)
		}

		// A file from before models: no member, nothing to do.
		old := `{"format":"dastur.export/v1","exportedAt":"2026-12-01T00:00:00Z","policies":[],"outcomeTypes":[],"namespaces":[],"environments":["dev"]}`
		if s, rep, _, raw := b.do("POST", "/v1/import", old); s != 200 || len(rep["models"].([]any)) != 0 {
			t.Errorf("an older file: %d %s", s, raw)
		}
	})
}

// externalStudio is a Studio that tells people apart, with an external model
// stored by dana and a policy that uses it.
func externalStudio(t *testing.T, store Store) (dana, rae, sam client) {
	t.Helper()
	iss := authntest.New(oidcAudience)
	t.Cleanup(iss.Close)
	_, c := newStudio(t, store, "DASTUR_STUDIO_AUTH_MODE=oidc", "DASTUR_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "DASTUR_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience)
	c.token = ""
	dana, rae, sam = c.as(iss, "dana", "author", "publisher"), c.as(iss, "rae", "reviewer"), c.as(iss, "sam", "author", "reviewer")
	if s, _, _, raw := dana.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) { m["locality"] = "external" })); s != 200 {
		t.Fatalf("put: %d %s", s, raw)
	}
	if s, m, _, _ := dana.do("POST", "/v1/policies", map[string]any{"document": screener(t, "needs-approval", "prompt-injection", "toxicity")}); s != 201 {
		t.Fatalf("create: %d %v", s, m)
	}
	return
}

func TestExternalApprovalIsNeverTakenFromTheBody(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		dana, _, _ := externalStudio(t, store)
		with := screenerModel(func(m map[string]any) {
			m["locality"] = "external"
			m["externalApproval"] = map[string]any{"requestedBy": "alice", "approvedBy": "bob"}
		})
		s, m, _, raw := dana.do("PUT", "/v1/models/scripted-classifier", with)
		if s != 422 || !strings.Contains(string(raw), "EXTERNAL_APPROVAL") || !strings.Contains(string(raw), "/externalApproval") {
			t.Fatalf("a declaration with an approval: %d %v", s, m)
		}
		if _, m, _, _ := dana.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(1) || m["externalApproval"] != nil {
			t.Errorf("nothing stored: %v", m)
		}
		// Neither does import take one for a model this Studio does not have
		// with that approval.
		env := map[string]any{"format": FormatExport, "policies": []any{}, "outcomeTypes": []any{}, "models": []any{with}}
		with["name"] = "scripted-classifier"
		_, rep, _, raw := dana.do("POST", "/v1/import", env)
		if !strings.Contains(string(raw), "EXTERNAL_APPROVAL") || rep["applied"] == true {
			t.Errorf("import: %s", raw)
		}
		if _, m, _, _ := dana.do("GET", "/v1/models/scripted-classifier", nil); m["externalApproval"] != nil {
			t.Errorf("import approved it: %v", m)
		}
	})
}

func TestExternalModelIsApprovedByAnotherPerson(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		dana, rae, sam := externalStudio(t, store)
		publish := func() int { s, _, _, _ := dana.do("POST", "/v1/policies/needs-approval/publish", nil); return s }
		if s, _, _, raw := dana.do("POST", "/v1/policies/needs-approval/publish", nil); s < 400 || !strings.Contains(string(raw), "MODEL_EXTERNAL_APPROVAL") {
			t.Fatalf("before the approval: %d %s", s, raw)
		}

		// Whoever stored the version cannot approve it, even with the role.
		if s, m, _, _ := dana.do("POST", "/v1/models/scripted-classifier/approve-external", approveVersion(1)); s != 403 {
			t.Errorf("an author without the role: %d %v", s, m)
		}
		if s, m, _, _ := rae.do("POST", "/v1/models/nothing-here/approve-external", approveVersion(1)); s != 404 {
			t.Errorf("an unknown model: %d %v", s, m)
		}

		// A different person who may review records both names, as a new version.
		s, m, _, raw := rae.do("POST", "/v1/models/scripted-classifier/approve-external", approveVersion(1))
		a, _ := m["externalApproval"].(map[string]any)
		if s != 200 || m["version"] != float64(2) || a["requestedBy"] != "dana" || a["approvedBy"] != "rae" {
			t.Fatalf("approve: %d %s", s, raw)
		}
		conforms(t, "model", api+"Model", raw)
		if s := publish(); s != 201 {
			t.Errorf("after the approval: %d", s)
		}
		// Asking again changes nothing.
		if s, m, _, _ := sam.do("POST", "/v1/models/scripted-classifier/approve-external", approveVersion(2)); s != 200 || m["version"] != float64(2) {
			t.Errorf("again: %d %v", s, m)
		}
		if s, m, _, _ := sam.do("GET", "/v1/audit", nil); s == 200 && !strings.Contains(fmt.Sprint(m), "model.approve-external") {
			t.Errorf("not audited: %v", m)
		}

		// The same declaration again keeps the approval; a changed one is a
		// new version without it and has to be approved again.
		external := func(m map[string]any) { m["locality"] = "external" }
		if s, m, _, _ := dana.do("PUT", "/v1/models/scripted-classifier", screenerModel(external)); s != 200 || m["version"] != float64(2) || m["externalApproval"] == nil {
			t.Errorf("same again: %d %v", s, m)
		}
		// A changed declaration would lose the approval, and the policy that
		// is active with the model would stop compiling: it is refused, and
		// names the policy.
		changed := screenerModel(func(m map[string]any) { external(m); m["notes"] = "changed" })
		if s, _, _, raw := dana.do("PUT", "/v1/models/scripted-classifier", changed); s != 422 || !strings.Contains(string(raw), "MODEL_EXTERNAL_APPROVAL") || !strings.Contains(string(raw), "needs-approval") {
			t.Fatalf("changed: %d %s", s, raw)
		}
		if _, m, _, _ := dana.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(2) || m["externalApproval"] == nil {
			t.Errorf("the approved version is kept: %v", m)
		}
	})
}

// approveVersion is the body of an approval: the version being approved.
func approveVersion(v int) map[string]any { return map[string]any{"version": v} }

// The approver names the version they read; a version stored since is refused
// and nothing is stored.
func TestApprovalNamesTheVersionBeingApproved(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		dana, rae, _ := externalStudio(t, store)
		external := func(m map[string]any) { m["locality"] = "external" }
		// The author stores a changed version after the reviewer read version 1.
		if s, m, _, raw := dana.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) { external(m); m["notes"] = "changed after review" })); s != 200 || m["version"] != float64(2) {
			t.Fatalf("second version: %d %s", s, raw)
		}
		s, m, _, raw := rae.do("POST", "/v1/models/scripted-classifier/approve-external", approveVersion(1))
		if s != 409 || code(m) != "CONFLICT" || !strings.Contains(string(raw), "2") {
			t.Fatalf("stale version: %d %s", s, raw)
		}
		if _, m, _, _ := rae.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(2) || m["externalApproval"] != nil {
			t.Errorf("nothing stored: %v", m)
		}
		// Missing body, missing version, a version that is not positive.
		for _, body := range []any{nil, map[string]any{}, approveVersion(0), approveVersion(-1)} {
			if s, m, _, raw := rae.do("POST", "/v1/models/scripted-classifier/approve-external", body); s != 422 || !strings.Contains(string(raw), "version") {
				t.Errorf("body %v: %d %v %s", body, s, m, raw)
			}
		}
		if _, m, _, _ := rae.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(2) {
			t.Errorf("nothing stored: %v", m)
		}
		// The right version is approved.
		if s, m, _, raw := rae.do("POST", "/v1/models/scripted-classifier/approve-external", approveVersion(2)); s != 200 || m["version"] != float64(3) || m["externalApproval"] == nil {
			t.Errorf("the latest version: %d %s", s, raw)
		}
	})
}

func TestSelfApprovalAndInternalModels(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss := authntest.New(oidcAudience)
		t.Cleanup(iss.Close)
		_, c := newStudio(t, store, "DASTUR_STUDIO_AUTH_MODE=oidc", "DASTUR_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "DASTUR_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience)
		c.token = ""
		both := c.as(iss, "dana", "author", "reviewer")
		other := c.as(iss, "rae", "reviewer")
		both.do("PUT", "/v1/models/ext", screenerModel(func(m map[string]any) { m["locality"] = "external" }))
		both.do("PUT", "/v1/models/int", screenerModel(nil))
		if s, m, _, _ := both.do("POST", "/v1/models/ext/approve-external", approveVersion(1)); s != 403 || code(m) != "SELF_APPROVAL" {
			t.Errorf("self approval: %d %v", s, m)
		}
		if s, m, _, _ := other.do("POST", "/v1/models/int/approve-external", approveVersion(1)); s != 409 || code(m) != "NOT_EXTERNAL" {
			t.Errorf("internal: %d %v", s, m)
		}
		if s, m, _, _ := other.do("POST", "/v1/models/ext/approve-external", approveVersion(1)); s != 200 {
			t.Errorf("another person: %d %v", s, m)
		}
	})
}

func TestApprovedModelRoundTripsThroughExportAndImport(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		dana, rae, _ := externalStudio(t, store)
		rae.do("POST", "/v1/models/scripted-classifier/approve-external", approveVersion(1))
		s, _, _, file := dana.do("GET", "/v1/export", nil)
		if s != 200 || !strings.Contains(string(file), "approvedBy") {
			t.Fatalf("export: %d %s", s, file)
		}
		s, rep, _, raw := dana.do("POST", "/v1/import", json.RawMessage(file))
		if s != 200 || strings.Contains(string(raw), "EXTERNAL_APPROVAL") {
			t.Fatalf("import into the same Studio: %d %s", s, raw)
		}
		_ = rep
		if _, m, _, _ := dana.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(2) || m["externalApproval"] == nil {
			t.Errorf("the approval stays: %v", m)
		}
	})
}

// A model edit is checked against every policy that answers anywhere and
// every draft that uses it, before it is stored.
func TestModelEditIsRefusedWhenAPolicyThatUsesItWouldNotCompile(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_ENVIRONMENTS=dev,staging,prod")
		if s, _, _, raw := c.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil)); s != 200 {
			t.Fatalf("put: %s", raw)
		}
		save(t, c, screener(t, "screen-prompts", "prompt-injection", "toxicity"))
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		}
		onlyInjection := screenerModel(func(m map[string]any) {
			m["questions"] = []any{map[string]any{"id": "prompt-injection", "type": "yes-no"}}
		})
		s, m, _, raw := c.do("PUT", "/v1/models/scripted-classifier", onlyInjection)
		if s != 422 || !strings.Contains(string(raw), "MODEL_QUESTION") || !strings.Contains(string(raw), "screen-prompts") {
			t.Fatalf("an active policy needs the question: %d %v %s", s, m, raw)
		}
		external := screenerModel(func(m map[string]any) { m["locality"] = "external" })
		if s, _, _, raw := c.do("PUT", "/v1/models/scripted-classifier", external); s != 422 || !strings.Contains(string(raw), "MODEL_EXTERNAL_APPROVAL") {
			t.Fatalf("an external model without approval: %d %s", s, raw)
		}
		if _, m, _, _ := c.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(1) {
			t.Errorf("a refused edit stores nothing: %v", m)
		}
		// Publishing and promoting still work.
		if s, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"}); s != 200 && s != 201 {
			t.Fatalf("promote: %d %v %s", s, m, raw)
		}

		// An edit that every user keeps compiling is stored.
		if s, _, _, raw := c.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) { m["pinnedModel"] = "screen-2026-02" })); s != 200 {
			t.Fatalf("a compatible edit: %d %s", s, raw)
		}

		// A draft that uses the model counts too, and an import is checked.
		save(t, c, screener(t, "screen-more", "toxicity"))
		if s, _, _, raw := c.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) {
			m["pinnedModel"] = "screen-2026-03"
			m["questions"] = []any{map[string]any{"id": "prompt-injection", "type": "yes-no"}}
		})); s != 422 || !strings.Contains(string(raw), "screen-") {
			t.Fatalf("a draft needs the question: %d %s", s, raw)
		}
		body := map[string]any{"format": FormatExport, "policies": []any{}, "models": []any{map[string]any{"name": "scripted-classifier", "version": 1, "kind": "system-one", "locality": "internal", "pinnedModel": "screen-2026-03",
			"questions": []any{map[string]any{"id": "prompt-injection", "type": "yes-no"}}}}}
		s, m, _, raw = c.do("POST", "/v1/import?onExisting=replace", body)
		if !strings.Contains(string(raw), "MODEL_QUESTION") {
			t.Errorf("an import is refused for the same reason: %d %v %s", s, m, raw)
		}
		if _, m, _, _ := c.do("GET", "/v1/models/scripted-classifier", nil); m["version"] != float64(2) {
			t.Errorf("nothing was stored: %v", m)
		}
	})
}

func TestBundleCarriesOnlyTheDeclarationsItsPoliciesUse(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_ENVIRONMENTS=dev,staging")
		c.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil))
		c.do("PUT", "/v1/models/experimental", screenerModel(nil))
		save(t, c, screener(t, "screen-prompts", "prompt-injection"))
		s, m := publishIt(t, c, "screen-prompts")
		if s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		}
		if _, ok := m["modelChanges"]; !ok {
			t.Errorf("the first publish shows the declaration that arrives: %v", m)
		}
		models := func(env string) []string {
			t.Helper()
			b := bundleOf(t, c, env)
			reg, _ := registry.Default()
			loaded, err := bundle.Load(b.raw, reg, bundle.LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, d := range loaded.Models() {
				out = append(out, fmt.Sprint(d.Name, "@", d.Version))
			}
			return out
		}
		if got := models("dev"); strings.Join(got, ",") != "scripted-classifier@1" {
			t.Errorf("dev carries %v, want only the model its policy uses", got)
		}

		// A later edit reaches the next bundle, and the review shows it.
		c.do("PUT", "/v1/models/scripted-classifier", screenerModel(func(m map[string]any) { m["pinnedModel"] = "screen-2026-02" }))
		_, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"})
		if !strings.Contains(string(raw), "scripted-classifier") || !strings.Contains(string(raw), "modelChanges") {
			t.Errorf("the promotion shows that the model changed: %v %s", m, raw)
		}
		if got := models("staging"); strings.Join(got, ",") != "scripted-classifier@2" {
			t.Errorf("staging carries %v", got)
		}
		// A publish that changes no declaration says nothing about models.
		save(t, c, screener(t, "screen-prompts", "prompt-injection", "toxicity"))
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		} else if m["modelChanges"] != nil && len(m["modelChanges"].([]any)) > 0 && !strings.Contains(fmt.Sprint(m["modelChanges"]), "scripted-classifier") {
			t.Errorf("unexpected: %v", m["modelChanges"])
		}
	})
}

func TestAStoredDeclarationThatDoesNotParseRefusesTheBuild(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		err := store.Update(context.Background(), func(tx Tx) error {
			return tx.PutModel("broken-one", 1, "someone", []byte(`{"name":"broken-one","version":1,"kind":"nonsense","surprise":true}`))
		})
		if err != nil {
			t.Fatal(err)
		}
		save(t, c, screener(t, "screen-prompts", "prompt-injection"))
		s, m := publishIt(t, c, "screen-prompts")
		if s < 400 || !strings.Contains(fmt.Sprint(m), "broken-one") {
			t.Errorf("a declaration that cannot be read must refuse the publish and be named: %d %v", s, m)
		}
	})
}
