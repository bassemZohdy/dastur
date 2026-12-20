// Each policy has one condition refusal.
permit (principal, action, resource) when { principal in Group::"x" };
permit (principal, action, resource) when { context.tags.contains("a") };
permit (principal, action, resource) when { ["a"].containsAll(context.tags) };
permit (principal, action, resource) when { context.tags like "a*" };
permit (principal, action, resource) when { context.n + 1 > 5 };
permit (principal, action, resource) when { if context.b then true else false };
permit (principal, action, resource) when { context.ip.isInRange(ip("10.0.0.0/8")) };
permit (principal, action, resource) when { principal is User };
permit (principal, action, resource) when { {name: "x"} == context.r };
permit (principal, action, resource) when { context.owner == User::"alice" };
permit (principal, action, resource) when { principal == resource };
permit (principal, action, resource) when { principal };
permit (principal, action, resource) when { action.name == "x" };
permit (principal, action, resource) when { 1 == 2 };
permit (principal, action, resource) when { context.n < "m" };
permit (principal, action, resource) when { foo };
permit (principal, action, resource) when { -context.n > 1 };
permit (principal, action, resource) when { principal == ?principal };
