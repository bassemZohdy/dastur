# Cedar import, subset cedar/1

The Cedar importer turns one Cedar policy set into one policy draft
(ADR-044). It is one way, and it never publishes: the draft is checked,
saved, tested and reviewed like any draft typed in the editor. Run it in
shadow mode beside the source (ADR-023) before it is enforced. Equivalence is
checked against cedar-go by the differential test in
`studio-api/importer/cedarcheck`, for the corpus of that test only.

A construct that this page does not list is refused. The package is
`studio-api/importer`, and `Cedar(file, mapping, opts)` is its entry point.

## The file

- One file is one policy set. Each policy is `permit` or `forbid`, with an
  optional annotation before it. A file with no policy is refused with
  `NO_POLICIES`.
- The grammar read is the Cedar policy grammar. A file that does not parse is
  an error, with the line and the column of the first token that is wrong. A
  file over the size limit (`studio.limits.maxPolicyBytes`, 262144 by default
  in Studio; 1 MiB when the library is used alone), a file with more policies
  than `MaxRules` (2000), or expressions nested deeper than `MaxDepth` (64) is
  an error too. Nothing is fetched and no file is opened.
- A relation is not chained: `a has b has c`, `a < b < c` and `a == b == c`
  are syntax errors, as in Cedar's grammar.
- The mapping paths have at most 16 names and 256 characters; a longer path
  is an error of the mapping.
- Each condition is checked against the 4000-character limit while it is
  built, so the work stays within a constant factor of the file size. Findings
  are capped as in `spec/import-dmn.md`: 100 per list, and a last
  `FINDINGS_OMITTED` finding; a finding quotes at most 200 characters of the file.
- The draft is all or nothing. A construct outside the subset refuses the
  whole policy set, and every refusal is listed with its position. A missing
  rule would change decisions, so no rule is left out.

## The draft

| Cedar | Draft |
|---|---|
| the policy set | one policy, `id` given by the mapping (below) |
| each policy | one rule of a `ruleSet` with `combinator: deny-overrides`, in file order |
| `permit` | outcome `ALLOW` |
| `forbid` | outcome `DENY` |
| scope and `when` and `unless` | the rule's `when`: the scope, then each clause in file order, `unless` negated |
| `@id("...")` | the rule id, normalized (`ROW_ID_NORMALIZED`); without one, `policy-N` (`ROW_ID_GENERATED`) |

The draft's other fields are fixed:

| Field | Value | Why |
|---|---|---|
| `outcomeType` | enum `ALLOW`, `DENY`, with `closed: DENY` and `open: ALLOW` | Cedar answers Allow or Deny |
| `default` | `DENY` | Cedar denies when no policy applies |
| `onIndeterminate` | `fail-closed` | an error of a condition is DENY (below) |
| `language` | `cel@1` | the only language of the subset |
| `mode` | `shadow` | nothing is enforced by accident; an import never publishes |
| `scope` | `{ "kind": "cedar" }` | Cedar has no scope of its own in the file |

The input schema names the top-level fields the mapping reads. It types a
field as an object only when the mapping reads a field inside it. It gives
no type to an attribute, so a wrong type is an error in the condition, as it
is in Cedar, and not an input refused before any rule runs.

## Scope

| Cedar | In `cedar/1` |
|---|---|
| `principal`, `action`, `resource` (unconstrained) | yes |
| `principal == T::"id"`, `resource == T::"id"` | yes: the type and the id match the mapping |
| `action == Action::"id"` | yes; the type must be `Action` (`ACTION_TYPE` otherwise) |
| `principal is T`, `resource is T` | yes: the type matches |
| `action in [..]`, `action in X` | refused (`SCOPE_ACTION_IN`) |
| `principal in X`, `resource in X` | refused (`SCOPE_IN`) |
| `principal is T in X` | refused (`SCOPE_IS_IN`) |
| `action is ...` | refused (`SCOPE_ACTION_IS`) |
| a scope with a value that is not an entity uid | refused (`SCOPE_NOT_ENTITY`) |
| a template slot such as `?principal` | refused (`TEMPLATE_NOT_SUPPORTED`) |

`action in [...]` is refused, not read as equality with each action. Cedar's
`in` follows the action hierarchy, and the file does not give that hierarchy.
`action == Action::"id"` is equality, and it needs no hierarchy.

