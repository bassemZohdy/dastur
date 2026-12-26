# Models

A model is an evaluator that Studio knows by name and describes. Policies still reach it through an evaluator leaf (ADR-030, ADR-031); what is added is a declaration that travels in the bundle, a stated behavior when the model does not answer, and a check that the node binds what the bundle needs. The decisions are ADR-046 and ADR-047; the design is `docs/superpowers/specs/2026-12-16-model-management-design.md`.

Two things are kept apart on purpose:

- The declaration says what the model is. It is in Studio, in the signed bundle, and holds no address and no credential.
- The binding says where it is and how to call it. It is in the evaluators file of each Verdict node, with the credential read from the node's environment or a file.

## 1. The declaration

A declaration (`spec/models.md`, `spec/model.schema.json`) has a `name` (the evaluator name a leaf uses), a `version`, a `kind` (`llm` or `system-one`), a `locality` (`internal` or `external`), the `questions` a system-one model answers, `defaults` (timeout, breaker, `onUnavailable`), an optional `disabled`, and `notes`.

```yaml
name: fraud-signal
version: 3
kind: system-one
locality: external
pinnedModel: jev-1.14.0        # a versioned id, never jev-latest or jev-preview
questions:
  - {id: is-fraud, type: yes-no, instructions: Does the transaction show signs of fraud?}
  - {id: channel, type: choice, instructions: Through which channel?, options: [web, mobile, branch]}
defaults:
  timeout: 800ms
  breaker: {failures: 5, cooldown: 30s}
  onUnavailable: indeterminate
```

`defaults` are copied into a leaf when it is added in Studio. They are not inherited at run time: the leaf in the policy is what decides (ADR-030). A model with `disabled: true` is never asked; its leaves are unavailable.

A leaf that names an evaluator with no declaration in the bundle works as it did before: the declaration is optional, and a declaration that no policy uses needs no binding.

## 2. The binding on the node

The binding is an entry of the evaluators file (`DASTUR_VERDICT_EVALUATORS_FILE`, `spec/evaluators.schema.json`). For Jev of TypeSafe AI, protocol `systemone`:

```yaml
evaluators:
  - name: fraud-signal            # the declaration's name
    type: classifier
    protocol: systemone
    url: https://api.example-jev-host.invalid   # the node calls POST {url}/v1/systemone
    bearerTokenEnv: JEV_API_KEY   # the name of the variable; the key is never in the file
    version: "1"
```

Use `bearerTokenEnv` or `bearerTokenFile`. A variable that is not set makes the file invalid, and the node says so at start. When no declaration in the bundle pins the model, the entry can carry `model: jev-1.14.0`.

Two more protocols reach models through standard APIs. Both are classifiers, and both send the leaf's `classify.text` and nothing else of the input.

**`openai`**: an OpenAI-compatible chat completions API: OpenAI itself, vLLM, llama.cpp's server, and others that implement structured outputs. `url` is the base that ends in `/v1`, as an OpenAI client is given it.

```yaml
  - name: ticket-triage
    type: classifier
    protocol: openai
    url: https://vllm.internal.example/v1   # the node calls POST {url}/chat/completions
    bearerTokenEnv: VLLM_API_KEY
    model: llama-3.1-8b-instruct            # when no declaration pins it
```

The node asks for one number from 0 to 1 per label, with a strict JSON schema (`response_format: json_schema`) and temperature 0. The message to the model gives the meaning of each label: the `instructions` of the declaration's question with that id (and, for `question:option`, the option), or else the label itself. A leaf may add `params: {instructions: "..."}`, a sentence about the task. The numbers are what the model states, not calibrated probabilities: choose the thresholds from samples and run the leaf in shadow first. An answer that was cut off, refused, is not the JSON object asked for, lacks a label or has a number outside 0 to 1 makes the leaf unavailable. A server that does not support structured outputs answers with an error, which is the same.

Three settings matter on a server you run yourself, seen with llama.cpp's server (FEAT-043):

- **The name it answers with.** Start it with `--alias` and the name you pin. Without it, it answers with the path of the model file, and every leaf is unavailable with `MODEL_DRIFT`.
- **The prompt cache.** With the cache on, the same request at temperature 0 gave different numbers the first and the second time (0.99 and 0.1 for one label). With `--no-cache-prompt` they were equal. Leave the cache off where a decision must be repeatable.
- **Speed.** Three labels took about 5 s with a model of 0.5 billion parameters on two CPU cores, and a leaf waits 30 s at most. In a container with a CPU limit, set `--threads` to that limit.

