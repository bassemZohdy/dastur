# ADR-034: Envoy ext_authz and a guardrail webhook as adapters, and advice never blocks through an adapter

- Status: Accepted (2026-12-13 by the owner; written 2026-12-11 under FEAT-007.5)
- Date: 2026-12-13
- Decision ID: D30
- Related: ADR-006, ADR-016, ADR-029, ADR-032, FR-6.5, FR-8.14, FR-2.7
- Settled by: FEAT-007.5

## Context

FR-6.5 and FR-8.14 ask for two more ways to reach a policy without code written for Policy Manager: Envoy's external authorization, and a webhook an agent gateway calls before it passes on a prompt, an answer or a tool call. ADR-016 fixed that such adapters are mappings on the decision service, each behind its own flag and off by default. ADR-029 made the first one (AuthZEN).

Forces:

- An adapter's caller enforces what it is told. It cannot read mode, status or obligations unless its protocol has a place for them.
- ext_authz is a defined protocol. The guardrail call is not: gateway products each have their own hook.
- ADR-029 left open what an adapter does with an advisory policy and answered with the policy's word, so mapping an advisory policy enforced it.

## Options considered

**ext_authz: which policy answers**

1. One policy for the listener. A proxy with several routes needs several listeners.
2. A policy chosen from the path or host by configuration in Verdict. A second routing table next to Envoy's.
3. **The route names the policy in a context extension, with one configured default.** Chosen. Routing stays in Envoy.

**ext_authz: dependency**

1. Generate the service from a copy of Envoy's protocol files. Several dozen files to copy and keep.
2. **Depend on `github.com/envoyproxy/go-control-plane/envoy`.** Chosen. It is the published Go form of the protocol. It brings newer versions of gRPC and protobuf.

**Guardrail: shape**

1. Implement one gateway product's hook. Ties the adapter to a product that cannot be run here.
2. **A small contract of our own: `stage` plus whatever the gateway sends, answered with `allow` or `block`.** Chosen. Each gateway needs a hook of a few lines.

**Advisory policies through an adapter**

1. Answer with the policy's word (ADR-029 as written). An advisory policy then blocks, which is what advisory mode exists to avoid.
2. Refuse to map an advisory policy. A policy could not be tried on real traffic through the interface it is written for.
3. **Answer yes, and pass the policy's word along as advice where the protocol has a place.** Chosen, for all three adapters.

## Decision

- `verdict.interfaces.grpc.adapters.extAuthz` serves `envoy.service.auth.v3.Authorization/Check` on the gRPC decision listener. The policy is the context extension `policy`, otherwise `interfaces.grpc.extAuthz.policy`. The input is `request`, `source`, `destination` and `context` as Envoy sends them. The answer is OK or denied, with the decision in dynamic metadata under `dastur` (`spec/ext-authz.md`).
- `verdict.interfaces.http.adapters.guardrail` serves `POST /guardrail/v1/check` on the HTTP decision listener. The policy is chosen by `stage` (`interfaces.http.guardrail.policies`, `.policy`), the input is the request, and the answer is `action: allow` or `block` with the reason and the obligations (`spec/guardrail-webhook.md`). Starting with the flag on and no policy is a configuration error.
- One rule for every adapter: yes is `FIRED` with the open decision of the outcome type or the value `true`; everything else is no, including no answer, an escalation and a policy that has only a shadow version. A check that cannot be evaluated is never yes.
- An advisory policy answers yes through every adapter. What it would have answered is passed along: `context.advice` in AuthZEN, `advice` in the dynamic metadata of ext_authz, `advice` in the guardrail answer. This changes the AuthZEN adapter of ADR-029, where the boolean was the advice.
- Decisions are counted and logged under the interface names `ext_authz` and `guardrail`.
- With this the last option reserved for a later phase is available; the mechanism that refuses reserved options stays for future ones.

## Consequences

