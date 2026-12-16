package studio

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core/authn/authntest"
)

// FEAT-022.3: the publish-time check on models.

const checkEnvs = "DASTUR_STUDIO_ENVIRONMENTS=dev,staging"

// nodeSays records a report of one node of an environment.
func nodeSays(t *testing.T, rt *Runtime, instance, env string, models ...ModelReport) {
	t.Helper()
	err := rt.svc.Store.ReportRuntime(context.Background(), RuntimeStatus{ID: instance, Environment: env, PollSeconds: 3600, LastSeen: rt.svc.now(), Models: models})
	if err != nil {
		t.Fatal(err)
	}
}

func modelOf(t *testing.T, c client) {
	t.Helper()
	if s, _, _, raw := c.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil)); s != 200 {
		t.Fatalf("declare: %d %s", s, raw)
	}
	save(t, c, screener(t, "screen-prompts", "prompt-injection"))
}

func modelWarningsOf(m map[string]any) []map[string]any {
	var out []map[string]any
	list, _ := m["modelWarnings"].([]any)
	for _, w := range list {
		out = append(out, w.(map[string]any))
	}
	return out
}

func TestPublishWarnsOnUnboundModel(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, checkEnvs)
		modelOf(t, c)
		nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelUnbound))
		nodeSays(t, rt, "node-2", "dev", rep("scripted-classifier", ModelHealthy))
		s, m := publishIt(t, c, "screen-prompts")
		w := modelWarningsOf(m)
		if s != 201 || len(w) != 1 || w[0]["model"] != "scripted-classifier" || w[0]["state"] != "unbound" {
			t.Fatalf("an unbound model is a warning, and the publish goes through: %d %v", s, m)
		}
		if n := w[0]["nodes"].(map[string]any); n["unbound"] != float64(1) || n["healthy"] != float64(1) {
			t.Errorf("the nodes: %v", n)
		}
		conforms(t, "version", api+"VersionSummary", mustJSONBytes(m))

		// The promotion is checked in its own environment: staging has a
		// healthy node, and dev's report does not count there.
		nodeSays(t, rt, "node-3", "staging", rep("scripted-classifier", ModelHealthy))
		s, p, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"})
		if s != 200 || len(modelWarningsOf(p)) != 0 {
			t.Fatalf("staging is healthy: %d %s", s, raw)
		}
		nodeSays(t, rt, "node-3", "staging", rep("scripted-classifier", ModelDrifted))
		save(t, c, screener(t, "screen-prompts", "prompt-injection", "toxicity"))
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 || len(modelWarningsOf(m)) != 1 || modelWarningsOf(m)[0]["state"] != "unbound" {
			t.Fatalf("publish: %d %v", s, m)
		}
		s, p, _, raw = c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 2, "environment": "staging"})
		if w := modelWarningsOf(p); s != 200 || len(w) != 1 || w[0]["state"] != "drifted" {
			t.Fatalf("a drifted model warns on promotion: %d %s", s, raw)
		}
	})
}

