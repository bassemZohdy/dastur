# ADR-043: An OPA-compatible data endpoint on Verdict, as an adapter for the read path of the Data API

- Status: Accepted (decided by the owner on 2026-12-22, with one change of the text)
- Date: 2026-12-15
- Decision ID: D39
- Related: ADR-011, ADR-016, ADR-019, ADR-023, ADR-029, ADR-031, ADR-034, FR-6.2, FR-8.14
- Settled by: FEAT-012

## Context

FR-6.2 asks for OPA/Rego as an evaluator, and ADR-031 settled that Verdict reaches an OPA server over HTTP through its Data API, `POST /v1/data/{path}` with `{"input": ...}`. The other direction is open: many services already call OPA for decisions, through OPA's SDKs or through plain HTTP. Those callers would have to change code to move to Verdict. ADR-034 and ADR-029 solved the same problem for Envoy and AuthZEN by adding an adapter: a route on the decision listener that speaks the other system's protocol, mapped onto the decision service.

Forces:

- An OPA client sends a path and an input, and reads a `result`. It does not send a policy id, a version or a mode, and it cannot read a trace or obligations unless the response has a place for them.
- OPA's "undefined" is the document that has no value. An OPA client reads an empty answer as no value and usually treats it as deny. The same is true of NOT_APPLICABLE here, so the two can be mapped without a new meaning.
- OPA's error envelope is `{"code", "message"}` with an HTTP status. It is not the error model of this project (`spec/error-model.yaml`), so the adapter has to translate.
- Rego is what OPA runs. Verdict does not run Rego (ADR-031 kept OPA out of the process), so a client that depends on Rego semantics cannot be served by Verdict. The endpoint can only serve policies written for Verdict.
- A policy id is `^[a-z][a-z0-9]*(-[a-z0-9]+)*$` (`spec/policy.schema.json`). It has no `/` and no `.`, so an OPA path cannot be a policy id as it stands.

## Options considered

**What is served**

1. The whole OPA REST API: the Data API with writes, `/v1/policies`, `/v1/query`, `/v1/compile`, bundles. Verdict would have to become OPA for the callers, and would need writes that break ADR-005 (immutable bundles).
2. **The read path of the Data API for decisions: `POST /v1/data/{path}`, with the result and error shapes of OPA, and nothing else.** Chosen. It is what OPA's SDKs call to decide.
3. Run Rego inside Verdict for these paths. Rejected: it is the engine ADR-031 left out, and it would be a second policy language inside one runtime.

**Path to policy**

1. **The path, with `/` replaced by `-`, is the policy id.** Needs no configuration, but the mapping is not reversible: `a/b-c` and `a-b/c` give the same id. A convention that can collide is not safe for a decision.
2. The namespace of the policy (ADR-024) as the first segment and the id as the last. Ties the path to the Studio model and drops every path whose last segment is not an id.
3. **A configured table from exact paths to policy ids, as the AuthZEN and guardrail adapters do.** Chosen. Each path is named once, and an unnamed path is not served. Two OPA paths can point at one policy, and the table is checked at start.

**Scope.** The policy field `scope` is a description the caller reads (ADR-003). It is not a key, so it is not used for routing.

**Shadow and advisory policies**

1. Answer as the policy's word, as ADR-029 did for AuthZEN. An advisory policy then blocks, which ADR-034 says must not happen through an adapter.
2. Refuse to serve an advisory or shadow policy through this endpoint. The policy could not be tried on live traffic through the interface a client already uses.
3. **Follow ADR-034: an advisory policy answers yes, and what it would have answered goes along as advice. A shadow policy is no.** Chosen.

## Decision

**Flag and routes.** `verdict.interfaces.http.adapters.opa` turns the adapter on. It is off by default, and with the flag off the route does not exist. It is served by the HTTP decision listener, next to `/v1/decide`. Authentication, TLS, the size limit and the request timeout are those of the listener. Starting with the flag on and no table is a configuration error.

**Which policy answers.** `verdict.interfaces.http.opa.policies` maps paths to policy ids, written as the decoded path without the `/v1/data/` prefix (`a/b=policy-b`). A path that is not in the table is answered with 404 and the OPA code `not_found`. The table is read at startup. A policy id that is not in the bundle does not stop the start: a request for its path is answered with 404 `not_found`, because the policy may be published later. A path that names no policy never reaches the engine.

