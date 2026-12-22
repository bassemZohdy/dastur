package bare

import rego.v1

truthy if input.flag
nested if input.g.h
notflag if not input.flag
notnested if not input.g.h
either if {
	input.flag
	not input.g.h
}
