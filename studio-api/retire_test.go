package studio

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"slices"
	"testing"

	"github.com/bassemZohdy/policy-manager/core/bundle"
)

// policiesIn lists the policy ids a bundle holds.
func policiesIn(t *testing.T, raw []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err != nil {
			t.Fatal("no manifest in the bundle")
		}
		if hdr.Name != "manifest.json" {
			continue
		}
		var m bundle.Manifest
		if err := json.NewDecoder(tr).Decode(&m); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, e := range m.Policies {
			ids = append(ids, e.ID)
		}
		slices.Sort(ids)
		_, _ = io.Copy(io.Discard, tr)
		return ids
	}
}

// ADR-038, ADR-039: a retired policy leaves the bundle of every
// environment and keeps its versions and audit entries; a publish brings
// it back, and a promotion does not.
func TestRetirePolicy(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod")
		publish := func(id string) {
			t.Helper()
			doc := example(t, "guardrail-agent-tool.yaml")
			delete(doc, "version")
			doc["id"] = id
			if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
				t.Fatalf("create %s: %d %v", id, s, m)
			}
			s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil)
			if s != 201 {
				t.Fatalf("publish %s: %d %v", id, s, m)
			}
			if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": int(m["version"].(float64)), "environment": "prod"}); s != 200 {
				t.Fatalf("promote %s: %d %v", id, s, m)
			}
		}
		bundleOf := func(env string) []string {
			t.Helper()
			s, _, _, raw := c.do("GET", "/v1/bundles/latest?environment="+env, nil)
			if s != 200 {
				t.Fatalf("bundle of %s: %d", env, s)
			}
			return policiesIn(t, raw)
		}
		publish("retire-a")
		publish("retire-b")
		for _, env := range []string{"dev", "prod"} {
			if got := bundleOf(env); !slices.Equal(got, []string{"retire-a", "retire-b"}) {
				t.Fatalf("%s before: %v", env, got)
			}
		}

		if s, m, _, _ := c.do("POST", "/v1/policies/nope/retire", nil); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("retire an unknown policy: %d %v", s, m)
		}
		s, m, _, raw := c.do("POST", "/v1/policies/retire-a/retire", nil)
		if s != 200 || m["retired"] != true || m["deployed"] != nil || m["latestVersion"] != float64(1) {
			t.Fatalf("retire: %d %s", s, raw)
		}
		for _, env := range []string{"dev", "prod"} {
			if got := bundleOf(env); !slices.Equal(got, []string{"retire-b"}) {
				t.Errorf("%s after: %v", env, got)
			}
		}
		// History and audit stay.
		if s, m, _, _ := c.do("GET", "/v1/policies/retire-a/versions", nil); s != 200 || len(m["versions"].([]any)) != 1 {
			t.Errorf("versions after retire: %d %v", s, m)
		}
		if s, m, _, _ := c.do("GET", "/v1/policies/retire-a/versions/1", nil); s != 200 {
			t.Errorf("version 1 after retire: %d %v", s, m)
		}
		_, m, _, _ = c.do("GET", "/v1/audit?policy=retire-a", nil)
		var actions []string
		for _, e := range m["entries"].([]any) {
			actions = append(actions, e.(map[string]any)["action"].(string))
		}
		if actions[0] != ActionRetire || !slices.Contains(actions, ActionPublish) || !slices.Contains(actions, ActionPromote) {
			t.Errorf("audit: %v", actions)
		}
		if _, m, _, _ := c.do("GET", "/v1/policies", nil); len(m["policies"].([]any)) != 2 {
			t.Errorf("a retired policy is still listed: %v", m)
		}

		// Retiring again changes and records nothing.
		if s, _, _, _ := c.do("POST", "/v1/policies/retire-a/retire", nil); s != 200 {
			t.Errorf("retire again: %d", s)
		}
		_, m2, _, _ := c.do("GET", "/v1/audit?policy=retire-a", nil)
		if len(m2["entries"].([]any)) != len(m["entries"].([]any)) {
			t.Error("retiring a retired policy wrote an audit entry")
		}

		// A promotion does not bring it back.
		if s, m, _, _ := c.do("POST", "/v1/policies/retire-a/promote", map[string]any{"version": 1, "environment": "prod"}); s != 409 || code(m) != "CONFLICT" {
			t.Errorf("promote a retired policy: %d %v", s, m)
		}
		// Rolling an environment back does not either.
		if s, m, _, _ := c.do("POST", "/v1/environments/prod/rollback", nil); s == 200 && slices.Contains(bundleOf("prod"), "retire-a") {
			t.Errorf("a rollback brought the retired policy back: %v", m)
		}

		// Unretire lifts the flag only; a publish puts it in the first
		// environment again.
		if s, m, _, _ := c.do("POST", "/v1/policies/retire-a/unretire", nil); s != 200 || m["retired"] != nil {
			t.Errorf("unretire: %d %v", s, m)
		}
		if got := bundleOf("dev"); !slices.Equal(got, []string{"retire-b"}) {
			t.Errorf("unretire must not deploy: %v", got)
		}
		c.do("POST", "/v1/policies/retire-a/retire", nil)
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		doc["id"] = "retire-a"
		doc["description"] = "back"
		if s, m, _, _ := c.do("POST", "/v1/policies/retire-a/draft", nil); s == 0 {
			t.Log(m)
		}
		if s, m, _, _ := c.do("PUT", "/v1/policies/retire-a/draft", map[string]any{"document": doc}); s != 200 {
			t.Fatalf("draft of a retired policy: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/retire-a/publish", nil); s != 201 || m["version"] != float64(2) {
			t.Fatalf("publish a retired policy: %d %v", s, m)
		}
		if got := bundleOf("dev"); !slices.Equal(got, []string{"retire-a", "retire-b"}) {
			t.Errorf("after a publish: %v", got)
		}
		if _, m, _, _ := c.do("GET", "/v1/policies/retire-a", nil); m["retired"] != nil {
			t.Errorf("a publish must lift the retirement: %v", m)
		}
	})
}

// A policy that never reached an environment can be retired, and so can
// the last one of an environment.
func TestRetireEdges(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		doc["id"] = "only"
		if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/only/retire", nil); s != 200 || m["retired"] != true {
			t.Errorf("retire a draft-only policy: %d %v", s, m)
		}
		c.do("POST", "/v1/policies/only/unretire", nil)
		if s, m, _, _ := c.do("POST", "/v1/policies/only/publish", nil); s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		}
		if s, m, _, raw := c.do("POST", "/v1/policies/only/retire", nil); s != 200 {
			t.Errorf("retire the last policy: %d %v %s", s, m, raw)
		}
	})
}
