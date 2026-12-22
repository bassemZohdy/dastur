package authz

import rego.v1

allow if {
	input.role == "admin"
}

limit(x) := true if {
	x > 0
}
