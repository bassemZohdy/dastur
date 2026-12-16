# OPA-compatible decision endpoint

Dastur can answer the decision calls of a client written for OPA. A service that asks OPA with `POST /v1/data/{path}` can point at Dastur instead, if its policies are Dastur policies and the client only reads the answer. This page says what that covers, how to turn it on, and what changes for the client. The design is in [ADR-043](adr/043-opa-compatible-endpoint.md).

## What it is and what it is not

It is the read path of OPA's Data API, and only that: one route, `POST /v1/data/{path}`, that decides with a Dastur policy and answers in OPA's shape (`{"result": ...}`, `{}` for no value, OPA's error envelope for a failure).

It is not OPA:

- **Rego is not run.** The path is mapped to a Dastur policy. A Rego module is not in the bundle, and Dastur does not evaluate Rego. A client that depends on Rego semantics (partial evaluation, OPA's built-in functions, rules with several values) cannot be served here. Such a path stays on an OPA server, which Dastur reaches as an evaluator (ADR-031).
- **The Data API's writes are not served.** No `PUT`, `PATCH` or `DELETE` on `/v1/data`. Policies are published from Studio.
- **`/v1/policies`, `/v1/query` and `/v1/compile` are not served.**
- **Explain, provenance and metrics are not served.** The query parameters `explain`, `provenance`, `metrics`, `instrument` and `strict-builtin-errors` are refused with 400.
- **Reasons and obligations are not in the answer.** They stay in the decision record.

The full list is in ADR-043, "What it loses".

## Turn it on

The endpoint is off by default. With the flag off the route does not exist. The settings are in [configuration.md](configuration.md); the names are these:

| Setting | Env variable | Purpose |
| --- | --- | --- |
| `verdict.interfaces.http.adapters.opa` | `DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA` | Turns the endpoint on. It is served on the HTTP decision listener, next to `/v1/decide`. |
| `verdict.interfaces.http.opa.policies` | `DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES` | Paths to policy ids, as `path=policy`, comma-separated. |
| `verdict.interfaces.http.opa.resultShapes` | `DASTUR_VERDICT_INTERFACES_HTTP_OPA_RESULT_SHAPES` | Result shape per path, as `path=shape`. |
| `verdict.interfaces.http.opa.behavior.resultShape` | `DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_RESULT_SHAPE` | Result shape for every path that has no entry above. |
| `verdict.interfaces.http.opa.behavior.onShadowOnly` | `DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_ON_SHADOW_ONLY` | Answer for a policy that has only a shadow version. |
| `verdict.interfaces.http.opa.behavior.onIndeterminate` | `DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_ON_INDETERMINATE` | Answer for INDETERMINATE. |
| `verdict.interfaces.http.opa.behavior.onEscalate` | `DASTUR_VERDICT_INTERFACES_HTTP_OPA_BEHAVIOR_ON_ESCALATE` | Answer for ESCALATE. |

For example:

```
DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA=true
DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=authz/allow=records-access,acct/decision=account-access
DASTUR_VERDICT_INTERFACES_HTTP_OPA_RESULT_SHAPES=authz/allow=boolean
```

The path is written as the client writes it after `/v1/data/`, decoded, with no leading slash. A path that is not in the table is answered with 404 `not_found`. ADR-043 also makes a policy id that is not in the bundle, and the flag on with no table, configuration errors at start; the code does not check either at start (see "Not verified").

## The request

```
POST /v1/data/authz/allow
Authorization: Bearer <token>
Content-Type: application/json

{"input": {"action": "read", "user": "alice", "resource": {"owner": "alice"}}}
```

The body may have only the member `input`. The `input` is the input of the policy, unchanged, and is checked against the policy's `inputSchema`. An absent `input` is an empty object, which a policy with a required field refuses (see the test cases below). An `input` that is not a JSON object is a malformed request.

## The answer

The answer is `{"result": ...}` with status 200 when the policy answers. The examples below are the cases of `verdict/opaapi_test.go`, with a policy whose outcome is a value (`doc/allow`, a boolean) and one whose outcome is an enum string (`acct/decision`, `PERMIT`, `DENY`, `STEP_UP`).

**Allow** (a boolean outcome, true):

```
POST /v1/data/doc/allow
{"input": {"subject": {"type": "user", "id": "alice"}, "resource": {"type": "account", "id": "123", "properties": {"owner": "x"}}, "action": {"name": "read"}}}

200 {"result": true}
```

**Not the open decision** (`resultShape` boolean). A non-boolean outcome that is not the open decision of its type becomes false. In `TestOPAResultShape`, `acct/decision` gives `STEP_UP` for a night-time request, and with `resultShape=boolean` the answer is `{"result": false}`. The test has no case with a boolean outcome of false, so `{"result": false}` for a false boolean is not confirmed by a test.

**Non-boolean outcome** (the outcome as it is, the default):

```
POST /v1/data/acct/decision
{"input": {"subject": {"type": "user", "id": "alice"}, "resource": {"type": "account", "id": "123", "properties": {"owner": "alice"}}, "action": {"name": "can_read"}}}

200 {"result": "PERMIT"}
```

**Undefined** (no value; a client that reads a missing `result` as no value):

```
POST /v1/data/doc/allow   (action "write", no rule applies)

200 {}
```

**Error in OPA's envelope.** An error is `{"code": ..., "message": ...}` with the status in the table below. The message is a fixed text.

```
POST /v1/data/doc/allow   (the subject of the input is empty, so the policy cannot be evaluated)

500 {"code": "internal_error", "message": "..."}
```

```
POST /v1/data/acct/decision   (ESCALATE)

503 {"code": "unavailable", "message": "..."}
```

Other errors:

| Cause | Status | `code` |
| --- | --- | --- |
| Malformed body, a member other than `input`, a non-object `input`, a refused query parameter | 400 | `invalid_argument` |
| No token, or a token that is not valid | 401 | `unauthorized` |
| Token not allowed (`FORBIDDEN`) | 403 | `forbidden` |
| Path not in the table, or the policy is not found | 404 | `not_found` |
| Body larger than the limit | 413 | `invalid_argument` |
| INDETERMINATE | 500 | `internal_error` |
| No bundle, timeout, overloaded, ESCALATE | 503 | `unavailable` |
| Any method other than `POST` | 405 | `METHOD_NOT_ALLOWED` |

Use `?pretty=true` to indent the body. It has no effect on the answer.

## Shape of the result

`resultShape` decides what a non-boolean outcome answers:

- `value` (default): the outcome as it is. A `STEP_UP` outcome is `{"result": "STEP_UP"}`.
- `boolean`: true when the outcome is the open decision of its outcome type, false otherwise. A boolean outcome is always true or false.

Set it for the whole endpoint with `behavior.resultShape`, or per path with `resultShapes`. A path entry wins over the global value (`TestOPAResultShape`).

## Behavior settings

Three settings decide what the endpoint answers for cases where a policy gives no plain answer: `onShadowOnly`, `onIndeterminate` and `onEscalate`. Each is resolved on its own.

**Where the value comes from.** The code resolves the endpoint's settings from the platform configuration, over the default. The `adapters.opa` member of a policy (the bundle layer that [adapter-behavior.md](adapter-behavior.md) describes) is not read by this endpoint (see "Not verified" below).

**Defaults:**

| Setting | Values | Default | What the default answers |
| --- | --- | --- | --- |
| `onShadowOnly` | `allow`, `deny`, `error` | `deny` | `{"result": false}`. A shadow-only policy has no answer yet, and an OPA client reads `true` as a grant. |
| `onIndeterminate` | `error`, `undefined`, `false` | `error` | 500 `internal_error` |
| `onEscalate` | `error`, `undefined`, `false` | `error` | 503 `unavailable` |
| `resultShape` | `value`, `boolean` | `value` | the outcome as it is |

`undefined` answers 200 with `{}`, and `false` answers 200 with `{"result": false}`. `allow` for a shadow-only policy answers `{"result": true}`, and it is an explicit opt-in.

A shadow policy is never visible to the caller beyond this. An advisory policy (ADR-034) always answers `{"result": true}`, with what the policy said beside it as `"advice"`: `{"result": true, "advice": {"result": false}}`. An advisory INDETERMINATE is still an error. Anyone who wants an advisory policy to block must use a policy in mode enforce.

## Migration example

An OPA client that calls OPA directly looks like this:

```
POST http://opa:8181/v1/data/authz/allow
Authorization: Bearer <token>
{"input": {"action": "read", "user": "alice", "resource": {"owner": "alice"}}}

200 {"result": true}
```

The same client after the move changes the base URL and the token, and nothing else in the call:

```
POST http://dastur:8080/v1/data/authz/allow
Authorization: Bearer <token for Dastur>
{"input": {"action": "read", "user": "alice", "resource": {"owner": "alice"}}}

200 {"result": true}
```

The path has to be in the table, so the Dastur side needs `DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=authz/allow=records-access` and `DASTUR_VERDICT_INTERFACES_HTTP_OPA_RESULT_SHAPES=authz/allow=boolean`.

A Rego rule becomes a Dastur policy. Illustration only (this is not in the repo): a Rego module such as

```rego
package authz

default allow := false

allow if {
  input.action == "read"
  input.user == input.resource.owner
}

allow if {
  input.action == "read"
  "auditor" in input.roles
}
```

has the same two rules as the example policy `spec/examples/valid/authorization-records-access.yaml`, which is in the repo:

```yaml
id: records-access
scope: { kind: data-access }
inputSchema:
  type: object
  required: [action, user, resource]
  properties:
    action: { type: string, enum: [read, write, delete] }
    user: { type: string }
    roles: { type: array, items: { type: string } }
    resource:
      type: object
      required: [owner]
      properties:
        owner: { type: string }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - id: owner-can-read
      when: input.action == "read" && input.user == input.resource.owner
      then: { outcome: ALLOW }
    - id: auditor-can-read
      when: input.action == "read" && has(input.roles) && "auditor" in input.roles
      then: { outcome: ALLOW, reason: Auditors may read every record }
default: { outcome: DENY, reason: No rule allows this access }
onIndeterminate: fail-closed
mode: enforce
```

The rules map one to one: `when` is the body of a Rego rule, `outcome` is the value it gives. The Rego default `false` is the policy's `default` outcome. The client's input does not change, and the answer is `{"result": true}` for `ALLOW`, which is the open decision of the outcome type, when the path is set to `boolean`. Without `RESULT_SHAPES=...=boolean` the same request answers `{"result": "ALLOW"}`, and a client that expects a boolean reads that wrongly.

The policy is published from Studio, and the path is mapped in the table. A client that calls `/v1/data/authz/allow` gets the policy's answer, not a Rego evaluation.

## Authentication

The listener's authentication applies (ADR-019). An OPA client sends its token as `Authorization: Bearer <token>`, the form the listener's `jwt` mode checks and the `apiKey` mode accepts (`verdict/opaapi.go`, `verdict/verdict_test.go`). A client that holds a valid token for Dastur does not need another change. The listener has no roles on decision paths, so the path table is the only control on which policy a caller reaches.

## Known differences from OPA

- **No GET.** `GET /v1/data/{path}` answers 405 `METHOD_NOT_ALLOWED`. A client that sends the input in the query string must change to POST.
- **Query parameters.** Only `pretty` changes the output. `explain`, `provenance`, `metrics`, `instrument` and `strict-builtin-errors` are refused with 400, and other parameters are ignored, as OPA ignores them (ADR-043).
- **Undefined versus error.** OPA returns undefined in some cases where Dastur returns an error. A missing or wrong input is an error (500 `internal_error`), not `{}`. INDETERMINATE and ESCALATE are errors by default, and a client that reads undefined as deny will see an error. ADR-043 asks clients to treat any non-200 as deny.
- **Non-boolean outcomes** are strings or numbers unless `resultShape` is `boolean`.
- **`advice`** is an extra top-level member for advisory policies. Whether OPA's SDKs ignore it is not tested (see below).

## Not verified

- **No OPA client conformance run.** The planned test that runs an OPA client against this endpoint (FEAT-012.3, `verdict/opaapi_test.go` and the external-engines job) is not in the repo. The tests in `verdict/opaapi_test.go` use a plain HTTP client. The `opa` binary is used only in `evaluators/evaluators_test.go` (`TestAgainstOPA`), which tests Dastur's OPA evaluator as a client of OPA, not this endpoint. So the claim that an OPA SDK works unchanged is not confirmed.
- **Advisory `advice` and OPA SDKs.** ADR-043 assumes OPA's SDKs ignore the top-level `advice` member. This is not tested.
- **Bundle layer of the behavior settings.** [adapter-behavior.md](adapter-behavior.md) lists `opa` among the bundle's `adapters` members, but `verdict/opaapi.go` resolves the endpoint's settings from platform configuration and the default only, and `verdict/adapters.go` `forPolicy` is not called for this endpoint. Set the behavior in platform configuration until this is resolved.
- **Shadow default.** `docs/configuration.md` and `verdict/opaapi.go` say `deny`. `docs/adapter-behavior.md` says the OPA-style adapter defaults to `allow`. The code and the configuration reference agree, and this guide follows them.
- **Status.** ADR-043 is Proposed until the owner accepts it.
