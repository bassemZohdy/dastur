# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-009** · P1 · high · Verify what is built against the real thing
  - Done when: `bash .todo/check.sh` passes and every item of "What remains unverified" in docs/ecosystem.md is verified or a stated known limit
  - Links: Ref: docs/ecosystem.md · Lane: verification
  - [!] **FEAT-009.2** · low · OIDC against one cloud identity provider (Entra ID, Google, Okta or Auth0), with the session renewal
    - Done when: `npm run e2e` in studio-ui passes and deploy/README.md names the provider, its settings and the date of a sign-in and a renewal through Studio
    - Links: Ref: tier=strong; files=deploy/README.md,studio-api/auth.go; docs=docs/adr/019-authentication-and-roles.md · Depends: FEAT-010
    - Blocked: no account at a cloud identity provider is available to the runner → `npm run e2e` cannot sign in at a provider it has no client for → the owner registers a client (redirect URI, PKCE, roles claim) at one provider and gives its issuer and client id; Keycloak and the renewal are done (FEAT-009.11)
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
  - [ ] **FEAT-018.4** · high · The Cedar subset `cedar/1` written in spec/, and a translator for permit and forbid policies with the owner's mapping file
    - Done when: `go test ./studio-api/importer/...` passes and spec/import-cedar.md states the subset, every warning and every refusal
    - Links: Ref: tier=strong; files=studio-api/importer; docs=docs/adr/044-policy-importers.md,docs/adr/017-runtime-flavors-and-performance-budget.md,bench/cedar-spike.md
  - [ ] **FEAT-018.5** · mid · Cedar through Studio and the command line, and a differential test against the cedar command line in CI
    - Done when: `go test ./cli/... ./studio-api/...` passes and a CI job compares the translated policies with cedar's own decisions
    - Links: Ref: tier=strong; files=studio-api/importexport.go,cli/importexport.go,.github/workflows/ci.yml; docs=spec/import-cedar.md · Depends: FEAT-018.4
  - [ ] **FEAT-018.6** · low · The Import page of the UI takes a DMN or Cedar file, and a review shows an import's warnings next to the diff
    - Done when: `npm run check` in studio-ui passes and `npm run e2e` imports a DMN file through the UI
    - Links: Ref: tier=mid; files=studio-ui/src/transfer.tsx,studio-ui/e2e/transfer.e2e.mjs; docs=docs/import-export.md
