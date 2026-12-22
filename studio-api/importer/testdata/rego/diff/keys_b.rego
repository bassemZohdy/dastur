package keys_b

import rego.v1

same if input.k1 == input.k2
differ if input.k1 != input.k2
deep if input.k1.n == input.k2
