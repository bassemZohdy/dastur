permit (principal == User::"alice", action, resource);
forbid (principal, action, resource == Doc::"d2");
permit (principal is User, action == Action::"write", resource is Doc) when { principal != User::"bob" };
