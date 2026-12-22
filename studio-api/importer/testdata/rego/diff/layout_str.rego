package layout_str

import rego.v1

surrogate if input.s == "\ud83d\ude00"
raw_crlf if input.s == `a\nb`
