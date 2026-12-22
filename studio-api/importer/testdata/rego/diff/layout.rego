package layout

import rego.v1

bracket_space if {
	input.a[ "b" ] == false
}

paren_statement if {
	input.a
	(input.n == 1)
}

if_own_line
if {
	input.n == 1
}

else_new_line := true if input.a
else := false if input.n == 2

assign_new_line :=
	true if input.n == 1

commented if {
	input.n == 1 # the number
	# a whole line
	input.a
}
