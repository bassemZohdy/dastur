permit (principal, action, resource) when { context.amount == "5" };
forbid (principal, action, resource) when { principal.department == 5 };
permit (principal, action, resource) when { context.flag != "yes" && context.amount != 200 };
