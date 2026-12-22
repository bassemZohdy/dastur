package keys_a

import rego.v1

hyphen if input["a-b"].c == 1
reserved if input.in == "x"
truthy_hyphen if input["a-b"].c
