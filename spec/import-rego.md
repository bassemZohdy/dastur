# Rego import, subset rego/1

The Rego importer turns one Rego module into policy drafts (ADR-044). It is
one way, and it never publishes: each draft is checked, saved, tested and
reviewed like any draft typed in the editor. Run it in shadow mode beside the
source (ADR-023) before it is enforced. Equivalence is checked against Open
Policy Agent by the differential test `TestRegoAgainstOPA`, for the corpus in
`studio-api/importer/testdata/rego/diff` only.

A construct that this page does not list is refused. The package is
`studio-api/importer`, and `Rego(file, opts)` is its entry point. The subset
version is `rego/1`.

## The file

- One file is one module. It starts with `package a.b` and may have imports
  and comments (`#`). The module is read, never run: no built-in is called,
  no module is loaded and no network address is used.
- The syntax read is Rego v1 (OPA 1.x). A file that does not parse is an
  error, with the line and the column of the first token that is wrong.
  Text that is not valid UTF-8, or that holds a NUL byte, is a syntax error.
- A module with no rule is an error.
- Each complete rule name of the module is one unit and one policy draft.
  Its source is `<package>.<rule>`, for example `authz.allow`. Its id is the
  source normalized as the DMN importer does: lower case, and each character
  outside a to z and 0 to 9 becomes a dash, so `authz.allow` is `authz-allow`.
  A normalized id is reported as `ID_NORMALIZED`.
- Units are independent. A refused unit is refused with its own findings; the
  other units are still translated. Two units that get the same id are
  refused: the later one is `ID_DUPLICATE`.
- Imports of `rego.v1` and of `future.keywords` (and its parts) are accepted
  and ignored. Any other import is recorded; a reference through its alias is
  refused with `IMPORT_NOT_SUPPORTED`.

## Layout and syntax

The importer reads spaces, newlines and comments as OPA does, in these cases.

- A `.`, a `[` or a `(` continues the reference or call before it only when
  nothing (no space, no newline, no comment) comes between them:
  `input.a.b`, `input.a["b"]`, `count(xs)`. With a space, `input.a ["b"]`,
  `input .a`, `input. a` and `count (xs)` are syntax errors, as in OPA.
- A `[` or a `(` that starts a line, or follows a comment, begins a new
  expression. `input.a` and then `["b"]` on the next line are two expressions,
  and the second one is refused (`EXPRESSION_NOT_SUPPORTED`). Inside
  parentheses, a line break before `[` is a syntax error, as in OPA.
- A semicolon separates two expressions of a body. A semicolon at the start
  of a body, at its end, doubled, or at the top level is a syntax error.
- An `if`, an `else` or a `:=` may start its own line. An `import` may come
  after the rules.
- A number starts with a digit. `01` and `00` (zero followed by a digit) are
  syntax errors; `0`, `0.5` and `0e1` are fine.
- A rule cannot be named `input` or `data`, and an import cannot be named
  `input`, `data` or `rego` with `as`; each is a syntax error, as in OPA. An
  `else` cannot follow a `default` rule.

### Imports that shadow input

`import input` on its own is valid and harmless. `import data.input`, or
`import data.foo.input`, binds the name `input` to the data document. A unit
that reads `input` is then refused with `IMPORT_NOT_SUPPORTED`, because the
draft reads the request input and OPA would read the data.

### Stricter than OPA

These files are valid in OPA and are a syntax error here. Each is a choice,
and none makes a draft from a file that OPA would not accept.

- An operator at the start of a line, as in `input.a` newline `== 1`.
- Two rules on one line, as in `x if input.a y if input.b`.
- A number that starts with `.`, as in `.5`.
- A package named by a keyword, as in `package if`.
- A module with no rule, which is an error for another reason (see "The file").

### Acceptance check

`TestRegoAcceptsNoFileOPARejects` runs `opa check` on each file of
`studio-api/importer/testdata/rego/shapes`. A file that OPA rejects must
be an error from the importer, or give no draft for any unit. The
differential test `TestRegoAgainstOPA` compares the answers on the corpus,
which includes the layout shapes that OPA accepts.

