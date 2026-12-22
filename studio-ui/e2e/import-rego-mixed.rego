package authz

# authz.allow is in the subset; authz.limit is a function, which the subset refuses.
import rego.v1

allow if {
	input.role == "admin"
}

limit(x) := true if {
	x > 0
}
