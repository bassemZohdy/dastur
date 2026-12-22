# DMN import, subset dmn/1

The DMN importer turns the decision tables of one DMN file into policy
drafts (ADR-044). It is one way, and it never publishes: a draft is
checked, saved, tested and reviewed like any draft typed in the editor.
Equivalence is not checked. Run each draft in shadow mode beside the
source engine (ADR-023) before it is enforced.

This page is the subset `dmn/1`. A construct that is not listed here is
refused. The package is `studio-api/importer`, and its tests are the
evidence for each rule below.

## Files

- The root element is `definitions` in one of these namespaces. The
  reader takes the same subset from each:
  - DMN 1.1: `http://www.omg.org/spec/DMN/20151101/dmn.xsd`
  - DMN 1.2: `http://www.omg.org/spec/DMN/20180521/MODEL/`
  - DMN 1.3: `https://www.omg.org/spec/DMN/20191111/MODEL/`
  - DMN 1.4: `https://www.omg.org/spec/DMN/20211108/MODEL/`
  - DMN 1.5: `https://www.omg.org/spec/DMN/20230324/MODEL/`
- A file with another root, or another namespace, is not a DMN file: the
  import fails with an error. So is a file that is not well-formed.
- A file is read as XML only. A DOCTYPE is refused, and no entity is
  expanded. Nothing is fetched and no file is opened.
- Limits, each one an option with a default: size 1 MiB (`MaxBytes`; Studio
  passes `studio.limits.maxPolicyBytes`, 262144 by default), element nesting
  64 (`MaxDepth`), decisions per file 100 (`MaxDecisions`), rules per file
  2000 (`MaxRules`), inputs per table 50 (`MaxColumns`), outputs per table 50
  (`MaxOutputs`). A file over the file limits is an error. A table over the
  column or output limit is refused with `TOO_MANY_COLUMNS` or
  `TOO_MANY_OUTPUTS`.
- Fixed limits of the subset: an input expression has at most 16 names and
  is at most 256 characters (`INPUT_PATH_TOO_LONG`); a decision keeps at most
  100 warnings and 100 refusals, and a last finding `FINDINGS_OMITTED` says
  how many were left out; a finding quotes at most 200 characters of the
  file.
- The work is bounded: each condition is checked against its length limit
  while it is built, so the time and the memory stay within a constant factor
  of the file size, and no time limit is needed.

## Decisions

Each decision of the file gives one result: a draft, or a refusal. A
decision is refused as a whole when it breaks a rule below. The file
keeps the decisions in file order. A refused decision has no document.

Only a **decision table** is in the subset. A decision with a literal
expression, a context, an invocation or no expression is refused with
`DECISION_NOT_TABLE`.

## What a table becomes

| DMN | Draft |
|---|---|
| decision `id` | policy `id`. The id is normalized (below) |
| decision `name` | `description` |
| `inputExpression` (a name or a dotted path) | an input of the input schema, and a column `input-N` |
| `typeRef` of the input expression | the JSON type of the input (below) |
| `rule` | a row. The row id is the rule `id`, normalized, or `row-N` for a rule without one |
| `inputEntry` | the row's `when` for that column. `-` leaves the column out |
| `outputEntry` | `then.outcome` |
| `output` `typeRef` | the JSON type of the outcome |
| `hitPolicy` | `hitPolicy` (below) |

The hit policies:

| DMN `hitPolicy` | Draft | Notes |
|---|---|---|
| absent, or `UNIQUE` | `unique` | warning `UNIQUE_OVERLAP` |
| `FIRST` | `first` | |
| `PRIORITY` | `priority` | one output with `outputValues` (below); warning `PRIORITY_COMPUTED` |
| `COLLECT` without an aggregator | `collect` | the outcome is a list |

Every other hit policy is refused (see the refusals).

**Outcome.** With one output the outcome is the output's value. With
several outputs it is an object with one key per output, and each output
needs a `name`. Warning `MULTIPLE_OUTPUTS_OBJECT`. With `COLLECT` the
outcome type is an array of that value (or of that object).