func TestPublishBlocksWhenConfigured(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, checkEnvs, "DASTUR_STUDIO_MODEL_CHECK=dev=block,staging=warn")
		modelOf(t, c)
		for _, state := range []string{ModelUnbound, ModelUnreachable, ModelDegraded, ModelDrifted} {
			nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelHealthy))
			nodeSays(t, rt, "node-2", "dev", rep("scripted-classifier", state))
			s, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/publish", nil)
			if s != 409 || code(m) != "MODEL_UNHEALTHY" || !strings.Contains(string(raw), "scripted-classifier") || !strings.Contains(string(raw), state) {
				t.Fatalf("%s: a blocked publish names the model: %d %s", state, s, raw)
			}
		}
		if s, _, _, _ := c.do("GET", "/v1/policies/screen-prompts/versions/1", nil); s != 404 {
			t.Errorf("a refused publish stores nothing: %d", s)
		}
		if s, _, _, _ := c.do("GET", "/v1/policies/screen-prompts/draft", nil); s != 200 {
			t.Errorf("the draft stays: %d", s)
		}
		// Healthy there: it goes through. The setting is per environment.
		nodeSays(t, rt, "node-2", "dev", rep("scripted-classifier", ModelHealthy))
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 || len(modelWarningsOf(m)) != 0 {
			t.Fatalf("healthy publishes without a warning: %d %v", s, m)
		}
		nodeSays(t, rt, "node-9", "staging", rep("scripted-classifier", ModelUnbound))
		if s, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"}); s != 200 || len(modelWarningsOf(m)) != 1 {
			t.Fatalf("staging only warns: %d %s", s, raw)
		}
		_, envs, _, raw := c.do("GET", "/v1/environments", nil)
		if !strings.Contains(string(raw), `"modelCheck":"block"`) || !strings.Contains(string(raw), `"modelCheck":"warn"`) {
			t.Errorf("the setting is shown: %v", envs)
		}
	})
}

func TestUnknownNeverBlocks(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, checkEnvs, "DASTUR_STUDIO_MODEL_CHECK=dev=block,staging=block")
		modelOf(t, c)
		// No node reports at all.
		s, m := publishIt(t, c, "screen-prompts")
		if w := modelWarningsOf(m); s != 201 || len(w) != 1 || w[0]["state"] != "unknown" {
			t.Fatalf("no report is a warning and never a block: %d %v", s, m)
		}
		// A node that reports unknown, and one that reports nothing about this model.
		nodeSays(t, rt, "node-s", "staging", rep("scripted-classifier", ModelUnknown))
		nodeSays(t, rt, "node-2", "staging", rep("another-model", ModelUnbound))
		s, p, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"})
		if w := modelWarningsOf(p); s != 200 || len(w) != 1 || w[0]["state"] != "unknown" {
			t.Fatalf("a reported unknown is a warning and never a block: %d %s", s, raw)
		}
	})
}

func TestRollbackIsNeverBlocked(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, checkEnvs, "DASTUR_STUDIO_MODEL_CHECK=dev=block,staging=block")
		modelOf(t, c)
		nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelHealthy))
		nodeSays(t, rt, "node-s", "staging", rep("scripted-classifier", ModelHealthy))
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 {
			t.Fatalf("v1: %d %v", s, m)
		}
		if s, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"}); s != 200 {
			t.Fatalf("promote: %d %v %s", s, m, raw)
		}
		save(t, c, screener(t, "screen-prompts", "prompt-injection", "toxicity"))
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 {
			t.Fatalf("v2: %d %v", s, m)
		}
		if s, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 2, "environment": "staging"}); s != 200 {
			t.Fatalf("promote 2: %d %v %s", s, m, raw)
		}
		// Now every node is sick, and the change that brought v2 is undone.
		nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelUnreachable))
		nodeSays(t, rt, "node-s", "staging", rep("scripted-classifier", ModelUnbound))
		if s, _, _, raw := c.do("POST", "/v1/environments/staging/rollback", nil); s != 200 {
			t.Fatalf("an environment rollback is never refused for model health: %d %s", s, raw)
		}
		if s, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/rollback", map[string]any{"version": 1}); s != 200 {
			t.Fatalf("a policy rollback is never refused for model health: %d %v %s", s, m, raw)
		}
		// A new publish of anything is still checked.
		if s, m := publishIt(t, c, "screen-prompts"); s != 409 || code(m) != "MODEL_UNHEALTHY" {
			t.Fatalf("a publish is still blocked: %d %v", s, m)
		}
	})
}

