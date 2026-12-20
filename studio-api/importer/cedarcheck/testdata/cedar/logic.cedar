permit (principal, action, resource) when { !(context.flag) && context.amount != 200 };
forbid (principal, action, resource) when { !(context has blocked) || context.blocked };