## Conditions

`when { e }` and `unless { e }`, several of each. The expression is built from:

- `&&`, `||`, `!`, with the operands of Cedar;
- `==`, `!=` between an attribute and a literal, or between two attributes;
- `==`, `!=` between `principal`, `resource` or `action` and an entity uid:
  `principal == User::"alice"` compares the type and the id, and an action
  compares its id;
- `<`, `<=`, `>`, `>=` between an attribute and a long literal, or between two
  attributes (see the errors below);
- attribute access on `principal`, `resource` and `context`, dotted
  (`context.amount`) or with brackets (`context["a-b"]`);
- `has`, as in `context has amount`;
- a long literal, possibly negative, a string literal, `true` and `false`.

Everything else is refused, each with its own code:

| Construct | Code |
|---|---|
| `in` (hierarchy) | `IN_NOT_SUPPORTED` |
| `is` | `IS_NOT_SUPPORTED` |
| `like` | `LIKE_NOT_SUPPORTED` |
| `if ... then ... else` | `IF_NOT_SUPPORTED` |
| a set literal `[...]`, `contains`, `containsAll`, `containsAny` | `SET_NOT_SUPPORTED` |
| a record literal `{...}` | `RECORD_NOT_SUPPORTED` |
| `+`, `-`, `*`, and negation of an expression | `ARITHMETIC_NOT_SUPPORTED` |
| an extension function (`ip`, `decimal`, ...) or method | `EXTENSION_NOT_SUPPORTED` |
| an entity uid compared with a value (`context.owner == User::"alice"`) | `ENTITY_REFERENCE_NOT_SUPPORTED` |
| two entities compared (`principal == resource`) | `ENTITY_COMPARISON` |
| an entity used as a value (`when { principal }`) | `ENTITY_AS_VALUE` |
| an attribute of `action` | `ATTRIBUTE_ON_ACTION` |
| two literals compared | `COMPARE_LITERALS` |
| an ordering on a string or a boolean literal | `ORDER_NOT_LONG` |
| a name that is not `principal`, `action`, `resource` or `context` | `UNKNOWN_NAME` |
| a template slot | `TEMPLATE_NOT_SUPPORTED` |

## Errors: the central point

Cedar skips a policy whose condition errors, and it still answers. A failing
`forbid` therefore yields Allow when a `permit` allows (ADR-017 decision 3;
`bench/cedar-spike.md`). The draft does not do that. A rule whose condition
errors is INDETERMINATE, and under `deny-overrides` with `fail-closed` that is
DENY. The stated difference is the warning `CEDAR_ERROR_SKIPPED`, which every
draft carries.

What the differential test establishes against cedar-go (v1.9.4):

- A missing attribute is an error (`context.amount` with no `amount`). An
  attribute of an entity is read the same way (`principal.department`).
- `has` on a missing attribute is false, with no error. `has` on a value that
  is not a record (a long, a set) is an error.
- `==` and `!=` across types are false, with no error. The draft's `==` is
  CEL's, which agrees for the types the input holds.
- `<` and its siblings take longs only. On a string or a boolean they are an
  error, for a literal and for an attribute alike.
- `&&` and `||` short-circuit: `false && E` is false when `E` errors, and
  `true || E` is true. But `E && false` is an error when `E` errors. CEL's
  `&&` and `||` absorb an error (`E && false` is false). So the draft writes
  `&&` as `a ? b : false` and `||` as `a ? true : b`, where an error in `a` is
  an error of the whole, as in Cedar.
- `when` and `unless` clauses are evaluated in file order and stop at the
  first clause that is false. A later clause that would error is not reached.
- A non-boolean where a boolean is needed is an error, both in `when` and in
  `!`.
- Every policy is evaluated, so a `forbid` that fires and a `forbid` that
  errors give Deny with an error. The draft gives Deny too: the firing
  `forbid` stops the rule set before the error is reached.

Where the draft is INDETERMINATE, the test asserts it. Where Cedar errs and
allows, the test records it: the number is printed by the differential test
as the Cedar answers that the warning is about.

## Mapping

`CedarMapping` says where the decision input holds the request. It is also
read from JSON:

```json
{
  "policyId": "doc-access",
  "principal": { "type": "subject.type", "id": "subject.id", "attributes": "subject.properties" },
  "action": { "id": "action.name" },
  "resource": { "type": "resource.type", "id": "resource.id", "attributes": "resource.properties" },
  "context": "context"
}
```

