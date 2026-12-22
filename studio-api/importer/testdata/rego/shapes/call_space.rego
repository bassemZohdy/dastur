package p
import rego.v1
x if { count (input.a) == 1 }
