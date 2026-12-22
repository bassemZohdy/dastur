package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bassemZohdy/dastur/core/authn/authntest"
	"github.com/bassemZohdy/dastur/spec"
)

// releaseNamespaces is a namespaces file of three namespaces without
// constraints, for the namespace tests of release.
func releaseNamespaces(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte("namespaces:\n  - id: pricing\n  - id: ops\n  - id: risk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return "DASTUR_STUDIO_NAMESPACES_FILE=" + file
}

// protectedStudioRT is a Studio with the environments dev, stage and prod,
// signing in with people, whose protected environments are the given
// list (FEAT-030.3, ADR-020). Its namespaces are pricing, ops and risk.
func protectedStudioRT(t *testing.T, store Store, protected string, extra ...string) (*Runtime, *authntest.Issuer, client) {
	t.Helper()
	iss := authntest.New(oidcAudience)
	t.Cleanup(iss.Close)
	env := append([]string{
		releaseNamespaces(t), "DASTUR_STUDIO_AUTH_MODE=oidc", "DASTUR_STUDIO_AUTH_OIDC_ISSUER=" + iss.URL,
		"DASTUR_STUDIO_AUTH_OIDC_AUDIENCE=" + oidcAudience, "DASTUR_STUDIO_ENVIRONMENTS=dev,stage,prod",
		"DASTUR_STUDIO_PROTECTED_ENVIRONMENTS=" + protected,
	}, extra...)
	rt, c := newStudio(t, store, env...)
	c.token = ""
	return rt, iss, c
}

// protectedStudio is protectedStudioRT without the runtime.
func protectedStudio(t *testing.T, store Store, protected string, extra ...string) (*authntest.Issuer, client) {
	t.Helper()
	_, iss, c := protectedStudioRT(t, store, protected, extra...)
	return iss, c
}

// setDraftNamespace writes a draft whose namespace is ns, bypassing the
// check of SaveDraft that keeps the namespace of a policy fixed. The API
// never allows it; this is the state the namespace rule guards against.
func setDraftNamespace(t *testing.T, rt *Runtime, id, ns string) {
	t.Helper()
	err := rt.Service().Store.Update(context.Background(), func(tx Tx) error {
		d, err := tx.Draft(id)
		if err != nil {
			return err
		}
		if d == nil {
			// Publishing consumes the draft: start from the latest version.
			latest, err := latestOf(tx, id)
			if err != nil || latest == nil {
				return fmt.Errorf("no version of %s to start a draft from: %v", id, err)
			}
			d = &Draft{PolicyID: id, Revision: 1, BasedOnVersion: latest.Version, Document: latest.Document, Valid: true}
		}
		doc := map[string]any{}
		if err := json.Unmarshal(d.Document, &doc); err != nil {
			return err
		}
		doc["namespace"] = ns
		raw, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		d.Document = raw
		return tx.PutDraft(*d)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// refusedForNamespace is refusedForRelease that also names the namespace
// missing.
func refusedForNamespace(t *testing.T, what string, s int, m map[string]any, raw []byte, env, ns string) {
	t.Helper()
	refusedForRelease(t, what, s, m, raw, env)
	if msg := fmt.Sprint(m["error"].(map[string]any)["message"]); !strings.Contains(msg, "'"+ns+"'") {
		t.Errorf("%s: the refusal must name the namespace %s missing: %q", what, ns, msg)
	}
}

var policySeq atomic.Int64

// createPublished stores a policy with an id of its own and publishes it
// into the first environment. The policy is in namespace ns, or in none.
func createPublished(t *testing.T, c client, ns string) string {
	t.Helper()
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	if ns != "" {
		doc["namespace"] = ns
	}
	id := fmt.Sprintf("release-%d", policySeq.Add(1))
	doc["id"] = id
	if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
		t.Fatalf("create: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", map[string]any{}); s != 201 {
		t.Fatalf("publish: %d %v", s, m)
	}
	return id
}

// environmentView returns what GET /v1/environments says about one
// environment.
func environmentView(t *testing.T, c client, name string) map[string]any {
	t.Helper()
	s, m, _, _ := c.do("GET", "/v1/environments", nil)
	if s != 200 {
		t.Fatalf("environments: %d %v", s, m)
	}
	for _, e := range m["environments"].([]any) {
		if e := e.(map[string]any); e["name"] == name {
			return e
		}
	}
	t.Fatalf("no environment %s in %v", name, m)
	return nil
}

// environmentPolicies returns how many policies are active in one
// environment, as GET /v1/environments reports it.
func environmentPolicies(t *testing.T, c client, name string) int {
	t.Helper()
	s, m, _, _ := c.do("GET", "/v1/environments", nil)
	if s != 200 {
		t.Fatalf("environments: %d %v", s, m)
	}
	for _, e := range m["environments"].([]any) {
		e := e.(map[string]any)
		if e["name"] == name {
			return int(e["policies"].(float64))
		}
	}
	t.Fatalf("no environment %s in %v", name, m)
	return -1
}

// promoteInOrder promotes version 1 through the environments in turn, as
// a promotion needs the environment before it.
func promoteInOrder(t *testing.T, c client, id string, envs ...string) {
	t.Helper()
	for _, env := range envs {
		if s, m, _ := promoteTo(c, id, env); s != 200 {
			t.Fatalf("promote to %s: %d %v", env, s, m)
		}
	}
}

func promoteTo(c client, id, env string) (int, map[string]any, []byte) {
	return promoteVersion(c, id, 1, env)
}

func promoteVersion(c client, id string, version int, env string) (int, map[string]any, []byte) {
	s, m, _, raw := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": version, "environment": env})
	return s, m, raw
}

// refusedForRelease checks the answer of a refused call: FORBIDDEN, the
// permission it lacks, and the environment it would have changed.
func refusedForRelease(t *testing.T, what string, s int, m map[string]any, raw []byte, env string) {
	t.Helper()
	if s != http.StatusForbidden || code(m) != "FORBIDDEN" {
		t.Fatalf("%s: want 403 FORBIDDEN, got %d %v", what, s, m)
	}
	msg := fmt.Sprint(m["error"].(map[string]any)["message"])
	if !strings.Contains(msg, "'release'") || !strings.Contains(msg, "'"+env+"'") {
		t.Errorf("%s: the refusal must name the permission and the environment: %q", what, msg)
	}
	conforms(t, what, spec.ErrorSchema, raw)
}

// A promotion into a protected environment needs release in addition to
// publish; a publisher is refused and nothing changes; an unprotected
// environment is as before.
func TestPromotionToProtectedEnvironmentNeedsRelease(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := protectedStudio(t, store, "prod")
		writer := c.as(iss, "dana", "author", "publisher")
		publisher := c.as(iss, "sam", "publisher")
		releaser := c.as(iss, "rae", "releaser")
		id := createPublished(t, writer, "")

		if s, m, _ := promoteTo(publisher, id, "stage"); s != 200 {
			t.Fatalf("an unprotected environment stays open to a publisher: %d %v", s, m)
		}
		s, m, raw := promoteTo(publisher, id, "prod")
		refusedForRelease(t, "publisher to prod", s, m, raw, "prod")
		if n := environmentPolicies(t, writer, "prod"); n != 0 {
			t.Errorf("a refused promotion changed prod: %d policies", n)
		}
		if s, m, _ := promoteTo(releaser, id, "prod"); s != 200 {
			t.Fatalf("releaser to prod: %d %v", s, m)
		}
		if n := environmentPolicies(t, writer, "prod"); n != 1 {
			t.Errorf("prod has %d policies after the release, want 1", n)
		}
		if environmentView(t, writer, "prod")["protected"] != true || environmentView(t, writer, "stage")["protected"] != false {
			t.Errorf("GET /v1/environments must say which environments are protected")
		}
	})
}

// The first environment protected: a publish needs release too.
func TestPublishIntoProtectedFirstEnvironmentNeedsRelease(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := protectedStudio(t, store, "dev")
		writer := c.as(iss, "dana", "author")
		publisher := c.as(iss, "sam", "publisher")
		releaser := c.as(iss, "rae", "releaser")
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		id := doc["id"].(string)
		if s, m, _, _ := writer.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		s, m, _, raw := publisher.do("POST", "/v1/policies/"+id+"/publish", map[string]any{})
		refusedForRelease(t, "publish into dev", s, m, raw, "dev")
		if n := environmentPolicies(t, writer, "dev"); n != 0 {
			t.Errorf("a refused publish changed dev: %d", n)
		}
		if s, m, _, _ := releaser.do("POST", "/v1/policies/"+id+"/publish", map[string]any{}); s != 201 {
			t.Fatalf("releaser publish: %d %v", s, m)
		}
	})
}

