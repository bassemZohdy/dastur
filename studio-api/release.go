package studio

import (
	"context"
	"slices"
)

// Protected environments (FEAT-030.3, ADR-020). A change that reaches an
// environment listed in studio.protectedEnvironments needs the permission
// release in addition to the permission the operation needs. A role
// limited to a namespace (releaser@ns) gives it for that namespace's
// policies; a whole-environment operation (a rollout or a rollback of the
// environment) needs it without a limit. Every change to a protected
// environment goes through these helpers, in the service layer, so that no
// route can leave them out. Approval of a review performs the change; see
// checkApproval.

// isProtected reports whether the environment is listed in
// studio.protectedEnvironments.
func (s *Service) isProtected(environment string) bool {
	return slices.Contains(s.ProtectedEnvironments, environment)
}

// checkRelease refuses a change of a policy of namespace ns that reaches
// the given environments, when one of them is protected and the caller does
// not hold release for the namespace. It returns whether the change reaches
// a protected environment: a request records that, so that its approval
// knows what the asker was allowed to do.
func (s *Service) checkRelease(ctx context.Context, ns string, environments ...string) (bool, *Error) {
	for _, env := range environments {
		if !s.isProtected(env) {
			continue
		}
		if !identityOf(ctx).CanIn(PermRelease, ns) {
			return true, releaseRefused(env, scopeOf(ns))
		}
		return true, nil
	}
	return false, nil
}

// checkReleaseEverywhere refuses a whole-environment change of a protected
// environment unless the caller holds release without a namespace limit.
func (s *Service) checkReleaseEverywhere(ctx context.Context, environment string) *Error {
	if s.isProtected(environment) && !identityOf(ctx).CanEverywhere(PermRelease) {
		return releaseRefused(environment, "without a namespace limit")
	}
	return nil
}

// checkApproval is the check of approving a review. A review that was asked
// for while the environments were protected was asked by someone who held
// release, so approving it needs review alone (ADR-025). A review asked for
// before the environment was protected performs a change to a protected
// environment that its asker was not asked to make, so the approver needs
// release too: the environment became protected after the request, and the
// safe reading is that the approval is the change.
func (s *Service) checkApproval(ctx context.Context, r *Review, environments ...string) *Error {
	if r.Released {
		return nil
	}
	_, e := s.checkRelease(ctx, r.Namespace, environments...)
	return e
}

// protectedReach lists the protected environments in which the policy is
// active, or was active before it was retired. Retiring or unretiring the
// policy reaches them.
func (s *Service) protectedReach(tx Tx, id string) ([]string, error) {
	var out []string
	for _, env := range s.ProtectedEnvironments {
		reached, err := tx.Reached(env, id)
		if err != nil {
			return nil, err
		}
		if reached {
			out = append(out, env)
		}
	}
	return out, nil
}

// releaseRefused is the answer to a change of a protected environment by
// someone without release. It names the permission and the environment.
func releaseRefused(environment, scope string) *Error {
	return errf(CodeForbidden, "this changes the protected environment '%s' and needs the permission '%s' %s, besides the one the operation needs; none of your roles has it", environment, PermRelease, scope)
}

// scopeOf says which policies a release check covers, for releaseRefused.
func scopeOf(namespace string) string {
	if namespace == "" {
		return "for the policies that belong to no namespace"
	}
	return "in namespace '" + namespace + "'"
}

// approvalEnvironments lists the protected environments that the approval of
// a review changes: the first one for a publish, the one it names for a
// promotion, and every one the policy is in for a retirement.
func (s *Service) approvalEnvironments(tx Tx, r *Review) ([]string, error) {
	switch r.Kind {
	case ReviewPublish:
		return []string{s.firstEnvironment()}, nil
	case ReviewRetire:
		return s.protectedReach(tx, r.PolicyID)
	default:
		return []string{r.Environment}, nil
	}
}
