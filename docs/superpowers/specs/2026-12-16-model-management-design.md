# Model management: design

Date: 2026-12-16. Status: draft for the owner's approval. Not an ADR: the decisions below become ADRs (as Proposed) when the work starts.

## Intent

Policies and rules that need an AI model should pick one from a managed list instead of writing an address into a file on each node. The control plane (Studio) keeps the list: for each model its name, kind and the structure of what it takes and gives. The data plane (Verdict) reaches the models. Some models are hosted internally and are reachable only from the data plane, so Studio learns about them through what the data nodes report, and does not call them itself.

The owner's reason: policies need AI models, authors should select a model by name and structure, and the platform must cope with models that only the data plane can reach.

## Goals

- One catalog of models in Studio, shown as Models, with kinds `llm` and `system-one` (fast models that give typed, calibrated answers; the first is Jev by TypeSafe AI). The kinds are open to more.
- A model's declared structure is what a policy author selects from: for a system-one model its typed questions and their allowed answers; for an LLM its input and the structured output it is asked for.
- A policy leaf names a model and the question; thresholds stay in the policy (ADR-032).
- Studio shows which models work where: nodes report the binding and health of each model.
- A stated, safe behavior when a model is unreachable.
- A model change reaches nodes like any policy change, reviewed, signed and rolled back the same way.

## Non-goals

- Studio hosting, training, evaluating or choosing models.
- Prompt management or a prompt library. A leaf's parameters are part of the policy, as today.
- Proxying production decisions through Studio. Decisions never wait for the control plane (ADR-002).
- Pushing configuration to a node by any path other than the bundle (ADR-021).

## Anti-goals (a failure even if it works)

- A decision that differs between two nodes with the same bundle and the same model behavior because of something Studio said about health.
- A credential for a model stored in Studio, in a bundle or in a decision record.
- A model failure that reads as an allow where the policy did not say so.
- Input leaving the network to an external model without the policy author and the namespace having been able to see that it does.

## Constraints that already exist

- ADR-002, ADR-005, ADR-021: Studio does not call nodes; nodes pull and report. Notification is a hint only.
- ADR-007, ADR-030: what changes a decision is in the policy; only where an evaluator is and how to reach it is node configuration.
- ADR-031: evaluators are reached over HTTP from a file on the node; a node without an evaluator that a bundle needs refuses the bundle; changing an address or token needs a restart today.
- ADR-011, ADR-006: a failed leaf is INDETERMINATE and the combinators decide; defaults are explicit.
- ADR-032, ADR-033: classifier thresholds live in the policy; agent leaves are shadow or advisory unless reviewed.
- ADR-022: bundle sequence protects against replay.
- ADR-024: namespace constraints are checked at publish.

## Approaches considered

| Approach | What it is | Trade-off |
|---|---|---|
| A. Thin | A `systemone` evaluator protocol and a models section in the node's evaluators file. No catalog in Studio. | Smallest; no central management, no health view, nothing for Studio to check. |
| **B. Models module (chosen by the owner, 2026-12-16)** | Declarations in Studio, shipped in the signed bundle; bindings on the node; health reported on the poll; publish-time checks; protocols for generic HTTP and Jev. | The full idea; built in stages. |
| C. Node-only registry | Models file plus health reporting, nothing declared in the bundle. | Cheap, but the fallback behavior and thresholds cannot be reviewed, pinned or signed. |

## The design (B)

### Two halves of a model

| Half | Lives | Contains | Travels |
|---|---|---|---|
| Declaration | Studio (Registry), versioned and reviewed like a policy | name, version, kind, locality, typed questions or output structure, default timeout and breaker, `onUnavailable` | in the signed bundle, with its hash in every decision record |
| Binding | the node's configuration | address, credentials, TLS, protocol | never leaves the node; credentials by file or secret reference |

Reason: the same model name can resolve to different endpoints per region or environment, and credentials must not reach Studio. This is ADR-007 applied to models.

### How this relates to the evaluator leaves that exist

