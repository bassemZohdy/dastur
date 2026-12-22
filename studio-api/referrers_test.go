package studio

import (
	"fmt"
	"strings"
	"testing"
)

// referrersOf asks Studio which policies refer to a policy.
func referrersOf(c client, id string) (int, map[string]any, []byte) {
	s, m, _, raw := c.do("GET", "/v1/policies/"+id+"/referrers", nil)
	return s, m, raw
}

// referrerLines formats the answer as "policy env@version direct|indirect"
// per referrer, in the order Studio gives them.
func referrerLines(t *testing.T, m map[string]any) string {
	t.Helper()
	list, ok := m["referrers"].([]any)
	if !ok {
		t.Fatalf("referrers must be an array: %v", m)
	}
	var out []string
	for _, r := range list {
		r := r.(map[string]any)
		kind := "indirect"
		if r["direct"] == true {
			kind = "direct"
		}
		out = append(out, fmt.Sprintf("%v %v@%v %s", r["policy"], r["environment"], r["version"], kind))
	}
	return strings.Join(out, "; ")
}

// withoutRule takes a rule out of the body of a document, by its id.
func withoutRule(doc map[string]any, id string) {
	body := doc["body"].(map[string]any)
	var kept []any
	for _, r := range body["rules"].([]any) {
		if r.(map[string]any)["id"] != id {
			kept = append(kept, r)
		}
	}
	body["rules"] = kept
}

// publishWith changes the draft of a policy and publishes it as the next
// version.
func publishWith(t *testing.T, c client, id string, edit func(doc map[string]any)) {
	t.Helper()
	_, m, _, _ := c.do("GET", "/v1/policies/"+id+"/draft", nil)
	doc := m["document"].(map[string]any)
	edit(doc)
	if s, m, _, _ := c.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc}); s != 200 {
		t.Fatalf("save %s: %d %v", id, s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
		t.Fatalf("publish %s: %d %v", id, s, m)
	}
}

// ADR-028 (Studio shows the referrers before a promotion): the answer lists
// the policies whose decision depends on a policy, direct or through
// another, ordered by environment and then by policy id.
func TestReferrersAnswer(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_ENVIRONMENTS=dev,prod")
		mustPublish(t, c, guard(t, "base", nil))
		mustPublish(t, c, guard(t, "direct", func(doc map[string]any) { addRule(doc, refTo("uses-base", "base")) }))
		mustPublish(t, c, guard(t, "via-direct", func(doc map[string]any) { addRule(doc, refTo("uses-direct", "direct")) }))

		s, m, raw := referrersOf(c, "base")
		if s != 200 {
			t.Fatalf("referrers: %d %v", s, m)
		}
		conforms(t, "referrers", api+"PolicyReferrers", raw)
		if m["id"] != "base" {
			t.Errorf("the answer names the policy: %v", m["id"])
		}
		if got := referrerLines(t, m); got != "direct dev@1 direct; via-direct dev@1 indirect" {
			t.Errorf("referrers of base: %s", got)
		}
		// A policy with nothing that depends on it gets an empty array.
		s, m, raw = referrersOf(c, "via-direct")
		if s != 200 || !strings.Contains(string(raw), `"referrers":[]`) {
			t.Errorf("no referrers must be an empty array: %d %s", s, raw)
		}
	})
}

// Two environments with different versions: each environment lists what is
// active there, and the version that is active there. A change published
// to the first environment only does not show in the second.
func TestReferrersPerEnvironment(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_ENVIRONMENTS=dev,prod")
		mustPublish(t, c, guard(t, "base", nil))
		mustPublish(t, c, guard(t, "refers", func(doc map[string]any) { addRule(doc, refTo("uses-base", "base")) }))
		if s, m, _ := referrersOf(c, "base"); s != 200 || referrerLines(t, m) != "refers dev@1 direct" {
			t.Fatalf("only dev has the referrer so far: %d %v", s, m)
		}
		promoteInOrder(t, c, "base", "dev", "prod")
		promoteInOrder(t, c, "refers", "dev", "prod")
		if s, m, _ := referrersOf(c, "base"); s != 200 || referrerLines(t, m) != "refers dev@1 direct; refers prod@1 direct" {
			t.Fatalf("after the promotion to prod: %d %v", s, m)
		}
		publishWith(t, c, "refers", func(doc map[string]any) { doc["description"] = "Second version" })
		if s, m, _ := referrersOf(c, "base"); s != 200 || referrerLines(t, m) != "refers dev@2 direct; refers prod@1 direct" {
			t.Fatalf("a new version in dev only: %d %v", s, m)
		}
	})
}

