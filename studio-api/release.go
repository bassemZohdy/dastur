package studio

import (
	"context"
	"slices"
)

// Protected environments (FEAT-030.3, ADR-020). A change that reaches an
// environment listed in studio.protectedEnvironments needs the permission
// release besides the one the operation needs, for the policy's namespace
// (releaser@ns), or without a limit for a whole-environment change. The
// check uses the namespace of the policy alone, because that is fixed at
// creation: a draft cannot change it (a save is refused in
// TestNamespaceConstraintStopsAPublish, namespaces_test.go; an import over
// it in TestImportRespectsRolesAndNamespaces, importexport_test.go).

// isProtected reports whether the environment is listed in
// studio.protectedEnvironments.
func (s *Service) isProtected(environment string) bool {
	return slices.Contains(s.ProtectedEnvironments, environment)
}

// checkRelease refuses a change to the policies of namespace ns that reaches
// one of the environments when that one is protected and the caller does not
// hold release for ns. It reports whether a protected environment is reached,
// which a request records.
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
// for with release needs review alone (ADR-025). Any other review performs a
// change to a protected environment that its asker was not checked for, so
// the approver needs release for the protected environments the change
// reaches now.
func (s *Service) checkApproval(ctx context.Context, r *Review, environments ...string) *Error {
	if r.Released {
		return nil
	}
	_, e := s.checkRelease(ctx, r.Namespace, environments...)
	return e
}

// activeProtected lists the protected environments in which the policy is
// active now: the ones a retirement takes it out of.
func (s *Service) activeProtected(tx Tx, id string) ([]string, error) {
	var out []string
	for _, env := range s.ProtectedEnvironments {
		active, err := tx.Active(env)
		if err != nil {
			return nil, err
		}
		if _, in := active[id]; in {
			out = append(out, env)
		}
	}
	return out, nil
}

// approvalEnvironments lists the environments that approving the review
// changes now: the first one for a publish, the one it names for a promotion,
// and the protected ones the policy is active in for a retirement.
func (s *Service) approvalEnvironments(tx Tx, r *Review) ([]string, error) {
	switch r.Kind {
	case ReviewPublish:
		return []string{s.firstEnvironment()}, nil
	case ReviewRetire:
		return s.activeProtected(tx, r.PolicyID)
	default:
		return []string{r.Environment}, nil
	}
}

// releaseRefused is the answer to a change of a protected environment by
// someone without release. It names the permission, the environment and the
// namespace.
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