// An empty list changes nothing: a publisher promotes to prod as before.
func TestEmptyProtectedEnvironmentsChangesNothing(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := protectedStudio(t, store, "")
		writer := c.as(iss, "dana", "author", "publisher")
		id := createPublished(t, writer, "")
		if s, m, _ := promoteTo(writer, id, "stage"); s != 200 {
			t.Fatalf("stage: %d %v", s, m)
		}
		if s, m, _ := promoteTo(writer, id, "prod"); s != 200 {
			t.Fatalf("with no protected environment a publisher promotes to prod: %d %v", s, m)
		}
	})
}

// Retiring a policy takes it out of every protected environment it is
// active in now, so it needs release there. Unretiring puts it in no
// environment, so it needs nothing: a publish lifts the retirement anyway.
func TestRetireNeedsReleaseOnlyWhereActiveNow(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := protectedStudio(t, store, "prod")
		writer := c.as(iss, "dana", "author", "publisher")
		publisher := c.as(iss, "sam", "publisher")
		releaser := c.as(iss, "rae", "releaser")
		id := createPublished(t, writer, "")
		promoteInOrder(t, publisher, id, "stage")
		promoteInOrder(t, releaser, id, "prod")
		s, m, _, raw := publisher.do("POST", "/v1/policies/"+id+"/retire", map[string]any{})
		refusedForRelease(t, "publisher retires a policy active in prod", s, m, raw, "prod")
		if n := environmentPolicies(t, writer, "prod"); n != 1 {
			t.Errorf("a refused retirement changed prod: %d", n)
		}
		if s, m, _, _ := releaser.do("POST", "/v1/policies/"+id+"/retire", map[string]any{}); s != 200 {
			t.Fatalf("releaser retires: %d %v", s, m)
		}
		if s, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/unretire", nil); s != 200 {
			t.Fatalf("unretiring needs no release: %d %v", s, m)
		}
		// Not active in prod any more: a publisher retires it.
		if s, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/retire", map[string]any{}); s != 200 {
			t.Fatalf("a policy in no protected environment is retired by a publisher: %d %v", s, m)
		}
	})
}

