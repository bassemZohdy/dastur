package strings

import rego.v1

tab if input.s == "a\tb"
quote if input.s == "say \"hi\""
raw if input.s == `raw\n`
slash if input.s == "a\/b"
