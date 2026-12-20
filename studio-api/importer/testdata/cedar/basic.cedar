// A policy set in the subset: scope, when, unless, and a forbid.
@id("alice-reads")
permit (principal == User::"alice", action == Action::"read", resource);

@id("no-large-deletes")
forbid (principal, action == Action::"delete", resource)
when { context.amount > 100 };

permit (principal, action, resource)
when { principal has department && principal.department == "sales" }
unless { context has blocked && context.blocked };