// A rollout raise and a rollback of a protected environment are about the
// whole environment: a role limited to a namespace is refused, and a
// publisher too.
func TestRolloutAndRollbackOfProtectedEnvironmentNeedReleaseEverywhere(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := protectedStudio(t, store, "prod", "DASTUR_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE=prod=10")
		writer := c.as(iss, "dana", "author", "publisher")
		releaser := c.as(iss, "rae", "releaser")
		limited := c.as(iss, "ria", "releaser@pricing")
		id := createPublished(t, writer, "")
		promoteInOrder(t, writer, id, "stage")
		promoteInOrder(t, releaser, id, "prod")
		raise := func(c client) (int, map[string]any, []byte) {
			s, m, _, raw := c.do("POST", "/v1/environments/prod/rollout", map[string]any{"share": 100})
			return s, m, raw
		}
		s, m, raw := raise(writer)
		refusedForRelease(t, "publisher raises the rollout of prod", s, m, raw, "prod")
		if s, m, _, _ := limited.do("POST", "/v1/environments/prod/rollout", map[string]any{"share": 100}); s != http.StatusForbidden || code(m) != "FORBIDDEN" {
			t.Errorf("a releaser limited to a namespace raises the rollout of prod: %d %v", s, m)
		}
		// The first promotion into prod had nothing to stage against, so no
		// rollout is in progress here: the releaser is past the check, which
		// is all this asserts.
		if s, m, _ := raise(releaser); s == http.StatusForbidden {
			t.Fatalf("releaser raises the rollout: %d %v", s, m)
		}
		rollback := func(c client) (int, map[string]any, []byte) {
			s, m, _, raw := c.do("POST", "/v1/environments/prod/rollback", map[string]any{})
			return s, m, raw
		}
		s, m, raw = rollback(writer)
		refusedForRelease(t, "publisher rolls back prod", s, m, raw, "prod")
		if s, m, _ := rollback(releaser); s == http.StatusForbidden {
			t.Fatalf("releaser rolls back prod: %d %v", s, m)
		}
	})
}

