// Every construct of the subset, each in one policy.
permit (principal is User, action == Action::"read", resource is Doc);
permit (principal, action, resource == Doc::"d1");
permit (principal, action, resource) when { principal != User::"mallory" };
forbid (principal, action, resource) when { context["a-b"] == "x" };
permit (principal, action, resource) when { context has amount && context.amount >= 10 };
permit (principal, action, resource) when { !(context.flag) || context.n <= 3 };
permit (principal, action, resource) when { context.lo < context.hi };
permit (principal, action, resource) when { context.n != -4 && context.n > -10 };
permit (principal, action, resource) when { resource.owner == principal.name } unless { resource.locked == true };
