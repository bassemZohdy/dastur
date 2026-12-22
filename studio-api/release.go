package studio

import (
	"context"
	"slices"
)

// Protected environments (FEAT-030.3, ADR-020). A change that reaches an
// environment listed in studio.protectedEnvironments needs the permission
// release in addition to the permission the operation needs. The release
// is needed for every namespace that the change touches in that
// environment: the namespace of the policy, that of the version that
// becomes active there, and that of the version active there now. A role
// limited to a namespace (releaser@ns) gives it for that namespace. A
// whole-environment operation (a rollout or a rollback of the environment)
// needs it without a namespace limit. Every change to a protected
// environment goes through these helpers, in the service layer, so that no
// route can leave them out.

// ReleaseGrant is the release for one namespace in one protected
// environment, which the asker held when asking. A review records the grants
// of its request, so that its approval knows what the asker was allowed to
// change; a namespace that is needed later needs release from the approver.
type ReleaseGrant struct {
	Environment string `json:"environment"`
	Namespace   string `json:"namespace"`
}

// need is what a change requires in one environment: release for each of
// its namespaces. Only protected environments count.
type need struct {
	environment string
	namespaces  []string
}

// isProtected reports whether the environment is listed in
// studio.protectedEnvironments.
func (s *Service) isProtected(environment string) bool {
	return slices.Contains(s.ProtectedEnvironments, environment)
}

// protectedNeeds keeps the needs in protected environments.
func (s *Service) protectedNeeds(needs []need) []need {
	var out []need
	for _, n := range needs {
		if s.isProtected(n.environment) {
			out = append(out, n)
		}
	}
	return out
}

// checkRelease refuses a change that lacks release for one of the namespaces
// it needs in a protected environment. The refusal names the namespace
// missing. It returns the grants the caller holds for what it needs, which a
// request records.
func (s *Service) checkRelease(ctx context.Context, needs []need) ([]ReleaseGrant, *Error) {
	id := identityOf(ctx)
	var grants []ReleaseGrant
	for _, n := range s.protectedNeeds(needs) {
		for _, ns := range n.namespaces {
			if !id.CanIn(PermRelease, ns) {
				return nil, releaseRefused(n.environment, scopeOf(ns))
			}
			grants = append(grants, ReleaseGrant{Environment: n.environment, Namespace: ns})
		}
	}
	return grants, nil
}

// checkApproval is the check of approving a review. Approving performs the
// change, so every namespace it needs now is checked again. A namespace the
// asker held release for is covered (ADR-025): the approver needs review
// alone for it. Any other namespace of a protected environment, one that
// entered the change after the request or one the asker did not hold, needs
// release from the approver.
func (s *Service) checkApproval(ctx context.Context, r *Review, needs []need) *Error {
	id := identityOf(ctx)
	for _, n := range s.protectedNeeds(needs) {
		for _, ns := range n.namespaces {
			if slices.Contains(r.Released, ReleaseGrant{Environment: n.environment, Namespace: ns}) {
				continue
			}
			if !id.CanIn(PermRelease, ns) {
				return releaseRefused(n.environment, scopeOf(ns))
			}
		}
	}
	return nil
}

// checkReleaseEverywhere refuses a whole-environment change of a protected
// environment unless the caller holds release without a namespace limit.
func (s *Service) checkReleaseEverywhere(ctx context.Context, environment string) *Error {
	if s.isProtected(environment) && !identityOf(ctx).CanEverywhere(PermRelease) {
		return releaseRefused(environment, "without a namespace limit")
	}
	return nil
}

