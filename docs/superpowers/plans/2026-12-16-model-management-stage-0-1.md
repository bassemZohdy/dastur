# Model management, stages 0 and 1: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. This repository runs tasks as runners from `TODO.md` (see `docs/development.md`, "Running tasks with subagents"); each task below is one `FEAT-021.n` there. Steps use checkbox syntax.

**Goal:** Models are declared in Studio, shipped in the signed bundle, bound on the node, and used by classifier and agent leaves, with a stated behavior when a model is unavailable; Jev (TypeSafe AI) is the first system-one model.

**Architecture:** A model is a declared evaluator (design, "How this relates to the evaluator leaves"). The declaration (`core/model`) travels in the bundle manifest; the binding stays in the node's evaluators file, which becomes reloadable; the leaf gets `onUnavailable`; a new `systemone` protocol adapter in `evaluators/` turns a classifier leaf's labels into Jev questions.

**Tech Stack:** Go (module `github.com/bassemZohdy/dastur`), JSON Schema, the existing `core`, `evaluators`, `verdict`, `studio-api` and `cli` packages. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-16-model-management-design.md` (approved 2026-12-16). Stages 2 to 4 of the spec (health, catalog UI, check-now) and stage 1b (`openai`, `kserve` adapters) are separate plans.

## Global Constraints

- Timeout, breaker and `onUnavailable` are on the leaf in the policy (ADR-030); declaration `defaults` are copied in when a leaf is added, never inherited at runtime.
- Fail closed: `onUnavailable` defaults to `indeterminate`; `skip` means NOT_APPLICABLE; "unavailable" is every leaf failure (timeout, error, bad answer, open breaker) plus unbound and disabled; `fallback` is one level, no cycle.
- A model reaches a runtime only in the bundle (declaration) and the node's file (binding). Credentials never in Studio, bundles or decision records. No new traffic direction.
- Only models a policy in the bundle uses must be bound for the bundle to load.
- The leaf names the input fields it sends; the whole input is never sent by default.
- Jev: `POST {url}/v1/systemone`, `Authorization: Bearer`, `{model, state, questions}`; question types `noul`, `choice`, `score` (no `box`); a declaration pins a versioned id (never `jev-latest`); the response's `model` must equal the pin; `GET /v1/models` is the probe. Written from docs.typesafe.ai read on 2026-12-16; acceptance of the first real call needs the owner's key.
- `locality: external` needs `externalApproval: {requestedBy, approvedBy, review?}` (two different people) before a policy may use the model, as `agentEnforcement` (ADR-033).
- Runners write ADRs as `Status: Proposed`. Every task keeps `go test ./...` green and `go run ./config/cmd/configdoc` free of diff.

## Review Focus

- A leaf names a model whose declaration is missing from the bundle (an undeclared evaluator): works as today, no error.
- A declaration that no policy uses and has no binding: the bundle loads.
- A binding removed by reload while a bundle that uses it is active: the leaf answers by its `onUnavailable`, never panics, never allows by accident.
- A reload with a broken file: the old bindings stay and the error is logged and reported.
- A Jev answer whose `model` differs from the pin, a `429`, a body over the limit, a probability outside 0 to 1, a missing option: each is an unavailable leaf with a distinct cause text, and none reaches the trace with the address or the body.

## File structure

| File | Responsibility |
|---|---|
| `docs/adr/046-*.md`, `047-*.md`, `048-*.md` | Proposed ADRs (Task 1) |
| `spec/model.schema.json`, `spec/models.md`, `spec/examples/models/` | the declaration (Task 2) |
| `core/model/model.go` | `Declaration`, `Parse`, `Validate` (Task 2) |
| `core/bundle/bundle.go` | manifest `Models`, `BuildFull`, `Loaded.Models()` (Task 3) |
| `core/policy.go`, `spec/policy.schema.json` | leaf `onUnavailable`, model-aware compile (Tasks 4, 5) |
| `core/evaluator/evaluator.go` | swappable `Registry`, `Request.Declaration` (Task 6) |
| `evaluators/systemone.go` | the Jev adapter (Task 7) |
| `studio-api/models.go`, `cli/` | store, API, GitOps, export (Task 8) |
| `docs/models.md` | the guide (Task 9) |

---

### Task 1 (FEAT-021.1): Three Proposed ADRs

**Files:** Create `docs/adr/046-models-as-declared-evaluators.md`, `047-model-unavailability-and-external-models.md`, `048-model-health-reporting.md`; Modify `docs/adr/README.md`, `README.md` (decision rows D42 to D44).

- [ ] Write ADR-046 (declaration vs binding; a model is a declared evaluator; bundle carries declarations; pinning and drift), ADR-047 (`onUnavailable` values and meaning, locality, `externalApproval`, namespace constraints), ADR-048 (health summary on the poll, "check now" flag in the poll answer, publish-time warn or block). Each copies its decisions from the spec's "Decided by the owner" and marks "My calls" as such; each has `- Status: Proposed`.
- [ ] Run: `grep -c "^- Status: Proposed" docs/adr/046-models-as-declared-evaluators.md docs/adr/047-model-unavailability-and-external-models.md docs/adr/048-model-health-reporting.md` prints three 1s; `bash .todo/check.sh` passes (known local Ruby failure aside). Commit.

### Task 2 (FEAT-021.2): The declaration

**Files:** Create `spec/model.schema.json`, `spec/models.md`, `spec/examples/models/valid/fraud-signal.yaml`, `spec/examples/models/invalid/*.yaml`, `core/model/model.go`, `core/model/model_test.go`.

**Produces:**
```go
package model
type Question struct{ ID, Type, Instructions string; Options []string; Levels []string } // Type: "yes-no"|"choice"|"scale"
type Declaration struct {
    Name string; Version int; Kind, Locality string // Kind: "llm"|"system-one"; Locality: "internal"|"external"
    PinnedModel string                              // the versioned id a node must see, e.g. "jev-1.14.0"
    Questions []Question; Defaults Defaults; Disabled bool
    ExternalApproval *Approval; Notes string
}
type Defaults struct{ Timeout string; Breaker *Breaker; OnUnavailable string }
func Parse(raw []byte) (*Declaration, error)   // YAML or JSON
func (d *Declaration) Validate() []Issue        // Issue{Code, Path, Message}
```

- [ ] Tests (`TestDeclarationValid`, `TestDeclarationInvalid` table): invalid when `kind` unknown, a question id repeated, a `choice` with fewer than 2 options, `scale` with fewer than 2 levels, `system-one` with no questions, `pinnedModel` equal to an alias (`jev-latest`, `jev-preview`) for a `system-one` model (`MODEL_ALIAS_PIN`), `locality: external` and `externalApproval` with `requestedBy == approvedBy` (`MODEL_APPROVAL`), `onUnavailable` outside the four values. `spec/policy_test.go`-style test that every file under `spec/examples/models/{valid,invalid}` behaves as `expect.yaml` says.
- [ ] Run to fail, implement, run to pass: `go test ./core/model/... ./spec/...`. Commit.

### Task 3 (FEAT-021.3): The bundle carries declarations

**Files:** Modify `core/bundle/bundle.go`, `core/bundle/bundle_test.go`.

**Consumes:** `model.Declaration`. **Produces:**
```go
type Manifest struct { /* existing */ Models []Entry `json:"models,omitempty"` } // same Entry shape; File "models/<name>.json"
func BuildFull(environment string, sequence int64, policies []map[string]any, models []map[string]any) ([]byte, string, error)
func (l *Loaded) Models() []*model.Declaration
```
`Build` and `BuildSequenced` call `BuildFull` with no models; their output bytes for no models stay identical (a test pins the hash of an existing bundle).

- [ ] Tests: `TestBundleWithoutModelsKeepsItsHash`, `TestModelsChangeTheBundleHash`, `TestLoadedModels` (a declaration round-trips), `TestLoadRefusesInvalidDeclaration`, `TestModelsAreSigned` (changing a declaration byte fails verification like a policy byte).
- [ ] Implement; run `go test ./core/...`. Commit.

### Task 4 (FEAT-021.4): `onUnavailable` on the leaf

**Files:** Modify `spec/policy.schema.json` (leaf), `spec/policy.md`, `core/policy.go` (`leafEval`, the compile of an evaluator leaf), `core/evaluator_test.go`; add `spec/examples/valid/model-leaf-fixed.yaml`.

Leaf gains `onUnavailable: { mode: indeterminate|skip|fixed|fallback, outcome?, reason?, fallback? }` (default `indeterminate`). `fixed` needs `outcome` of the policy's outcome type (existing outcome check); `fallback` names another evaluator of the same `type`, one level, never itself.

- [ ] Tests, table over each mode and each failure cause (`timeout`, `EVALUATOR_ERROR`, bad score, open breaker, `ev == nil`): `indeterminate` gives INDETERMINATE with the existing cause; `skip` gives NOT_APPLICABLE with `trace` naming the cause; `fixed` gives FIRED with the stated outcome and `trace.unavailable: true`; `fallback` asks the second evaluator and, if it also fails, is INDETERMINATE. Compile errors `UNAVAILABLE_FIXED_OUTCOME`, `UNAVAILABLE_FALLBACK_SELF`, `UNAVAILABLE_FALLBACK_TYPE`.
- [ ] Implement in the leaf failure path (where `CauseEvaluatorError/Timeout/Unavailable` are produced). Run `go test ./core/... ./spec/...`. Commit.

### Task 5 (FEAT-021.5): Model-aware compile and the external approval

**Files:** Modify `core/policy.go` (`Options` gains `Models map[string]*model.Declaration`), `core/bundle/bundle.go` (passes the bundle's declarations to compile), `core/evaluator_test.go`.

- [ ] Tests: a leaf naming a declared model: `type` must match the kind (`llm` to `agent`, `system-one` to `classifier`) else `MODEL_TYPE`; each `classify` label must be `question` or `question:option` of the declaration else `MODEL_QUESTION`; a `disabled` model resolves through `onUnavailable` (no compile error); a policy using a `locality: external` model without `externalApproval` is `MODEL_EXTERNAL_APPROVAL`; an undeclared evaluator is unchanged (no error); a policy whose declaration has no leaf using it loads.
- [ ] Implement; run `go test ./core/...`. Commit.

### Task 6 (FEAT-021.6): Reloadable bindings

**Files:** Modify `core/evaluator/evaluator.go`, `core/policy.go` (`leafEval` resolves by name per call), `evaluators/evaluators.go`, `verdict/runtime.go` (watch and SIGHUP), `config/config.schema.json` (`verdict.evaluators.reload` bool, default true; mark `x-reloadable` as the schema does for log level), `verdict/evaluator_test.go`, `core/evaluator_test.go`.

**Produces:** `func (r *Registry) Replace(next *Registry)` (atomic, safe for concurrent `Evaluator(name)`); `Request.Declaration map[string]any` (the declaration of the leaf's model, nil when undeclared).

- [ ] Tests: `TestReloadChangesTheAddress` (a leaf's next call goes to the new URL; a call in flight finishes against the old), `TestReloadWithBrokenFileKeepsOldBindings`, `TestReloadRemovedBindingMakesLeafUnavailable` (answer by `onUnavailable`, cause `EVALUATOR_UNAVAILABLE`), `TestBundleLoadStillRefusesUnboundModelThatIsUsed` and `...AcceptsUnboundModelThatIsUnused`.
- [ ] Implement: `leafEval.ev` becomes a lookup by name at call time (compile still checks existence and type); Verdict re-reads `evaluators.file` on SIGHUP and when its mtime changes (poll at the sync interval, no new dependency). Run `go test ./core/... ./evaluators/... ./verdict/... ./config/...` and `go run ./config/cmd/configdoc`. Commit.

### Task 7 (FEAT-021.7): The `systemone` adapter

**Files:** Create `evaluators/systemone.go`, `evaluators/systemone_test.go`, `evaluators/testdata/systemone/*.json`; Modify `spec/evaluators.schema.json` (protocol enum gains `systemone`; `type` for it is `classifier`), `evaluators/evaluators.go` (`Build`), `docs/ecosystem.md`.

**Consumes:** `Request.Labels`, `Request.Declaration`, `Result.Scores`. The leaf's `params` is `{ state: ["field", ...] }` (fields of the input sent as the state object).

- [ ] Tests against an `httptest.Server` that implements the documented API (`TestSystemOneChoice`: labels `department:billing` get the option's probability; `TestSystemOneNoul`: label `is-urgent` gets the probability; `TestSystemOneScore`: label `frustration:1` gets the level probability; `TestSystemOneSendsOnlyNamedFields`; `TestSystemOneRefusesDrift` (response `model` differs from the pin: error `MODEL_DRIFT`); `TestSystemOne429`, `...BodyTooLarge`, `...ProbabilityOutOfRange`, `...MissingOption` each an error with a fixed text that contains neither the address nor the body; `TestSystemOneProbe` calls `GET /v1/models`; the bearer token is read from `bearerTokenEnv`).
- [ ] Implement `type systemOne struct{ *client }` with `Evaluate` and `Probe(ctx) error`; request body is `{model: pin, state, questions}` built from the declaration (`yes-no` to `noul`, `choice` with `criteria`, `scale` to `score` with `criteria`). One request, no retry, redirects not followed, answer at most 1 MiB (ADR-031). Run `go test ./evaluators/...`. Commit. The first real call is the owner's step (see Global Constraints).

### Task 8 (FEAT-021.8): Studio keeps and ships declarations

**Files:** Create `studio-api/models.go`, `studio-api/models_test.go`; Modify `studio-api/store.go` (`Tx` gains `Models`, `PutModel`), `studio-api/postgres.go` (migration `dastur_models`), `studio-api/service.go` (`buildBundle` passes the environment's declarations), `studio-api/importexport.go`, `spec/studio-api.openapi.yaml`, `cli/` (`pm models put|get|list`), `docs/gitops.md`.

**Produces:** `GET /v1/models`, `GET /v1/models/{name}`, `PUT /v1/models/{name}` (a new version; validated with `model.Validate`; role as for policy authoring), included in publish and promotion for the environment, in the export envelope (`models` member; older readers ignore it), and handled by `pm sync` from `models/*.yaml`.

- [ ] Tests (`eachStore`): put, version increments, publish includes the declaration in the bundle, a policy using an undeclared `question` is refused at publish with `MODEL_QUESTION`, an external model without approval is refused, export and import round trip, `pm sync` creates a model from a file.
- [ ] Implement; run `go test ./studio-api/... ./cli/...`. Commit. PostgreSQL is run if `DASTUR_TEST_DATABASE_URL` is set; say so in the report.

### Task 9 (FEAT-021.9): Refusal names the missing models, and the guide

**Files:** Modify `verdict/sync.go` (the refusal text), `verdict/evaluator_test.go`, `docs/README.md`; create `docs/models.md`.

- [ ] Test: a bundle whose policy uses model `x` that is not bound is refused and the error, the metrics label and the next report's `lastError` all name `x` (and no address). Guide: declaration, binding file with a Jev example (key by `bearerTokenEnv`), the leaf with `onUnavailable`, external approval, reload, drift, what is not verified (the first real Jev call).
- [ ] Run `go test ./verdict/...` and `bash .todo/check.sh` (known local Ruby failure aside). Commit.

---

## Self-review

- **Spec coverage:** declaration (2), bundle (3), `onUnavailable` and its meaning (4), kinds and types, external approval, disabled (5), reload and bindings (6), Jev and pinning and probe (7), Studio store and GitOps (8), refusal names and guide (9), ADRs (1). Not in this plan, by design: health aggregation, publish-time warn or block, namespace constraints on `locality` and `onUnavailable`, the Models UI, check-now (stages 2 to 4), `openai` and `kserve` (1b), `scale` outside Jev's rubric, and declaration defaults copied into new leaves by the UI (stage 3; the API accepts a leaf without them).
- **Order:** 1 first. 2 before 3, 5, 8. 4 and 6 independent. 5 after 2 and 3. 7 after 2 and 6. 8 after 2, 3 and 5. 9 last.
- **Proportion:** nine tasks for a design of about 170 lines; signatures and test names only, no bodies.