// A namespaced releaser releases the policies of its namespace only.
func TestReleaseLimitedToANamespace(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := protectedStudio(t, store, "prod")
		writer := c.as(iss, "dana", "author", "publisher")
		ria := c.as(iss, "ria", "publisher", "releaser@pricing")
		inNS := createPublished(t, writer, "pricing")
		loose := createPublished(t, writer, "")
		promoteInOrder(t, writer, inNS, "stage")
		promoteInOrder(t, writer, loose, "stage")
		if s, m, _ := promoteTo(ria, inNS, "prod"); s != 200 {
			t.Fatalf("releaser@pricing promotes a pricing policy: %d %v", s, m)
		}
		s, m, _ := promoteTo(ria, loose, "prod")
		if s != http.StatusForbidden || code(m) != "FORBIDDEN" {
			t.Fatalf("releaser@pricing promotes a policy of no namespace: %d %v", s, m)
		}
	})
}

// Review (ADR-025): a request to change a protected environment is checked
// when it is asked; the approval performs it with the review permission
// alone.
func TestReviewOfPromotionToProtectedEnvironment(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := protectedStudio(t, store, "prod", "DASTUR_STUDIO_REVIEW_ENVIRONMENTS=prod")
		writer := c.as(iss, "dana", "author", "publisher")
		publisher := c.as(iss, "sam", "publisher")
		releaser := c.as(iss, "rae", "releaser")
		reviewer := c.as(iss, "rev", "reviewer")
		id := createPublished(t, writer, "")
		promoteInOrder(t, writer, id, "stage")

		s, m, _ := promoteTo(publisher, id, "prod")
		if s != http.StatusForbidden || code(m) != "FORBIDDEN" {
			t.Fatalf("a publisher asks for prod: %d %v", s, m)
		}
		if _, m, _, _ := writer.do("GET", "/v1/reviews", nil); len(m["reviews"].([]any)) != 0 {
			t.Errorf("a refused request stored a review: %v", m)
		}
		s, m, _, _ = releaser.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": "prod"})
		if s != 202 || m["status"] != "pending" || releasedCount(m) == 0 {
			t.Fatalf("a releaser asks for prod: %d %v", s, m)
		}
		reviewID := fmt.Sprint(m["id"])
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+reviewID+"/approve", map[string]any{"reason": "ok"}); s != 200 {
			t.Fatalf("a reviewer approves without release: %d %v", s, m)
		}
		if n := environmentPolicies(t, writer, "prod"); n != 1 {
			t.Errorf("the approved promotion did not reach prod: %d", n)
		}
	})
}

// A protection added after the request: the approval performs a change
// to a protected environment, so the approver needs release too.
func TestApprovalOfRequestMadeBeforeProtection(t *testing.T) {
	iss := authntest.New(oidcAudience)
	t.Cleanup(iss.Close)
	rt, c := newStudio(t, NewMemoryStore(), withNamespaces(t), "DASTUR_STUDIO_AUTH_MODE=oidc", "DASTUR_STUDIO_AUTH_OIDC_ISSUER="+iss.URL,
		"DASTUR_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience, "DASTUR_STUDIO_ENVIRONMENTS=dev,prod", "DASTUR_STUDIO_REVIEW_ENVIRONMENTS=prod")
	c.token = ""
	writer := c.as(iss, "dana", "author", "publisher")
	publisher := c.as(iss, "sam", "publisher")
	reviewer := c.as(iss, "rev", "reviewer")
	releaser := c.as(iss, "rae", "releaser", "reviewer") // approves what it asks for only if it is not the asker
	id := createPublished(t, writer, "")
	s, m, _ := promoteTo(publisher, id, "prod")
	if s != 202 || releasedCount(m) != 0 {
		t.Fatalf("prod is not protected yet, the request waits: %d %v", s, m)
	}
	reviewID := fmt.Sprint(m["id"])
	rt.Service().ProtectedEnvironments = []string{"prod"}
	if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+reviewID+"/approve", map[string]any{"reason": "ok"}); s != http.StatusForbidden || code(m) != "FORBIDDEN" {
		t.Fatalf("a reviewer approves into a protected environment without release: %d %v", s, m)
	}
	if _, m, _, _ := reviewer.do("GET", "/v1/reviews/"+reviewID, nil); m["status"] != "pending" {
		t.Errorf("the refused approval must leave the review waiting: %v", m)
	}
	if s, m, _, _ := releaser.do("POST", "/v1/reviews/"+reviewID+"/approve", map[string]any{"reason": "ok"}); s != 200 {
		t.Fatalf("a releaser approves: %d %v", s, m)
	}
}

