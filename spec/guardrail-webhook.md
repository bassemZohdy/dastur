# The guardrail webhook

Verdict can answer an agent gateway that asks, before it passes something
on, whether it may: a prompt on its way to a model, an answer on its way
back, a tool call (FR-6.5, ADR-034). There is no one standard for this
call, so the adapter defines a small one that a gateway's webhook or
callback hook can be pointed at. It is a mapping on top of the decision
service (ADR-016).

It is off by default. With `verdict.interfaces.http.adapters.guardrail` on,
the HTTP decision listener also serves `POST /guardrail/v1/check`, and the
two routes of agentgateway's prompt guard (below). With the flag off the
routes do not exist. Authentication, TLS, the size limit and
the request timeout are those of the listener.

## Request

```json
{
  "stage": "tool_call",
  "text": "…",
  "tool": { "name": "send_email", "arguments": { "to": "someone@example.com" } },
  "user": { "id": "u-17" },
  "session": "s-204"
}
```

Only `stage` is required: a string that says where in the exchange the
gateway is. `input`, `output` and `tool_call` are the usual values; any
other string is accepted. Everything else is up to the gateway and the
policy.

Which policy answers:

- `verdict.interfaces.http.guardrail.policies` maps stages to policies
  (`input=prompt-guardrail,tool_call=tool-guardrail`);
- `verdict.interfaces.http.guardrail.policy` answers every other stage.

The input of the policy is the request, unchanged. The policy's
`inputSchema` says what it needs, and a request that does not match it is
an indeterminate decision like any other. A classifier leaf (ADR-032) is
the usual way to judge `text`.

## Answer

```json
{
  "action": "block",
  "reason": "The text contains a private key",
  "obligations": [ { "type": "redact" } ],
  "decision": { "status": "FIRED", "policy": "prompt-guardrail", "version": 4, "mode": "enforce", "outcome": "DENY" }
}
```

| The policy answers | `action` |
|---|---|
| `FIRED` with the `open` decision of its outcome type, or the value `true` | `allow` |
| `FIRED` with any other outcome | `block` |
| `NOT_APPLICABLE`, `INDETERMINATE`, `ESCALATE` | `block` |
| A policy that only has a shadow version | `block` |
| An advisory policy, whatever it says | `allow` |

`reason` and `obligations` are those of the policy. For an advisory policy
they are not at the top: the answer is `"action": "allow"` with

```json
"advice": { "action": "block", "reason": "…", "obligations": [ … ] }
```

which is what the policy would have answered had it been enforcing. A
gateway may log or show it; it must not block on it.

The status is 200 whenever there is an action. A check that cannot be
answered gets an error of the one error model (`error.schema.json`) and a
status that is not 200, never an action: `MALFORMED_REQUEST` (400, no
`stage`, not a JSON object), `POLICY_NOT_FOUND` (404, no policy for the
stage or the policy is not in the bundle), `NO_BUNDLE` (503), `TIMEOUT`
(504). **A gateway must treat everything but a 200 with `"action":
"allow"` as block.**

A caller over the rate limit (`verdict.limits.rate`, ADR-049) gets an HTTP
429 with `RATE_LIMITED` and a `Retry-After` header, never an answer. The
caller's own failure setting then decides, such as `failClosed` for
agentgateway; a setting that fails open lets the request through unchecked.

## agentgateway's prompt guard

agentgateway (run standalone) can call a webhook before a prompt goes to the
model and before an answer goes back (ADR-034, amendment 1). With the
guardrail adapter on, the listener also serves that webhook's contract:

| Route | Stage | The policy's input |
|---|---|---|
| `POST /guardrail/agentgateway/request` | `input` | `{"stage":"input","messages":[...],"text":"..."}` |
| `POST /guardrail/agentgateway/response` | `output` | `{"stage":"output","choices":[...],"text":"..."}` |

`messages` and `choices` are the gateway's `body.messages` and
`body.choices` as it sends them. `text` is the text of every message
joined with a newline: a string content, or the text parts of a list of
parts. A policy written for this contract's own `input` and `output`
stages that reads `text` works on both. The policy is chosen by stage, as
above.

