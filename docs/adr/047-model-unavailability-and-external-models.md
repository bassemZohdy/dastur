# ADR-047: A model that cannot answer is handled by a stated `onUnavailable` on the leaf, fail closed by default; an external model needs a recorded approval

- Status: Accepted (decided by the owner on 2026-12-22)
- Date: 2026-12-16
- Decision ID: D43
- Related: ADR-006, ADR-007, ADR-011, ADR-024, ADR-030, ADR-031, ADR-032, ADR-033, ADR-046
- Settled by: FEAT-021

## Context

ADR-011 makes a failed leaf INDETERMINATE and lets the combinators decide. A model is a leaf that can be slow, unbound, switched off or wrong, so the failure has to be stated where the policy is written. A failure must never read as an allow (NFR-12), and a decision must not wait for a model without bound (ADR-030).

A model may be hosted outside the network. Input sent to an external model must not leave without the policy author and the namespace having been able to see that it will. ADR-033 already requires recorded approval before an agent can enforce; the same pattern applies here.

The redaction of the decision log does not cover a model call (ADR-031), so the content of a model call is a risk to manage in the design.

## Decision

Owner's decisions (2026-12-16):

- The default `onUnavailable` is set on the model, a leaf may override it, and the default is fail closed.
- An external model needs a recorded approval before its first use: the declaration carries `externalApproval: { requestedBy, approvedBy, review? }`, with two different people, added when a review is approved. Core refuses a policy that uses an external model without it, following the pattern of `agentEnforcement` (ADR-033).

Proposals (from "My calls", accepted by the owner on 2026-12-22):

- "Unavailable" means every way a leaf fails to give an answer today (timeout, error, a bad or out-of-range answer, an open breaker) plus a model that is unbound on the node or declared `disabled`.
- The four values of `onUnavailable` and what each gives:

  | Value | Result of the leaf | Fits |
  |---|---|---|
  | `indeterminate` (default) | the leaf is INDETERMINATE; the combinators decide (ADR-011) | security, authorization |
  | `skip` | the leaf is NOT_APPLICABLE, with the cause in the trace | guardrails where no signal means allow |
  | `fixed` | a stated outcome and reason | business rules |
  | `fallback` | ask one other model of the same kind | redundancy |

- `fallback` is one level deep, with no chain and no cycle, and names a model of the same type.
- `disabled` resolves through `onUnavailable`; it is not a compile error.
- Studio does not analyse which combinator would turn `skip` into an allow. A namespace that needs the guarantee constrains the value (for example, a security namespace requires `indeterminate`). Health is observed, never an input to a decision (see ADR-048).
- A namespace can forbid `locality: external` models and can require particular `onUnavailable` values. These are checked at publish (ADR-024).
- The leaf names the fields it sends, and the whole input is not sent by default.
- A Jev declaration is `locality: external`. Its data-handling terms belong in the declaration's notes.

## Consequences

- A policy author sees the failure behaviour in the policy, and the bundle shows the value each leaf actually has.
- An unbound model in a used bundle is refused at load (ADR-046). After load, a binding removed by reload makes the leaf answer by its `onUnavailable`. It must never panic and never allow by accident.
- A `fixed` or `skip` leaf can let a decision pass without the model. That is why the namespace constraint exists, and why `skip` is not the default.
- External approval adds a second person to the path of an external model, and the record of approval is part of the bundle.
- The trace for a failed model names the cause, never the address or the body of the call.

## Alternatives considered

- Fixed default of `skip` for all models: convenient for guardrails, but it lets an unreachable model read as "no signal", which is the failure the owner excluded.
- A per-model default with no per-leaf override: simpler to review, but a security policy and a guardrail often want different values from the same model.
- Analysing combinators to find where `skip` can allow: a much larger checker for the same guarantee, which a namespace constraint gives more simply.

## Open points for the owner

- Whether the namespace constraints on `locality` and `onUnavailable` are needed before stage 2 or can wait for stage 3.
- Whether a Jev declaration is `external` in every environment, or only where the account's data-handling terms are not confirmed.
- The exact names and fields of `externalApproval.review`, which are left to the builder.

## Built on 2026-12-22 (FEAT-027)

The leaf's `send` names the input fields its evaluator is sent, and a leaf that uses a declared model must have it, unless it has `classify` (`MODEL_SEND_REQUIRED`). An undeclared evaluator without `send` is still sent the whole input. See [What an evaluator is sent](../../spec/policy.md#what-an-evaluator-is-sent).
