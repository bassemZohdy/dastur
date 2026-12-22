package basic

import rego.v1

default allow := false

allow if {
	input.role == "admin"
}

allow if input.user.active

default deny := true

deny := false if input.trusted