- `policyId` is required. A Cedar file names no policy, and the id must be a
  valid policy id (`importer: the policy id ... is not a valid policy id`
  otherwise, as an error).
- Each path is a dotted path into the decision input. Its names must be
  usable in a condition. Any field left out takes the default above, which is
  the AuthZEN shape (`spec/authzen.md`).
- The type of an entity compares with the name the file gives, so `User` in
  the file matches the value of `subject.type` only when the input says
  `User`. AuthZEN's lower-case example (`user`) needs the owner to map it or
  to write the file with that name.
- An attribute is read from the `attributes` path. A missing `attributes` or
  `context` is an empty record, as in Cedar, where an entity or a context is
  always there.
- The action has the type `Action`, so an action is compared by its id only.

## Warnings

A warning is a difference the draft keeps and states. A draft with warnings is
imported.

| Code | The difference |
|---|---|
| `ROW_ID_NORMALIZED` | a rule id (an `@id`) is written in another form in the draft |
| `ROW_ID_GENERATED` | a policy has no `@id`; its rule is `policy-N` |
| `ANNOTATION_DROPPED` | an annotation other than `@id` is not read, so it is not in the draft |
| `CEDAR_ERROR_SKIPPED` | a policy whose condition errors is INDETERMINATE in the draft, and the decision is DENY. Cedar skips it and may answer Allow. Every draft carries this |
| `ENTITY_DATA_NOT_IMPORTED` | the file has no entity data: an attribute is a plain value from the mapped path, and an attribute whose value is an entity is not followed. Every draft carries this |
| `EQUIVALENCE_NOT_CHECKED` | the draft is not checked against the source. Every draft carries this |

## Refusals

A refusal names the construct and its position. A refused file has no document.

**Scope**

| Code | Refused because |
|---|---|
| `SCOPE_IN` | a scope element is `in` a hierarchy |
| `SCOPE_ACTION_IN` | `action in` a list or a value |
| `SCOPE_ACTION_IS` | `action is` |
| `SCOPE_IS_IN` | `is T in X` |
| `SCOPE_NOT_ENTITY` | `==` takes a value that is not an entity uid |
| `ACTION_TYPE` | an action is not of type `Action` |
| `TEMPLATE_NOT_SUPPORTED` | a template slot is used |

**Conditions**

| Code | Refused because |
|---|---|
| `IN_NOT_SUPPORTED` | `in` in a condition |
| `SET_NOT_SUPPORTED` | a set literal or a set operation |
| `LIKE_NOT_SUPPORTED` | `like` |
| `IS_NOT_SUPPORTED` | `is` in a condition |
| `IF_NOT_SUPPORTED` | `if` |
| `ARITHMETIC_NOT_SUPPORTED` | arithmetic, or negation of an expression |
| `EXTENSION_NOT_SUPPORTED` | an extension function or method |
| `RECORD_NOT_SUPPORTED` | a record literal |
| `ENTITY_REFERENCE_NOT_SUPPORTED` | an entity uid compared with a value |
| `ENTITY_COMPARISON` | two entities compared |
| `ENTITY_AS_VALUE` | an entity used as a value |
| `ATTRIBUTE_ON_ACTION` | an attribute of `action` |
| `COMPARE_LITERALS` | two literals compared |
| `ORDER_NOT_LONG` | an ordering on a string or a boolean |
| `UNKNOWN_NAME` | a name that is not a variable of a policy |

**Ids and the file**

| Code | Refused because |
|---|---|
| `ROW_ID_NOT_NORMALIZABLE` | an `@id` has no letter or digit, or is longer than 63 characters |
| `ROW_ID_DUPLICATE` | two policies have the same rule id |
| `NO_POLICIES` | the file has no policy |
| `EXPRESSION_TOO_LONG` | a condition is over 4000 characters |
| `FINDINGS_OMITTED` | more findings of the policy were left out; the last one says how many |

## Known limits

- Entity hierarchies (`in`) are refused. The file gives no entity data, so the
  draft cannot follow them.
- Attributes whose values are entities are read as plain values.
- Reasons (`@reason`) are dropped with `ANNOTATION_DROPPED`. A later version
  may read them as the reason of the rule.
- The action hierarchy is refused, not read.
