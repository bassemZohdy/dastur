package studio

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/bassemZohdy/dastur/core"
)

// Referrer is a policy whose decision in an environment depends on another
// policy (ADR-028). Version is the version that refers: the answering one
// when it refers, else the shadow version next to it. Direct is true when
// that document names the policy itself, and false when it does so through
// another policy.
type Referrer struct {
	Policy      string `json:"policy"`
	Environment string `json:"environment"`
	Version     int    `json:"version"`
	Direct      bool   `json:"direct"`
}

// ReferrerList is the answer to which policies refer to one policy.
type ReferrerList struct {
	ID        string     `json:"id"`
	Referrers []Referrer `json:"referrers"`
}

// referrerCandidate is a referrer with the namespace of its policy, so that
// the caller's read access can be checked.
type referrerCandidate struct {
	Referrer
	namespace string
}

// answerView is what an environment answers for a policy: the answering
// version and its document. When a shadow version is active next to it,
// shadow and shadowDoc are that version; otherwise shadow is 0.
type answerView struct {
	version   int
	doc       map[string]any
	shadow    int
	shadowDoc map[string]any
}

// Referrers lists, per environment, the policies that are active there and
// whose decision depends on the policy: directly, or through another
// policy. It reports what is active, not drafts. It leaves out a referrer
// whose namespace the caller may not read. A policy that does not exist is
// a NOT_FOUND error.
func (s *Service) Referrers(ctx context.Context, id string) (*ReferrerList, *Error) {
	caller := identityOf(ctx)
	out := &ReferrerList{ID: id, Referrers: []Referrer{}}
	err := s.Store.View(ctx, func(tx Tx) error {
		_, found, err := policyNamespace(tx, id)
		if err != nil {
			return err
		}
		if !found {
			return errf(CodeNotFound, "policy '%s' does not exist", id)
		}
		var cands []referrerCandidate
		for _, env := range s.environments() {
			found, err := s.referrersIn(tx, env, id)
			if err != nil {
				return err
			}
			for _, r := range found {
				ns, _, err := policyNamespace(tx, r.Policy)
				if err != nil {
					return err
				}
				cands = append(cands, referrerCandidate{Referrer: r, namespace: ns})
			}
		}
		out.Referrers = keepReadable(cands, caller)
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// keepReadable returns the referrers whose namespace the caller may read,
// in the order given.
func keepReadable(cands []referrerCandidate, caller Identity) []Referrer {
	out := []Referrer{}
	for _, c := range cands {
		if caller.CanIn(PermRead, c.namespace) {
			out = append(out, c.Referrer)
		}
	}
	return out
}

// referrersIn finds the policies active in one environment whose decision
// depends on target, ordered by policy id. A policy that is not active
// there is not a referrer, and does not carry a dependency either.
func (s *Service) referrersIn(tx Tx, environment, target string) ([]Referrer, error) {
	active, err := tx.Active(environment)
	if err != nil {
		return nil, err
	}
	answers := map[string]answerView{}
	edges := map[string][]string{}
	ids := slices.Sorted(maps.Keys(active))
	for _, id := range ids {
		if id == target {
			continue
		}
		a, err := s.answeringOf(tx, environment, id, active[id])
		if err != nil {
			return nil, err
		}
		answers[id] = a
		// A dependency goes through a policy only by the version that
		// answers, so the edges come from the answering documents alone.
		edges[id] = policyReferences(a.doc)
	}
	var out []Referrer
	for _, id := range ids {
		a, ok := answers[id]
		if !ok {
			continue
		}
		r := Referrer{Policy: id, Environment: environment, Version: a.version}
		switch {
		case slices.Contains(edges[id], target):
			r.Direct = true
		case a.shadowDoc != nil && slices.Contains(policyReferences(a.shadowDoc), target):
			r.Version, r.Direct = a.shadow, true
		case !reachesTarget(edges, id, target):
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// answeringOf returns what an environment answers for a policy whose active
// version is active. Next to a shadow version, the version before it keeps
// answering, as the bundle of the environment resolves it.
func (s *Service) answeringOf(tx Tx, environment, id string, active int) (answerView, error) {
	doc, err := storedDocument(tx, id, active)
	if err != nil {
		return answerView{}, err
	}
	a := answerView{version: active, doc: doc}
	if mode, _ := doc["mode"].(string); mode != core.ModeShadow {
		return a, nil
	}
	behind, err := s.answeringBehind(tx, environment, id, active)
	if err != nil {
		return answerView{}, err
	}
	if behind == 0 {
		// Nothing answers behind it. A shadow version gives no verdict, and
		// core/link.go refuses a reference to a policy that has only one
		// (REFERENCE_NOT_FOUND); the stored document is used as it is.
		return a, nil
	}
	prior, err := storedDocument(tx, id, behind)
	if err != nil {
		return answerView{}, err
	}
	return answerView{version: behind, doc: prior, shadow: active, shadowDoc: doc}, nil
}

// storedDocument reads a stored version of a policy as a document.
func storedDocument(tx Tx, id string, version int) (map[string]any, error) {
	v, err := tx.Version(id, version)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, fmt.Errorf("policy %s@%d is active but not in the Registry", id, version)
	}
	return core.ParseDocument(id+".json", v.Document)
}

// reachesTarget reports whether from depends on target through the edges,
// which give the policies each policy refers to. Each policy is walked
// once, so a cycle in the stored state does not hang the walk.
func reachesTarget(edges map[string][]string, from, target string) bool {
	seen := map[string]bool{from: true}
	var walk func(id string) bool
	walk = func(id string) bool {
		for _, next := range edges[id] {
			if next == target {
				return true
			}
			if seen[next] {
				continue
			}
			seen[next] = true
			if walk(next) {
				return true
			}
		}
		return false
	}
	return walk(from)
}

// policyReferences lists the policies a document names as a child (kind
// policy), anywhere in its body.
func policyReferences(v any) []string {
	var out []string
	switch n := v.(type) {
	case map[string]any:
		if k, _ := n["kind"].(string); k == "policy" {
			if id, _ := n["policy"].(string); id != "" {
				out = append(out, id)
			}
		}
		for _, c := range n {
			out = append(out, policyReferences(c)...)
		}
	case []any:
		for _, c := range n {
			out = append(out, policyReferences(c)...)
		}
	}
	return out
}
