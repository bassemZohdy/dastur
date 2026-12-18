# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-009** · P1 · high · Verify what is built against the real thing
  - Done when: `bash .todo/check.sh` passes and every item of "What remains unverified" in docs/ecosystem.md is verified or a stated known limit
  - Links: Ref: docs/ecosystem.md · Lane: verification
  - [ ] **FEAT-009.2** · high · OIDC against Keycloak and one cloud identity provider, and a token refresh in the UI
    - Done when: `npm run e2e` in studio-ui signs in through a Keycloak container and refreshes before expiry
    - Links: Ref: tier=strong; files=studio-api/auth.go,studio-ui/src; docs=deploy/README.md · Depends: FEAT-010
    - State: next: decompose
  - [ ] **FEAT-009.3** · mid · AuthZEN interoperability suite, Envoy with ext_authz, and one agent gateway with the guardrail webhook
    - Done when: `go test ./verdict/...` passes and a CI job runs the AuthZEN suite and an Envoy container
    - Links: Ref: tier=strong; files=verdict/authzen.go,verdict/extauthz.go,verdict/guardrail.go; docs=spec/authzen.md,spec/ext-authz.md,spec/guardrail-webhook.md
    - State: next: decompose
  - [ ] **FEAT-009.8** · low · Run bench/run-round3.sh on a dedicated Linux runner with PostgreSQL on its own host, and decide a latency target for the analytics report
    - Done when: `bash bench/run-round3.sh` writes both tables and bench/BASELINE.md has the figures with the runner described
    - Links: Ref: tier=mid; files=bench/run-round3.sh,bench/BASELINE.md,README.md; docs=bench/README.md
- [ ] **FEAT-014** · P1 · mid · First release 0.1.0
  - Done when: `bash .todo/check.sh` passes and the release notes are in CHANGELOG.md
  - Links: Depends: FEAT-009, FEAT-019 · Lane: release
  - [ ] **FEAT-014.3** · low · Decide the criteria for 1.0 of the embedded library and freeze its API (ADR-035)
    - Done when: `go test ./embedded/...` passes and docs/embedding.md no longer says experimental
    - Links: Ref: tier=mid; files=embedded,docs/embedding.md,docs/adr/035-in-process-library.md
  - [ ] **FEAT-014.4** · low · Turn the Unreleased section of CHANGELOG.md into the 0.1.0 release notes
    - Done when: `grep -c "## \[0.1.0\]" CHANGELOG.md` prints 1 and `bash .todo/todo-lint.sh TODO.md CHANGELOG.md` passes
    - Links: Depends: FEAT-014.2, FEAT-014.3 · Ref: tier=cheap; files=CHANGELOG.md,VERSION
- [ ] **FEAT-015** · P2 · high · Only if wanted: Kafka or NATS adapter, OpenFeature provider, Rust runtime or SDK, .NET SDK
  - Done when: `bash .todo/check.sh` passes and each chosen item has an Accepted ADR
  - Links: Ref: docs/adr/017-runtime-flavors-and-performance-budget.md · Lane: reach
  - State: next: decompose
- [ ] **FEAT-018** · P2 · high · One-way importer for DMN decision tables and Cedar policies, drafts only (ADR-044)
  - Done when: `go test ./cli/... ./studio-api/...` passes and docs/import-export.md describes the supported subset
  - Links: Ref: docs/adr/044-policy-importers.md · Lane: portability
  - State: next: decompose
- [ ] **FEAT-023** · P2 · mid · The openai and kserve protocol adapters (stage 1b)
  - Done when: `go test ./evaluators/...` passes with stand-in servers for both
  - Links: Ref: tier=strong; files=evaluators; docs=docs/superpowers/specs/2026-12-16-model-management-design.md · Lane: models
