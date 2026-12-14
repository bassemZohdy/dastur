package studio

import (
	"fmt"
	"strings"
	"testing"
)

// ADR-025, ADR-038: where a change to an environment needs a review,
// retiring does too; nothing leaves a bundle until a second person approves.
func TestRetireWaitsForReview(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := reviewStudio(t, store)
		publisher := c.as(iss, "sam", "publisher", "reviewer")
		reviewer := c.as(iss, "rae", "reviewer")
		author := c.as(iss, "dana", "author")
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		id := doc["id"].(string)
		if s, m, _, _ := author.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		_, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/publish", nil)
		if s, m, _, _ := reviewer.do("POST", fmt.Sprintf("/v1/reviews/%v/approve", m["id"]), nil); s != 200 {
			t.Fatalf("approve publish: %d %v", s, m)
		}

		s, m, _, raw := publisher.do("POST", "/v1/policies/"+id+"/retire", map[string]any{"comment": "no longer needed"})
		if s != 202 || m["kind"] != "retire" || m["status"] != "pending" || m["requestedBy"] != "sam" {
			t.Fatalf("retiring must wait for review: %d %s", s, raw)
		}
		conforms(t, "review", api+"Review", raw)
		if b := bundleOf(t, c.as(iss, "x", "viewer"), "dev"); b.status != 200 || !strings.Contains(string(b.raw), id) {
			t.Fatalf("the policy stays in the bundle until the approval: %d", b.status)
		}
		if s, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/retire", nil); s != 202 || fmt.Sprint(m["id"]) == "" {
			t.Errorf("asking again names the waiting review: %d %v", s, m)
		}
		review := fmt.Sprint(m["id"])
		if s, m, _, _ := publisher.do("POST", "/v1/reviews/"+review+"/approve", nil); s != 403 {
			t.Errorf("the requester must not approve: %d %v", s, m)
		}
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+review+"/approve", nil); s != 200 {
			t.Fatalf("approve retire: %d %v", s, m)
		}
		if b := bundleOf(t, c.as(iss, "x", "viewer"), "dev"); strings.Contains(string(b.raw), `"`+id+`"`) && b.status == 200 {
			t.Errorf("the approved retirement takes the policy out of the bundle")
		}
		if _, m, _, _ := publisher.do("GET", "/v1/policies/"+id, nil); m["retired"] != true {
			t.Errorf("the policy is retired after the approval: %v", m)
		}
	})
}

// A retirement is not staged: while a gradual rollout runs it is refused,
// so that it does not finish the rollout for the other policies.
func TestRetireIsRefusedDuringARollout(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store)
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		id := doc["id"].(string)
		if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		}
		env := rt.Service().firstEnvironment()
		if err := store.Update(t.Context(), func(tx Tx) error { return tx.PutRollout(Rollout{Environment: env, Share: 30}) }); err != nil {
			t.Fatal(err)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/retire", nil); s != 409 || !strings.Contains(fmt.Sprint(m), "gradual rollout") {
			t.Errorf("retiring during a rollout: %d %v", s, m)
		}
		if _, m, _, _ := c.do("GET", "/v1/policies/"+id, nil); m["retired"] == true {
			t.Errorf("a refused retirement changes nothing")
		}
	})
}

// A request to retire is about the policy as it was asked: a publish after
// it leaves nothing to approve.
func TestRetireReviewGoesStaleWhenThePolicyChanges(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := reviewStudio(t, store)
		publisher := c.as(iss, "sam", "publisher", "reviewer")
		reviewer := c.as(iss, "rae", "reviewer")
		author := c.as(iss, "dana", "author")
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		id := doc["id"].(string)
		author.do("POST", "/v1/policies", map[string]any{"document": doc})
		_, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/publish", nil)
		reviewer.do("POST", fmt.Sprintf("/v1/reviews/%v/approve", m["id"]), nil)

		_, m, _, _ = publisher.do("POST", "/v1/policies/"+id+"/retire", nil)
		retire := fmt.Sprint(m["id"])
		// The policy changes: a new version is published (and approved).
		doc["description"] = "changed after the request to retire"
		author.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc, "revision": 0})
		_, m, _, _ = publisher.do("POST", "/v1/policies/"+id+"/publish", nil)
		reviewer.do("POST", fmt.Sprintf("/v1/reviews/%v/approve", m["id"]), nil)

		if _, m, _, _ := reviewer.do("GET", "/v1/policies/"+id, nil); m["latestVersion"] != float64(2) {
			t.Fatalf("the second version must be published: %v", m)
		}
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+retire+"/approve", nil); s < 400 {
			t.Errorf("approving a request that went stale must fail: %d %v", s, m)
		}
		if _, m, _, _ := reviewer.do("GET", "/v1/policies/"+id, nil); m["retired"] == true {
			t.Errorf("a stale approval must not retire the new version: %v", m)
		}
	})
}