**Request.** `POST /v1/data/{path}` with `Content-Type: application/json` and the body `{"input": <object>}`. The body may have no other members; any other member is a malformed request. The `input` is the input of the policy, unchanged, and is validated against the policy's `inputSchema` like any other request. An absent `input` is an empty object. An `input` that is not a JSON object is a malformed request, because every policy input is an object.

**Result.** The answer is a JSON object with a `result` member, decided as follows.

| The policy answers | HTTP status | Body |
|---|---|---|
| `FIRED` with a boolean outcome type | 200 | `{"result": true}` or `{"result": false}` |
| `FIRED` with any other outcome type | 200 | `{"result": <the outcome value>}` |
| `NOT_APPLICABLE`, including a policy that has only a shadow version and a request that names a shadow version | 200 | `{}` (the document is undefined) |
| `INDETERMINATE` | 500 | error, below |
| `ESCALATE` | 503 | error, below |

Reason and obligations are not in the result. OPA has no place for them, and they stay in the decision record.

For an advisory policy the answer is yes (ADR-034). The result is `true` whatever the policy said. The member `advice` is added at the top level of the body, beside `result`, with the answer the policy would have given: `{"result": true, "advice": {"result": false}}`. For an advisory answer of NOT_APPLICABLE, `advice` is `{}`. An advisory INDETERMINATE is still an error: a check that cannot be evaluated is never yes.

**Errors.** Errors use OPA's envelope, `{"code": ..., "message": ...}`, and the status below. The message is a fixed text. It does not contain the input, the policy's body or the address of the engine.

| Verdict error | HTTP status | OPA code |
|---|---|---|
| `MALFORMED_REQUEST` (also a query parameter that is refused) | 400 | `invalid_argument` |
| `UNAUTHENTICATED` | 401 | `unauthorized` |
| `FORBIDDEN` | 403 | `forbidden` |
| `POLICY_NOT_FOUND`, and a path that is not in the table | 404 | `not_found` |
| `REQUEST_TOO_LARGE` | 413 | `invalid_argument` |
| `INDETERMINATE` | 500 | `internal_error` |
| `NO_BUNDLE`, `TIMEOUT`, `OVERLOADED`, and `ESCALATE` | 503 | `unavailable` |

**Query parameters.**

- `pretty` is served. It indents the body and has no effect on the answer.
- `explain`, `provenance`, `metrics`, `instrument` and `strict-builtin-errors` are refused with 400 `invalid_argument`. Verdict's trace is not OPA's explanation, and returning it under OPA's name would mislead. Metrics are on the operations interface (`/metrics`). Provenance has no equal in Verdict yet: the bundle hash is in the decision record.
- Other query parameters are ignored, as OPA ignores them.

**Methods.** Only `POST` is served. `GET` and the write methods of the Data API (`PUT`, `PATCH`, `DELETE`) answer 405 `METHOD_NOT_ALLOWED`.

**Authentication.** The listener's authentication applies (ADR-019). An OPA client sends its token as `Authorization: Bearer <token>`, which is the form the listener's `jwt` mode checks, so a client that holds a valid token for Verdict needs no other change. The listener has no roles on decision paths, so the table is the only control on which policy a caller can reach through this endpoint.

**Records and metrics.** A decision through this endpoint is recorded with `interface: opa` and counted under that name. The record holds the input, so the same rule as for the guardrail applies: `log.redact` in the policy, or `verdict.decisionLog.includeInput` off.

**Code.** The client side already exists in `evaluators/opa.go`, which sends the same request and reads the same answer. The server side is new and is tested against that client and against OPA's own SDKs.

## Consequences

- A service that uses OPA's SDK for decisions can point at Verdict by changing the base URL, the token and the policy paths, and the policies behind the paths. The answer is OPA's shape for every answer a client can act on.
- A boolean outcome type is what makes an OPA client read a clear answer. A policy with an enum outcome returns the enum string, and the client must be written for it.
- A missing or wrong input is an error (500 `internal_error`), not an undefined document. OPA returns undefined for some of these cases, and a client that reads undefined as deny will now see an error. Clients should treat any non-200 as deny, as ADR-034 asks of gateways.
- ESCALATE is an error, not a value. OPA has no way to say that a decision waits for a person, and a value would read as yes or as no.
- What a client can call is only what the table names. A caller cannot reach a policy by guessing its path.
- The endpoint serves Verdict policies. A path whose answer comes from Rego stays on the OPA server, which Verdict reaches as an evaluator (ADR-031). Rego modules are not in the bundle.

## What it loses