The answer is agentgateway's action:

- **Yes** is a pass: `{"action":{}}`.
- **No** is a reject: `{"action":{"body":"Blocked by policy","status_code":403,"reason":"<the policy's reason>"}}`. The body is what the end user sees, so it never holds the reason. Without a reason from the policy, the reason is `blocked by policy <id>`.
- **An advisory policy** passes. agentgateway's pass carries nothing but a reason, so the advice is only in the decision record.
- **What cannot be answered** is an error in the platform's error model, with a status other than 2xx. This covers a body without `body.messages` (or `body.choices`), no policy for the stage, no bundle, and an evaluation error. The webhook's `failureMode` then decides: use `failClosed`, which is agentgateway's default.

The adapter's behavior settings (`adapters.guardrail` in the policy,
`verdict.interfaces.http.guardrail.behavior` on the platform) turn a
decision into yes or no as for the own contract. Masking is not
supported, and obligations are not passed on.

agentgateway sends the webhook to `/request` and `/response` unless a
`:path` header expression replaces them. It reaches Verdict's key through
an `authorization` header expression. `deploy/agentgateway/config.yaml` is
a working example:

```yaml
guardrails:
  request:
  - webhook:
      target:
        host: verdict.example:8080
      headers:
        ":path": '"/guardrail/agentgateway/request"'
        authorization: '"Bearer <Verdict listener key>"'
      failureMode: failClosed
  response:
  - webhook:
      target:
        host: verdict.example:8080
      headers:
        ":path": '"/guardrail/agentgateway/response"'
        authorization: '"Bearer <Verdict listener key>"'
      failureMode: failClosed
```

A key written in the file is visible to whoever can read it. agentgateway's
`backendTLS` with a client certificate is the alternative, with Verdict's
listener in mTLS mode.

### Streamed answers

agentgateway 1.8.1 does not call the response webhook when the client asks
for a streamed answer (`"stream": true`). The answer goes back unchecked,
and it is the client that sets the flag, so an answer policy alone does
not hold. The request webhook is still called. To keep the answer guard,
make the gateway ask the model for a whole answer:

```yaml
llm:
  models:
  - name: my-model
    overrides:
      stream: false
```

The client then gets one JSON answer where it asked for a stream, and the
answer is checked. `deploy/agentgateway/config.yaml` has the override, and
the test in CI fails without it. A deployment that must stream answers has
no answer guard through this webhook.

## What the mapping loses

- **Everything but allow and block.** A third decision (`STEP_UP`,
  `MODIFY`) is `block`. The outcome is in `decision.outcome`.
- **Obligations are told, not carried out.** A policy can answer "allow,
  and redact the card number" only when the gateway acts on
  `obligations`. Verdict does not change the text.
- **Streams.** A check is one request with one answer. A gateway that
  streams an answer has to check it whole, or in the pieces it chooses.
- **The trace and the bundle hash.** They are in the decision record,
  which the adapter writes like every interface, with `interface:
  guardrail`.
- **A version.** The adapter always asks the active version.

## Decision records hold the request

The record of a check holds its input, which is the prompt, the answer or
the tool arguments. Use `log.redact` in the policy for what must not be
kept, or leave inputs out of the records
(`verdict.decisionLog.includeInput`).

## What is not verified

The own contract (`/guardrail/v1/check`) is tested as an HTTP service. It
has not been connected to a particular gateway product; each needs a hook
that sends this request and reads this answer.

agentgateway's prompt guard is verified behind a real agentgateway, version
1.8.1 pinned by digest, in the CI job `agentgateway`
(`deploy/agentgateway/ci/guardrail-test.sh`): a prompt that passes, a
prompt and an answer rejected with 403 and the generic body, a prompt whose
content is a list of parts, a client that asks for a streamed answer, one
decision record for each check, and a stopped Verdict, which the gateway
answers with 503. Not verified through the gateway: mTLS to Verdict
(`backendTLS`), an advisory policy and the behavior settings (the Go tests
cover them at the route), the gateway on Kubernetes, and other versions.
The webhook carries messages only, so a tool call is not checked.
