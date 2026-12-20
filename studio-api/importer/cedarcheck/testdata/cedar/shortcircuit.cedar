permit (principal, action, resource) when { true || context.flag == true };
forbid (principal, action, resource) when { false && context.flag == true };
forbid (principal, action, resource) when { context.flag == true || true };
permit (principal, action, resource) when { context has flag && context.flag == true };
