@id("own-docs")
permit (principal, action == Action::"read", resource)
when { resource has owner && resource.owner == principal.name };

@id("sales-read")
permit (principal, action == Action::"read", resource)
when { principal has department && principal.department == "sales" }
unless { context has blocked && context.blocked };

@id("no-large-deletes")
forbid (principal, action == Action::"delete", resource)
when { context has amount && context.amount > 100 };