**`kserve`**: the Open Inference Protocol (the V2 protocol of KServe, Triton, Seldon MLServer and others), for a classifier model that returns probabilities.

```yaml
  - name: toxicity
    type: classifier
    protocol: kserve
    url: http://toxicity.models.svc.cluster.local  # the node calls POST {url}/v2/models/{model}/infer
    model: toxicity-v3                             # the server's model name, when no declaration pins it
    inputTensor: text                              # gets the text, as one BYTES element (shape [1])
    outputTensor: probabilities                    # one value from 0 to 1 per label
    labels: [clean, toxic, threat]                 # the label of each value, in order
```

The name of the output tensor is the server's. The scikit-learn runtime of Seldon MLServer calls the probabilities `predict_proba`, and answers a name it does not know (such as `probabilities`) with HTTP 400; it needs no other setting, and its values are in the order in which scikit-learn sorts the classes, so write `labels` in that order.

The output tensor must be `FP16`, `FP32` or `FP64` with exactly as many values as `labels` (shape `[1, n]` or `[n]`); a leaf asks about some or all of the labels. Logits are refused (a value outside 0 to 1): serve the model with its softmax or sigmoid. A leaf gives no `params`.

For both, the model asked is the declaration's `pinnedModel`, else the entry's `model`, and the `model` (openai) or `model_name` (kserve) of the answer must be the same, else `MODEL_DRIFT`. Pin a dated or versioned id: `gpt-4o-2024-08-06` and not `gpt-4o`, `toxicity-v3` and not `toxicity`. Only Jev's aliases are known and refused; any other alias is your responsibility. A declaration for either is `kind: system-one`: its questions become the labels, as they do for Jev (a yes-no question is the label `id`, a choice question `id:option`, a scale question `id:level`; for kserve the binding's `labels` must use those names). Without a declaration, any label names work.

A bundle is refused when a policy in it uses an evaluator with no binding. The error, the `verdict_bundle_unbound_evaluators` metric label and the `lastError` of the next report all name the missing evaluators, for example `evaluators not bound here: fraud-signal`. They name nothing else: no address, no token. The bundle in use stays as it was.

## 3. The leaf and `onUnavailable`

A classifier leaf names the evaluator, the input field it sends (`classify.text`, and for a system-one model `params.state`: only the fields listed are sent, never the whole input), its labels and thresholds, and what happens when the model does not answer:

```yaml
- kind: evaluator
  id: fraud-check
  evaluator: fraud-signal
  type: classifier
  timeout: 800ms
  params: {state: [amount, currency, channel]}
  classify:
    text: transaction.summary
    labels:
      - {label: is-fraud, atLeast: 0.9, then: {outcome: DENY, reason: Likely fraud}}
  onUnavailable:
    mode: fixed
    outcome: REVIEW
    reason: The fraud model is not available, a person reviews
```

An agent leaf that uses a declared `llm` names the input fields it is sent with `send`, and the model is never sent the whole input. A policy whose leaf uses an `llm` without `send` does not compile (`MODEL_SEND_REQUIRED`), so Studio refuses it and refuses a declaration that would leave such a leaf behind:

```yaml
- kind: evaluator
  id: judge-reason
  evaluator: support-llm
  type: agent
  timeout: 10s
  send: [amount, reason, customer.email]
```

What each kind of leaf is sent (FEAT-027):

| Leaf | Sent to the evaluator |
| --- | --- |
| A classifier with `classify` | the text and the labels, nothing else |
| A leaf with `send` | only the named fields, nested as in the input; a field that is not there is left out |
| A leaf without `send` whose evaluator is not declared as a model | the whole input, as before. Log redaction does not apply to this call: it changes only what is logged |
| A leaf that uses a declared model | it must have `send`, or `classify` where it asks for scores; the whole input is never sent |

A named field that `log.redact` covers is not sent: the leaf is INDETERMINATE with cause `INVALID_INPUT`, and the model is not asked. A fallback model gets the same fields.

"Unavailable" is every case where the leaf gets no usable answer: timeout, error, a bad answer, an open breaker, no binding, and a disabled model. The mode says what the leaf is then:

| Mode | The leaf is |
| --- | --- |
| `indeterminate` (default) | INDETERMINATE, with the cause. The policy's `onIndeterminate` decides; fail closed by default |
| `skip` | NOT_APPLICABLE; the trace names the cause. The rules after it decide |
| `fixed` | FIRED with the stated `outcome` (and `reason`); the trace has `unavailable: true` |
| `fallback` | the answer of another evaluator of the same type (`fallback: other-name`), asked once. If it also fails, INDETERMINATE |

`fixed` and `skip` are business decisions: use them only where "the model is down" has a safe known answer.

## 4. External models and approval

A model with `locality: external` sends data outside your boundary. A policy may use it only when its declaration has `externalApproval: {requestedBy, approvedBy, review?}` with two different people, as `agentEnforcement` does (ADR-033). Without it the policy does not compile (`MODEL_EXTERNAL_APPROVAL`).

Studio records the approval; a declaration cannot bring it. `PUT /v1/models/{name}` and an import refuse a declaration that has `externalApproval` (`EXTERNAL_APPROVAL`), so one author cannot approve a model by writing two names. A person with the `review` permission who is not the identity that stored the latest version calls `POST /v1/models/{name}/approve-external` with `{"version": N}`, the version they read (required; without it the answer is 422); if the author has stored another version since, the approval is refused with `CONFLICT` (409, the message names the latest version) and nothing is stored, so the reviewer reads again. The check is made in the same transaction as the write. Studio stores a new version with `requestedBy` (who stored the version) and `approvedBy` (the caller). The same person gets `SELF_APPROVAL` (403), and an internal model `NOT_EXTERNAL` (409). A changed declaration is a new version without the approval and has to be approved again (confirmed by the owner on 2026-12-22), so nobody can point an approved model elsewhere alone; the same declaration put again changes nothing. An export of this Studio imports back with its approvals, because the same declaration with the same approval is unchanged; into another Studio an approval is refused, so approve there. Jev is hosted by TypeSafe AI, so it is external; put the data-handling terms in `notes`.

### What a model edit checks, and where it ships

Before Studio stores a new version of a declaration (`PUT`, an import, or an approval) it compiles every policy version that answers in any environment, and every draft, that uses the model, against the new declaration. An edit that would stop one from compiling, for example one that drops a question a policy asks or makes the model external without approval, is refused with the Core code (`MODEL_QUESTION`, `MODEL_EXTERNAL_APPROVAL`) and the policy named, so that no publish, promotion or rollback is refused later because of it. A bundle carries only the declarations that the policies in it use, at their latest version, so an unused or experimental declaration never reaches an environment. A publish or promotion that brings a declaration, changes its version or stops shipping it lists that in `modelChanges` of its answer and in the audit entry, so the review sees it. A stored declaration that cannot be read refuses the bundle build and is named.

The same policies are also judged against the constraints their namespace puts on models (below): the answering and shadow versions, the drafts, and the policies that reach the model through a reference. An edit, an import or an approval that makes one of them break `forbidExternal` or `requireOnUnavailable` is refused with `NAMESPACE_MODEL_EXTERNAL` or `NAMESPACE_ON_UNAVAILABLE` and the policy named, also when that policy does not compile today (a draft with another fault). A finding that is already there under the current declarations is not blamed on the edit.

## 5. Reload, and what makes it refuse

Verdict reads the evaluators file again on SIGHUP and when the file changes (`DASTUR_VERDICT_EVALUATORS_RELOAD`). Before the new bindings replace the old ones, every leaf of every active policy (the answering version and its shadows, with fallbacks) is checked against the new file:

- if the evaluator is there, its type is the type the leaf needs,
- if it is there, it accepts the leaf's params.

A binding the new file no longer has is allowed: the leaf answers by its `onUnavailable` with cause `EVALUATOR_UNAVAILABLE`, so an operator can decommission a model. Verdict logs a warning and sets `verdict_evaluators_unbound{evaluators="a,b"}` to the number of names removed (the label is empty and the value 0 when none). A binding that is retyped, or that no longer accepts the params of an active leaf, is refused: a reload must not bind a name to something the policy was not validated against.

A bundle can become active while the file is being read. After the swap the leaves of the bundle then active are checked again, and a swap that does not fit is undone: the earlier bindings are restored and the reload is refused.