// An unknown name in studio.protectedEnvironments is a configuration error.
func TestProtectedEnvironmentsConfiguration(t *testing.T) {
	if _, err := newStudioErr(t, "DASTUR_STUDIO_ENVIRONMENTS=dev,prod", "DASTUR_STUDIO_PROTECTED_ENVIRONMENTS=qa"); err == nil || !strings.Contains(err.Error(), "studio.protectedEnvironments") {
		t.Errorf("an unknown protected environment must be refused at start: %v", err)
	}
}

// The namespace of what a protected environment runs needs release too,
// not only the namespace of the latest version. The namespace of a policy is
// fixed by the API, so the state below is written to the store directly. P
// runs version 1 in namespace ops in prod; version 2, in namespace pricing,
// is in dev.
func policyMovedBehindProdRun(t *testing.T, rt *Runtime, iss *authntest.Issuer, c client) (id string, writer, releaser client) {
	t.Helper()
	writer = c.as(iss, "dana", "author", "publisher")
	releaser = c.as(iss, "rae", "releaser")
	id = createPublished(t, writer, "ops")
	promoteInOrder(t, writer, id, "stage")
	// Where review is required for prod, the first promotion waits for a reviewer.
	if s, m, _ := promoteTo(releaser, id, "prod"); s == 202 {
		reviewer := c.as(iss, "rv", "reviewer")
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+fmt.Sprint(m["id"])+"/approve", map[string]any{"reason": "ok"}); s != 200 {
			t.Fatalf("approve the first promotion into prod: %d %v", s, m)
		}
	} else if s != 200 {
		t.Fatalf("promote version 1 to prod: %d %v", s, m)
	}
	setDraftNamespace(t, rt, id, "pricing")
	if s, m, _, _ := writer.do("POST", "/v1/policies/"+id+"/publish", map[string]any{}); s != 201 {
		t.Fatalf("publish version 2 into dev: %d %v", s, m)
	}
	if s, m, _ := promoteVersion(writer, id, 2, "stage"); s != 200 {
		t.Fatalf("promote version 2 to stage: %d %v", s, m)
	}
	return id, writer, releaser
}

// Promotion into a protected environment: every namespace the change touches
// there needs release, the one of the policy, of the version promoted and of
// the version active there now. A namespaced releaser who holds one of them
// is refused, and the refusal names the one missing.
func TestPromotionNeedsReleaseForEveryNamespaceItTouches(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, iss, c := protectedStudioRT(t, store, "prod")
		id, _, _ := policyMovedBehindProdRun(t, rt, iss, c)
		pricing := c.as(iss, "ria", "releaser@pricing")
		both := c.as(iss, "rab", "releaser@pricing", "releaser@ops")
		s, m, raw := promoteVersion(pricing, id, 2, "prod")
		refusedForNamespace(t, "releaser@pricing promotes into prod over ops", s, m, raw, "prod", "ops")
		if s, m, _ := promoteVersion(both, id, 2, "prod"); s != 200 {
			t.Fatalf("a releaser of both namespaces promotes: %d %v", s, m)
		}
	})
}

// Publishing into a protected first environment needs release for the
// namespace of the draft as well as the one of the policy and the version
// active there.
func TestPublishNeedsReleaseForTheDraftNamespace(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, iss, c := protectedStudioRT(t, store, "dev")
		writer := c.as(iss, "dana", "author")
		ops := c.as(iss, "ro", "publisher", "releaser@ops")
		both := c.as(iss, "rb", "releaser@ops", "releaser@pricing")
		id := createPublished(t, c.as(iss, "rae", "releaser", "author"), "ops")
		setDraftNamespace(t, rt, id, "pricing")
		s, m, _, raw := ops.do("POST", "/v1/policies/"+id+"/publish", map[string]any{})
		refusedForNamespace(t, "publish of a draft in pricing by a releaser of ops", s, m, raw, "dev", "pricing")
		if n := environmentPolicies(t, writer, "dev"); n != 1 {
			t.Errorf("a refused publish changed dev: %d policies", n)
		}
		if s, m, _, _ := both.do("POST", "/v1/policies/"+id+"/publish", map[string]any{}); s != 201 {
			t.Fatalf("a releaser of both namespaces publishes: %d %v", s, m)
		}
	})
}

