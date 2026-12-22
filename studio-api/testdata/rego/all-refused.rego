package authz

import rego.v1

limit(x) := true if {
	x > 0
}