If a check fails, the whole reload is refused. The old bindings stay and keep answering, the error is logged and kept for `EvaluatorsError`, and `verdict_evaluators_reload_failed` is 1. The error names the policy, the leaf and the evaluator, and nothing of the file. A file that cannot be read or is not valid is refused the same way. A refused file is not read again until its modification time or size changes; fixing it, even to the same size, is picked up.

So a reload can change an address, a token or a version, and can add or remove evaluators. It cannot retype one that is in use. To retire a model cleanly, publish the policy that stops using it, then remove the binding; removing it first leaves its leaves unavailable until then. A call in flight finishes against the binding it started with.

## 6. Drift and pinning

Aliases such as `jev-latest` move when a release ships. A declaration pins a versioned id (`pinnedModel`), and an alias is refused for a system-one model (`MODEL_ALIAS_PIN`). Each response names the model that answered; if it is not the pin, the leaf is unavailable with cause `MODEL_DRIFT`, answered by its `onUnavailable`. The probe is `GET /v1/models`. To move to a new version, publish a declaration with the new pin; do not let it move by itself.

## 7. What is not verified

The `systemone` adapter was written from the TypeSafe documentation (docs.typesafe.ai, read on 2026-12-16) and tested against a stand-in server that behaves as that documentation says. On 2026-12-16 it was also run once against the real Jev API (`TestSystemOneLive`, opt-in: `DASTUR_TEST_LIVE_JEV=1 TYPESAFE_API_KEY=... go test ./evaluators -run TestSystemOneLive -v`): the probe, a yes-no, a choice and a score question came back as documented, from `jev-1.14.0`. What the run does not cover: a rate limit (`429`, a failure like any other, with no retry), a large state, images, `box` questions and other Jev versions. Run a new model in shadow mode first, watching for a different response shape or a `model` that differs from the pin.

The `openai` and `kserve` adapters were written from the OpenAI API reference (chat completions with structured outputs) and the Open Inference Protocol specification, and are tested against stand-in servers that answer as those describe (`evaluators/models_test.go`, and through a policy in `core/model_flow_test.go`).

On 2026-12-26 both were run against real servers, and neither adapter had to change: `openai` against llama.cpp's server (build b13719) with Qwen2.5-0.5B-Instruct, `kserve` against Seldon MLServer 1.6.1 with a small scikit-learn classifier. The run covers the probe, the scores, the name of the model that answers, and a model the server does not have: llama.cpp answers under its own name, which is `MODEL_DRIFT`, and MLServer answers 404, which is an error like any other. `bash deploy/ci/model-servers.sh` repeats it. It needs Docker, Go, and about 16 GB of disk, nearly all of it for the MLServer image; no CI job runs it.

Neither has been run against OpenAI, Azure OpenAI, vLLM, KServe itself or Triton. The run says nothing about the quality of a model: the small language model gave 0.99 to the billing team for a message about a database that is down.

## Health in Studio

A node reports the health of its models in the `X-Verdict-Models` header of its bundle poll: names and states, at most 20 models and 2048 bytes, no address, token or error text. Studio keeps the last report of each instance with its time, under the same bounds as the fleet view (2,000 instances, forgotten after a day). The report is a claim by a holder of the bundle key, so it is parsed strictly: a header that is not JSON or is over 2048 bytes is dropped, an entry that is malformed, has a state outside the six, or repeats a name is dropped, names, identities and the token keep visible ASCII only (0x21 to 0x7e), so bidirectional overrides, zero-width characters and look-alike letters are removed, an entry whose name that would change is dropped, and text is cut to 64 bytes. A bad header never fails or slows the poll.

Studio aggregates the reports for each model and environment (an instance belongs to the environment it polls). The state is the worst of any node: `unbound`, `drifted`, `unreachable`, `degraded`, `unknown`, `healthy`, worst first. `nodes` counts the nodes in each state and `drifted` names the instances whose model is not the pinned one. A node whose report is older than three of its poll intervals counts as `unknown`, whatever it said, and a node that reports nothing (an old Verdict) is not counted; `unknown` is never a refusal. Two environments that use the same model name are never mixed.

`GET /v1/models/{name}/health` gives one entry for each environment that reports the model, and `GET /v1/environments/{environment}/models` gives the models of one environment. Both need `read`. A role limited to a namespace sees only the models that policies of the namespaces it can read use; any other model is `404`, as if it did not exist. Health is observed only and never changes a decision.