A model is a **declared evaluator**, not a new kind of leaf. The leaf stays `{ kind: evaluator, id, evaluator, type, timeout, params?, breaker? }` (ADR-030); its `evaluator` name now can have a declaration in the bundle. The types stay: an `llm` model is used by an `agent` leaf, so ADR-033 (`AGENT_ORDER`, `AGENT_MODE`, reviewed enforcement) applies unchanged; a `system-one` model is used by a `classifier` leaf and its typed questions become the labels of `classify` (ADR-032). The node's evaluators file (ADR-031) is the binding file: it gains reload, and nothing else about it changes. An evaluator without a declaration keeps working and shows in Studio as undeclared, so no existing policy migrates.

Timeout, breaker and `onUnavailable` stay in the policy, on the leaf, as ADR-030 requires: two nodes with the same bundle must behave alike. The declaration holds **defaults** that Studio copies into the leaf when the author adds it (the same way profiles and namespace defaults are copied, not inherited at runtime). "The default is on the model, a leaf may override it" is therefore true when authoring, and the bundle shows the value each leaf actually has.

### Declaration (sketch)

```yaml
name: fraud-signal
version: 3
kind: system-one          # or llm
locality: external        # internal | external: where the input goes
questions:                # for system-one; an llm declares `output` (a schema)
  - id: is-fraud
    type: yes-no          # yes-no | choice | scale
  - id: channel
    type: choice
    options: [web, mobile, branch]
defaults:                      # copied into a leaf when it is added; the leaf's own value wins
  timeout: 800ms
  breaker: { failures: 5, cooldown: 10s }
  onUnavailable: indeterminate # indeterminate | skip | fixed | fallback
```

A classifier leaf for a system-one model names the model as its `evaluator`, picks questions as labels and carries its thresholds as it does now (a yes-no question gives one score; a choice question gives one score per option). `scale` questions are not in stage 1. A leaf that names a question the declaration does not have is invalid where Studio has the declaration. The leaf's `onUnavailable` is part of the leaf.

### When a model is unavailable

"Unavailable" means every way the leaf fails to give an answer today (timeout, error, a bad or out-of-range answer, an open breaker) plus a model that is unbound on the node or declared `disabled`. `skip` makes the leaf NOT_APPLICABLE. `fallback` names one other model, no chain and no cycle.

Owner's decision: the default is on the model, a leaf may override it, and the default is fail closed.

| `onUnavailable` | Result of the leaf | Fits |
|---|---|---|
| `indeterminate` (default) | the leaf is INDETERMINATE; the policy's combinators decide (ADR-011) | security, authorization |
| `skip` | the leaf does not apply | guardrails where no signal means allow |
| `fixed` | a stated outcome and reason | business rules |
| `fallback: <model>` | ask a second model first | redundancy |

The circuit breaker makes a dead model fail fast. A namespace constraint can require a value (for example "the security namespace requires `indeterminate`"). Studio does not analyse which combinator would turn `skip` into an allow: the constraint is on the value, and a namespace that needs the guarantee requires `indeterminate`. Health never changes the result: it is observed, not an input.

### Reaching a model