## The draft

| Rego | Draft |
|---|---|
| a complete rule `name := true\|false if {...}`, `name if {...}`, `name := v` | one rule of a `ruleSet`, in file order |
| `else := v if {...}` branches | further rules of the same `ruleSet`, after the rule they follow |
| several definitions of one name with the same value | rules of the same `ruleSet`; any of them gives the value |
| `default name := v` | the default outcome `{ "outcome": v }` |
| no `default` | the default is `none`, so an undefined rule is NOT_APPLICABLE |
| the module's package | `scope: { "kind": "rego" }`, with the id of the unit |

Every draft has: `outcomeType` a JSON boolean value (`{"kind":"value","schema":{"type":"boolean"}}`),
`body` a `ruleSet` with combinator `first-match`, `language` `cel@1`,
`mode` `shadow`, `onIndeterminate` `error` (as the DMN importer), and an
`inputSchema` of type object whose properties are the top-level keys of
`input` the unit reads. Each property has no type and no key is required, so
a missing or oddly typed input reaches the condition.

A rule with a value and no `if` is always true. A unit that has only a
`default` gets one rule, `when: true`, with the default's value.

## The subset

### Rules

| Form | In the subset |
|---|---|
| `name if {...}`, `name if expr` | yes; the value is true |
| `name := true\|false if ...`, `name = ...` | yes; the value must be a literal `true` or `false` |
| `name := v` without `if` | yes, always true when the value is true or false |
| `default name := v` | yes; `default` takes no body |
| `else := v if ...`, `else if ...` | yes, in the order of the file |
| `name(args) := ...` | no: `FUNCTION` |
| `name contains x`, `name[x] := ...`, `name.x := ...` | no: `PARTIAL_RULE` |
| `name { ... }` (a body without `if`, Rego v0) | no: `V0_BODY` |

Definitions of one name are combined like Rego does, with two rules:

- Definitions of one name must give one value. Several definitions with the
  same value are OR. Within one `else` chain the values may differ: the first
  branch whose body holds gives its value, as Rego does.
- Two or more definitions (not counting their `else` branches) that give
  different values are refused with `CONFLICTING_VALUES`, because Rego reports
  that as an error.
- A name may have at most one `default`; a second is `DEFAULT_DUPLICATE`.
- A name has at most 64 definitions and `else` branches together.

### Bodies and expressions

A body is a set of expressions separated by newlines or `;`. The body holds
when every expression holds. A body has at most 64 expressions.

| Expression | In the subset | Draft |
|---|---|---|
| `input.a.b`, `input["a-b"].c` | a reference into `input` with string keys, up to 16 keys and 256 characters of key text | defined and not `false` |
| `input.a == lit`, `!=` | a reference and a literal (string, number, `true`, `false`, `null`) | defined, then compared |
| `input.a == input.b`, `!=` | two references | both defined, then compared |
| `input.a < lit`, `<=`, `>`, `>=` | a reference and a number or a string literal | see Ordering |
| `input.a in [lit, ...]`, `in {lit, ...}` | a reference on the left, literal scalars in an array or a set of at most 64 | defined, and a scalar, and a member |
| `not e` | `not` of any expression above | `!(e)` |
| two expressions on separate lines, or after `;` | the body of several expressions | `&&` of them |

Each expression compiles to a CEL boolean that is true exactly when the Rego
expression is defined and true, so `not` negates it. A reference is
defined when every key before the last holds an object and holds the next
key. A missing key, or a key of something that is not an object, is
undefined in Rego and so false here; it is never an error.

A bare reference holds for every defined value except `false`: `null`, `0`
and `""` hold. A comparison with a literal of another type is `false` for `==`
and `true` for `!=`, as Rego does. Numbers compare by value, so `1 == 1.0`.

A `not` takes a body expression. `not` before a comparison negates the whole
comparison.

### Not in the subset

Each of these is refused with the code in the last column.

