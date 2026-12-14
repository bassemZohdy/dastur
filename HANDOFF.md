# Project handoff

## Resume here

Use GitHub `main` and the acceptance criteria in [TODO.md](TODO.md). The
history below records earlier milestones.

- **The backlog is empty: every task is built**
  (TASK-014 to TASK-029, see `CHANGELOG.md`). TASK-015 (rule indexing) is
  built and verified against the conformance vectors and random inputs, but
  no real policy has needed it yet; the index applies only to rule sets of
  8 or more `input.field == constant` rules.
- **TASK-017 is complete.** The CI job `kubernetes-pod` built the real
  images, started kind and brought a `Policy` object to Published in
  [GitHub Actions run 49247882338](https://github.com/bassemZohdy/policy-manager/actions/runs/49247882338),
  where all nine jobs passed, including the browser tests.
- **Verified here only on a developer laptop** (not on a shared Linux
  runner): the benchmark figures of TASK-026 and TASK-015, and the PostgreSQL
  migrations of TASK-021 and TASK-027, which ran against PostgreSQL 16 in
  Docker. The real kube-apiserver test (`TestAgainstKubernetes`) did not run
  locally; it passes in CI.
- **Generated code.** `spec/decisionpb` was regenerated with `protoc` 29.3
  (`protoc -I spec --go_out=. --go_opt=module=github.com/bassemZohdy/policy-manager
  --go-grpc_out=. --go-grpc_opt=module=github.com/bassemZohdy/policy-manager
  spec/decision-api.proto`); `protoc-gen-go` came from the repository's own
  `google.golang.org/protobuf` v1.36.12 and `protoc-gen-go-grpc` is v1.5.1.
  The result matched the earlier hand edits.
- **Known gaps recorded in `docs/security-review.md`:** namespace limits are
  not rechecked when a referenced policy changes; a configuration change that
  switches review off is not in the audit log; the operator's role can patch
  Policy objects.
- **Flaky tests are fixed.** `e2e.TestGradualRolloutAcrossRuntimes` took the
  time of a round for movement, and `mirror.TestKeepsOnlyWhatIsSigned`
  assumed that a served bundle is already saved (the mirror serves first and
  saves a moment later, which is fine). Both now pass 12 and 25 times in a
  row with the CPU saturated. `operator.TestOperatorGoesThroughReview` failed
  once under load with an expired token and passed 10 of 10 afterwards; if it
  returns, look at the lifetime of the test issuer's tokens. `spec/validate.sh`
  fails locally on macOS system Ruby 2.6 for `single-rule-no-default.yaml`;
  CI passes it.
- **Import, export and examples** are new: [docs/import-export.md](docs/import-export.md)
  and [examples/](examples/README.md). Import validates against the target
  Studio, so a policy that refers to another needs that one published there
  first (`project-guardrail` after `company-guardrail`).
- **Running the demo natively** (no Docker): build `studio`, `verdict` and
  `pmdemo`, start Studio with `PM_STUDIO_REGISTRY_STORE=memory` and a token
  and Verdict against it with the same settings as `deploy/compose.yaml`,
  then `pmdemo seed` and `pmdemo try`.

## Status

- **Phases 0 to 5 are complete** and recorded in `CHANGELOG.md`
  (TASK-001 to TASK-003, TASK-009, FEAT-004 to FEAT-008).
  `TODO.md` tracks the remaining work. On 2026-12-13 the owner settled
  ADR-017 to ADR-040 (see "For the owner to decide"). All six jobs passed in
  the [CI run on `main`](https://github.com/bassemZohdy/policy-manager/actions/runs/49101179642),
  including the Compose quickstart, the Studio browser test, and the
  operator test against a Kubernetes API server and etcd.
- What exists: the evaluation core and bundles (`core/`), Verdict with HTTP
  and gRPC (`verdict/`), Studio with its Registry and API (`studio-api/`), the
  web UI (`studio-ui/`, built into the Studio binary), the Compose quickstart
  with three demo policies (`deploy/`), end-to-end tests (`e2e/`), and the
  benchmark with its first baseline (`bench/`).
- The nine Phase 1 exit criteria are each covered by an automated test or, for
  the benchmark, by `bench/BASELINE.md`.

- Phase 2 (FEAT-005) was eleven tasks. FEAT-005.1, Verdict starting from a local bundle file
  (`verdict.sync.bundleFile`, `verdict.sync.saveBundle`) and batch decide over
  HTTP and gRPC (off by default, `...endpoints.batch`). FEAT-005.2, the combinators
  permit-overrides, priority, sum and max. Their semantics were chosen in
  `spec/policy.md` without an ADR and are for the owner to confirm: the rank
  order of permit-overrides, `priority` as an integer on a child with
  document order among equals, sum and max evaluating every child and turning
  any INDETERMINATE child into INDETERMINATE, and sum joining reasons with
  `; ` and concatenating obligations. FEAT-005.3, decision tables (`kind: table`
  as a policy body). Also for the owner to confirm: a cell is a boolean
  expression in the policy language, `priority` is a number on the row (not
  an order over output values, as in DMN), `collect` returns the list of
  outcomes with no built-in aggregation, and an ambiguous `unique` table is
  INDETERMINATE with the new cause `AMBIGUOUS_MATCH`. The Studio form edits a
  table cell by cell since FEAT-005.10. FEAT-005.4, saved test
  cases that gate a publish (`TESTS_FAILED`), version diff and rollback in
  the Studio API and UI, and the `pm` command line (`cli/README.md`). Choices
  to confirm: test cases are stored per policy beside it, not per version and
  not in the bundle; a rollback replaces the draft and is published as a new
  version through the same gate; `pm` reads `POLICY_STUDIO_URL` and
  `POLICY_STUDIO_TOKEN`. FEAT-005.5, the audit log (`GET /v1/audit`, the
  Activity list in the UI) and `log.redact` in the policy. To know: until
  FEAT-005.7 brings named identities, the actor of every audit entry is
  `api-token` (or `anonymous` without authentication), so the log says what
  and when but cannot tell two people apart. Redaction is part of the policy
  document, not of Verdict's configuration; that is a choice to confirm. FEAT-005.6,
  signed bundles: Studio signs each bundle it serves with an Ed25519 key
  (`studio.signing.privateKey`), Verdict accepts only bundles signed by a key
  in `verdict.sync.trustedKeys`, and `pm keygen` makes the pair
  (`deploy/README.md`, "Signed bundles"). TASK-018 makes verification the
  default, and the unsigned Compose demo explicitly sets `sync.allowUnsigned`.
  TASK-010 adds signed bundle sequences for rollback protection.
  FEAT-005.7, authentication: `jwt`
  and `mtls` on Verdict's decision interfaces, `oidc` for Studio with the
  five roles enforced from `spec/roles.yaml`, and sign-in in the UI
  (`deploy/README.md`, "Sign-in and roles"). To know: it was tested against a
  test issuer written for the tests, never against a real identity provider
  (Keycloak, Entra ID, Okta); the UI keeps the ID token in session storage
  and there is no token refresh, so a session ends when the token expires;
  the shared token and mode `none` still exist and act as `admin`; mTLS
  accepts every certificate of the configured CA. FEAT-005.8, environments:
  `studio.environments` lists them in order, a publish reaches the first,
  `POST /v1/policies/{id}/promote` (History tab, `pm promote`) moves a
  version on, each environment has its own bundle and a Verdict with
  `sync.environment` takes no other. Custom profiles are stored in the
  Registry through `PUT` and `DELETE /v1/profiles/{id}`. To know:
  `studio.environment` was replaced by `studio.environments`, which stops a
  Studio that still sets the old name; custom profiles have an API and no
  editor in the UI; one bundle key opens every environment's bundle unless the environment has keys of its own (TASK-011); and
  the Compose quickstart still has one environment. FEAT-005.9, distribution
  and operations: Studio offers `GET /v1/bundles/events` (SSE, off by
  default) and Verdict listens with `sync.push.enabled`, then pulls as
  always; polling never stops. Verdict describes itself in headers of the
  bundle request and Studio shows the fleet at `GET /v1/runtimes` and on the
  Runtimes page. `listen: unix:/path` works on every interface. Measured in
  `e2e.TestNotificationAndPollingFallback`: about 0.1 to 0.25 s with
  notification, under the 2 s poll interval with the stream cut. To know:
  the Compose quickstart does not switch notification on; there is no limit
  on open notification streams; the fleet view is as old as each runtime's
  last request. FEAT-005.10, authoring quality: `(*core.Policy).Analyze`
  reports rules that never match, unreachable rules, and overlaps, conflicts
  and gaps of tables as warnings (codes in `spec/policy.md`), and Studio
  adds them to every validation; the UI lists them before publish and asks
  before publishing with one. A rule's condition is built from controls when
  it is comparisons joined by `&&`, and a decision table is edited cell by
  cell (`studio-ui/src/builder.tsx`). To know: the analysis only reads such
  comparisons over fields with a declared type, so silence is not proof; a
  condition with `||` stays an expression in the UI; nested rule sets are
  edited in the raw view. FEAT-005.11, the security review:
  `docs/security-review.md` lists thirteen findings (nine fixed, one
  mitigated with a startup warning, two fixed afterwards as TASK-010 and TASK-011,
  one accepted) and names the tests that verify NFR-3, NFR-4, NFR-5 and
  NFR-7. Behaviour that changed with it: Studio wants
  `Content-Type: application/json` on a request body, refuses
  state-changing requests that a browser sends for another site, and with
  `auth.mode: none` on loopback answers only requests addressed to
  `localhost` or a loopback address; an internal error no longer carries
  its cause to the caller (the log has it); a bundle key is at least 16
  characters; a Unix socket open to every local user needs authentication
  or the acknowledgment; Verdict cuts off stalled and idle connections;
  notification streams are limited (`...push.sse.maxStreams`).

## Not verified

- The mirror has yet to be tested across regions. The operator runs as a
  pod in CI since TASK-017.
- [Ecosystem verification](docs/ecosystem.md#what-remains-unverified) also
  tracks package publication, analytics at scale, and other limits.
- The benchmark ran on a shared 4-core cloud VM with the load generator in the
  same process. It is a baseline to compare against, not a sizing figure.

## For the owner to decide

Settled on 2026-12-13:

- **ADR-017 to ADR-036 and ADR-038 are Accepted.** Each ends
  with "Owner's decisions (2026-12-13)", which settles its open points.
  Most open points are "not now"; the ones wanted are backlog tasks.
- **ADR-037, ADR-039 and ADR-040 are decided but stay Proposed**
  until the code follows: the decision id returned to the caller (TASK-019), and the Java package,
  Maven group and CRD group under bassem.dev (TASK-020). Each task's last
  step is accepting its record.
- **Cedar is not planned.** ADR-017 decision 3 was reworded before
  acceptance: if Cedar is added it is an evaluator leaf, and where it runs
  is decided with the use case.
- **Performance targets.** Above 100 rules, the in-process target is p50
  under 3 µs per rule evaluated (README section 5.10). The cheaper fixes
  come first (TASK-026); rule indexing (TASK-015) waits for a real policy
  that needs it.
- **Secrets.** FR-7.4 and ADR-007 now say environment variables and
  mounted files only; a secret store is reached through its file mount.
- **ADR-041 (D37)**, the choices made without a record, was decided by the
  owner with three changes: `onChildIndeterminate` gains a stated outcome
  beside skip and propagate (amends ADR-011, TASK-029), saved test cases
  belong to a version (TASK-027), and a non-loopback operations interface
  needs the acknowledgment (TASK-028). It stays Proposed until they land.

## Working locally

Run `bash .todo/check.sh` from the repository root: backlog lint, all Go tests
and spec validation. Set `PM_TEST_DATABASE_URL` to a scratch PostgreSQL
database to include the PostgreSQL adapter of the Registry; without it those
tests are skipped. Narrower runs:

```
go test ./core/conformance/ -v         # both vector layers on the built-in engines
go test ./verdict/ -v                  # Verdict, including vectors through HTTP and gRPC
go test ./studio-api/ -v               # Studio, including vectors through the test run
go test ./e2e/ ./deploy/... -v         # the two components together, and the demo
go run ./config/cmd/configdoc          # regenerate docs/configuration.md
go run ./bench/cmd/pmbench -h          # the benchmark (bench/README.md)
```

The UI: `cd studio-ui && npm ci && npm run check`. After changing anything
under `studio-ui/src`, run `npm run build` and commit `studio-api/ui/dist`
with it; CI fails when they differ. `npm run e2e` drives a real Studio in
Chromium and needs Playwright (see `studio-ui/README.md`).

Regenerating `spec/decisionpb` needs `protoc` with the Go plugins; the command
is at the top of `spec/decision-api.proto`.

## Where to start next

Phases 0 to 2 are finished, and so is TASK-010: every bundle Studio builds
carries a sequence per environment, and a Verdict that verifies signatures
refuses a bundle that is not newer than its active one (ADR-022, Proposed;
`sync.acceptOlderBundles` is the way out after a Registry restore). To
know: Studio now writes manifest version 2, which Verdicts of earlier
builds do not read, so Verdicts are upgraded first; a Verdict that never
saw the newer bundle still accepts an old one.

TASK-011 is finished too: `studio.interfaces.bundles.environmentKeys` gives
an environment bundle keys of its own.

FEAT-006 (Phase 3) is decomposed into ten tasks. FEAT-006.1 is done: a
version published in mode `shadow` is evaluated and logged by Verdict next
to the version that keeps answering (Studio keeps that version in the
bundle), a policy with only shadow versions answers that it gives no
verdict, and `advisory` answers with `trace.mode: advisory` (ADR-023,
`spec/policy.md` "Modes"). Decision records of shadow evaluations carry
`shadow` and `answered`; the metric is `verdict_shadow_decisions_total`.
To know: Verdicts of earlier builds reject a bundle that holds a shadow or
advisory policy, so they are upgraded before one is published.

FEAT-006.2 is done: a policy names a namespace in the field `namespace`
(fixed at creation), `studio.namespaces.file` declares the namespaces and
what each requires (`spec/namespaces.schema.json`, example in
`spec/examples/namespaces.yaml`), a draft that breaks a constraint is
invalid and cannot be published, and a role can be limited to one
namespace as `role@namespace` (ADR-024). Constraints are checked at
publish and not at promotion.

FEAT-006.3 is done: with `studio.review.required`, or `review: required`
on a namespace, a publish or a promotion answers 202 with a review, and
the approval of a second person with the `review` permission carries it
out (`studio-api/reviews.go`, ADR-025). The approver is neither the one
who asked nor an author of the draft; saving the draft makes the request
outdated. Review needs `auth.mode: oidc`. Reviews are in `pm_reviews`
(a new migration) and in the UI under History and Reviews.

FEAT-006.4 is done: with `verdict.decisionLog.ship.enabled`, Verdict
sends its decision records in batches to `POST /v1/decisions` of Studio
(`verdict/ship.go`), off the decision path and best effort; with
`studio.decisions.enabled`, Studio keeps them (`studio-api/decisions.go`,
table `pm_decisions`, a new migration), removes those older than
`studio.decisions.retention`, and shows them on the Decisions page with
filters and the trace of one (ADR-026). Every decision record now has an
`id`. Reading decisions needs the permission `audit`. The Compose demo
switches both sides on.

FEAT-006.5 is done: `POST /v1/policies/{id}/replay` evaluates a version,
the draft or an unsaved document against the stored inputs of the policy
and lists the decisions whose answer would change
(`studio-api/replay.go`, ADR-026). Decisions without an input or with
redacted values are skipped and counted. The UI has it in the Test tab
as "What if". It needs the permission `audit` and the decision store.

FEAT-006.6 is done: in the environments listed in
`studio.distribution.rollout.initialShare` a publish or promotion first
reaches a share of the runtimes, chosen by a bucket of the instance id
(`studio-api/rollout.go`, ADR-027). `POST /v1/environments/{environment}/rollout`
raises the share (100 ends the rollout), and
`POST /v1/environments/{environment}/rollback` makes the versions from
before active again in a new bundle for every runtime; without a rollout
it undoes the newest deployment. Both need `publish` without a namespace
limit and do not wait for review. New table `pm_rollouts`, new column
`pm_deployments.removed` (one migration). The UI has both on the
Runtimes page; `studio-ui/e2e/rollout.e2e.mjs` and
`e2e/rollout_test.go` cover them.

FEAT-006.7 is done (ADR-028): outcome types are registered in Studio
(`/v1/outcome-types`, table `pm_outcome_types`, `studio-api/model.go`)
and named by policies with `outcomeType.ref`; Studio writes the
definition into the version at publish. A child of a rule set can be
`{ kind: policy, policy, use: rules|answer }`; `core/link.go` resolves
references within one bundle and refuses cycles, and `bundle.Load` and
Studio's `compileTx` go through it. `onIndeterminate: escalate` answers
with the new status `ESCALATE` (`core.Escalate`). The trace nodes gained
fields in `spec/output.schema.json` and `spec/decision-api.proto`
(regenerate with protoc 29.3, `-I spec`). Vectors:
`spec/conformance/policy/{escalate,references,shared-outcome-type}.yaml`.
The UI has all three in the policy form; `studio-ui/e2e/model.e2e.mjs`
and `e2e/model_test.go` cover them. A change that would leave an
environment with a bundle that cannot load is now refused with 409.

FEAT-006.8 is done (ADR-029): with
`verdict.interfaces.http.adapters.authzen` on, Verdict serves
`POST /access/v1/evaluation` and, with `endpoints.batch`,
`POST /access/v1/evaluations` (`verdict/authzen.go`). The policy comes
from `interfaces.http.authzen.policy` or `.policies` (by resource type);
the decision is true for the open decision or the value true.
`spec/authzen.md` is the mapping and what it loses. Not run against the
AuthZEN interoperability suite.

FEAT-006.9 is done: `log.level` is marked `x-reloadable` in the config
schema. Both binaries run `Config.ReloadLoop` (`config/reload.go`), which
reads the configuration again on SIGHUP and when the config file changes
(looked at every 5 s), sets the level the loggers share
(`Config.LogLevel`), logs the change, and warns for every other option
that differs that it changes only at a restart. An invalid configuration
changes nothing. To make another option reloadable: mark it in the
schema and add a case in `Config.Reload`.

FEAT-006.10 is done and closes Phase 3: `e2e/phase3_test.go` runs the
exit scenario with three people (author, publisher, reviewer), a staging
runtime and two production runtimes, and checks the audit log entry by
entry. An approval performs the change, so the audit log has the change
first and the approval right after it.

FEAT-007 (Phase 4) is decomposed into FEAT-007.1 to FEAT-007.7 in
`TODO.md`.

FEAT-007.1 is done (ADR-030, D26, Proposed): a rule set can hold an
evaluator leaf (`kind: evaluator`, with `evaluator`, `type`, a required
`timeout`, optional `params` and `breaker`). The contract is
`core/evaluator` (Evaluator, Resolver, Registry, and Scripted for tests).
Core calls a leaf in `askLeaf` (`core/eval.go`) with the timeout and the
circuit breaker; failure, timeout and an open circuit are INDETERMINATE
with the causes `EVALUATOR_ERROR`, `EVALUATOR_TIMEOUT` and
`EVALUATOR_UNAVAILABLE`. `core.Options.Evaluators` decides how strict
compile is: Verdict always passes a registry (empty unless
`verdict.Options.Evaluators` is set), so a bundle naming an evaluator it
does not have is refused; Studio passes none by default, checks the form
only, and a test run there gets `EVALUATOR_UNAVAILABLE`. Nothing yet
builds evaluators from configuration: that is FEAT-007.2. The vectors
are `spec/conformance/policy/evaluators.yaml`, answered by the scripted
evaluators of `conformance.Evaluators()`. Open: stubbed leaf answers for
Studio test runs and saved test cases, and replay of decisions with a
leaf (see ADR-030, open points).

FEAT-007.2 is done (ADR-031, D27, Proposed): the package `evaluators`
builds a runtime's evaluators from the file named by
`verdict.evaluators.file` / `studio.evaluators.file`
(`spec/evaluators.schema.json`, example `spec/examples/evaluators.yaml`)
and asks them over HTTP in one of three protocols: `http` (the evaluator
protocol), `opa` (Data API) and `dmn` (Camunda 7 evaluate call).
`spec/evaluator-protocol.md` is the contract and what each mapping
loses. An evaluator can implement `evaluator.ParamChecker`, which Core
calls at compile (`EVALUATOR_PARAMS`). `TestAgainstOPA` runs against a
real `opa` when `PM_TEST_OPA` or the PATH has one (CI builds it in the
job `external-engines`); the DMN mapping has only a stand-in server.

FEAT-007.3 is done (ADR-032, D28, Proposed): a classifier leaf with a
`classify` part (`text`, `labels` with `atLeast` and `then`) is decided
in Core (`askLeaf`): the evaluator gets `Request.Text` and `Labels`,
returns `Result.Scores`, and the first threshold reached fires. The
trace node has `scores` (output schema, proto field 12). Over HTTP the
evaluator protocol carries `text`/`labels` and `scores`. Vectors:
`spec/conformance/policy/classifier.yaml`. The form edits labels and
thresholds. Not done: a mapping onto a specific model server's API.

FEAT-007.4 is done (ADR-033, D29, Proposed): Core refuses an agent leaf
that is not last in a first-match rule set (`AGENT_ORDER`) and a policy
with one in mode enforce without `agentEnforcement` (`AGENT_MODE`).
Studio compiles with `core.Options.AgentReviewPending`, which makes that
a warning; `publishTx` returns `errAgentReview` for such a draft unless
it runs for an approval, `RequestPublish` then stores a review also where
review is not required (needs `auth.mode oidc`, `Service.PeopleKnown`),
and the approval stamps the record into the version. `draftOf` drops the
record when a draft starts from a version. Nothing calls a real agent
yet: an agent is an evaluator of type agent in the evaluators file,
speaking the evaluator protocol.

FEAT-007.5 is done (ADR-034, D30, Proposed): two more adapters on the
decision service. `verdict/extauthz.go` serves Envoy's
`envoy.service.auth.v3.Authorization/Check` on the gRPC listener when
`interfaces.grpc.adapters.extAuthz` is on (policy from the context
extension `policy` or `interfaces.grpc.extAuthz.policy`; the decision is
in dynamic metadata under `policy_manager`). `verdict/guardrail.go` serves
`POST /guardrail/v1/check` when `interfaces.http.adapters.guardrail` is on
(policy by `stage`). `verdictOf` is the one yes/no rule of all adapters,
and an advisory policy now answers yes with its word as advice, also in
the AuthZEN adapter. Contracts: `spec/ext-authz.md`,
`spec/guardrail-webhook.md`. The module depends on
`github.com/envoyproxy/go-control-plane/envoy`, which moved gRPC and
protobuf forward. Not run behind a real Envoy or a gateway product.

FEAT-007.6 is done (ADR-035, D31, Proposed): package `embedded` is the
library mode. `Manager.Load` repeats the checks of `verdict/sync.go`
`activate` (signature, environment, sequence); a new check has to go into
both. `service.Permits` and `service.Verdict` are the yes/no rule, moved
from `verdict` so both use it. `embedded/embedded_test.go` runs the
policy vectors through the public API; `docs/embedding.md` is the guide.

FEAT-007.7 is done and closes Phase 4: `e2e/phase4_test.go` runs the exit
scenario with an agent that is an HTTP service of the test, named in an
evaluators file that Studio and Verdict both read. Reading stored
decisions needs the permission `audit`, which the reviewer role has and
the author role does not.

FEAT-008 (Phase 5) is decomposed into FEAT-008.1 to FEAT-008.7 in
`TODO.md`.

FEAT-008.1 is done (ADR-036, D32, Proposed): `mirror/` is a third
component with its own section in the config schema (`config.Mirror`,
`PM_MIRROR_*`) and its own binary and Dockerfile. It passes every bundle
request to its upstream and answers from memory (and `cache.dir`) when
the upstream fails; `docs/mirror.md` is the guide. `e2e/images_test.go`
checks that each Dockerfile copies every package its binary imports: the
Verdict and Studio images had missed `evaluators/` since FEAT-007.2.

FEAT-008.2 is done (ADR-037, D33, Proposed): `sdk/` holds the SDKs and
their conformance harness. `sdk/harness_test.go` (package `sdk` of the
main module) starts a Verdict and runs the policy vectors through each
SDK's driver program; `sdk/README.md` has the driver protocol. `sdk/go`
is a module of its own, so `go test ./...` at the root does not reach
it: `sdk/check.sh` (called by `.todo/check.sh`) runs each SDK's own
tests. `PM_SDK_REQUIRE` turns a missing toolchain from a skip into a
failure.

FEAT-008.3 is done: `sdk/typescript` (fetch only; its tests and driver
import the TypeScript source, which needs Node.js 22.18) and `sdk/java`
(Java 11, `java.net.http`, its own JSON in `Json.java`; tests are a
program with a main method, compiled by `build.sh` with javac alone,
and `pom.xml` packages the jar). All four SDKs pass the harness.

FEAT-008.4 is done (ADR-038, D34, Proposed): `pm sync DIRECTORY`
(`cli/sync.go`, guide `docs/gitops.md`). Package `studioclient` now
holds the client of Studio's API that the command line uses:
`Compare` says how a document differs from Studio, `Apply` saves the
draft, the test cases and asks to publish, and does nothing when Studio
already has it. A publish answered with 202 is a review, not a version:
`pm publish` used to print it as version 0. The comment of a publish is
now written to its audit entry (`details.comment`) when no review is
needed.

FEAT-008.5 is done (ADR-039, D35, Proposed): `operator/` is a fourth
configured component (`config.Operator`, `PM_OPERATOR_*`) with its own
binary and Dockerfile; the CRD and the deployment are in
`deploy/kubernetes/`, the guide is `docs/kubernetes.md`. It calls the
Kubernetes REST API directly (`operator/kube.go`), not through
client-go. `operator/kubetest_test.go` is a stand-in API server for the
ordinary tests. `TestAgainstKubernetes` runs against a real
kube-apiserver and etcd when `PM_TEST_KUBE_APISERVER` and
`PM_TEST_ETCD` name them (CI job `kubernetes`; etcd is built from
`operator/testdata/etcd`, a module of its own). The operator has never
run as a pod.

FEAT-008.6 is done (ADR-040, D36, Proposed): feedback analytics
(`studio-api/analytics.go`, guide `docs/analytics.md`). The evaluator
names the rules an outcome comes from in `core.Output.DecidedBy`, which
is not serialised with the output; Verdict writes it on the decision
record as `decidedBy`. `GET /v1/policies/{id}/analytics` counts from
the stored records; `PUT` and `DELETE /v1/decisions/{decision}/override`
keep the note that a person decided otherwise (store methods
`PutOverride`, `Override`, `Overrides`, `DeleteOverride`; PostgreSQL
table `pm_overrides`, removed with the decisions by `PurgeDecisions`).
The UI has an Analytics tab on a policy and an override form on a
decision. Records of runtimes before this change have no `decidedBy`
and are attributed only when one rule fired.

FEAT-008.7 is done and closes Phase 5: `docs/ecosystem.md` says how the
mirror, the SDKs, GitOps, the operator and the analytics fit together,
what was verified and what was not.