// promotionNeeds is what promoting version of the policy into the
// environment needs: the namespaces of the policy, of the version, and of
// the version active there now.
func (s *Service) promotionNeeds(tx Tx, id string, version int, environment string) ([]need, error) {
	if !s.isProtected(environment) {
		return nil, nil
	}
	policy, _, err := policyNamespace(tx, id)
	if err != nil {
		return nil, err
	}
	versionNS, err := versionNamespace(tx, id, version)
	if err != nil {
		return nil, err
	}
	namespaces := []string{policy, versionNS}
	if active, found, err := activeNamespace(tx, environment, id); err != nil {
		return nil, err
	} else if found {
		namespaces = append(namespaces, active)
	}
	return []need{{environment: environment, namespaces: uniqueStrings(namespaces)}}, nil
}

// publishNeeds is what publishing the draft needs when the first environment
// is protected: the namespaces of the policy, of the draft, and of the version
// active there now.
func (s *Service) publishNeeds(tx Tx, id string) ([]need, error) {
	first := s.firstEnvironment()
	if !s.isProtected(first) {
		return nil, nil
	}
	policy, _, err := policyNamespace(tx, id)
	if err != nil {
		return nil, err
	}
	draft, err := tx.Draft(id)
	if err != nil {
		return nil, err
	}
	namespaces := []string{policy}
	if draft != nil {
		namespaces = append(namespaces, namespaceOfDocument(draft.Document))
	}
	if active, found, err := activeNamespace(tx, first, id); err != nil {
		return nil, err
	} else if found {
		namespaces = append(namespaces, active)
	}
	return []need{{environment: first, namespaces: uniqueStrings(namespaces)}}, nil
}

// retireNeeds is what retiring the policy needs: in each protected
// environment where it is active now, the namespaces of the policy and of the
// version active there.
func (s *Service) retireNeeds(tx Tx, id string) ([]need, error) {
	var out []need
	var policy string
	havePolicy := false
	for _, env := range s.ProtectedEnvironments {
		active, found, err := activeNamespace(tx, env, id)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		if !havePolicy {
			if policy, _, err = policyNamespace(tx, id); err != nil {
				return nil, err
			}
			havePolicy = true
		}
		out = append(out, need{environment: env, namespaces: uniqueStrings([]string{policy, active})})
	}
	return out, nil
}

// activeNamespace returns the namespace of the version of the policy that is
// active in the environment; found is false when it is not active there.
func activeNamespace(tx Tx, environment, id string) (namespace string, found bool, err error) {
	active, err := tx.Active(environment)
	if err != nil {
		return "", false, err
	}
	version, ok := active[id]
	if !ok {
		return "", false, nil
	}
	ns, err := versionNamespace(tx, id, version)
	return ns, true, err
}

// versionNamespace returns the namespace of a stored version of a policy, or
// "" when there is no such version (the change then fails on its own).
func versionNamespace(tx Tx, id string, version int) (string, error) {
	v, err := tx.Version(id, version)
	if err != nil || v == nil {
		return "", err
	}
	return namespaceOfDocument(v.Document), nil
}

// uniqueStrings keeps the first of each value, in order.
func uniqueStrings(values []string) []string {
	var out []string
	for _, v := range values {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// releaseRefused is the answer to a change of a protected environment by
// someone without release. It names the permission and the environment.
func releaseRefused(environment, scope string) *Error {
	return errf(CodeForbidden, "this changes the protected environment '%s' and needs the permission '%s' %s, besides the one the operation needs; none of your roles has it", environment, PermRelease, scope)
}

// scopeOf says which policies a release check covers, for releaseRefused.
// The namespace is named in quotes, so that a refusal names the one missing.
func scopeOf(namespace string) string {
	if namespace == "" {
		return "for the policies that belong to no namespace"
	}
	return "in namespace '" + namespace + "'"
}

// approvalNeeds is what approving a review performs, computed again now:
// the state may have changed since the request.
func (s *Service) approvalNeeds(tx Tx, r *Review) ([]need, error) {
	switch r.Kind {
	case ReviewPublish:
		return s.publishNeeds(tx, r.PolicyID)
	case ReviewRetire:
		return s.retireNeeds(tx, r.PolicyID)
	default:
		return s.promotionNeeds(tx, r.PolicyID, r.Version, r.Environment)
	}
}
