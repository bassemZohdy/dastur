# OPA-compatible decision endpoint

Dastur can answer the decision calls of a client written for OPA. A service that asks OPA with `POST /v1/data/{path}` can point at Dastur instead, if its policies are Dastur policies and the client only reads the answer. This page says what that covers, how to turn it on, and what changes for the client. The design is in [ADR-043](adr/043-opa-compatible-endpoint.md).

## What it is and what it is not

It is the read path of OPA's Data API, and only that: one route, `POST /v1/data/{path}`, that decides with a Dastur policy and answers in OPA's shape (`{"result": ...}`, `{}` for no value, OPA's error envelope for a failure).

It is not OPA:

- **Rego is not run.** The path is mapped to a Dastur policy. A Rego module is not in the bundle, and Dastur does not evaluate Rego. A client that depends on Rego semantics (partial evaluation, OPA's built-in functions, rules with several values) cannot be served here. Such a path stays on an OPA server, which Dastur reaches as an evaluator (ADR-031).
- **The Data API's writes are not served.** No `PUT`, `PATCH` or `DELETE` on `/v1/data`. Policies are published from Studio.
- **`/v1/policies`, `/v1/query` and `/v1/compile` are not served.**
- **Explain, provenance and metrics are not served.** Only `explain=notes` and `explain=off` are accepted, and `explain=notes` gets an empty explanation (see Known differences). `explain=fails`, `full`, `debug` and other values are refused with 400, and so are `provenance`, `metrics`, `instrument` and `strict-builtin-errors` unless the value is `false`.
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

The path is written as the client writes it after `/v1/data/`, decoded, with no leading slash. A path that is not in the table is answered with 404 `not_found`. The flag on with no table stops the start with a message. A policy id that is not in the bundle does not (ADR-043): bundles change while Verdict runs, so such a path is answered with 404 until the policy is published.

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

**Where the value comes from.** Platform configuration, over the `adapters.opa` member of the policy that answered (the bundle layer that [adapter-behavior.md](adapter-behavior.md) describes), over the default.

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

A Rego rule becomes a Dastur policy. For simple boolean rules, `dastur import --from rego` writes the draft ([import-export.md](import-export.md#importing-from-rego)); anything else is rewritten by hand, as here. Illustration only (this is not in the repo): a Rego module such as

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
- **Query parameters.** `pretty` changes the output. `explain=notes` (and `off`) is served: a defined answer carries `"explanation": []`, which is what OPA 1.23.2 gives for a policy with no `trace()` notes, and an undefined answer is `{}`, as in OPA. The explanation is never Dastur's trace, which stays in the decision record. With `pretty=true` OPA writes `"explanation": [""]`; Dastur writes `[]`. `explain=fails` is answered by OPA with an empty explanation too, and is refused here. `full` and `debug` are refused with 400, and so are `provenance`, `metrics`, `instrument` and `strict-builtin-errors` unless `false`. Other parameters are ignored, as OPA ignores them (ADR-043).
- **Undefined versus error.** OPA returns undefined in some cases where Dastur returns an error. A missing or wrong input is an error (500 `internal_error`), not `{}`. INDETERMINATE and ESCALATE are errors by default, and a client that reads undefined as deny will see an error. ADR-043 asks clients to treat any non-200 as deny.
- **Non-boolean outcomes** are strings or numbers unless `resultShape` is `boolean`.
- **`advice`** is an extra top-level member for advisory policies. The TypeScript and Java client libraries ignore it: the answer is read as `result` alone (see [Client libraries](#client-libraries)).

## Client libraries

`e2e/opa_clients_test.go` (`TestOPAClients`) runs the client libraries that the Open Policy Agent project publishes for the REST API against a Dastur started in the test, with the OPA adapter on and the policies of the table. It is opt-in: `DASTUR_TEST_OPA_CLIENTS=1` runs it, and then a missing toolchain fails it. Run on 2026-12-22.

| Library | Version | Where it is published |
| --- | --- | --- |
| TypeScript, `@open-policy-agent/opa` | 2.0.0 (npm, pinned in `e2e/opa-clients/typescript/package-lock.json`) | repository `open-policy-agent/opa-typescript`; npm maintainers are Styra staff |
| Java, `io.github.open-policy-agent:opa` | 2.2.0 (Maven Central, pinned in `e2e/opa-clients/java/pom.xml`) | repository `open-policy-agent/opa-java`; the Styra-supported Java SDK |

The Java client is named `com.styra:opa` on the OPA ecosystem page. That artifact is not on Maven Central; the one above is, and its repository is the OPA one.

The OPA Go `sdk` package (`github.com/open-policy-agent/opa/v1/sdk`) is not a client of the Data API: it is an embedded engine that loads bundles and evaluates locally. It does not apply here, and no test uses it.

The Java library has two APIs, and both were run: the high-level `OPAClient` and the low-level `OpaApiClient`. Each row is what the library gave for the call; "error" means the library raised an error.

| Call | TypeScript `OPAClient` | Java `OPAClient` (high-level) | Java `OpaApiClient` (low-level) |
| --- | --- | --- | --- |
| Boolean true, false | `true`, `false` | `true`, `false` | `true`, `false` |
| String, object | `"PERMIT"`, object | `"PERMIT"`, object | `"PERMIT"`, object |
| No rule applies (`{}`) | undefined | error: "OPA did not reply with a result" (200) | undefined |
| Advisory policy with `advice` | `true`, `advice` ignored | `true`, `advice` ignored | `true`, `advice` ignored |
| Shadow-only policy | `false` | `false` | `false` |
| INDETERMINATE | error, 500 `internal_error` | error, 500 | error, 500 |
| ESCALATE | error, 503 | error, 503 | error, 503 |
| Unknown path | error, 404 | error, 404 | error, 404 |
| Bearer token refused, none sent | error, 401 | error, 401 | error, 401 |
| Default path (`POST /`, no path) | error, 404 `NOT_FOUND` | error, 404 `NOT_FOUND` | error, 404 `NOT_FOUND` |
| Batch (`POST /v1/batch/data/{path}`) | error, 404 `NOT_FOUND` | value `{"one": true}`: one call per input to `/v1/data/{path}` | error, 404 `NOT_FOUND` |
| `GET /v1/data/{path}` | error, 405 `METHOD_NOT_ALLOWED` | error, 405 (low-level call) | error, 405 |

Every call that reaches Dastur is one of these, with no other request. The TypeScript client sends no `explain`. The high-level Java client sends `explain=notes`, and `provenance`, `metrics`, `instrument` and `strict-builtin-errors` set to `false`, on every call; Dastur accepts all of them (see [Known differences](#known-differences-from-opa)).

What the table shows that is the library's own behavior, not Dastur's:

- **`{}` in the high-level Java client.** It raises "OPA did not reply with a result". OPA's own `{}` gets the same error from this client, so a service reads no value as a failure, which is the fail-closed reading.
- **Batch in the high-level Java client.** When the batch path answers 404 it falls back to one call per input, and each call is answered. The TypeScript client does not fall back by default.
- **The default path.** Both libraries post to `/`, not `/v1/data`. Dastur answers 404 with its own envelope, `{"error":{"code":"NOT_FOUND"}}`, which the libraries do not parse as OPA's error (they raise a validation or deserialisation error). It is still an error, so the call denies.

What a caller has to do:

1. Pin the library version, the base URL and the token. The path table must hold every path the client calls.
2. Use the path form, `/v1/data/{path}`. Treat any error as deny; do not use the default path or batch.
3. With the high-level Java client, read `{}` as no value, which this client reports as an error.

How to run it: `DASTUR_TEST_OPA_CLIENTS=1 go test -count=1 ./e2e/ -run TestOPAClients` needs Node 22 with npm, a JDK 17 with `javac` and Maven 3.8. In the Linux build container it took about 8 seconds with the dependencies cached. Nothing in `.github/workflows` runs it.

## Not verified

- **The real `opa` client.** `verdict/opaapi_conformance_test.go` runs the `opa` binary as a client (it calls the endpoint with `http.send` from `opa eval`, since OPA has no client for a remote Data API); the CI job `external-engines` runs it with OPA 1.23.2 (`TestAgainstOPAClient`) and it passes.
- **C#.** The OPA C# SDK (`open-policy-agent/opa-csharp`) was not run: no .NET toolchain was available in the build container.