**Outcome type.** `kind: value`. The schema is the output's type:
`string`, `integer` (for `integer` and `long`), `number` (for `double`),
or `boolean`. An output without a `typeRef` is refused.

**No rule matches.** The decision is `NOT_APPLICABLE`. DMN returns null
or an empty list here, and the draft has `default: none` for this reason.
With `COLLECT` and no match the draft is `NOT_APPLICABLE` too, where DMN
returns an empty list.

**Several rules match.** With `UNIQUE` the decision is INDETERMINATE
with `AMBIGUOUS_MATCH`. Operaton 2.2.2 answers an error (HTTP 500) for the same case. Warning
`UNIQUE_OVERLAP`. With `FIRST` the first matching rule decides, as in DMN.
With `COLLECT` every matching rule adds its output in rule order, as in DMN.

**PRIORITY.** DMN orders the outputs by the order of `outputValues`. The
first value listed is the highest priority. A rule gets the priority
`count of values - index`, so the highest value is tried first. The
draft then works as `priority`: rows are tried by priority, and the first
matching row decides. Rules with equal values keep their file order. This
mapping is written from the DMN specification as the importer's tests
check it. It is not yet compared with an engine: see the open points.

**Policy fields the file does not have.** Each is the same for every
draft, and the owner changes it after import:

| Field | Value | Why |
|---|---|---|
| `scope` | `{ "kind": "dmn" }` | DMN has no scope |
| `language` | `cel@1` | the only language of the subset |
| `default` | `none` | no match is `NOT_APPLICABLE`, as in DMN |
| `onIndeterminate` | `error` | `fail-closed` needs a decision enum, and an outcome type of a table is a value |
| `mode` | `shadow` | nothing is enforced by accident; an import never publishes |

## Ids

A decision id that is not a valid policy id is normalized: lower case,
each other character becomes `-`, repeated and trailing dashes are
removed, and a leading digit gets the prefix `d-`. The draft says so with
`ID_NORMALIZED`, which names both ids. Two decisions that normalize to
the same id: the second is refused with `ID_DUPLICATE`. An id with no
letter or digit is refused with `ID_NOT_NORMALIZABLE`. An id longer than
63 characters is refused with `ID_TOO_LONG`.

Rule ids are normalized the same way, with `ROW_ID_NORMALIZED`. A rule
without an id gets `row-N`, with `ROW_ID_GENERATED`. Two rules with the
same id are refused with `ROW_ID_DUPLICATE`. An id with no letter or
digit is refused with `ROW_ID_NOT_NORMALIZABLE`.

## Input expressions and types

- An input expression is a name, or names joined by dots: `amount`,
  `customer.tier`. Each name is a CEL identifier and not a reserved word
  (`in`, `true`, `null`, and the others). Any other expression is refused
  with `INPUT_EXPRESSION_NOT_PATH`, or `INPUT_NAME_RESERVED`.
- Two inputs may use one path with one type. A path that is also the
  parent of another path, or two types for one path, is refused with
  `INPUT_PATH_CONFLICT`.
- `typeRef` of an input: `string`, `integer`, `long` (both whole
  numbers), `double` or `boolean`. Another type, such as `date`, is
  refused with `INPUT_TYPE_NOT_SUPPORTED`.
- No `typeRef` at all: the input has no type in the draft, and the
  finding `INPUT_TYPE_UNSTATED` says so.
- A missing input is null. Each condition is guarded with `has(...)`, so a
  missing input is not matched by a comparison, an interval or a literal.
  `not(...)` matches it only when every part of its list is a literal.
  Operaton 2.2.2 gives the same answers (tests `not-lit`, `not-list`, `forms`).
- An input that is present but of another JSON type than its `typeRef`, or
  null, fails the input schema for a typed input. The decision is
  INDETERMINATE with `INVALID_INPUT`. This is the documented difference
  `INVALID_INPUT_INDETERMINATE`. Operaton 2.2.2 reads a null as no value
  (a comparison does not match, but `-` does and gives a result), and
  refuses a fraction for an integer input with HTTP 400. The test asserts
  both sides of each case.
