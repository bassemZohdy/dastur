# ADR-041: Choices made without a record

- Status: Proposed (written 2026-12-13; acceptance is the owner's decision after reading it)
- Date: 2026-12-13
- Decision ID: D37
- Related: ADR-010, ADR-011, ADR-012, ADR-016, FEAT-005.2, FEAT-005.3, FEAT-005.4, FEAT-005.5, TASK-003, `spec/policy.md`, `HANDOFF.md`

## Context

Some choices were made while the specifications and Phases 0 to 2 were written, without a record of their own. They were listed in `HANDOFF.md` for the owner to confirm. `HANDOFF.md` is a snapshot that is rewritten at every handoff, and these choices shape decisions and outputs as much as the numbered records do, so they are collected here.

## Decision (proposed)

**1. Combinators (FEAT-005.2, `spec/policy.md`).**
- permit-overrides ranks outcomes in the order written in `spec/policy.md`.
- `priority` is an integer on a child; among equal priorities, document order decides.
- `sum` and `max` evaluate every child, and any INDETERMINATE child makes the result INDETERMINATE.
- `sum` joins reasons with `; ` and concatenates obligations.

**2. Decision tables (FEAT-005.3).**
- A cell is a boolean expression in the policy language.
- `priority` is a number on the row, not an order over output values as in DMN.
- `collect` returns the list of outcomes with no built-in aggregation.
- A `unique` table where more than one row matches is INDETERMINATE with the cause `AMBIGUOUS_MATCH`.

**3. Authoring workflow (FEAT-005.4, FEAT-005.5).**
- Saved test cases are stored per policy, beside it, not per version and not in the bundle.
- A rollback replaces the draft and is published as a new version through the same gate.
- `pm` reads `POLICY_STUDIO_URL` and `POLICY_STUDIO_TOKEN`.
- Redaction (`log.redact`) is part of the policy document, not of Verdict's configuration.

**4. Phase 0 specifications (TASK-003).**
- The policy document carries its rules under `body`, and `outcomeType` is an object (`kind: enum` or `kind: value`).
- Trace entries carry a `status` per rule, and the trace has `onIndeterminateApplied` and `indeterminate`.
- The prefix `PM_` is reserved: an unknown `PM_*` environment variable stops startup.
- The operations interface has no authentication. On a non-loopback address it logs a warning instead of requiring the acknowledgment that ADR-016 asks of decision interfaces.
- Studio's bundle holds the latest version of every policy, so a request that pins an older version gets `VERSION_NOT_FOUND` from Verdict.
- An invalid input to a policy with `onIndeterminate: fail-closed` answers with status FIRED and the closed outcome, and the trace records the INDETERMINATE cause.

## Consequences

- Accepting this record makes these choices as binding as the numbered records: a change is a new record that supersedes it.
- `HANDOFF.md` no longer needs to carry them as open.

## Points worth a second look

- `sum` and `max` fail as a whole on one INDETERMINATE child. A scoring policy with one failing evaluator leaf then has no score at all; skipping the child and recording it in the trace is the alternative.
- Saved test cases do not follow versions, so a rollback keeps today's test cases, which may not fit the older version.
- The operations interface stays unauthenticated on a non-loopback address with only a warning.

## Alternatives considered

- **Leave them in `HANDOFF.md`.** Cheaper, but the next handoff can drop them, and nothing marks them as decided.
- **One record per choice.** Precise, but many small records for choices that were never contested.