## The check at publish and promotion

A publish (into the first environment) or a promotion into environment E looks up, for each model the policy uses (its own leaves and those of the policies it refers to), the health of that model in E. A model that is `unbound`, `unreachable`, `degraded` or `drifted` on any node, or that no node reports (or only stale reports: state `unknown`), gives an entry `{model, state, nodes}` in `modelWarnings` of the answer and in the audit entry of the publish or promotion; the change goes through. The environment setting `studio.modelCheck` (`DASTUR_STUDIO_MODEL_CHECK`, `environment=warn|block` entries, for example `prod=block`; default `warn`; shown as `modelCheck` of `GET /v1/environments`) makes a model in one of the first four states a refusal instead: `MODEL_UNHEALTHY` (409), the message names the model and its state, and nothing changes. `unknown` is a warning and never a block, so a node that reports nothing, an old Verdict or a stale report cannot stop a publish. A referenced policy that cannot be read (no such version, or a document that does not parse) never stops the check: it gives an entry `{model: "", state: "unknown", reason: "a referenced policy could not be read: <id>"}`, the models below the other references are still checked, and such a gap is a warning in every mode, never a block. `modelWarnings` in the answer and in the `MODEL_UNHEALTHY` details list only the models the caller may see the health of (as `GET /v1/models/{name}/health` does); a model used through a policy the caller cannot read still blocks in block mode, with the message `a model used through a policy you cannot read is unhealthy`, and is not named. The audit entry keeps the full list. A dry run for a review checks the same, and approving the review checks again. An environment rollback (`POST /v1/environments/{environment}/rollback`, which restores the previous bundle of the environment) is never refused for model health. `POST /v1/policies/{id}/rollback` only makes a draft from an older version; publishing that draft is a publish and is checked like any other. The setting is configuration, as `initialShare` is; it is not stored in the Registry.

## Checking now

`POST /v1/environments/{environment}/models/check` (permission `write`, without a namespace limit; one request for each environment every ten seconds, else `429` `RATE_LIMITED`) asks the nodes of an environment to probe their models. Studio stores a random token and the time on the environment; the answer to every bundle poll of that environment carries the token in `X-Dastur-Probe` for an hour. Studio never connects to a node.

A Verdict that sees a token it has not handled probes each bound model that has a probe (the `systemone` protocol's `GET /v1/models`, the `openai` protocol's `GET {url}/models`, the `kserve` protocol's `GET /v2/models/{model}/ready`, or `GET /v2/health/ready` when the entry names no model; the `http`, `opa` and `dmn` protocols have no cheap and safe probe, so they report `p: none`), five seconds at most for each, all in parallel, one round at a time, in the background: the poll and the decisions never wait for it. A probe that fails or times out makes the model `unreachable`. The same token is probed once. Verdict then echoes the token as `t` in its next `X-Verdict-Models` header, with the result of each probe as `p`. The answer is there within about two poll intervals. A Verdict that does not know the header ignores it and reports as before.

Both answers hold at most 500 entries, the unhealthiest first, and `truncated` says how many were left out. A request that is stored writes the audit entry `model.check` (environment, the first 8 characters of the token, actor). A probe result counts for three poll intervals (five minutes when the interval is unknown), and a call that succeeds after a failed probe supersedes it. A model whose declaration is `disabled` is not probed and is reported `unknown` with `p: none`. `GET /v1/environments/{environment}/models` and `GET /v1/models/{name}/health` show `checked: true`, `checkedAt` and `checkedNodes` for a model once a node has echoed the latest token of its environment with a probe result for that model (`p` is not `none`); until then `checked` is false and the state is what the last reports said. Setting `verdict.evaluators.probe.interval` above `0s` also makes a node probe by itself, at its polls, when that time has passed since its last round; those rounds echo no token.

## Namespace constraints for models

A namespace can set `constraints.models` (ADR-024): `forbidExternal: true` refuses a leaf, or a fallback evaluator, that uses a model declared `locality: external` (`NAMESPACE_MODEL_EXTERNAL`), and `requireOnUnavailable: [indeterminate|skip|fixed|fallback]` refuses a leaf whose `onUnavailable` mode is not listed, a leaf without one counting as `indeterminate` (`NAMESPACE_ON_UNAVAILABLE`). Both are checked at validation and publish, also for the policies a policy refers to.