- An Envoy route or an agent gateway can use a policy with configuration only.
- A third decision, obligations in ext_authz, header changes, streamed text and the trace do not reach the caller. Each contract lists what is lost.
- An advisory policy can be tried through an adapter without blocking anyone. Someone who relied on the AuthZEN adapter to enforce an advisory policy now gets `true`; the policy must be in mode enforce to bind.
- The records of these interfaces hold request headers, prompts and tool arguments. Policies used through them should set `log.redact`.
- The module now depends on Envoy's Go protocol package, and gRPC, protobuf and the `golang.org/x` modules moved to newer versions with it.
- The ext_authz adapter was tested with a client built from the protocol, not behind a running Envoy. The guardrail webhook was not connected to a gateway product.

## Open points for the owner

1. Whether ext_authz should be able to add headers to the request from obligations (for example the subject it resolved).
2. Whether the guardrail contract should follow a specific gateway's hook once one is chosen.
3. Whether to run both behind real counterparts in CI.
4. Whether the HTTP form of ext_authz is wanted.

## Owner's decisions (2026-12-13)

The record was accepted on 2026-12-13. Its open points were settled as follows.

- Every open point is left for later: none is planned now.

## Amendment 1 (2026-12-19): open point 2, the agentgateway prompt guard

Status: Accepted by the owner on 2026-12-19, with two changes that the text below already includes: the routes sit under `/guardrail/agentgateway/`, and a reject's body is generic. Written under FEAT-009.3.

### Context

The owner chose a gateway on 2026-12-19: agentgateway, run standalone. Its prompt guard can call a webhook, and the owner asked for that webhook to be a second mapping of the guardrail adapter. The contract below was read from agentgateway's source at tag v1.8.1 (`crates/agentgateway/src/llm/policy/webhook.rs`) and its configuration reference.

- Before a prompt goes to the model, the gateway sends `POST /request` with `{"body":{"messages":[{"role","content"}]}}`.
- Before an answer goes back, it sends `POST /response` with `{"body":{"choices":[{"message":{"role","content"}}]}}`.
- The path is `/request` or `/response` at the root of the webhook's target. A CEL expression for the `:path` header can replace it.
- The answer is `{"action": ...}`, and the action takes one of three shapes:
  - Pass: `{}` or `{"reason"}`, and nothing else is allowed.
  - Reject: `{"body", "status_code", "reason"?}`. The gateway returns `body` with that status.
  - Mask: replaces the messages or choices.
- An answer with a status other than 2xx is an error, and the webhook's `failureMode` applies. The default is `failClosed`; the other value is `failOpen`.
- `action: audit` on the gateway side only records the webhook's answer and does not enforce it.

### Decision

Open point 2 is answered: the own contract (`/guardrail/v1/check`) stays, and agentgateway's hook is mapped next to it. Nothing else in this record changes.

- **Switch.** No new switch. When `verdict.interfaces.http.adapters.guardrail` is on, the HTTP decision listener also serves `POST /guardrail/agentgateway/request` and `POST /guardrail/agentgateway/response`. The gateway's webhook sets these paths with a `:path` header expression. Bare `/request` and `/response` would be too generic for a listener that serves other routes.
- **Policy.** `.../request` is stage `input` and `.../response` is stage `output`. The policy comes from the same `guardrail.policies` and `guardrail.policy` settings as the own contract.
- **Input.** The policy's input is the hook's body plus the stage:
  - For `.../request`: `{"stage":"input","messages":[...]}`.
  - For `.../response`: `{"stage":"output","choices":[...]}`.
  - Both also get `text`, the message contents joined with a newline, so a rule or a classifier leaf can read one string. A content that is not a plain string (a list of parts) contributes its `text` parts.
  - A policy written for the own contract's input `output` stage must read `choices` or `text`.
- **Answer.**
  - The decision is mapped with the adapter's existing behavior (`adapters.guardrail` in the policy, `interfaces.http.guardrail.behavior` on the platform, default YesNo).
  - Yes is a pass: `{"action":{}}`.
  - No is a reject: `{"action":{"body":"Blocked by policy","status_code":403,"reason":<reason>}}`. The body reaches the end user, so it is always that generic text. `<reason>` is the policy's reason, for the gateway's logs. If the policy gave none, it is `blocked by policy <id>`.
  - A behavior that answers with an error gives an error, as below.
