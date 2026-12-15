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

### Changed

- Verdict requires a trusted bundle signature by default; the Compose quickstart opts out explicitly.
- Saved test cases belong to a version, and a non-loopback operations interface needs an explicit acknowledgment.
- Documentation: the diagrams are SVG, drawn by archgram from `docs/diagrams/`; the README status is a list; `docs/README.md` indexes the guides and `docs/development.md` holds the working notes. The handoff note and the plan documents were removed, since the documentation describes the current state (2026-12-15).

### Verified

All nine jobs of the CI run on `main` pass, including the Compose quickstart, the Studio browser tests and the operator as a pod in a kind cluster. What is not verified is listed in [docs/ecosystem.md](docs/ecosystem.md#what-remains-unverified) and [docs/development.md](docs/development.md#known-limits).
