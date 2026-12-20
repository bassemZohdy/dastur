// Each policy has one scope refusal.
permit (principal in Group::"admins", action, resource);
permit (principal, action in [Action::"read"], resource);
permit (principal is User in Group::"x", action, resource);
permit (principal, action == Doc::"read", resource);
permit (principal, action, resource in Folder::"f");
permit (principal == "alice", action, resource);
permit (principal, action is Action, resource);
permit (principal == ?principal, action, resource);
