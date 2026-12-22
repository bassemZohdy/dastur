package order

import rego.v1

adult if input.age >= 18
older if input.age > 65
early if input.name < "m"
late if input.name >= "m"
