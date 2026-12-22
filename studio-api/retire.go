package studio

import (
	"context"
	"maps"
	"slices"
)

// Retiring a policy (ADR-038, ADR-039): it leaves the bundle of every
// environment and cannot be promoted again, and it keeps its versions,
// draft and audit entries. A publish brings it back.
const (
	ActionRetire   = "policy.retire"
	ActionUnretire = "policy.unretire"
)

// RequestRetire retires the policy, or, where a change to an environment
// it is active in needs a review, stores the request to retire it: the
// approval of a second person carries it out (ADR-025, ADR-038). Retiring
// changes every environment at once, so one reviewed environment is enough.
// Retiring a retired policy changes and records nothing.
func (s *Service) RequestRetire(ctx context.Context, id, comment string) (*ReviewOutcome, *Error) {
	if e := checkReviewText("comment", comment); e != nil {
		return nil, e
	}
	out := &ReviewOutcome{}
	announce := map[string]string{}
	err := s.Store.Update(ctx, func(tx Tx) error {
		if _, err := s.summary(tx, id); err != nil {
			return err
		}
		if already, err := tx.Retired(id); err != nil || already {
			return err
		}
		ns, _, err := policyNamespace(tx, id)
		if err != nil {
			return err
		}
		reach, err := s.protectedReach(tx, id)
		if err != nil {
			return err
		}
		released, e := s.checkRelease(ctx, ns, reach...)
		if e != nil {
			return e
		}
		gated := false
		for _, env := range s.environments() {
			active, err := tx.Active(env)
			if err != nil {
				return err
			}
			if _, in := active[id]; in && s.reviewRequired(ns, env) {
				gated = true
			}
		}
		if !gated {
			var extra map[string]any
			if comment != "" {
				extra = map[string]any{"comment": comment}
			}
			announce, err = s.retireTx(ctx, tx, id, extra)
			return err
		}
		if waiting, err := pendingReview(tx, id, ReviewRetire, ""); err != nil {
			return err
		} else if waiting != nil {
			out.Review = waiting
			return nil
		}
		r := Review{Kind: ReviewRetire, PolicyID: id, Namespace: ns, Status: ReviewPending, RequestedBy: actorOf(ctx), RequestedAt: s.now(), Comment: comment, Released: released}
		if r.ID, err = tx.AddReview(r); err != nil {
			return err
		}
		out.Review = &r
		return s.audit(ctx, tx, ActionReviewRequest, id, map[string]any{"review": r.ID, "kind": r.Kind})
	})
	if err != nil {
		return nil, internal(err)
	}
	s.announceAll(announce)
	return out, nil
}

func (s *Service) announceAll(announce map[string]string) {
	for _, env := range slices.Sorted(maps.Keys(announce)) {
		s.announce(env, announce[env])
	}
}

// retireTx takes the policy out of every environment, in the transaction.
// It refuses while a gradual rollout is in progress anywhere the policy is
// active: a retirement is not staged, and rebuilding the bundle then would
// also finish the rollout of the other policies. It returns the new bundle
// hash of each environment that changed.
func (s *Service) retireTx(ctx context.Context, tx Tx, id string, extra map[string]any) (map[string]string, error) {
	approving, _ := extra["review"].(int64)
	announce := map[string]string{}
	now := s.now()
	removed := map[string]any{}
	for _, env := range s.environments() {
		active, err := tx.Active(env)
		if err != nil {
			return nil, err
		}
		version, ok := active[id]
		if !ok {
			continue
		}
		if ro, err := tx.Rollout(env); err != nil {
			return nil, err
		} else if ro != nil {
			return nil, errf(CodeConflict, "a gradual rollout is in progress in %s; raise it to 100 or roll it back before retiring %s, so that retiring does not finish it for the other policies", env, id)
		}
		rest := maps.Clone(active)
		delete(rest, id)
		raw, hash, err := s.buildBundle(tx, env, rest, nil)
		if err != nil {
			return nil, err
		}
		if err := tx.AddDeployment(Deployment{Environment: env, PolicyID: id, Version: version, At: now, Removed: true}); err != nil {
			return nil, err
		}
		if err := tx.PutBundle(Bundle{Environment: env, Hash: hash, Raw: raw, CreatedAt: now}); err != nil {
			return nil, err
		}
		removed[env], announce[env] = version, hash
	}
	if err := tx.SetRetired(id, true); err != nil {
		return nil, err
	}
	if err := s.outdateReviews(ctx, tx, id, 0, "the policy was retired after the request"); err != nil {
		return nil, err
	}
	if err := s.outdateRetireReviews(ctx, tx, id, approving, "the policy was retired without this review"); err != nil {
		return nil, err
	}
	details := map[string]any{"removedFrom": removed}
	for k, v := range extra {
		details[k] = v
	}
	return announce, s.audit(ctx, tx, ActionRetire, id, details)
}

// Unretire lifts the retirement. The policy is in no environment until
// it is published or promoted again.
func (s *Service) Unretire(ctx context.Context, id string) (*PolicySummary, *Error) {
	err := s.Store.Update(ctx, func(tx Tx) error {
		if _, err := s.summary(tx, id); err != nil {
			return err
		}
		if was, err := tx.Retired(id); err != nil || !was {
			return err
		}
		ns, _, err := policyNamespace(tx, id)
		if err != nil {
			return err
		}
		reach, err := s.protectedReach(tx, id)
		if err != nil {
			return err
		}
		if _, e := s.checkRelease(ctx, ns, reach...); e != nil {
			return e
		}
		if err := tx.SetRetired(id, false); err != nil {
			return err
		}
		if err := s.outdateRetireReviews(ctx, tx, id, 0, "the retirement was lifted after the request"); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionUnretire, id, nil)
	})
	if err != nil {
		return nil, internal(err)
	}
	return s.GetPolicy(ctx, id)
}
