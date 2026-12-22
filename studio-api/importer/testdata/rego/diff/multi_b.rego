package multi_b

import rego.v1

default allowed := false

allowed if {
	input.c == "ok"
	input.d != "no"
}
