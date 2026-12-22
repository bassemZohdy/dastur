package chain

import rego.v1

high := true if input.n >= 10 else := false if input.n == 3
mid := true if input.n == 4 else := false if input.n == 5
