# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-031** · P1 · mid · Close the open items of HANDOFF.md that need no account, machine or decision of the owner
  - Done when: `bash .todo/check.sh` passes and HANDOFF.md lists none of the items below as open
  - Links: Ref: HANDOFF.md · Lane: hardening
  - [ ] **FEAT-031.1** · mid · Listener options: a renewed certificate is used without a restart (Studio, Verdict, mirror, operator), TLS on the operator's health port, a request timeout on the operations interface, the mirror and the operator, a warning when the admission adapter runs without TLS
    - Done when: `go test ./config/... ./verdict/... ./operator/... ./mirror/... ./studio-api/...` passes with a test for each option
    - Links: Ref: tier=mid; files=config/config.schema.json,config/config.go,verdict/runtime.go,operator/operator.go,mirror/mirror.go,studio-api/runtime.go; docs=docs/adr/042-kubernetes-admission-adapter.md
  - [ ] **FEAT-031.2** · mid · The input validator is a port with a test double (FR-6.13, ADR-015), and the two operator tests that failed on a busy machine no longer depend on its speed
    - Done when: `go test ./core/... ./operator/...` passes with a policy decided through a validator double
    - Links: Ref: tier=mid; files=core/policy.go,core/eval.go,operator/outage_test.go; docs=docs/adr/015-pluggable-engines-and-ports.md
  - [ ] **FEAT-031.3** · mid · The OPA-compatible endpoint is tested with OPA's own client libraries, including the `advice` member (ADR-043)
    - Done when: `DASTUR_TEST_OPA_CLIENTS=1 go test ./e2e/ -run OPAClients` runs the published client libraries against a real Verdict, and docs/opa-compatibility.md names their versions
    - Links: Ref: tier=mid; files=docs/opa-compatibility.md; docs=docs/adr/043-opa-compatible-endpoint.md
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
  - [!] **FEAT-014.6** · low · Trademark searches and a last check of the artifact names, before the first publish (ADR-014, ADR-045)
    - Done when: `bash .todo/check.sh` passes and docs/releasing.md has the date and the result of each search
    - Links: Ref: tier=cheap; files=docs/releasing.md; docs=docs/adr/045-project-name.md
    - Blocked: the searches are the owner's by ADR-045 → no register was searched → the owner searches the UAE and Saudi registers and looks again at Dastra and M.N. Dastur
  - [ ] **FEAT-014.4** · low · Turn the Unreleased section of CHANGELOG.md into the 0.1.0 release notes
    - Done when: `grep -c "## \[0.1.0\]" CHANGELOG.md` prints 1 and `bash .todo/todo-lint.sh TODO.md CHANGELOG.md` passes
    - Links: Depends: FEAT-014.2, FEAT-014.6 · Ref: tier=cheap; files=CHANGELOG.md,VERSION
- [ ] **FEAT-015** · P2 · high · Only if wanted: Kafka or NATS adapter, OpenFeature provider, Rust runtime or SDK, .NET SDK
  - Done when: `bash .todo/check.sh` passes and each chosen item has an Accepted ADR
  - Links: Ref: docs/adr/017-runtime-flavors-and-performance-budget.md · Lane: reach
  - State: next: decompose
