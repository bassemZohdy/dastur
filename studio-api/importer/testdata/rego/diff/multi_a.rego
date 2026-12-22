package multi_a

import rego.v1

default allowed := false

allowed if input.a == 1

allowed if input.b == 1
