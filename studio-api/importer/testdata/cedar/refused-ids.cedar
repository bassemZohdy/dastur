// Rule ids that cannot be used, and a duplicate.
@id("_")
permit (principal, action, resource);

@id("same")
permit (principal, action, resource);

@id("same")
forbid (principal, action, resource);