- **Advisory policies.** An advisory policy always passes, as the rest of this record decides. The pass shape allows only `reason`, so the advice is not passed on: it is in the decision record only.
- **Masking.** None. Obligations are not passed on.
- **Errors.** A request that cannot be answered gets a non-2xx answer in the platform's error model. This covers a body that is not the hook's shape, no policy for the stage, no bundle, and an evaluation error. The gateway's `failureMode` then decides, and `spec/guardrail-webhook.md` will recommend `failClosed`.
- **Records and metrics.** These carry the interface name `guardrail`, so one adapter keeps one name. The record's input says which hook it was: `stage` with `messages` or `choices`.
- **Authentication.** The listener's own authentication applies. With an API key, the gateway sets `Authorization` through a `headers` expression on the webhook. With mTLS, it uses `backendTLS`.
- **Contract.** `spec/guardrail-webhook.md` gains a section for this mapping, and the agentgateway configuration used in CI goes under `deploy/agentgateway/`.

### Consequences

- An agentgateway route can be guarded by a Dastur policy without code between them.
- The listener answers two more paths when the guardrail adapter is on.
- An advisory policy's advice does not reach agentgateway. A block from an advisory policy is passed as a pass, without the reason.
- The end user never sees a policy's reason through agentgateway.
- Masking and the gateway's streamed answers are not covered. Whether agentgateway calls the webhook on a streamed answer is not verified, so a streamed answer may not be checked.
- CI gains a job that runs agentgateway in front of a stub OpenAI-compatible upstream, with Studio and Verdict, and checks four things:
  - a prompt that passes;
  - a prompt rejected with 403 and the reason;
  - an answer rejected on the way back;
  - that the prompt is blocked when Verdict is down (`failClosed`).
- The image is `cr.agentgateway.dev/agentgateway`, pinned by version and digest. That registry is not reachable from the development container, only from GitHub's runners. To test locally first, `cr.agentgateway.dev` must be allowed for this environment.

### Verified on 2026-12-20

The test ran against agentgateway 1.8.1 on a machine that reaches the registry, and the CI job `agentgateway` now runs it. The mapping needed no change: the paths, the `:path` and `authorization` header expressions, the pass and the reject are as written above. With Verdict stopped the gateway answers 503.

One consequence above is now a fact. agentgateway 1.8.1 does not call the response webhook for a streamed answer, and the client sets `"stream": true`. An answer policy is therefore skipped by any client that asks for a stream. The example configuration sets `overrides: {stream: false}` on the model, which makes the gateway ask for a whole answer and check it; the client gets one JSON answer. The test fails without the override. `spec/guardrail-webhook.md` says so under "Streamed answers". Whether to accept that loss of streaming, or to leave answers unchecked where streaming is needed, is a choice for each deployment.

## Corrected on 2026-12-23: ext_authz checks that Verdict refuses

The decision is unchanged: a check that cannot be evaluated is never yes. The code did not keep it in two cases. With credentials that Verdict refuses, and with a check that ran out of time, the ext_authz adapter answered with a gRPC error. Envoy counts that as a failure of the service, and a run with Envoy 1.33.14 and `failure_mode_allow: true` let a request through that the policy denies. Both are now denied responses of status 503 (FEAT-036), as the refusal of the rate limit already was (ADR-049).

One case is left and cannot be closed in Verdict: the gRPC library refuses a check larger than `verdict.interfaces.grpc.maxRequestBytes` before the adapter sees it. `spec/ext-authz.md` says how to set Envoy's body limit so that no client can reach it.

Added on 2026-12-25 (FEAT-041): a second case is left. With `auth.mode: mtls` a client certificate is refused in the TLS handshake, so Envoy gets no answer, and with `failure_mode_allow: true` it lets the request through. A run with Envoy 1.40.2 showed it. The refusal belongs in the handshake, so this is documented and not changed.