- The node's binding file lists, per model name, the protocol, address and credential reference.
- **Protocols.** One small adapter interface in Verdict turns a leaf's typed questions into a provider's request and its answer into scores in 0 to 1, so a new provider is one adapter. Stage 1: `http` (Dastur's own evaluator protocol, ADR-031, for any service written to it) and `systemone`. Stage 1b, after stage 1 has run: `openai` (OpenAI-compatible chat completions with structured outputs, for LLMs and for self-hosted servers such as vLLM) and `kserve` (the Open Inference Protocol, `POST /v2/models/<name>/infer`, for classifiers served by KServe, Triton or similar; a binding names the input and output tensors and the label order). A Hugging Face style `[{label, score}]` classifier fits `http` through a small adapter. Which of these are standards: the Open Inference Protocol and the OpenAI API are widely implemented; `systemone` is TypeSafe AI's own API and is a standard only if other providers copy it.
- **`systemone` (Jev), from TypeSafe AI's official documentation (docs.typesafe.ai, read 2026-12-16).** `POST https://api.typesafe.ai/v1/systemone` with `Authorization: Bearer <key>` and `{ model, state, questions }`. `state` is a string or object (images allowed). Each question has an id, a `type` and `instructions`:
  - `noul`: a yes/no probability; the answer is `{ noul: 0..1 }`.
  - `choice` with `criteria` (an option to its description): the answer has the chosen option, `confidence` and `probabilities` per option.
  - `score` with `criteria` (an ordered list of rubric levels): the answer has a `score` (a position on the rubric), `confidence` and `probabilities` per level.
  - `box` (Jev 1.14 only): not in scope.
  The response also names the resolved `model` (for example `jev-1.14.0`) and the token `usage`. Aliases (`jev-latest`) move when a release ships, so a declaration pins a versioned id, and the `model` in each response is what the node compares to the pin: a mismatch is drift. `GET /v1/models` lists the names an account can use and is the light health probe. A `429` is a failure like any other (no retry, ADR-031); `GET /v1/models` is cheap. Context is 64k tokens per request and 32k per question; the body at most 32 MiB. The service is hosted by TypeSafe AI, not self-hostable as far as the documentation says, so a Jev declaration is `locality: external`, and its data-handling terms (not trained on customer data; zero data retention for enterprise customers) belong in the declaration's notes.
  - Mapping to a classifier leaf (ADR-032): a `noul` question is one label whose score is the probability; a `choice` question is one label per option with the probability of that option; a `score` question is one label per level. The `confidence` field is available to the leaf as an extra condition (`minConfidence`, to be settled in the ADR for the leaf).
- The binding file is re-read on SIGHUP or when it changes (the configuration reload that exists). Existing calls finish; new calls use the new binding. This is new: ADR-031 lists reload as open.
- A model that a policy in the bundle uses and that is not bound on a node: that node refuses the bundle (ADR-031), and says why in its report. A declaration that no policy uses does not cause a refusal.
- What is sent: the leaf names the input fields it sends (as a classifier leaf names its `text`); the whole input is never sent by default. The decision log's redaction does not cover this call (ADR-031).
- Pinned version: a declaration pins a version; the node's capabilities for the evaluator (name, type, deterministic, version, which the Go evaluator contract has) are the source of the version it reports.

### Health and what Studio shows

- Verdict records, per model: bound or not, the result of calls (passive, from the breaker and call outcomes), an optional light probe at an interval, the model identity or version the binding reports, and latency.
- The bundle request's headers carry the count of unhealthy models and, when a bundle is refused, the names of the missing models. A small periodic report of the per-model detail goes to a new Studio endpoint with the same credential: the same direction as the poll, a new endpoint. Stage 1 has the refusal names; the detail is stage 2.
- Studio aggregates per model and environment: `healthy`, `degraded`, `unreachable`, `unbound` and `unknown`, with how many nodes say so. A node whose binding reports a different version than the declaration pins is `drifted`.
- Reports are claims by a holder of the bundle key: an operations aid, not security input (ADR-021).

### How a change reaches a node

1. Studio: a declaration change is a draft, a review where required, a publish, a promotion through the environments, a gradual rollout if configured.
2. The node: poll (10 s by default) or the notification, then validation (hash, signature, environment, sequence, every policy compiles, every referenced model bound), then one atomic swap. A failure keeps the last good bundle and is reported.
3. Studio: the node asks again at once and reports the new hash; `behind` shows who has not converged.
4. Bindings are changed on the node, not from Studio.

Turning a model off from Studio is a declaration change (for example `disabled: true`), so it travels by bundle in seconds. Removing the binding on the node is the faster, local second layer.

### Publish-time checks

- Studio compares the models a policy needs with what the environment's nodes last reported. Models unbound or unhealthy on any node: a warning, or a block when configured (a setting of the environment). No report from any node, or reports older than three poll intervals, is a warning and never a block. This turns a node's refusal of a bundle into something seen before publishing.
- A namespace can forbid `locality: external` models, and can require `onUnavailable` values.
- A declaration marked `llm` follows the agent-leaf rules (ADR-033): shadow or advisory unless reviewed.

### Checking a model from Studio (lightweight)

Owner's decision (2026-12-16): the lightest option that works. Studio never opens a channel to a node. A "check now" in Studio sets a flag on the environment; Verdict sees it in the answer to its next poll (no new connection and no way to carry policy, only a request for a read-only probe), runs its light probe for each bound model (for Jev `GET /v1/models`) and reports the result with the next poll, so the answer arrives within about two poll intervals. Nothing about the model's inputs or outputs is sent to Studio.

### Testing a policy from Studio

Studio can test-run a policy with a model leaf only for models it can reach itself (the Studio's own evaluators file, ADR-031). For a model that only a node can reach, the first version uses recorded sample answers stored with the declaration. The probe above checks that a model is reachable; it does not run a test case.

## Stages

0. Before code: the decisions become Proposed ADRs (declaration and binding on top of evaluators; unavailable semantics and locality; health reporting), which the owner accepts.
1. Declarations in the bundle and the registry, created from files (GitOps, ADR-038) and the Studio API and CLI; the evaluators file's reload on the node; `onUnavailable` on the leaf; the `systemone` protocol (against a stand-in server in tests, and a real call once the owner provides a key); the refusal names in the report.
1b. The `openai` and `kserve` protocols. Only Verdict changes: the mirror carries bundles as it does, and the operator, the SDKs and the embedded library are not touched.
2. Health in the node's report, aggregation in Studio, the fleet view column, the publish-time check, namespace constraints.
3. The Studio catalog: the Models page, creating and versioning declarations, review.
4. "Check now" from Studio through the next poll (above).

## Decided by the owner

- Approach B, in stages.
- Model configuration is kept on the control plane and the node gets it from there; node status and health tell which models work.
- The default for an unreachable model is on the model, overridable per leaf, and fail closed.
- Kinds `llm` and `system-one`; Jev (TypeSafe AI) is the first system-one model, and other providers are reached through standard APIs where they exist (OpenAI-compatible, Open Inference Protocol) behind one adapter interface.
- A check of a data-only model is the lightweight kind: a flag carried by the poll answer and a probe on the node (no channel opened by Studio).
- A publish that uses an unbound or unhealthy model is warned by default; an environment may switch to blocking.
- An external model needs a recorded approval before its first use: the declaration carries `externalApproval: { requestedBy, approvedBy, review? }`, two different people, added when a review is approved, and Core refuses a policy that uses an external model without it (the pattern of `agentEnforcement`, ADR-033).

## My calls (not yet confirmed by the owner)

- A model is a declared evaluator on top of the existing leaves (not a new leaf kind); `llm` is used through `agent` leaves and `system-one` through `classifier` leaves; no migration.
- Timeout, breaker and `onUnavailable` stay on the leaf; the declaration only supplies defaults that are copied in when the leaf is added.
- `skip` means NOT_APPLICABLE; "unavailable" covers every leaf failure plus unbound and disabled; no combinator analysis, the namespace constrains the value.
- `fallback` is one level deep, no cycles; `disabled` resolves through `onUnavailable`.
- The bundle hash covers declarations; no separate declaration hash. Decision traces name the model and version a leaf used.
- Only models a policy uses must be bound for a bundle to load.
- The leaf names the fields it sends; the whole input is not sent.
- `scale` questions and an `llm` output schema beyond what `agent` leaves do today are later.
- Blocking or warning at publish is an environment setting; no reports is a warning.

- Declaration in the bundle; binding and credentials on the node only.
- `locality` as a declared field that namespaces can constrain.
- Version pinning and drift reporting.
- The four `onUnavailable` values and their names.
- The summary of health in the existing poll, not a new connection.
- Recorded samples for Studio test runs of data-only models.

## Left to the builder

- Exact schema of declarations and their place in the policy schema and the bundle.
- The wire format of the health summary and its size limits.
- Probe interval and what a light probe asks of each protocol (the Jev one is `GET /v1/models`).
- The details of the `systemone`, `openai` and `kserve` mappings, including how `confidence` and probabilities from a model without them (an OpenAI-compatible LLM gives none unless the server exposes token probabilities, which is not verified) become scores.
- Retention and display of health in Studio.

## Open for the owner

- A TypeSafe AI API key (or a test account), to run the first real Jev call as the acceptance step of stage 1. Until then the `systemone` adapter is tested against a stand-in server written from the official documentation.
- Whether the OpenAI-compatible and Open Inference Protocol adapters (stage 1b) are wanted before the Studio catalog (stage 3). The order above is my proposal.
