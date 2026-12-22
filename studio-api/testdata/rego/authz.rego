package authz

import rego.v1

# Who may act, and how large a payment may be.
allow if {
	input.role == "admin"
}

large_payment if {
	input.amount > 1000
}
