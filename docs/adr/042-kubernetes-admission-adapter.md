# ADR-042: A Kubernetes admission webhook as an adapter: one policy per resource with a default, advice as warnings, and failure left to the webhook's failurePolicy

- Status: Accepted (decided by the owner on 2026-12-22)
- Date: 2026-12-15
- Decision ID: D38
- Related: ADR-006, ADR-011, ADR-016, ADR-023, ADR-034, ADR-039
- Settled by: FEAT-011

## Context

A Kubernetes admission webhook is asked to admit or refuse an object before the API server stores it. A Verdict policy can already say what is allowed ("no privileged containers", "images from the approved registry only"), but only through a caller written for it. ADR-039 left admission out: an invalid policy is accepted by `kubectl apply` and refused later in the status, and the owner's open point was whether a webhook that validates with Core is wanted. FEAT-011 asks for it.

The API server is the caller, and it differs from the other adapters in three ways:

- It sends an AdmissionReview v1 and reads only `allowed`, `status` and `warnings`. Obligations and traces have no place in that answer.
- It does not decide what a failed call means. The webhook's `failurePolicy` does, and that setting lives in the cluster, not in Verdict.
- It sends no credentials. The webhook configuration gives a service or URL, a CA bundle and a timeout. It cannot give a bearer token or a client certificate.

Forces:

- Admission is on the write path. A webhook that is down or slow holds up every matched write, so the failure setting matters more here than for ext_authz.
- ADR-034 fixed that an adapter says yes only when the policy's answer is yes, and that advice never blocks.
- ADR-016 requires every adapter to sit behind an interface flag that is off by default.

## Options considered

**Which policy answers**

1. One policy for the webhook. Resources with different rules need several webhooks, each with its own configuration in the cluster.
2. **One configured default, and a per-resource choice in Verdict's configuration.** Chosen. It is the pattern of the guardrail's stage mapping in ADR-034. The resource-to-policy table lives with Verdict, not in the webhook rules.
3. The policy named by a label or annotation on the object. The author of the object would pick the policy, and could pick a lenient one. An admission check must not be chosen by the thing it checks.

**Shape**

1. A `ValidatingAdmissionPolicy` generated from the Verdict policy. It works only for rules that CEL can state. It cannot carry outcome types, references between policies or evaluator leaves (ADR-030 to ADR-032).
2. **A webhook that calls Verdict, served as an adapter.** Chosen. The policy runs where it is kept, with its decision records and its traces.
3. A third-party policy engine inside the cluster. It would be a second policy language next to Verdict's.

**The AdmissionReview types**

1. Import `k8s.io/api/admission/v1`. It brings the Kubernetes API module and its dependency tree.
2. **A small struct of our own, with the fields used: `request`, `response`, `uid`, `allowed`, `status`, `warnings`.** Chosen. The wire shape is small and fixed, and the same reason as the guardrail contract applies: each caller needs only a few lines to match it.

**What Verdict answers when it cannot give a decision**

1. Answer allow. A policy that cannot be evaluated then admits every write it is asked about. This goes against ADR-011 and ADR-034.
2. Answer HTTP 200 with `allowed: false`. Then `failurePolicy: Ignore` only covers an unreachable Verdict. A policy that fails on its input still blocks, whatever the cluster owner chose, so the setting no longer decides the outcome.
3. **Answer with an error status, so the webhook's `failurePolicy` decides in every case where there is no decision.** Chosen. A deny that a policy gives is still a deny under either setting. The failure setting then means one thing: what the cluster does when Verdict gives no answer.

**Advisory and shadow policies**

1. Answer with the policy's word, as ADR-029 did. An advisory policy then blocks writes, which is what advisory mode exists to avoid. ADR-034 rejected this.
2. **An advisory policy answers allowed, and its would-be answer goes into `warnings`.** Chosen, as in ADR-034. A shadow version never answers at all (ADR-023).

## Decision

- `verdict.interfaces.http.adapters.admission` serves `POST /admission/v1/review` on the HTTP decision listener. It is off by default, and with the flag off the route does not exist. Starting with the flag on and no default policy is a configuration error, as for the guardrail.
- Which policy answers: `verdict.interfaces.http.admission.policy` answers every resource. `verdict.interfaces.http.admission.policies` maps resources to policies. A resource is named the way `kubectl` names it: `pods` for the core group, `deployments.apps` for a named group. For example `policies: deployments.apps=deploy-guard,pods=pod-guard`. The key has no version, because one policy answers the same object in every version. A subresource (`pods/exec`) uses the policy of its resource, and the subresource is in the input.
- The input is the AdmissionReview `request` with `uid` removed. The adapter keeps `uid` and writes it back in the response. The fields are those of the AdmissionRequest: `resource`, `subResource`, `requestKind`, `name`, `namespace`, `operation`, `userInfo`, `object`, `oldObject`, `dryRun`, `options`. The policy's `inputSchema` says what it uses. `object` is absent on DELETE and `oldObject` on CREATE, so a policy that requires one of them must be bound to the operations that send it in the webhook's rules.
- The answer:

| The policy answers | AdmissionReview `response` |
|---|---|
| `FIRED` with the `open` decision of its outcome type, or the value `true` | `allowed: true` |
| `FIRED` with any other outcome | `allowed: false`, `status: { code: 403, message: <reason> }` |
| `NOT_APPLICABLE` | `allowed: false`, `status: { code: 403, message: "No rule of the policy applies" }` |
| An advisory policy, whatever it says | `allowed: true`, `warnings: ["advice: <its reason>"]` |
| A policy that only has a shadow version | `allowed: false`, as ADR-034 says for every adapter (see open point 2) |
| `INDETERMINATE`, `ESCALATE`, or no answer from the decision service | Not an AdmissionReview. An HTTP error, and the API server applies `failurePolicy` |

