permit (principal, action, resource) when { context has lo && context has hi && context.lo < context.hi };
forbid (principal, action, resource) when { context.lo <= 3 };
permit (principal, action, resource) when { context.lo >= 1 && context.hi > 5 };