func TestWarningIsInTheAuditEntry(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, checkEnvs)
		modelOf(t, c)
		nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelDegraded))
		if s, m := publishIt(t, c, "screen-prompts"); s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		}
		nodeSays(t, rt, "node-s", "staging", rep("scripted-classifier", ModelUnreachable))
		if s, m, _, raw := c.do("POST", "/v1/policies/screen-prompts/promote", map[string]any{"version": 1, "environment": "staging"}); s != 200 {
			t.Fatalf("promote: %d %v %s", s, m, raw)
		}
		_, m, _, _ := c.do("GET", "/v1/audit?limit=50", nil)
		found := map[string]string{}
		for _, e := range m["entries"].([]any) {
			e := e.(map[string]any)
			if d, ok := e["details"].(map[string]any); ok && d["modelWarnings"] != nil {
				found[fmt.Sprint(e["action"])] = fmt.Sprint(d["modelWarnings"])
			}
		}
		if !strings.Contains(found["policy.publish"], "degraded") || !strings.Contains(found["policy.promote"], "unreachable") {
			t.Errorf("the warnings are in the audit entries: %v", found)
		}
	})
}

// FEAT-022.3 (security): an edit of a declaration is judged against the
// namespace constraints of the policies that use it, also those that do not
// compile today (a draft with another fault): the edit must not be the
// way round a namespace that forbids external models.
func TestModelEditIsCheckedAgainstNamespaceConstraints(t *testing.T) {
	file := modelNamespaces(t)
	eachStore(t, func(t *testing.T, store Store) {
		iss := authntest.New(oidcAudience)
		t.Cleanup(iss.Close)
		_, c := newStudio(t, store, "DASTUR_STUDIO_NAMESPACES_FILE="+file, "DASTUR_STUDIO_AUTH_MODE=oidc", "DASTUR_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "DASTUR_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience)
		c.token = ""
		dana := c.as(iss, "dana", "author", "publisher")
		d := modelLeafPolicy(t, "internal-only", nil)
		d["id"] = "internal-draft"
		d["body"].(map[string]any)["rules"].([]any)[0].(map[string]any)["when"] = "input.tool =="
		if s, m, _, raw := dana.do("POST", "/v1/policies", map[string]any{"document": d}); s != 201 || m["validation"].(map[string]any)["valid"] == true {
			t.Fatalf("a draft with a fault is only a draft: %d %s", s, raw)
		}
		external := map[string]any{"kind": "llm", "locality": "external", "pinnedModel": "m-1"}
		s, m, _, raw := dana.do("PUT", "/v1/models/scripted-agent", external)
		if s != 422 || !strings.Contains(string(raw), "NAMESPACE_MODEL_EXTERNAL") || !strings.Contains(string(raw), "internal-draft") {
			t.Fatalf("the declaration is refused for the namespace: %d %v %s", s, m, raw)
		}
		if s, _, _, _ := dana.do("GET", "/v1/models/scripted-agent", nil); s != 404 {
			t.Errorf("nothing was stored: %d", s)
		}
		// An internal declaration is fine, and so is an external one once no
		// policy of that namespace uses the model.
		if s, _, _, raw := dana.do("PUT", "/v1/models/scripted-agent", map[string]any{"kind": "llm", "locality": "internal", "pinnedModel": "m-1"}); s != 200 {
			t.Fatalf("internal: %d %s", s, raw)
		}
		if s, _, _, raw := dana.do("DELETE", "/v1/policies/internal-draft/draft", nil); s != 204 && s != 200 {
			t.Fatalf("discard: %d %s", s, raw)
		}
		if s, _, _, raw := dana.do("PUT", "/v1/models/scripted-agent", external); s != 200 {
			t.Fatalf("external with no user: %d %s", s, raw)
		}
	})
}

// ---- security review: gaps in the walk, and what the caller may see ----------

func adminCtx() context.Context {
	return withIdentity(context.Background(), Identity{Actor: "ada", Roles: []string{RoleAdmin}})
}

