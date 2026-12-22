# ADR-025: Review and approval before publish or promotion

- Status: Accepted (2026-12-13 by the owner; written 2026-12-11 under FEAT-006.3)
- Date: 2026-12-13
- Decision ID: D21
- Related: ADR-011, ADR-019, ADR-020, ADR-024, FR-2.5, FR-2.14, FR-2.15
- Settled by: FEAT-006.3

## Context

FR-2.15 asks for a review and approval workflow before a publish or a promotion. Until now whoever holds the `publish` permission changes what Verdict answers alone.

Forces:

- A review only means something if Studio can tell people apart. With `auth.mode: token` every caller is the same actor (ADR-019).
- What is approved must be what goes live. A draft can change between the request and the approval.
- Publishing has checks (validation, saved test cases, namespace constraints) and promotion has its order (ADR-020). An approval must not bypass them.
- Not every installation or every team wants the extra step.
- The audit log (FR-2.5) is where an auditor looks for who asked and who agreed.

## Options considered

1. **A separate "approved" state on a draft**, after which anyone with `publish` publishes. Two steps for the publisher, and a window between approval and publish in which nothing ties the two together.
2. **The request is the publish or promote call itself; the approval carries it out.** Chosen.
3. **Several approvers, or approval rules per environment.** More than FR-2.15 asks; left open.

## Decision

**Where review is required, a publish or a promotion is a request, and the approval of a second person carries it out.**

- Review is required for every policy with `studio.review.required: true`, or for the policies of one namespace with `review: required` in the namespaces file (ADR-024). Either needs `auth.mode: oidc`; Studio refuses to start otherwise.
- `POST …/publish` and `POST …/promote` keep their permission (`publish`) and their checks. Where review is required and the change could be made now, they store a review and answer `202` with it in place of `200` with the result. An optional `comment` travels with the request. One request per policy can wait for a publish, and one per policy and environment for a promotion.
- A new permission, `review`, allows approving and rejecting. The built-in roles `reviewer` and `admin` hold it. It follows the namespace of the policy like every other permission.
- **The approver is a second person:** not the one who asked, and for a publish not anyone who created, saved or restored the draft since the last publish. The author of a draft cannot approve it even when someone else asked for the publish.
- On approval every check of the change runs again, in the same transaction as the change. If one fails, the error is returned and the review keeps waiting.
- A request to publish names the draft revision. Saving or discarding the draft, or publishing it another way, closes the request as `outdated`.
- Whoever asked can withdraw a request. A reviewer rejects with a reason, which is required.
- Reviews are kept: `pending`, `approved`, `rejected`, `withdrawn`, `outdated`. `GET /v1/reviews` lists them and the UI shows them per policy and on a Reviews page.
- The audit log records `review.request`, `review.approve`, `review.reject`, `review.withdraw` and `review.outdated`, and the entry of a publish or promotion made through a review names the review, who asked and who approved.

## Consequences

- With review required, nobody changes what Verdict answers alone, and the audit log shows both people.
- The publish and promote calls have two success answers. Clients that only know `200` see a `202` without a version; the body says what it is.
- An emergency change also needs a second person. There is no bypass; an operator who needs one turns the setting off, which is a configuration change.
- A request to promote does not become outdated when a newer version is published. Approving it promotes the version it names, if the promotion order still allows it.
- One approval is enough, and there are no rules per environment.

## Open points for the owner

- Whether a bypass for emergencies is wanted, and who would hold it.
- Whether more than one approval, or review only for chosen environments (for example prod), is needed.
- Whether the `reviewer` role should hold `review` by default, as it now does.

## Owner's decisions (2026-12-13)

The record was accepted on 2026-12-13. Its open points were settled as follows.

- No emergency bypass. Switching review off in configuration is the way out, and Studio's audit log records it at the next start (`config.review.changed`, actor `system`; FEAT-010.2).
- One approval is enough.
- Review required only in chosen environments (for example prod): wanted (TASK-025).
- The `reviewer` role keeps the `review` permission by default.

### Review in chosen environments (TASK-025)

`studio.review.environments` (for example `prod`) limits review to changes that reach the listed environments. Every name must be in `studio.environments`, and it needs `auth.mode: oidc`, like the other settings that ask for review. Set, it applies to those environments only and asks for review there also when `studio.review.required` is false; it narrows only that Studio-wide requirement: a namespace with `review: required` keeps review in every environment. Empty keeps the behavior described above: every environment.

- A publish counts as a change to the first environment, a promotion to the environment it names. With `prod` listed, a publish into `dev` and a promotion into `staging` are carried out at once, and a promotion into `prod` waits for an approval.
- The checks, the second-person rule and the audit entries are the same where review applies.
- Turning review off, or narrowing the environments, is a configuration change. Studio keeps the review settings of each start in the Registry and, when a start finds them changed, writes an audit entry by `system` with `details.from` and `details.to` (FEAT-010.2). The audit log shows when review stopped being required, at the first start after the change; the deployment's own record (the configuration in version control) still says who changed it.

### Protected environments (FEAT-030.3, 2026-12-22)

Whoever asks for a change to a protected environment (ADR-020, amendment 1) needs `release` when they ask, and the review records that they had it. The approver then needs `review` only. When the request was made without it, because the environment was not protected yet, the approver needs `release` too, because the approval is what carries the change out.
