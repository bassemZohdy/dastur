// Warnings only: a normalized @id, a generated rule id, and an annotation that is dropped.
@id("Read_Own")
@reason("Owners read their documents")
permit (principal, action == Action::"read", resource)
when { resource.owner == principal.name };

permit (principal, action, resource) when { context.x > 1 };
