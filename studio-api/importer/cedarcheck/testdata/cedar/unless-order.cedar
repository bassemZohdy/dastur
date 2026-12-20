permit (principal, action, resource) when { false } unless { context.missing == 1 };
permit (principal, action, resource) unless { context.missing == 1 } when { false };
forbid (principal, action, resource) when { context.amount == 5 } unless { context.flag };
