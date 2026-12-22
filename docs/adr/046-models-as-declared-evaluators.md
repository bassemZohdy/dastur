# ADR-046: Models are declared evaluators: the declaration travels in the signed bundle, the binding stays on the node

- Status: Accepted (decided by the owner on 2026-12-22)
- Date: 2026-12-16
- Decision ID: D42
- Related: ADR-002, ADR-005, ADR-007, ADR-021, ADR-022, ADR-024, ADR-030, ADR-031, ADR-032, ADR-033, ADR-038
- Settled by: FEAT-021

## Context

Policies that need an AI model today name an evaluator, and the node's evaluators file (ADR-031) holds its address and token. Each node is configured by hand, so the same model name can point at different places, and a policy author cannot see what a model takes or gives. Reload is an open point in ADR-031, and changing an address or token needs a restart.

The owner wants policies to pick a model from a managed list by name and structure, the platform to cope with models that only the data plane can reach, and model changes to be reviewed, signed and rolled back like policy changes. Studio does not call nodes (ADR-002, ADR-021), so Studio can hold what a model is but not where it is or how to log in to it.

Forces:

- A decision must not depend on something Studio said about a model's health or address (ADR-007).
- Credentials must never be in Studio, in a bundle or in a decision record.
- Existing policies and evaluators must keep working without migration.
- A leaf's timeout, breaker and failure behaviour are part of the policy (ADR-030).

## Decision

Owner's decisions (2026-12-16):

- Approach B, the models module, built in stages: declarations in Studio, shipped in the signed bundle; bindings on the node; health reported; publish-time checks; protocols for generic HTTP and Jev.
- Model configuration is kept on the control plane and the node gets it from there. Node status and health tell which models work.
- Two kinds: `llm` and `system-one`. Jev (TypeSafe AI) is the first system-one model. Other providers are reached through standard APIs where they exist, behind one adapter interface.

Proposals (from "My calls", accepted by the owner on 2026-12-22):

- A model is a declared evaluator on top of the existing leaves, not a new leaf kind. An `llm` model is used by an `agent` leaf (ADR-033); a `system-one` model is used by a `classifier` leaf (ADR-032) and its typed questions become the labels of `classify`. No migration: an evaluator without a declaration keeps working and shows in Studio as undeclared.
- The declaration (name, version, kind, locality, typed questions or output structure, defaults) is in the bundle. The binding (protocol, address, credential reference, TLS) is in the node's evaluators file and never leaves the node. The evaluators file becomes reloadable: re-read on SIGHUP or when it changes; calls in flight finish, new calls use the new binding.
- Timeout, breaker and `onUnavailable` stay on the leaf in the policy (ADR-030). The declaration supplies defaults that Studio copies into a leaf when the author adds it. Declaration defaults are never inherited at runtime.
- The bundle hash covers declarations, with no separate declaration hash. A decision trace names the model and version a leaf used.
- Only models that a policy in the bundle uses must be bound for the bundle to load. A declaration that no policy uses does not cause a refusal.
- The declaration pins a versioned id (for Jev, never an alias such as `jev-latest`). The model identity in each answer is compared with the pin; a mismatch is reported as drift.
- `locality` is a declared field that a namespace can constrain (ADR-024).
- The leaf names the input fields it sends. The whole input is never sent by default.
- `scale` questions, and an `llm` output schema beyond what `agent` leaves do today, are later work.

## Consequences

- A model change is a bundle change: it is reviewed, signed, promoted and rolled back with the policy that uses it, and it is covered by the sequence check (ADR-022).
- A node that runs a bundle needs its bindings for the models that bundle uses. A missing binding refuses the bundle and the refusal names the model (ADR-031).
- Credentials stay on the node. Studio and the bundle carry names and references only.
- The evaluators file gains reload and the rest of its shape is unchanged.
- A model's call sends only named fields, and it is outside the decision log's redaction (ADR-031). Its trace must not carry the address or the body.
- Each new protocol is one adapter. Stage 1 has `http` and `systemone`; `openai` and `kserve` follow in stage 1b.

## Alternatives considered

- **A. Thin**: a `systemone` protocol and a models section in the node's file, with no catalog in Studio. Smallest, but no central management, no health view and nothing for Studio to check.
- **C. Node-only registry**: the models file plus health reporting, nothing declared in the bundle. Cheaper, but fallback behaviour and thresholds could not be reviewed, pinned or signed.

## Open points for the owner

- A TypeSafe AI API key (or a test account) for the first real Jev call, the acceptance step of stage 1. Until then the `systemone` adapter is tested against a stand-in server written from the official documentation.
- Whether the `openai` and Open Inference Protocol adapters (stage 1b) come before the Studio catalog (stage 3). The proposed order is stages 1, 2, 3, then 1b; the owner has not confirmed it. (Built in that order: stage 1b is FEAT-023, tested against stand-in servers.)
- Whether the declaration and binding split above is accepted as written.

## Built on 2026-12-22 (FEAT-027)

The leaf's `send` names the input fields its evaluator is sent, and a leaf that uses a declared model must have it, unless it has `classify` (`MODEL_SEND_REQUIRED`). An undeclared evaluator without `send` is still sent the whole input. See [What an evaluator is sent](../../spec/policy.md#what-an-evaluator-is-sent).