- **Rego is not run.** The endpoint answers with Verdict policies only. Any Rego semantics that a client depends on (partial evaluation, built-in functions of OPA, rule sets with several values) are not there.
- **The Data API's writes.** No `PUT`, `PATCH` or `DELETE` on `/v1/data`. Bundles stay immutable and published from Studio (ADR-005).
- **`/v1/policies`, `/v1/query` and `/v1/compile`.** Not served. Policies are listed and published in Studio.
- **GET with `input` in the query string.** Not served.
- **Explain, provenance and metrics** as described above.
- **Reasons and obligations** are not in the answer.
- **Shadow and advisory semantics beyond ADR-034.** A shadow policy is never visible to the caller, and an advisory answer is `true`. Anyone who wants an advisory policy to block a request must use a policy in mode enforce.

## Open points for the owner

1. Whether a non-boolean outcome should be turned into a boolean for OPA clients, using the open decision of its outcome type as `true`. This record keeps the outcome as it is.
2. Whether ESCALATE should be 503 (as written) or undefined, as NOT_APPLICABLE is.
3. Whether the top-level `advice` member is ignored by OPA's SDKs. The record assumes so and does not test it; the test belongs to the FEAT-012 tasks.
4. Whether a namespace-based path (ADR-024) should replace the table for teams that have many paths.
5. Whether `explain` or `provenance` should get a Verdict form later, and what it would hold.
6. Whether `GET /v1/data/{path}` should be served for clients that send the input in the query string.

## Owner's decisions (2026-12-15)

The owner accepted the record on 2026-12-22 with one change: a path mapped to a policy that is not in the bundle answers 404, as built, where the text called it a configuration error.

- **Result for a non-boolean outcome (point 2):** configurable per path, from Studio and from platform configuration, platform winning (ADR-007, amended 2026-12-15). The default is the outcome value as it is; `true`/`false` is the other value.
- **INDETERMINATE and ESCALATE (point 3):** configurable the same way. The default is an error in OPA's envelope: 500 for INDETERMINATE and 503 for ESCALATE, which matches how OPA, the Envoy OPA plugin and Kubernetes webhooks leave a failure to the caller's fail-open or fail-closed setting. Undefined `{}` and `false` are the other values. The comparison with other platforms was made from memory on 2026-12-15, not re-checked online.
- **Not asked, so the draft stands:** whether OPA's SDK ignores the top-level `advice` member is to be tested with the opa binary in FEAT-012.3 (point 4); the path table stays the only mapping, a namespace-based path is later (point 5); `GET` is not served (point 6); an absent input becomes `{}` and a wrong input is an error (point 8).

## Note of 2026-12-22: the client libraries (FEAT-031.3)

The SDK test that the Context and Consequences sections refer to ("tested against OPA's own SDKs") was not done when the record was written. `e2e/opa_clients_test.go` does it now, against the TypeScript client `@open-policy-agent/opa` 2.0.0 and the Java client `io.github.open-policy-agent:opa` 2.2.0, in both its high-level and low-level APIs. The results are in [opa-compatibility.md](../opa-compatibility.md#client-libraries).

- **Amendment: `explain=notes` is served.** The high-level Java client sends `explain=notes` on every request, so the refusal of explain made it unusable. Dastur now answers `explain=notes` and `explain=off`, and refuses the other values with 400, `fails` included. A defined answer carries `"explanation": []`, which is what OPA 1.23.2 answers for a policy with no `trace()` notes; an undefined answer is `{}`, as OPA's is. The explanation is never Dastur's trace, which stays in the decision record, so the reason for refusing explain still holds. With this amendment a service using the TypeScript client or either Java API can point at Dastur. The high-level Java client reads `{}` as an error, which is the fail-closed reading.
- **The Go SDK does not apply.** `github.com/open-policy-agent/opa/v1/sdk` is an embedded engine that loads bundles and evaluates locally; it is not a client of the Data API.
- **`advice` is ignored** by the TypeScript and Java clients, in both Java APIs. The question of point 4 above is answered for these two libraries. `TestAgainstOPAClient` (CI job `external-engines`) runs the `opa` binary as the client and checks that the `advice` member arrives; it does not show what an OPA SDK does with it.
- **The default path and batch are not served as OPA clients call them.** Both libraries post the default path to `/`; the batch goes to `/v1/batch/data/{path}`, which Dastur answers 404 `NOT_FOUND` in its own envelope. The high-level Java client falls back to one call per input for a batch; the TypeScript client raises an error. Both still fail closed.
