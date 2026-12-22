# ADR-041: Choices made without a record

- Status: Accepted (decided by the owner on 2026-12-13, with the three changes in points 3, 4 and 5; accepted when TASK-027 to TASK-029 landed)
- Date: 2026-12-13
- Decision ID: D37
- Related: ADR-010, ADR-011 (amended by point 5), ADR-012, ADR-016, FEAT-005.2, FEAT-005.3, FEAT-005.4, FEAT-005.5, TASK-003, `spec/policy.md`

## Context

Some choices were made while the specifications and Phases 0 to 2 were written, without a record of their own. They were listed in a handoff note for the owner to confirm. `HANDOFF.md` is a snapshot that is rewritten at every handoff, and these choices shape decisions and outputs as much as the numbered records do, so they are collected here.

## Decision

**1. Combinators (FEAT-005.2, `spec/policy.md`).**
- permit-overrides ranks outcomes in the order written in `spec/policy.md`.
- `priority` is an integer on a child; among equal priorities, document order decides.
- `sum` and `max` evaluate every child, and by default any INDETERMINATE child makes the result INDETERMINATE. A rule set can choose otherwise with `onChildIndeterminate` (point 5).
- `sum` joins reasons with `; ` and concatenates obligations.

**2. Decision tables (FEAT-005.3).**
- A cell is a boolean expression in the policy language.
- `priority` is a number on the row, not an order over output values as in DMN.
- `collect` returns the list of outcomes with no built-in aggregation.
- A `unique` table where more than one row matches is INDETERMINATE with the cause `AMBIGUOUS_MATCH`.

**3. Authoring workflow (FEAT-005.4, FEAT-005.5).**
- Saved test cases belong to a version, not to the policy as a whole (changed by the owner, TASK-027). A version is published with its test cases, and they are frozen with it. A new draft starts with the test cases of the version it came from and is edited with them. The publish check runs the draft's own test cases. A rollback brings back the older version's test cases with its document. Fixing a test case of a published version means publishing a new version. Test cases are kept in Studio, not in the bundle.
- A rollback replaces the draft, test cases included, and is published as a new version through the same gate.
- `pm` reads `POLICY_STUDIO_URL` and `POLICY_STUDIO_TOKEN`. (Note of 2026-12-20: the names became `DASTUR_STUDIO_URL` and `DASTUR_STUDIO_TOKEN`; see ADR-045. Note of 2026-12-22: the names became `DASTUR_CLI_STUDIO_URL` and `DASTUR_CLI_STUDIO_TOKEN`; see ADR-045.)
- Redaction (`log.redact`) is part of the policy document, not of Verdict's configuration.

**4. Phase 0 specifications (TASK-003).**
- The policy document carries its rules under `body`, and `outcomeType` is an object (`kind: enum` or `kind: value`).
- Trace entries carry a `status` per rule, and the trace has `onIndeterminateApplied` and `indeterminate`.
- The prefix `PM_` is reserved: an unknown `PM_*` environment variable stops startup.
- The operations interface has no authentication, because health probes and metrics scrapers rarely can sign in. On a non-loopback address it needs the acknowledgment that ADR-016 asks of decision interfaces, `verdict.interfaces.management.allowUnauthenticatedNonLoopback: true`, and without it Verdict refuses to start (changed by the owner, TASK-028; it was a warning only).
- Studio's bundle holds the latest version of every policy, so a request that pins an older version gets `VERSION_NOT_FOUND` from Verdict.
- An invalid input to a policy with `onIndeterminate: fail-closed` answers with status FIRED and the closed outcome, and the trace records the INDETERMINATE cause.

**5. A child that cannot decide (amends ADR-011; TASK-029).** `onChildIndeterminate` on a rule set takes one of three values. It applies in every combinator.
- `propagate`, the default: an INDETERMINATE child is handled by the combinator's own rules in ADR-011 and `spec/policy.md`, so a rule set without the setting behaves as before.
- `skip`: the child counts as NOT_APPLICABLE, as today.
- `{ outcome: <value> }`: the child counts as FIRED with that outcome, for example the highest risk score in a `max` when a classifier fails. The value must conform to the outcome type (`INVALID_OUTCOME`).

With `skip` or an outcome, the trace still shows the child as INDETERMINATE with its cause and marks how it was treated (`skipped: true`, or the outcome that was used), and the validator warns (`SKIP_CHILD_INDETERMINATE`, or a new warning for the outcome form). With `sum`, an outcome of 0 works the same as `skip`.

## Consequences

- Accepting this record makes these choices as binding as the numbered records: a change is a new record that supersedes it.
- The handoff note no longer needs to carry them as open.

## Owner's decisions (2026-12-13)

The record listed three points worth a second look. The owner settled them:
- A scoring policy whose one evaluator leaf fails had no score at all. A rule set can now choose to propagate, skip or use a stated outcome for such a child, and propagation stays the default (point 5, TASK-029).
- Saved test cases did not follow versions, so a rollback kept test cases that might not fit the older version. They now belong to a version (point 3, TASK-027).
- The operations interface stayed unauthenticated on a non-loopback address with only a warning. It now needs the explicit acknowledgment (point 4, TASK-028).

Everything else in this record is kept as written.

## Alternatives considered

- **Leave them in a handoff note.** Cheaper, but the next handoff can drop them, and nothing marks them as decided.
- **One record per choice.** Precise, but many small records for choices that were never contested.
