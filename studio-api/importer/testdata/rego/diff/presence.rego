package presence

import rego.v1

role if input.user.role == "x"
has if input.user.role
not_role if not input.user.role
