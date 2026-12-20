permit (principal, action, resource) when { context.a.b == 1 };
forbid (principal, action, resource) when { context["a-b"] == "x" };
permit (principal, action, resource) when { context has a && context.a has b && context.a.b == 1 };
