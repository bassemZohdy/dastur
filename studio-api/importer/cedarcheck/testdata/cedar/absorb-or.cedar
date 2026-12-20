// A permit that always allows, and a forbid whose left side errors and whose
// right side is true: Cedar skips the forbid with an error, and CEL's || would absorb the error.
permit (principal, action, resource);
forbid (principal, action, resource) when { context.lo >= 1 || context.hi != 9 };
