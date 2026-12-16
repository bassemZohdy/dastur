# Changelog

Format: [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). There is no release yet, so everything is under Unreleased (the `VERSION` file says 0.1.0). Dates are YYYY-MM-DD; the work ran from 2026-12-09 to 2026-12-15.

## [Unreleased]

### Added

- **Phase 1, the MVP.** The evaluation core and immutable, content-addressed bundles; Verdict (HTTP, gRPC, operations interface, hot swap, last-known-good bundle); Studio with its Registry, API and web UI; externalized configuration with built-in profiles; explicit, configurable defaults (default-deny for security rules); a conformance suite with two vector layers and a differential runner; Docker Compose quickstart with three demo policies; a benchmark and its baseline.
- **Phase 2, the production core.** Offline start and batch decide; the combinators permit-overrides, priority, sum and max; decision tables; saved test cases that gate a publish; version diff and rollback; the audit log and log redaction; signed bundles with rollback protection and per-environment keys; JWT and mTLS for the decision interfaces; OIDC sign-in with five roles; environments with promotion; bundle notification over SSE and the fleet view; Unix socket listeners; static analysis warnings; the visual condition builder and table editor; the `pm` command line; a security review with its fixes.
- **Phase 3, governance and lifecycle.** Shadow and advisory modes; namespaces and their constraints; review and approval; the decision store, explorer and replay ("what if"); gradual rollout and environment rollback; shared outcome types, policy references and `escalate`; the AuthZEN adapter; reloadable log level.
- **Phase 4, pluggable evaluators.** Evaluator leaves over HTTP, OPA and DMN; classifier leaves; agent leaves with reviewed enforcement; Envoy ext_authz and guardrail webhook adapters; the in-process library.
- **Phase 5, scale and ecosystem.** The bundle mirror; client SDKs for Go, Python, TypeScript and Java; GitOps with `pm sync`; the Kubernetes operator; feedback analytics.
- **Afterwards.** OpenTelemetry tracing; rule indexing; namespace limits on evaluators; review per environment; retiring policies; the decision id in answers; import and export in Studio, `pm` and the UI; an overview page; ready-made examples in `examples/`; Java package, Maven group and CRD group under `bassem.dev`.
- Forty-one decision records in `docs/adr/`, all Accepted.
- **FEAT-021** (feat): Model management, stages 0 and 1. Models are declared in Studio (`spec/model.schema.json`, `core/model`), versioned, and shipped in the signed bundle only where a policy uses them; bindings stay in the node's evaluators file, which now reloads on SIGHUP or file change (a retyped binding or one whose parameters no longer pass is refused, a removed one makes its leaves unavailable). Evaluator leaves gain `onUnavailable` (`indeterminate` by default, `skip`, `fixed`, `fallback`); namespaces constrain it. The `systemone` protocol reaches TypeSafe AI's Jev from its published API, pinned to a versioned model id with a drift check, written from the documentation, tested against a stand-in server and once against the real API (`TestSystemOneLive`, opt-in). External models need a recorded approval by a second person through `POST /v1/models/{name}/approve-external`. Traces name the model and its version. `GET/PUT /v1/models`, `dastur models`, `dastur sync`, export and import carry declarations; a model edit is checked against the policies that use it. Docs: `docs/models.md`, ADR-046 to 048 (Proposed). Includes: FEAT-021, FEAT-021.1, FEAT-021.2, FEAT-021.3, FEAT-021.4, FEAT-021.5, FEAT-021.6, FEAT-021.7, FEAT-021.8, FEAT-021.9.

### Fixed

- **FEAT-010** (fix): The three open gaps of the security review are closed. A change to a policy that others refer to, or a promotion, is refused when it would break the namespace constraints of a referrer or of the promoted policy (shadow versions and uncompilable referrers included); a start that finds the review settings changed writes an audit entry (`config.review.changed`); and a ValidatingAdmissionPolicy limits the operator's patch of a `Policy` to `metadata.finalizers` (Kubernetes 1.30 or later). Includes: FEAT-010.1, FEAT-010.2, FEAT-010.3.
- **FEAT-014.1** (docs): Package, image and domain names re-checked on 2026-12-15 (ADR-014). The npm name `policy-manager` of the TypeScript SDK is taken and needs a new name before the first publish.

### Verified