- An untyped input has no schema type, so a null is accepted. The draft
  treats a null of an untyped input as missing, which Operaton 2.2.2 does
  too (test `untyped-ge`).

Input values follow the value model of `policy.md`: a number in a
`double` input is a double, and a whole number in an `integer` input is an
integer.

## Input entries (the FEEL subset)

An input entry is a list of unary tests separated by commas. The list
means "or". Each test is one of these forms. A test that is not listed is
refused with `CELL_NOT_IN_SUBSET`.

| Form | Example | Meaning |
|---|---|---|
| `-` | `-` | any value, including a missing input. The row needs no condition |
| literal | `1000`, `"ALLOW"`, `true` | equal to the literal |
| comparison | `< 1000`, `<= 1000`, `> 1000`, `>= 1000` | the operator on the input |
| closed interval | `[1000..10000]` | `>= 1000` and `<= 10000` |
| open interval | `(1000..10000)`, `]1000..10000[` | `> 1000` and `< 10000` |
| half-open interval | `[1000..10000)`, `(1000..10000]`, `]1000..10000]` | a square bracket includes its bound, a round bracket or `]` at the left, `[` or round at the right, excludes it |
| list | `1, 2, 3`, `<0, >100` | any of the tests |
| negation | `not(1000)`, `not(< 5, > 10)` | the inner list is false. A missing input matches `not` of literals only |

The form `= 7` is refused with `CELL_NOT_IN_SUBSET`. Operaton 2.2.2 answers
HTTP 500 for it, for every value, so the subset does not read it. Write the
literal (`7`) for equality.

Numbers are decimal: an optional minus, digits, and an optional fraction.
Exponents are not in the subset. A string is in double quotes. Its
escapes are `\"` and `\\`, and any other escape is refused. A comma inside
quotes does not split a list.

**Types of the literals.** A string is compared with a string input, a
number with a number input, and a boolean with a boolean input. Any other
pairing is refused with `CELL_TYPE_MISMATCH`. A fraction (`1.5`) for an
`integer` or `long` input is refused with the same code. A number that
does not fit in 64 bits is refused with `CELL_NOT_IN_SUBSET`.

**Ordering.** Numbers are ordered. Text is compared for equality only: an
ordering test on text (`< "m"`) is refused with `STRING_ORDER_NOT_SUPPORTED`,
because the text order of FEEL is not the order of CEL, and the draft does
not assume they are the same. A boolean is compared for equality only.

**Empty entries.** An empty input entry is any value, as `-`. Operaton 2.2.2
does the same (test `empty-entry`).

**Length.** A condition that is over 4000 characters is refused with
`EXPRESSION_TOO_LONG`. Break the table into smaller tables instead.

## Output entries

An output entry is a literal: a string in double quotes, a number, or
`true` or `false`. A `typeRef` that does not match the literal is refused
with `OUTPUT_TYPE_MISMATCH`. An expression, or an empty entry, is refused
with `OUTPUT_NOT_LITERAL`. A `defaultOutputEntry` with a value is refused
with `DEFAULT_OUTPUT`. The file says that the value is given where no rule
matches, but Operaton 2.2.2 applies no default there and answers an empty
list (test `TestEngineAppliesNoDefaultOutput`). The subset refuses the
default until the owner decides which reading to keep.

Each rule has one entry per input and one per output. A rule with another
count is refused with `RULE_SHAPE`.

## Warnings

A warning is a difference the draft keeps and states. A draft with
warnings is imported. Each warning names the element it is about.

