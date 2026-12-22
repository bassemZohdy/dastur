# Model declaration

The declaration says what a model is and what it is asked. It is validated
by `spec/model.schema.json` and by `core/model` (`Parse`, then `Validate`).
Examples: `spec/examples/models/valid/` and `spec/examples/models/invalid/`
(each invalid file names its layer in `expect.yaml`).

A declaration travels in the signed bundle. Where the model is, how to reach
it and its credentials are the node's binding; they never leave the node and
are not part of the declaration. Design: `docs/superpowers/specs/2026-12-16-model-management-design.md`.

## Fields

| Field | Meaning |
|---|---|
| `name` | The name policies use for the model. Kebab-case, at most 64 characters. |
| `version` | The declaration's version. Starts at 1. |
| `kind` | `llm` (used by an `agent` leaf) or `system-one` (used by a `classifier` leaf). A leaf that uses an `llm` must name the input fields it is sent (`send`); it is never sent the whole input (`MODEL_SEND_REQUIRED` otherwise). |
| `locality` | `internal` or `external`. An external model needs `externalApproval` before a policy may use it. |
| `pinnedModel` | The versioned id a node must see, for example `jev-1.14.0`. A system-one model never pins an alias such as `jev-latest` or `jev-preview`. |
| `questions` | Required for `system-one` (at least one); an `llm` declares none. |
| `defaults` | Copied into a leaf when the leaf is added; the leaf's own value wins. |
| `disabled` | The model is not used; a leaf that names it resolves through its `onUnavailable`. |
| `externalApproval` | `requestedBy` and `approvedBy`, two different people; optional `review`. |
| `notes` | For readers, for example the provider's data-handling terms. |

### Questions

Each question has an `id` (kebab-case, unique within the declaration) and a
`type`:

- `yes-no`: one probability. Takes neither `options` nor `levels`.
- `choice`: one probability per option. Takes `options` (at least two, unique).
- `scale`: one probability per level, in the order given. Takes `levels` (at least two, unique).

An optional `instructions` says what the question asks. A classifier leaf
refers to a question as `question` or `question:option`.

### Defaults

- `timeout`: a duration such as `800ms` or `2s`.
- `breaker`: `failures` (1 to 1000, required when present) and `cooldown`.
- `onUnavailable`: `indeterminate` (default, fail closed), `skip`, `fixed` or `fallback`.

## Example

```yaml
name: fraud-signal
version: 3
kind: system-one
locality: external
pinnedModel: jev-1.14.0
questions:
  - id: is-fraud
    type: yes-no
  - id: channel
    type: choice
    options: [web, mobile, branch]
defaults:
  timeout: 800ms
  breaker: { failures: 5, cooldown: 30s }
  onUnavailable: indeterminate
externalApproval:        # recorded by Studio when a second person approves; never sent in a request or file
  requestedBy: alice
  approvedBy: bob
```

## Validation codes

`Validate` returns issues with a stable code: `MODEL_NAME`, `MODEL_VERSION`,
`MODEL_KIND`, `MODEL_LOCALITY`, `MODEL_PIN`, `MODEL_ALIAS_PIN`,
`MODEL_NO_QUESTIONS`, `MODEL_QUESTION_ID`, `MODEL_QUESTION_DUPLICATE`,
`MODEL_QUESTION_TYPE`, `MODEL_QUESTION_SHAPE`, `MODEL_OPTIONS`, `MODEL_LEVELS`,
`MODEL_TIMEOUT`, `MODEL_BREAKER`, `MODEL_ON_UNAVAILABLE`, `MODEL_APPROVAL`.

A declaration that validates can still be refused by a policy that uses it
(a leaf whose type or labels do not match the declaration, or an external
model without approval, or an `llm` leaf without `send`); that check belongs to the policy compile.