- **FEAT-009.1** (test): The bundle mirror across two regions, behind a round-robin balancer, with a long Studio outage, a flapping link, a chained mirror and a rogue upstream, in-process with fault-injecting proxies; every promise of `docs/mirror.md` held. The tests found a data race in the mirror (a kept bundle's signature was rewritten in place), now fixed.
- **FEAT-009.4** (bench): `pmbench` scenarios `analytics` and `examples`. On a laptop with PostgreSQL 16: a report over 50,000 rows takes about 1 s at p50; rule indexing pays above about 100 rules (2.5x to 7.3x at 100, 10.9x to 27.7x at 10,000). Not the final baseline. Includes: FEAT-009.5, FEAT-009.7.
- **FEAT-009.5** (feat): Verdict sends trace context on bundle pulls and decision shipping, `tracing.protocol: grpc` exports OTLP over gRPC, and a CI job checks the spans in a real OpenTelemetry Collector (run by hand once; the job has not run on GitHub). With a short `sync.interval` every poll is a `bundle.sync` span.
- **FEAT-009.7** (test): Operator scale test (2,000 objects, 4 requests to Studio and 2 writes to the API server per object) and an API server outage test; the `kubernetes-pod` job runs on Kubernetes 1.36.1 and 1.37.0 (no node image exists for 1.38).
- **FEAT-013.1** (feat): Custom profiles are exported and imported (`--profiles`, `includeProfiles`); namespaces and environments are exported read-only and an import warns about differences. The export envelope now ignores unknown top-level members, which older importers rejected.
- **FEAT-014.2** (ci): A manual release workflow with a dry run and an environment gate; nothing is published without the owner's approval (`docs/releasing.md`).

- **FEAT-011.2** (docs): `spec/admission.md`, the contract of the Kubernetes admission adapter, from ADR-042 and the owner's decisions; not yet built.
- **FEAT-017.1** (feat): Adapter behavior (`onShadowOnly`, `onIndeterminate`, `onEscalate`) is read from platform configuration for AuthZEN, guardrail and ext_authz, and logged at start. The defaults of these three adapters stay as they were (a no); the new adapters will default to the owner's choices (`docs/adapter-behavior.md`).
- **FEAT-016** (perf): The operator finds a policy's owning object through an index instead of scanning the cache, so a full pass over 2,000 objects takes about 2 s instead of 16 s and grows linearly.
- **FEAT-009.6** (test): The DMN leaf runs against a real engine (Operaton, the open fork of Camunda 7) in CI. The engine needs a `historyTimeToLive` on every decision; the test tables carry it.
- **FEAT-011.3** (feat): `POST /admission/v1/review`, the Kubernetes admission webhook adapter, off by default, with the authentication of the listener, a policy by resource, and the shadow, INDETERMINATE and ESCALATE answers set as in `docs/adapter-behavior.md` (allow, error, error by default). Not yet tried against a real cluster.
- **FEAT-012.2** (feat): `POST /v1/data/{path}`, an OPA-compatible decision endpoint, off by default, a path table, a result shape per path and OPA's error envelope. A shadow-only policy answers no unless the platform allows it. No OPA client has run against it yet.
- **FEAT-017.2** (feat): A policy or namespace can carry `adapters` settings for what each adapter answers its caller; they are signed with the policy, edited in Studio and overridden by platform configuration. A namespace default is copied into the version when it is published.
- Changed: the operator's scale-ratio test now runs alone in CI (`DASTUR_TEST_SCALE_LINEAR=1`), because it failed now and then beside other test packages.
- **FEAT-011.4** (test): About 70 request vectors for the admission adapter, every row of the mapping in `spec/admission.md`.
- **FEAT-012** (feat): Includes FEAT-012.3 and FEAT-012.4. The OPA-compatible endpoint has 42 conformance vectors, a test that runs the `opa` binary against it (written without the binary at hand, not yet run) and a guide, `docs/opa-compatibility.md`. The `adapters.opa` setting of a policy reaches it.
- **FEAT-017** (feat): Includes FEAT-017.3. Verdict logs which adapter settings come from platform configuration and warns when an override widens an answer, a decision record says which setting decided a shadow-only, INDETERMINATE or ESCALATE answer, and the fleet view shows each instance's adapter behavior.
- **FEAT-011** (feat): Includes FEAT-011.5. The admission webhook is tried in a real kind cluster (1.36.1): a pod with the `owner` label is admitted, one without is refused with the policy's reason, dry-run and `failurePolicy` behave as documented, and mTLS and a bearer token both authenticate the API server's call. `docs/kubernetes.md` has the guide and a manifest. JWT, Kubernetes 1.37, several replicas and certificate rotation are not tried.

### Proposed

- **FEAT-011.1** (docs): ADR-042 (Kubernetes admission adapter), ADR-043 (OPA-compatible endpoint) and ADR-044 (policy importers) are written and wait for the owner's decisions. Includes: FEAT-012.1, FEAT-013.3.

### Changed

- **FEAT-019** (rename): The project is called Dastur (ADR-045). Go module `github.com/bassemZohdy/dastur` (the repository stays under the owner's account), environment prefix `DASTUR_`, command `dastur`, CRD group `dastur.dev`, Java group and package `dev.dastur`, artifact prefix `dastur-`, SDK packages `dastur`, protobuf package `dastur.decision.v1`, wire format ids `dastur.export/v1` and `dastur.rules/v1`, PostgreSQL tables `dastur_*`. Nothing was published under the old name, so nothing migrates. Accepted ADRs keep the old name and carry a note in their status line. Includes: FEAT-014.5 (the TypeScript SDK is `dastur`; the release workflow no longer stops on that name).
- The project has a logo: an open book with the rules on the left page and the verdict ring on the right (`docs/assets/logo.svg`, notes in `docs/assets/README.md`). Studio uses a simplified version as its favicon and next to its name; the README shows the lockup with the outlined wordmark (`docs/assets/logo-horizontal.svg`, wordmark files in Latin and Arabic, light and dark).
- Verdict requires a trusted bundle signature by default; the Compose quickstart opts out explicitly.
- Saved test cases belong to a version, and a non-loopback operations interface needs an explicit acknowledgment.
- Documentation: the diagrams are SVG, drawn by archgram from `docs/diagrams/`; the README status is a list; `docs/README.md` indexes the guides and `docs/development.md` holds the working notes. The handoff note and the plan documents were removed, since the documentation describes the current state (2026-12-15).

### Verified

All nine jobs of the CI run on `main` pass, including the Compose quickstart, the Studio browser tests and the operator as a pod in a kind cluster. What is not verified is listed in [docs/ecosystem.md](docs/ecosystem.md#what-remains-unverified) and [docs/development.md](docs/development.md#known-limits).