| Construct | Code |
|---|---|
| `with`, `some`, `every` | `WITH`, `SOME`, `EVERY` |
| a comprehension `[x \| ...]`, `{...\| ...}` | `COMPREHENSION` |
| `input.xs[_]`, `input[x]` (iteration, a variable key) | `ITERATION` |
| a key that is an expression, `input[f(x)]` | `KEY_NOT_LITERAL` |
| `input.xs[0]` (an index into an array) | `INDEX_NOT_SUPPORTED` |
| `x := e`, `x = e` in a body (assignment, unification) | `ASSIGNMENT` |
| `+ - * / %`, a negated expression | `ARITHMETIC` |
| a built-in or any call, `count(xs)`, `f(x)` | `BUILTIN_CALL` |
| a reference to a rule, a variable, `data` | `REFERENCE_NOT_SUPPORTED` |
| a reference through an import that is not accepted | `IMPORT_NOT_SUPPORTED` |
| `"...$"` interpolated strings | `INTERPOLATED_STRING` |
| a string with a lone surrogate escape (`"\ud800"`) | `STRING_NOT_READABLE` |
| an array, set or object literal compared as a value | `COMPOSITE_LITERAL` |
| a comparison of two literals, `1 == 1` | `TWO_LITERALS` |
| ordering of two references, ordering against `null` or a boolean | `ORDER_NOT_SUPPORTED` |
| `in` with a reference on the right, or members that are not literals | `IN_NOT_SUPPORTED` |
| `in` with more than 64 members | `IN_TOO_LARGE` |
| a bare literal or a bare object as a body expression, `a if 1`, and `a == b == c` (chained relations) | `EXPRESSION_NOT_SUPPORTED` |
| a number that cannot be read exactly (see Numbers) | `NUMBER_NOT_EXACT` |
| a value that is not `true` or `false`, `a := "yes"` | `NON_BOOLEAN_VALUE` |
| a value that is an expression, `a := input.x` | `VALUE_NOT_LITERAL` |
| a reference with more than 16 keys or 256 characters of keys | `PATH_TOO_LONG` |
| a body with more than 64 expressions | `BODY_TOO_LARGE` |
| a condition over 4000 characters | `EXPRESSION_TOO_LONG` |
| a name with more than 64 definitions and `else` branches | `TOO_MANY_DEFINITIONS` |
| definitions that give two values | `CONFLICTING_VALUES` |
| two defaults | `DEFAULT_DUPLICATE` |
| a rule id with no letter or digit | `ID_NOT_NORMALIZABLE` |
| a rule id over 63 characters | `ID_TOO_LONG` |
| two units with one id | `ID_DUPLICATE` |

### Numbers

The draft reads every input number as a double, as core does, so a number
literal is accepted only when it is exactly the shortest decimal of the double
the draft would compare with. `0.5`, `1.0`, `100` and `1e2` are read exactly.
`0.10000000000000001` and `9007199254740993` are refused with
`NUMBER_NOT_EXACT`. A literal over 64 characters, or with an exponent over
three digits, is refused the same way. Inputs with more digits than a double
holds are read as doubles by core; that is a difference in input reading, not
in the importer, and it is not checked.

### Ordering

Rego orders values of different types: null, boolean, number, string, array,
object, in that order. A comparison such as `input.age >= 18` is true for a
string age, because a string is after a number. The draft does not keep that
order. For a reference compared with a number or a string literal, the draft
checks the type of the input value first:

- a value of the literal's type is compared as Rego compares it;
- a value of another type makes the rule INDETERMINATE, with the warning
  `TYPE_ORDER_NOT_KEPT` on the unit;
- a value that is not there is undefined, as in Rego.

The same holds under `not`: `not` of an INDETERMINATE comparison is
INDETERMINATE. Ordering against `null` or a boolean literal is refused.

### Definedness and `&&`

A CEL `&&` gives `false` when one side is `false`, even if the other side is an
error. That is the right answer here: a body fails in Rego when one expression
is undefined or false, whatever the other expressions give. An error comes
only from an INDETERMINATE ordering, so an error is kept only when no other
expression of the body is false.

### First match and INDETERMINATE

