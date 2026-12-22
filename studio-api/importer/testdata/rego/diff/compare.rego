package compare

import rego.v1

eq if input.a == "x"
ne if input.a != "x"
less_than if input.n < 10
at_most if input.n <= 10
more_than if input.n > 2.5
at_least if input.n >= -1
two if input.a == input.b
ne2 if input.a != input.b
in1 if input.a in ["x", "y"]
in2 if input.n in {1, 2, 10}
neg if input.n == -3
