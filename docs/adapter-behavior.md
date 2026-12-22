# Adapter behavior

An adapter maps a decision onto the protocol of its caller: AuthZEN answers a boolean, the guardrail webhook allow or block, ext_authz OK or denied. Some decisions have no natural answer in those protocols, so how the adapter answers is a setting. No setting changes what a policy decides (ADR-007 amendment); each only decides what the adapter says to its caller.

## The settings

| Setting | Values | Meaning |
| --- | --- | --- |
| `onShadowOnly` | `allow`, `deny`, `error` | The policy has only a shadow version, so it has no answer yet. |
| `onIndeterminate` | `error`, `deny`, `allow-with-warning` | The policy could not be evaluated (status INDETERMINATE). |
| `onEscalate` | `error`, `deny`, `allow-with-warning` | The policy asks for the decision to be escalated (status ESCALATE). |
| `resultShape` | `value`, `boolean` | Only for the OPA-style endpoint (FEAT-012): the whole result, or only a boolean. |

The OPA-compatible endpoint (`verdict.interfaces.http.opa.behavior.*`) takes `error`, `undefined` (200 with `{}`) and `false` (200 with `{"result": false}`) for `onIndeterminate` and `onEscalate`, and `resultShape` can also be set per path with `verdict.interfaces.http.opa.resultShapes`. Its `error` is OPA's envelope: 500 `internal_error` for INDETERMINATE and 503 `unavailable` for ESCALATE.

`error` answers with the adapter's error (HTTP 500 `INTERNAL`, or gRPC `UNAVAILABLE` with a denied response for ext_authz), never with a yes. `allow-with-warning` answers yes and adds a `warning` to the answer (`context.warning` for AuthZEN, `warning` for the guardrail webhook, `warning` in the dynamic metadata for ext_authz). An advisory policy never blocks, so these settings do not apply to it.

The OPA-compatible endpoint has one exception ([ADR-043](adr/043-opa-compatible-endpoint.md)). An advisory policy answers `{"result": true, "advice": ...}` there too, also for ESCALATE, where `advice` holds the answer of `onEscalate`. But an advisory INDETERMINATE is answered by `onIndeterminate`, an error by default, because a check that could not be evaluated is never a yes on that endpoint. The decision record of that answer has no `adapterBehavior`.

## Three layers

Each setting is resolved on its own, and the first layer that sets it wins:

1. Platform configuration: `verdict.interfaces.http.authzen.behavior.*`, `verdict.interfaces.http.guardrail.behavior.*`, `verdict.interfaces.http.admission.behavior.*` and `verdict.interfaces.grpc.extAuthz.behavior.*` (see [configuration.md](configuration.md)). Empty means unset.
2. The bundle: the `adapters` member of the policy that answers, `adapters: { <adapter>: { onShadowOnly, onIndeterminate, onEscalate, resultShape } }` with the adapter names `authzen`, `guardrail`, `extAuthz`, `admission` and `opa`. It is edited in Studio ("Answers to callers" in the policy editor), is versioned, reviewed and signed with the policy, and a namespace may hold defaults in the same shape (`namespaces[].adapters`), which Studio copies into a version, for each setting the policy leaves unset, when it is published.
3. The default of the adapter.

## Defaults

The defaults of the owner's decision are `onShadowOnly: allow` (allow and log what the policy would have said), `onIndeterminate: error`, `onEscalate: error` and `resultShape: value`. They are the defaults of the admission adapter. The OPA-style endpoint has the same defaults except `onShadowOnly`, which is `deny` there: an OPA caller reads `{"result": true}` as a grant, so allowing a shadow-only policy is an explicit choice (2026-12-16).

The adapters that existed before the settings keep the answers they always gave (ADR-029, ADR-034), so an upgrade changes nothing: AuthZEN, the guardrail webhook and ext_authz answer no (`false`, `block`, denied) for a shadow-only policy, INDETERMINATE and ESCALATE. To get the new defaults, set the options explicitly. The owner confirmed both on 2026-12-22: these three adapters and the OPA-style endpoint keep their defaults.

Verdict logs the effective values of every enabled adapter at start (`adapter behavior`), with `source.<setting>` saying whether each comes from `platform` configuration or the `default`, and a warning (`platform override widens what this adapter answers`) when a platform value grants access where the default does not. A decision record of an adapter has `adapterBehavior` (`setting`, `value`, `source`) when the decision was a shadow-only policy, INDETERMINATE or ESCALATE, and Studio's runtime view shows the effective platform behavior each instance reports (`X-Verdict-Adapters`), including the result shape of each OPA-style path that sets its own (in path order, as many as fit the 2048-byte header that Studio reads, and the adapters' own behavior is always sent; the start log names every path). When it allows a decision the policy did not say yes to, it logs what the policy said at debug level.
