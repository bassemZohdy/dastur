# Model management, stages 2 to 4: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans. In this repository each task below is one `FEAT-022.n` in `TODO.md` and runs as a runner (see `docs/development.md`). Steps use checkbox syntax.

**Goal:** Studio sees which models work on which nodes, warns or blocks a publish that would meet a missing or sick model, can ask nodes to probe on demand, and has a Models page to read and edit declarations.

**Architecture:** Verdict keeps a small per-model health record and reports it in a second, size-capped header on the bundle poll it already makes (no new endpoint, no new direction). Studio parses, bounds and aggregates it per model and environment. "Check now" is a token Studio puts in the poll answer; Verdict probes when it sees a new token and reports the result on its next poll. Health is observed only and never changes a decision.

**Tech Stack:** Go (`verdict`, `studio-api`, `core`), JSON Schema, the Studio UI (`studio-ui`, Preact/TSX, esbuild, Playwright e2e). No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-16-model-management-design.md`, sections "Health and what Studio shows", "How a change reaches a node", "Publish-time checks", "Checking a model from Studio". Stage 0 and 1 are in `docs/superpowers/plans/2026-12-16-model-management-stage-0-1.md` (done).

## Global Constraints

- Health never changes a decision: it is reported, never read by the evaluator or the leaf (ADR-048, Proposed).
- No new traffic direction and no new endpoint on Verdict: the report is a header on the bundle poll, the probe request is a header on the poll answer. Studio never connects to a node.
- Reports are claims by a holder of the bundle key: parse strictly, bound every size, drop what is malformed, never fail the poll (as `RecordRuntime` does today).
- The health header is at most 2048 bytes, at most 20 models, unhealthy first, with `more` counting the rest. Names and states only: no address, no token, no error body, no input.
- States per model per environment: `healthy`, `degraded`, `unreachable`, `unbound`, `unknown`, `drifted`; no report, or one older than three poll intervals, is `unknown` and never a block.
- A publish that meets an unbound or unhealthy model is a warning by default; an environment setting `modelCheck: block` makes it a refusal. Namespace constraints `locality` and `onUnavailable` are checked at publish (ADR-024).
- Runners write ADR amendments as `Status: Proposed`. Every task keeps `go test ./...` and `cd studio-ui && npm run check` green.

## Review Focus

- A node that reports nothing, an old node without the header, a stale report: `unknown`, a warning at most, never a refusal and never an error in the poll.
- A hostile or oversized health header (huge, non-JSON, control characters, 10,000 models, duplicate names): dropped or truncated, the poll still answered, memory bounded.
- A probe token that repeats or goes back: probed once per new token, never in a loop; a probe that hangs times out and is reported `unreachable`, and never blocks the poll or a decision.
- Two environments using the same model name with different health: aggregated per environment, never mixed.
- The Models page for a user without write or review permission: read-only, no approve button, no create form; and a model name containing HTML is shown as text.

## File structure

| File | Responsibility |
|---|---|
| `verdict/modelhealth.go` | per-model record (bound, calls, breaker, latency, identity, probe), the compact report, probe runner (Task 1, 5) |
| `verdict/push.go`, `verdict/sync.go` | the `X-Verdict-Models` header out, the `X-Dastur-Probe` header in (Tasks 1, 5) |
| `studio-api/modelhealth.go` | parse, bound, store and aggregate; `GET` endpoints (Task 2) |
| `studio-api/environments.go`, `studio-api/models.go` | publish-time check and `modelCheck` setting (Task 3) |
| `studio-api/namespaces.go`, `spec/namespaces.schema.json` | namespace constraints (Task 4) |
| `studio-ui/src/models.tsx`, `app.tsx`, `api.ts`, `builder.tsx` | the Models page and the leaf model picker (Tasks 6, 7, 8) |

---

### Task 1 (FEAT-022.1): Verdict keeps model health and reports it

**Files:** Create `verdict/modelhealth.go`, `verdict/modelhealth_test.go`; Modify `verdict/push.go` (`headerModels = "X-Verdict-Models"`), `verdict/runtime.go`, `config/config.schema.json` (`verdict.evaluators.probe.interval`, duration, default 0 which means only on request; `x-reloadable` no), regenerate `docs/configuration.md`.

**Produces:**
```go
type modelState struct{ Bound bool; Calls, Failures uint64; LastCause string; LatencyMs int; Breaker string; Identity string; Pinned string; Probe *probeResult }
func (r *Runtime) modelReport() []byte // compact JSON, at most 2048 bytes, unhealthy first, {"m":[{"n":name,"s":state,"c":calls,"f":failures,"l":ms,"i":identity,"p":"ok|fail|none"}],"more":N}
```
State rule (one function, tested as a table): not bound → `unbound`; identity differs from the pin → `drifted`; breaker open or last probe failed → `unreachable`; failure ratio over the last 20 calls above 0.2 → `degraded`; otherwise `healthy`; no calls and no probe yet → `unknown`.

- [ ] Tests: `TestModelStateRules` (table over the six states), `TestModelReportIsBounded` (200 models give at most 20 entries, at most 2048 bytes, unhealthy first, `more` right), `TestModelReportHasNoSecrets` (no address, token or error text in the output), `TestModelHealthDoesNotChangeDecisions` (the same bundle and inputs give the same answers with the record on or off).
- [ ] Implement: record call outcomes where the leaf calls the evaluator (a counter per evaluator name, no change to the answer path); read `Result.Model` for identity; add the header in `describe()` only when at least one evaluator is declared. Verify `go test -race ./verdict/... ./core/...` and the configdoc diff is empty. Commit.

### Task 2 (FEAT-022.2): Studio receives, bounds and aggregates

**Files:** Create `studio-api/modelhealth.go`, `studio-api/modelhealth_test.go`; Modify `studio-api/fleet.go` (read `X-Verdict-Models` in the same place as adapters), `studio-api/http.go`, `spec/studio-api.openapi.yaml`.

**Consumes:** the header format of Task 1. **Produces:** `GET /v1/models/{name}/health` and `GET /v1/environments/{env}/models`:
```go
type ModelHealth struct{ Name, Environment, State string; Nodes map[string]int; Drift []string; Reported time.Time }
func aggregate(reports []runtimeModels, now time.Time, pollSeconds int) []ModelHealth
```
Worst state wins for the headline (`unreachable` over `degraded` over `healthy`), `Nodes` counts per state, reports older than three poll intervals count as `unknown`; forgotten after a day like runtime reports; at most 2,000 instances as today.

- [ ] Tests: `TestParseModelsHeaderDropsHostileInput` (non-JSON, 1 MiB, control characters, 10,000 entries, duplicate names, bad state values), `TestAggregateWorstStateWins`, `TestStaleReportIsUnknown`, `TestEnvironmentsAreNotMixed`, `TestHealthEndpointsNeedReadPermission` (an identity with a namespace limit sees only models its policies use).
- [ ] Implement and run `go test ./studio-api/... ./spec/...`. Commit.

### Task 3 (FEAT-022.3): The publish-time check

**Files:** Modify `studio-api/environments.go`, `studio-api/models.go`, `studio-api/model.go` (environment setting `modelCheck: warn|block`, default `warn`), `spec/studio-api.openapi.yaml`, `docs/models.md`; tests in `studio-api/models_test.go`.

**Consumes:** `aggregate` from Task 2. A publish or promotion that puts a policy using model M into environment E looks up the state of M in E: `unbound`, `unreachable`, `degraded` or `drifted` on any node gives a warning in the response (`modelWarnings: [{model, state, nodes}]`, also in the audit entry); with `modelCheck: block` the same refuses with code `MODEL_UNHEALTHY` and names the model; `unknown` is a warning and never a block.

- [ ] Tests: `TestPublishWarnsOnUnboundModel`, `TestPublishBlocksWhenConfigured`, `TestUnknownNeverBlocks`, `TestRollbackIsNeverBlocked` (a rollback must always be possible), `TestWarningIsInTheAuditEntry`.
- [ ] Implement; run `go test ./studio-api/...`. Commit.

### Task 4 (FEAT-022.4): Namespace constraints for models

**Files:** Modify `spec/namespaces.schema.json`, `studio-api/namespaces.go`, `docs/namespaces.md` (or the file that documents constraints), tests in `studio-api/namespaces_limits_test.go`.

Constraints gain `models: { forbidExternal: bool, requireOnUnavailable: [mode...] }`. At publish, a leaf in the namespace that uses an external model while `forbidExternal`, or whose `onUnavailable` mode is not in `requireOnUnavailable` (absent means `indeterminate`), is refused with the existing namespace error codes plus `NAMESPACE_MODEL_EXTERNAL` and `NAMESPACE_ON_UNAVAILABLE`; fallback evaluators are checked too (as in Task 5 of stage 1).

- [ ] Tests: one refusal and one acceptance per constraint, one with a fallback, and `TestConstraintAppliesToReferencedPolicies`.
- [ ] Implement; run `go test ./studio-api/... ./spec/...`. Commit.

### Task 5 (FEAT-022.5): Check now

**Files:** Modify `studio-api/modelhealth.go`, `studio-api/http.go`, `studio-api/environments.go`, `verdict/sync.go`, `verdict/modelhealth.go`, `spec/studio-api.openapi.yaml`, `docs/models.md`; tests in both packages.

`POST /v1/environments/{env}/models/check` (permission `write`, no namespace limit) stores a token (a random 16-byte hex) and a time on the environment. The bundle answer for that environment carries `X-Dastur-Probe: <token>`. Verdict probes each bound model (`Probe(ctx)` with a 5 s timeout, all in parallel, at most one probe round at a time) when the token differs from the last one it handled, remembers the token and echoes it as `"t"` in the next models header with a result per model. The call is rate limited to one per environment per 10 seconds.

- [ ] Tests: `TestProbeRunsOncePerToken` (the same token twice probes once), `TestProbeTimeoutIsUnreachable`, `TestProbeNeverBlocksThePoll`, `TestCheckNowIsRateLimited`, `TestCheckNowNeedsPermission`, `TestOldVerdictIgnoresTheHeader`.
- [ ] Implement; run `go test -race ./verdict/... && go test ./studio-api/...`. Commit.

### Task 6 (FEAT-022.6): The Models page, read-only

**Files:** Create `studio-ui/src/models.tsx`; Modify `studio-ui/src/app.tsx` (route and menu), `studio-ui/src/api.ts`, `studio-ui/e2e/models.e2e.mjs`, `docs/studio-ui.md` if it exists.

A list (name, kind, locality, pinned model, version, state per environment with node counts, approval) and a detail view (questions, defaults, history of versions, the nodes behind the state). Names and notes are rendered as text. A user without the permission to read models sees an explaining message, not an error.

- [ ] E2E: the list shows a seeded model with its state; a model name containing `<img onerror>` is shown as text; the detail shows versions. Verify `cd studio-ui && npm run check` and the e2e run.  Commit.

### Task 7 (FEAT-022.7): Edit, approve and check now from the page

**Files:** Modify `studio-ui/src/models.tsx`, `studio-ui/src/api.ts`, `studio-ui/e2e/models.e2e.mjs`.

A form to create or edit a declaration (validated by the API; errors shown by path), the Approve button for an external model (shown only with the review permission, sends the version shown on the page, shows the 409 when the version moved), a "Check now" button per environment (shows `unknown` until the next report, then the result), the warning list of a publish in the publish dialog.

- [ ] E2E: edit stores a new version; approving by the same identity shows SELF_APPROVAL; a stale approval shows the conflict; check now shows a state after a stand-in node reports; a user without write sees no form. Commit.

### Task 8 (FEAT-022.8): The leaf picks a model

**Files:** Modify `studio-ui/src/builder.tsx`, `studio-ui/src/conditions.ts`, `studio-ui/e2e/model.e2e.mjs`.

In the builder an evaluator leaf can pick a declared model; the leaf's `type`, `timeout`, `breaker` and `onUnavailable` are filled from the declaration's `defaults` (copied, never linked: the saved policy holds the values), the classifier labels are offered from the declaration's questions, and an undeclared evaluator keeps working as today.

- [ ] E2E: picking a model fills the defaults and the labels; changing a default stays in the leaf; saving and reopening shows the same values; the policy JSON has no reference to the declaration. Commit.

---

## Self-review

- **Spec coverage:** health in the report and aggregation (1, 2), the fleet-style per-model column (2, 6), publish-time warn or block (3), namespace constraints (4), check now (5), the catalog page, create, version, review (6, 7), defaults copied into leaves (8, which stage 1 left to the UI). `llm` agent rules are already in stage 1. Not here: `openai` and `kserve` (FEAT-023), the `box` Jev question type, Studio-run model tests with recorded samples.
- **Order:** 1 then 2 (needs the header format); 3 and 4 after 2 and 4 is independent of 1 and 2; 5 after 1 and 2; 6 after 2; 7 after 5 and 6; 8 after 6. Runnable in three waves: [1, 4], [2], [3, 5, 6], [7, 8].
- **My calls to confirm:** the health report is a capped second header, not a new endpoint; rollbacks are never blocked; `unknown` never blocks; `modelCheck` is an environment setting.