// Retiring a policy takes it out of the protected environments it runs in,
// so the namespaces of those versions need release as well as the policy's.
func TestRetireNeedsReleaseForTheNamespaceOfWhatRuns(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, iss, c := protectedStudioRT(t, store, "prod")
		id, _, _ := policyMovedBehindProdRun(t, rt, iss, c)
		pricing := c.as(iss, "ria", "releaser@pricing")
		s, m, _, raw := pricing.do("POST", "/v1/policies/"+id+"/retire", map[string]any{})
		refusedForNamespace(t, "releaser@pricing retires a policy that runs in ops", s, m, raw, "prod", "ops")
		both := c.as(iss, "rab", "releaser@pricing", "releaser@ops")
		if s, m, _, _ := both.do("POST", "/v1/policies/"+id+"/retire", map[string]any{}); s != 200 {
			t.Fatalf("a releaser of both namespaces retires: %d %v", s, m)
		}
	})
}

// A review of a promotion records what its asker held. The approver needs
// review alone for those; a namespace that enters the change after the
// request needs release from the approver.
func TestReviewOfPromotionCoversTheNamespacesAskedFor(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, iss, c := protectedStudioRT(t, store, "prod", "DASTUR_STUDIO_REVIEW_ENVIRONMENTS=prod")
		id, writer, _ := policyMovedBehindProdRun(t, rt, iss, c)
		pricing := c.as(iss, "ria", "releaser@pricing")
		both := c.as(iss, "rab", "releaser@pricing", "releaser@ops")
		reviewer := c.as(iss, "rev", "reviewer")
		s, m, raw := promoteVersion(pricing, id, 2, "prod")
		refusedForNamespace(t, "asking with releaser@pricing alone", s, m, raw, "prod", "ops")
		s, m, _, _ = both.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 2, "environment": "prod"})
		if s != 202 || releasedCount(m) != 2 {
			t.Fatalf("asking with both namespaces waits and records both grants: %d %v", s, m)
		}
		reviewID := fmt.Sprint(m["id"])
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+reviewID+"/approve", map[string]any{"reason": "ok"}); s != 200 {
			t.Fatalf("a reviewer approves what was asked with release for every namespace: %d %v", s, m)
		}
		if n := environmentPolicies(t, writer, "prod"); n != 1 {
			t.Errorf("the approved promotion did not reach prod: %d", n)
		}
	})
}

// The policy moves to a namespace nobody asked for while the review waits:
// the approver needs release for that namespace too.
func TestApprovalRecomputesTheNamespacesWhenTheyChanged(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, iss, c := protectedStudioRT(t, store, "prod", "DASTUR_STUDIO_REVIEW_ENVIRONMENTS=prod")
		id, writer, _ := policyMovedBehindProdRun(t, rt, iss, c)
		both := c.as(iss, "rab", "releaser@pricing", "releaser@ops")
		reviewer := c.as(iss, "rev", "reviewer")
		riskReleaser := c.as(iss, "rk", "releaser@risk", "reviewer")
		s, m, _, _ := both.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 2, "environment": "prod"})
		if s != 202 {
			t.Fatalf("ask: %d %v", s, m)
		}
		reviewID := fmt.Sprint(m["id"])
		// A version in risk becomes the latest one of the policy.
		setDraftNamespace(t, rt, id, "risk")
		if s, m, _, _ := writer.do("POST", "/v1/policies/"+id+"/publish", map[string]any{}); s != 201 {
			t.Fatalf("publish in risk: %d %v", s, m)
		}
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+reviewID+"/approve", map[string]any{"reason": "ok"}); s != http.StatusForbidden {
			t.Fatalf("the approver needs release for risk, which was not asked for: %d %v", s, m)
		} else {
			msg := fmt.Sprint(m["error"].(map[string]any)["message"])
			if !strings.Contains(msg, "'risk'") {
				t.Errorf("the refusal must name risk: %q", msg)
			}
		}
		if s, m, _, _ := riskReleaser.do("POST", "/v1/reviews/"+reviewID+"/approve", map[string]any{"reason": "ok"}); s != 200 {
			t.Fatalf("a releaser of risk approves: %d %v", s, m)
		}
	})
}

// releasedCount is how many release grants a review records; the field is
// absent when there are none.
func releasedCount(m map[string]any) int {
	list, _ := m["released"].([]any)
	return len(list)
}