A rule set takes the first rule whose condition holds. Core stops at an
INDETERMINATE rule (`core/eval.go`, `firstMatch`): if an earlier rule is
INDETERMINATE, a later rule that would fire is not used, and the answer is
INDETERMINATE. Rego would answer with the later value. The difference only
arises with a value of another type on an ordering (`TYPE_ORDER_NOT_KEPT`), and
the differential test checks it: an INDETERMINATE answer is explained by an
ordering on another kind in the input.

## Warnings

A draft with a warning is still imported. The warnings are shown in the
import report and in the review.

- `ID_NORMALIZED`: the rule's id differs from its source, for example
  `authz.allow` is `authz-allow`.
- `TYPE_ORDER_NOT_KEPT`: an ordering compares a value of another type; see
  Ordering.
- `EQUIVALENCE_NOT_CHECKED`: every draft carries it; the draft is not checked
  against the module it came from.

## Refusals

A refusal is listed with its position and refuses its unit. The codes are
those of the table above, and each one has a fixture in the tests:

`PARTIAL_RULE`, `FUNCTION`, `CONFLICTING_VALUES`, `DEFAULT_DUPLICATE`,
`TOO_MANY_DEFINITIONS`, `V0_BODY`, `NON_BOOLEAN_VALUE`, `VALUE_NOT_LITERAL`,
`REFERENCE_NOT_SUPPORTED`, `IMPORT_NOT_SUPPORTED`, `WITH`, `SOME`, `EVERY`,
`COMPREHENSION`, `ITERATION`, `KEY_NOT_LITERAL`, `INDEX_NOT_SUPPORTED`,
`ASSIGNMENT`, `ARITHMETIC`, `BUILTIN_CALL`, `INTERPOLATED_STRING`,
`STRING_NOT_READABLE`, `COMPOSITE_LITERAL`, `TWO_LITERALS`,
`ORDER_NOT_SUPPORTED`, `IN_NOT_SUPPORTED`, `IN_TOO_LARGE`,
`EXPRESSION_NOT_SUPPORTED`, `NUMBER_NOT_EXACT`, `PATH_TOO_LONG`,
`BODY_TOO_LARGE`, `EXPRESSION_TOO_LONG`, `ID_NOT_NORMALIZABLE`, `ID_TOO_LONG`,
`ID_DUPLICATE`.

## Limits

Each limit stops the work where it is reached. The output and the findings
cannot grow without bound.

| Limit | Value | When hit |
|---|---|---|
| file size | 1 MiB (`MaxBytes`) | an error matching `ErrLimit` |
| nesting of brackets, blocks and statements | 64 (`MaxDepth`) | an error matching `ErrLimit` |
| rules and else branches of the module | 2000 (`MaxRules`) | an error matching `ErrLimit` |
| rule names (units) | 100 (`MaxDecisions`) | an error matching `ErrLimit` |
| definitions and else branches of one name | 64 | `TOO_MANY_DEFINITIONS` |
| expressions of one body | 64 | `BODY_TOO_LARGE` |
| members of one `in` | 64 | `IN_TOO_LARGE` |
| keys of one input path | 16, and 256 characters of key text | `PATH_TOO_LONG` |
| characters of one condition | 4000 | `EXPRESSION_TOO_LONG`; the build stops as soon as the limit is passed |
| findings of one unit | 50; further ones are not stored | the unit is refused anyway |
| characters of file text quoted in a finding | 40, then `...` | not refused |
| characters of one number literal | 64 | `NUMBER_NOT_EXACT` |

The work is linear in the size of the file. The presence condition of a path
repeats the path's parents, which is bounded by the 16-key limit and by the
4000-character limit, checked while it is built.

## Not checked

- Equivalence with OPA beyond the differential corpus. The corpus is the only
  evidence, and it is run in CI by `TestRegoAgainstOPA` in the
  `external-engines` job.
- Rule names are not checked against the names of Rego built-ins. A rule
  named like a built-in operator, such as `lt`, is accepted by the importer,
  and OPA then refuses the module. The file is then wrong for OPA too.
- Input numbers with more digits than a double holds (see Numbers).
- Whether a Rego module would compile in OPA: the importer checks only the
  subset.
- Evaluation order, tracing, and the results of `print` or of errors in
  built-ins: none of them is in the subset.