// A shadow version keeps the version before it answering, so a referrer is
// judged by the version that answers when both refer, by the shadow
// version when only it refers, and a dependency goes through a policy only
// by the version that answers.
func TestReferrersShadow(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "DASTUR_STUDIO_ENVIRONMENTS=dev")
		mustPublish(t, c, guard(t, "base", nil))
		refs := func(doc map[string]any) { addRule(doc, refTo("uses-base", "base")) }
		shadow := func(doc map[string]any) { doc["mode"] = "shadow" }

		// Both versions refer: the answering version is named.
		mustPublish(t, c, guard(t, "answering-refers", refs))
		publishWith(t, c, "answering-refers", shadow)

		// Only the shadow version refers: it is named.
		mustPublish(t, c, guard(t, "shadow-refers", nil))
		publishWith(t, c, "shadow-refers", func(doc map[string]any) { refs(doc); shadow(doc) })

		// The shadow version of mid does not refer; its answering version does.
		// top depends on mid through that answering version.
		mustPublish(t, c, guard(t, "mid", refs))
		mustPublish(t, c, guard(t, "top", func(doc map[string]any) { addRule(doc, refTo("uses-mid", "mid")) }))
		publishWith(t, c, "mid", func(doc map[string]any) { withoutRule(doc, "uses-base"); shadow(doc) })

		// The shadow version of mid2 refers, its answering version does not:
		// top2 depends on mid2 only through the version that answers, so it
		// is not listed.
		mustPublish(t, c, guard(t, "mid2", nil))
		mustPublish(t, c, guard(t, "top2", func(doc map[string]any) { addRule(doc, refTo("uses-mid2", "mid2")) }))
		publishWith(t, c, "mid2", func(doc map[string]any) { refs(doc); shadow(doc) })

		s, m, _ := referrersOf(c, "base")
		want := "answering-refers dev@1 direct; mid dev@1 direct; mid2 dev@2 direct; shadow-refers dev@2 direct; top dev@1 indirect"
		if s != 200 || referrerLines(t, m) != want {
			t.Fatalf("referrers of base: %d %s, want %s", s, referrerLines(t, m), want)
		}
	})
}

// A stored state with a cycle does not hang the walk that looks for the
// dependencies of a policy.
func TestReachesTargetSurvivesACycle(t *testing.T) {
	edges := map[string][]string{"a": {"b"}, "b": {"a", "c"}, "c": {}}
	if reachesTarget(edges, "a", "x") {
		t.Fatal("nothing in the cycle refers to x")
	}
	edges["c"] = []string{"x"}
	if !reachesTarget(edges, "a", "x") {
		t.Fatal("a reaches x through b and c")
	}
}

// The answer leaves out a referrer whose namespace the caller may not read.
func TestKeepReadableDropsWhatTheCallerMayNotRead(t *testing.T) {
	cands := []referrerCandidate{
		{Referrer: Referrer{Policy: "in-pricing", Environment: "dev", Version: 1, Direct: true}, namespace: "pricing"},
		{Referrer: Referrer{Policy: "in-security", Environment: "dev", Version: 2, Direct: true}, namespace: "security"},
		{Referrer: Referrer{Policy: "shared", Environment: "prod", Version: 3}, namespace: ""},
	}
	reader := Identity{Actor: "pat", Roles: []string{"viewer@pricing"}}
	got := keepReadable(cands, reader)
	if len(got) != 1 || got[0].Policy != "in-pricing" {
		t.Fatalf("a reader of pricing sees only its referrer: %+v", got)
	}
	everywhere := Identity{Actor: "ada", Roles: []string{"viewer"}}
	if got := keepReadable(cands, everywhere); len(got) != 3 {
		t.Fatalf("a role that holds everywhere sees all: %+v", got)
	}
	if got := keepReadable(cands[:0], everywhere); got == nil || len(got) != 0 {
		t.Fatalf("no candidates gives an empty list, not nil: %#v", got)
	}
}

// A policy that does not exist is a 404, as for GET /v1/policies/{id}.
func TestReferrersUnknownPolicy(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		s, m, _ := referrersOf(c, "nope")
		if s != 404 || code(m) != "NOT_FOUND" {
			t.Fatalf("an unknown policy: %d %v", s, m)
		}
	})
}

// A reader limited to a namespace sees the referrers of a policy of that
// namespace, and is refused for a policy of another namespace, as
// GET /v1/policies/{id} is.
func TestReferrersNamespaceRestrictedReader(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := newOIDCStudio(t, withNamespaces(t))
		admin := c.as(iss, "ada", "admin")
		pricing := c.as(iss, "pat", "viewer@pricing")
		security := c.as(iss, "sam", "viewer@security")
		mustPublish(t, admin, guard(t, "price-base", func(doc map[string]any) { doc["namespace"] = "pricing" }))
		mustPublish(t, admin, guard(t, "price-user", func(doc map[string]any) {
			doc["namespace"] = "pricing"
			addRule(doc, refTo("uses-base", "price-base"))
		}))

		if s, m, _ := referrersOf(pricing, "price-base"); s != 200 || referrerLines(t, m) != "price-user default@1 direct" {
			t.Fatalf("a reader of pricing sees the referrer: %d %v", s, m)
		}
		if s, m, _ := referrersOf(security, "price-base"); s != 403 || code(m) != "FORBIDDEN" {
			t.Fatalf("a reader of security is refused for a pricing policy: %d %v", s, m)
		}
	})
}