- The HTTP errors are those of the one error model (`error.schema.json`): `MALFORMED_REQUEST` (400), `POLICY_NOT_FOUND` (404, no policy for the resource, and no default), `INDETERMINATE` and `ESCALATE` (500), `NO_BUNDLE` (503), `TIMEOUT` (504). Verdict being unreachable is the same to the API server: a failed call.
- The response is `apiVersion: admission.k8s.io/v1`, `kind: AdmissionReview`, with the `response` block. Only v1 is served. The webhook configuration must set `admissionReviewVersions: ["v1"]`, and a request in any other version is a 400.
- Dry-run requests get the same answer. Their decision records carry `dryRun: true`.
- The adapter returns no patch and never sets `patchType`. Mutating webhooks are out of scope.
- TLS: the flag needs the listener's TLS. The certificate must name the service (`<service>.<namespace>.svc`), and the CA bundle in the webhook configuration must be the CA that signed it. The API server sends no client certificate for this call.
- Decisions are counted and logged under the interface name `admission`.

## Consequences

- A cluster can enforce a Verdict policy with a webhook configuration and Verdict's configuration only. No code runs in the cluster.
- The webhook is on the write path. With `failurePolicy: Fail`, a Verdict outage refuses every write the webhook matches. The webhook rules must exclude Verdict's own namespace and `kube-system`, or the cluster cannot restart Verdict once it is down.
- A policy change is a publish in Studio, and the adapter asks the active version, as the guardrail does. Only the flags are read at startup (ADR-016).
- The records hold the `object`, and for a Secret that is its data. The policy should set `log.redact` on what must not be kept, or the interface should leave inputs out of its records (`verdict.decisionLog.includeInput`).
- Third outcomes do not reach the caller. A `STEP_UP` or `MODIFY` decision is a deny. The outcome itself is in the record, and the status message carries only the policy's reason.
- Obligations are not sent. A policy that says "allow, and remove the secret" cannot be carried out through this adapter, because the adapter does not change objects.
- The object size limit of the listener must be at least the size of the largest object the API server sends, which is about 1.5 MiB with the default etcd limit.
- The webhook timeout (`timeoutSeconds`, 10 seconds by default, at most 30) must be longer than Verdict's own request timeout, so that Verdict's `TIMEOUT` is what the API server sees.
- The adapter is not built yet. Its tests would use recorded AdmissionReview JSON. Nothing is yet run against a cluster.

## Open points for the owner

1. Whether `INDETERMINATE` and `ESCALATE` return an error that `failurePolicy` decides (this record's choice), or an answer of deny as ADR-034 has for the guardrail. Under the second, `failurePolicy` only covers an unreachable Verdict.
2. What a policy that only has a shadow version does on this adapter. ADR-034 says it is a no, which denies writes. The FEAT-011 brief says shadow policies never block. Both cannot hold, and this record follows ADR-034 until the owner says otherwise.
3. How the API server's anonymous call is authenticated. The listener's authentication cannot require a token, since the API server sends none. The options are a separate listener for this path, an exemption for this path on the shared listener, or a client certificate configured on the API server's admission configuration. This blocks building the adapter.
4. Whether a subresource (`pods/status`) can have a policy of its own, or always uses the resource's policy.
5. Whether a certificate can be reloaded without a restart. ADR-016 reads flags at startup, and this record says nothing about certificate rotation.
6. Whether dry-run requests write decision records, since they change no object.
7. Whether a mutating webhook is wanted later, which would need a patch contract of its own.

## Owner's decisions (2026-12-15)

Answers to the open points that blocked the build. The owner accepted the record as written on 2026-12-22.

- **Authentication of the API server's call (point 3):** chosen by configuration, not fixed. The admission endpoint supports mTLS (the API server presents a client certificate through its AdmissionConfiguration kubeConfigFile; this is the recommended default), a bearer token, JWT, and no authentication, which Verdict refuses on a non-loopback address unless the acknowledgment of ADR-041 is set. The mode is platform configuration only: a credential setting is not stored in Studio.
- **Shadow-only policy (point 2):** the default is to allow and log the answer it would have given. It is configurable in Studio (per policy or namespace) and in platform configuration, platform winning (ADR-007, amended 2026-12-15).
- **INDETERMINATE and ESCALATE (point 1):** the default is an HTTP error, so the webhook's `failurePolicy` decides; configurable the same way, with a deny or an allow with a warning as the other values.
- **Not asked, so the draft stands and the owner may change it:** subresources use the resource's policy unless a `resource/subresource` key is configured (point 4); certificates are reloaded on file change as the listener's TLS already allows, or at restart (point 5); dry-run requests are evaluated and logged with `dryRun: true` (point 6); a mutating webhook is out of scope (point 7).

## Note, 2026-12-22: certificate reload (point 5, FEAT-031.1)

Point 5 is answered by the listeners, not by this record: the HTTP, gRPC and operations listeners of Verdict, Studio's API, the mirror and the operator's health port reload their certificate and key from the files, at most once a second and without a restart. A pair that does not load (half written, mismatched, unreadable) keeps the certificate in use, is logged once per problem, and is tried again when the files change. A renewal is logged with its new expiry, never with key material. The client CA of mutual TLS is read at start, so changing it is a restart.

The admission endpoint needs TLS on the HTTP listener, which the API server requires. Verdict warns at start when the adapter is on and the listener has no TLS, since the warning is the only check: a plain listener behind a TLS-terminating proxy is a valid setup.