| Code | The difference |
|---|---|
| `ID_NORMALIZED` | the decision id is written in another form in the draft |
| `ROW_ID_NORMALIZED` | a rule id is written in another form in the draft |
| `ROW_ID_GENERATED` | a rule has no id, and its row is `row-N` |
| `EXTENSION_IGNORED` | attributes of another namespace (Camunda, Operaton, others) are not read. None of the attributes that the subset meets changes a decision, except `inputVariable`, which is refused |
| `AUTHORITY_REQUIREMENT_IGNORED` | the authority requirements (knowledge sources) are not read. They do not change the decision's logic |
| `INPUT_TYPE_UNSTATED` | an input has no `typeRef`, so its values are not checked against a type |
| `UNIQUE_OVERLAP` | a unique table with two matching rules is INDETERMINATE (AMBIGUOUS_MATCH); Operaton 2.2.2 answers an error (HTTP 500) for the same case |
| `PRIORITY_COMPUTED` | rule priorities are computed from the order of `outputValues` |
| `MULTIPLE_OUTPUTS_OBJECT` | the outcome is an object with one key per output, not one value |
| `INVALID_INPUT_INDETERMINATE` | a null or wrongly typed input is INDETERMINATE in the draft; Operaton 2.2.2 reads a null as no value and refuses a fraction for an integer (HTTP 400) |
| `EQUIVALENCE_NOT_CHECKED` | the draft is not checked against the source. Run it in shadow mode beside the source engine (ADR-023) |

## Refusals

A refusal names the construct and the element it is about. A refused
decision has no document. The import keeps its other decisions.

**Decisions and the graph**

| Code | Refused because |
|---|---|
| `DECISION_NOT_TABLE` | the decision is not a decision table |
| `REQUIRED_DECISION` | the decision reads another decision (an information requirement). A table cannot hold a policy reference, so this is a known limit of `dmn/1`. After the import, the owner can add a reference by hand where a rule set calls the other policy. |
| `KNOWLEDGE_REQUIREMENT` | the decision calls a function or a business knowledge model |
| `DESCRIPTION_TOO_LONG` | the decision name is over 2000 characters |

**Ids**

| Code | Refused because |
|---|---|
| `ID_NOT_NORMALIZABLE` | the decision id has no letter or digit |
| `ID_TOO_LONG` | the normalized decision id is over 63 characters |
| `ID_DUPLICATE` | an earlier decision normalizes to the same id |
| `ROW_ID_NOT_NORMALIZABLE` | a rule id has no letter or digit, or is over 63 characters |
| `ROW_ID_DUPLICATE` | two rules of the table have the same id |

**Hit policies and outputs of a table**

| Code | Refused because |
|---|---|
| `HIT_POLICY_UNKNOWN` | the hit policy is not one DMN defines |
| `HIT_POLICY_ANY` | `ANY` is not in the subset |
| `HIT_POLICY_RULE_ORDER` | `RULE ORDER` is not in the subset |
| `HIT_POLICY_OUTPUT_ORDER` | `OUTPUT ORDER` is not in the subset |
| `COLLECT_AGGREGATOR` | `COLLECT` with `SUM`, `MIN`, `MAX` or `COUNT` is not the plain collect |
| `AGGREGATION_NOT_SUPPORTED` | an aggregation is set on a table that is not `COLLECT` |
| `PRIORITY_NEEDS_OUTPUT_VALUES` | `PRIORITY` needs one output with `outputValues` |
| `PRIORITY_OUTPUT_VALUE_UNKNOWN` | a rule gives an output that is not in `outputValues` |
| `NO_OUTPUTS` | the table has no output |
| `TOO_MANY_COLUMNS` | the table has more inputs than `MaxColumns` |
| `TOO_MANY_OUTPUTS` | the table has more outputs than `MaxOutputs` |
| `INPUT_PATH_TOO_LONG` | an input expression has more than 16 names or is over 256 characters |
| `FINDINGS_OMITTED` | more findings of the decision were left out; the last one says how many |
| `RULE_SHAPE` | a rule does not have one entry per input and one per output |
| `OUTPUT_TYPE_MISSING` | an output has no `typeRef` |
| `OUTPUT_TYPE_NOT_SUPPORTED` | an output has a type the subset does not read |
| `OUTPUT_TYPE_MISMATCH` | an output literal is not of the output's type |
| `OUTPUT_NOT_LITERAL` | an output entry is not a literal |
| `OUTPUT_NAME_MISSING` | with several outputs, an output has no `name` |
| `OUTPUT_NAME_DUPLICATE` | two outputs have the same `name` |
| `DEFAULT_OUTPUT` | an output has a default value where no rule matches |

