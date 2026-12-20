permit (principal, action, resource) when { context.amount > 10 };
forbid (principal, action == Action::"delete", resource) when { resource.locked == true };
