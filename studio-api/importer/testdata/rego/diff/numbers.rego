package numbers

import rego.v1

half if input.v == 0.5
fraction if input.v < 1.5
whole if input.v == 1e2
signed if input.v > -1.5
