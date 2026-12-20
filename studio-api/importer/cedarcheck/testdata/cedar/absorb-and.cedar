// A permit that always allows, and a condition whose left side errors and whose
// right side is false: Cedar reports the error, and CEL's && would absorb it.
permit (principal, action, resource);
permit (principal, action, resource) when { context.lo >= 1 && context.hi > 5 };