**Inputs**

| Code | Refused because |
|---|---|
| `INPUT_EXPRESSION_NOT_PATH` | the input expression is not a name or a dotted path |
| `INPUT_NAME_RESERVED` | a name of the path is a reserved word of CEL |
| `INPUT_TYPE_NOT_SUPPORTED` | the input's `typeRef` is not in the subset |
| `INPUT_PATH_CONFLICT` | two inputs clash on a path or on its type |
| `INPUT_VARIABLE_OVERRIDE` | the attribute `inputVariable` makes an input read another variable |

**Entries**

| Code | Refused because |
|---|---|
| `CELL_NOT_IN_SUBSET` | an input entry uses a form that is not listed above, such as `= 7` |
| `CELL_TYPE_MISMATCH` | a literal does not match the type of its input |
| `STRING_ORDER_NOT_SUPPORTED` | text is ordered (`<`, `>`), which the subset does not do |
| `EXPRESSION_TOO_LONG` | a condition is over 4000 characters |

## Confirmed against Operaton 2.2.2

The differential test `TestAgainstEngine` (run with `DASTUR_TEST_DMN`, in the
CI job external-engines-dmn) deploys each file of its corpus to Operaton
2.2.2 and compares every draft with the engine's answer, value by value.
The corpus has 42 decisions and 836 values with an answer, plus 66 typed
values of the wrong type, whose documented difference is asserted.

- Rows, no row, COLLECT lists in rule order, and several outputs as an
  object agree for: the comparisons, every interval form, lists, `not` of
  a list, text (equality, a comma, an escaped quote, a backslash), booleans,
  doubles (fraction and whole), an untyped input (whole and fraction),
  FIRST, UNIQUE without overlap, COLLECT with one output and with two, and
  the two real files of `evaluators/testdata/dmn`.
- A dotted path (`customer.tier`) agrees when the engine receives the
  variable `customer` as a `Json` value. The engine reads a flat variable
  named `customer.tier` differently; the subset does not use one.
- An empty input entry is any value, in the engine and in the draft.
- Namespaces `1.2` (`20180521`), `1.4` (`20211108`) and `1.5` (`20230324`)
  are deployed and evaluated by the engine. The namespace `1.1` is not in
  the corpus and is not confirmed.

Where the engine and the draft differ, the difference is documented and
the test asserts both sides:

- A typed null: the draft is INDETERMINATE. The engine gives no result for
  a comparison, and gives a result for `-`.
- A fraction for an integer input: the draft is INDETERMINATE. The engine
  refuses the value with HTTP 400.
- UNIQUE with two matching rules: the draft is INDETERMINATE with
  AMBIGUOUS_MATCH. The engine answers HTTP 500.

## Not confirmed, and why

- PRIORITY. Operaton 2.2.2 does not deploy the PRIORITY hit policy at all
  (`DMN-02007`). The corpus deploys `priority.dmn` and asserts that refusal.
  The mapping in this document is therefore not checked against an engine.
  If an engine that supports the hit policy is used, the test fails at that
  point, and this section must be updated with the answer. The owner keeps the
  mapping with its warning (2026-12-22).
- `defaultOutputEntry`. Refused, as above; the owner confirmed it (2026-12-22),
  because following the file would answer differently from the engine.
- Namespace `1.1` (`dmn.xsd`) is not in the corpus.
- A dotted path with a flat variable of the same name.
- Nested `not(not(...))`, and `not` of an interval with a missing input. Only
  `not` of literals and of a list of comparisons is in the corpus.

## Known limits

- `REQUIRED_DECISION`: a decision that reads another decision is refused.
  ADR-044 says it becomes a policy reference. A table cannot hold a policy
  reference (`policy.md`, "References"), so `dmn/1` does not translate it.
  After the import, the owner can add a reference by hand where a rule set
  calls the other policy.