// seedVersions stores versions straight into the Registry, to give the check
// references that cannot be read.
func seedVersions(t *testing.T, rt *Runtime, versions ...Version) {
	t.Helper()
	err := rt.svc.Store.Update(context.Background(), func(tx Tx) error {
		for _, v := range versions {
			if err := tx.AddVersion(v); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func refBody(ids ...string) map[string]any {
	var rules []any
	for _, id := range ids {
		rules = append(rules, map[string]any{"id": "r-" + id, "kind": "policy", "policy": id, "use": "rules"})
	}
	return map[string]any{"body": map[string]any{"rules": rules}}
}

// A reference that is missing or does not parse does not stop the walk.
func TestMissingReferenceDoesNotHideModelsBelowIt(t *testing.T) {
	rt, _ := newStudio(t, NewMemoryStore(), checkEnvs)
	seedVersions(t, rt,
		Version{PolicyID: "inner", Version: 1, Document: mustJSONBytes(screener(t, "inner", "toxicity"))},
		Version{PolicyID: "broken", Version: 1, Document: []byte("{not json")},
	)
	active := map[string]int{"gone": 3, "broken": 1, "inner": 1}
	// Repeat: the order the references are met in is not fixed.
	for i := 0; i < 20; i++ {
		err := rt.svc.Store.View(context.Background(), func(tx Tx) error {
			used, gaps, err := usedModels(tx, active, refBody("gone", "broken", "inner"))
			if err != nil {
				return err
			}
			if !used["scripted-classifier"] {
				t.Fatalf("the model below the unreadable references is checked: %v", used)
			}
			if fmt.Sprint(gaps) != "[broken gone]" {
				t.Fatalf("both gaps are recorded: %v", gaps)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestGapIsAWarningNeverABlock(t *testing.T) {
	rt, c := newStudio(t, NewMemoryStore(), checkEnvs, "DASTUR_STUDIO_MODEL_CHECK=dev=block,staging=block")
	modelOf(t, c)
	seedVersions(t, rt, Version{PolicyID: "inner", Version: 1, Document: mustJSONBytes(screener(t, "inner", "toxicity"))})
	active := map[string]int{"gone": 1, "inner": 1}
	check := func() ([]ModelWarning, []ModelWarning, error) {
		var shown, full []ModelWarning
		ctx, e := rt.svc.withModelReports(adminCtx())
		if e != nil {
			t.Fatal(e)
		}
		err := rt.svc.Store.View(context.Background(), func(tx Tx) (err error) {
			shown, full, err = rt.svc.modelWarnings(ctx, tx, "dev", active, refBody("gone", "inner"))
			return err
		})
		return shown, full, err
	}
	// The model found elsewhere is healthy: only the gap is reported, and it does not block.
	nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelHealthy))
	shown, _, err := check()
	if err != nil || len(shown) != 1 || shown[0].Model != "" || shown[0].State != ModelUnknown ||
		shown[0].Reason != "a referenced policy could not be read: gone" {
		t.Fatalf("a gap is a warning only: %v %+v", err, shown)
	}
	// The model found elsewhere is still judged, and blocks.
	nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelUnbound))
	_, _, err = check()
	if e, ok := err.(*Error); !ok || e.Code != CodeModelUnhealthy || !strings.Contains(e.Message, "scripted-classifier") {
		t.Fatalf("the unhealthy model is judged: %v", err)
	}
}

// hiddenScenario: a policy of no namespace, which a pricing
// publisher cannot read uses the model; a pricing policy refers to it.
func hiddenScenario(t *testing.T, env ...string) (*Runtime, *authntest.Issuer, client, client) {
	t.Helper()
	iss := authntest.New(oidcAudience)
	t.Cleanup(iss.Close)
	rt, c := newStudio(t, NewMemoryStore(), append([]string{
		checkEnvs, withNamespaces(t), "DASTUR_STUDIO_AUTH_MODE=oidc", "DASTUR_STUDIO_AUTH_OIDC_ISSUER=" + iss.URL, "DASTUR_STUDIO_AUTH_OIDC_AUDIENCE=" + oidcAudience,
	}, env...)...)
	c.token = ""
	admin := c.as(iss, "ada", "admin")
	if s, _, _, raw := admin.do("PUT", "/v1/models/scripted-classifier", screenerModel(nil)); s != 200 {
		t.Fatalf("model: %d %s", s, raw)
	}
	secret := screener(t, "secret-screen", "toxicity")
	save(t, admin, secret)
	if s, m := publishIt(t, admin, "secret-screen"); s != 201 {
		t.Fatalf("publish secret: %d %v", s, m)
	}
	nodeSays(t, rt, "node-1", "dev", rep("scripted-classifier", ModelUnbound))
	return rt, iss, admin, c.as(iss, "pat", "author@pricing", "publisher@pricing", "viewer@pricing")
}

func pricingRefers(t *testing.T, c client) {
	t.Helper()
	doc := example(t, "guardrail-content-classifier.yaml")
	delete(doc, "version")
	doc["id"], doc["namespace"] = "price-rules", "pricing"
	body := doc["body"].(map[string]any)
	body["rules"] = []any{refTo("r-secret", "secret-screen")}
	save(t, c, doc)
}

func TestWarningsHideModelsTheCallerCannotRead(t *testing.T) {
	_, _, _, pat := hiddenScenario(t)
	pricingRefers(t, pat)
	s, m := publishIt(t, pat, "price-rules")
	if s != 201 {
		t.Fatalf("publish: %d %v", s, m)
	}
	if w := modelWarningsOf(m); len(w) != 0 || strings.Contains(fmt.Sprint(m), "scripted-classifier") {
		t.Fatalf("a model the caller cannot read is not named: %v", m)
	}
}

func TestBlockForHiddenModelDoesNotNameIt(t *testing.T) {
	_, _, _, pat := hiddenScenario(t, "DASTUR_STUDIO_MODEL_CHECK=dev=block")
	pricingRefers(t, pat)
	s, m := publishIt(t, pat, "price-rules")
	if s != 409 || code(m) != "MODEL_UNHEALTHY" {
		t.Fatalf("still refused: %d %v", s, m)
	}
	if all := fmt.Sprint(m); strings.Contains(all, "scripted-classifier") || !strings.Contains(all, "a model used through a policy you cannot read is unhealthy") {
		t.Fatalf("the refusal does not name it: %v", m)
	}
}

func TestAuditKeepsTheFullList(t *testing.T) {
	_, _, admin, pat := hiddenScenario(t)
	pricingRefers(t, pat)
	if s, m := publishIt(t, pat, "price-rules"); s != 201 {
		t.Fatalf("publish: %d %v", s, m)
	}
	_, m, _, _ := admin.do("GET", "/v1/audit?limit=50", nil)
	for _, e := range m["entries"].([]any) {
		e := e.(map[string]any)
		if e["action"] == "policy.publish" && fmt.Sprint(e["policy"]) == "price-rules" {
			if !strings.Contains(fmt.Sprint(e["details"]), "scripted-classifier") {
				t.Fatalf("the audit entry has the full list: %v", e)
			}
			return
		}
	}
	t.Fatalf("no audit entry: %v", m)
}

// A caller limited to some namespaces is not told the id of an unreadable
// policy; the generic text names nothing (security review of FEAT-022.3).
func TestGapReasonHidesIdFromLimitedCallers(t *testing.T) {
	w := ModelWarning{State: ModelUnknown, Reason: "a referenced policy could not be read: secret-policy"}
	if strings.Contains(genericGapReason(w, true), "secret-policy") {
		t.Fatal("a limited caller must not see the id")
	}
	if !strings.Contains(genericGapReason(w, false), "secret-policy") {
		t.Fatal("a caller who reads everything sees the id")
	}
}
