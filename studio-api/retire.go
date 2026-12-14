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

// Retire takes a policy out of every environment. Retiring a retired
// policy changes and records nothing.
func (s *Service) Retire(ctx context.Context, id string) (*PolicySummary, *Error) {
	announce := map[string]string{}
	err := s.Store.Update(ctx, func(tx Tx) error {
		if _, err := s.summary(tx, id); err != nil {
			return err
		}
		if already, err := tx.Retired(id); err != nil || already {
			return err
		}
		now := s.now()
		removed := map[string]any{}
		for _, env := range s.environments() {
			active, err := tx.Active(env)
			if err != nil {
				return err
			}
			version, ok := active[id]
			if !ok {
				continue
			}
			rest := maps.Clone(active)
			delete(rest, id)
			raw, hash, err := s.buildBundle(tx, env, rest, nil)
			if err != nil {
				return err
			}
			if err := tx.AddDeployment(Deployment{Environment: env, PolicyID: id, Version: version, At: now, Removed: true}); err != nil {
				return err
			}
			if err := tx.PutBundle(Bundle{Environment: env, Hash: hash, Raw: raw, CreatedAt: now}); err != nil {
				return err
			}
			// Not staged: a retired policy leaves every runtime at once.
			if err := tx.DeleteRollout(env); err != nil {
				return err
			}
			removed[env], announce[env] = version, hash
		}
		if err := tx.SetRetired(id, true); err != nil {
			return err
		}
		if err := s.outdateReviews(ctx, tx, id, 0, "the policy was retired after the request"); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionRetire, id, map[string]any{"removedFrom": removed})
	})
	if err != nil {
		return nil, internal(err)
	}
	for _, env := range slices.Sorted(maps.Keys(announce)) {
		s.announce(env, announce[env])
	}
	return s.GetPolicy(ctx, id)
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
		if err := tx.SetRetired(id, false); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionUnretire, id, nil)
	})
	if err != nil {
		return nil, internal(err)
	}
	return s.GetPolicy(ctx, id)
}
