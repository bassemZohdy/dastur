# Handoff

Current state for the next session, nothing else. The tasks are in `TODO.md`, what shipped is in `CHANGELOG.md`, how things work is in `docs/`. Delete this file when the open items below are closed.

## Next session: start here (2026-12-20)

The work of 2026-12-20 is on the branch `claude/project-analysis-missing-tasks-4faf1f`, with a pull request against `main`. Read its CI first. Four things run on GitHub for the first time there; each ran locally on 2026-12-20, on a machine that reaches the registries:

- the job `agentgateway` (agentgateway 1.8.1 from `cr.agentgateway.dev`);
- the Keycloak browser test in the job `ui` (Keycloak 26.8.3 from `quay.io`, required there by `DASTUR_E2E_REQUIRE_KEYCLOAK`);
- the DMN importer's step in `external-engines-dmn` (Operaton 2.2.2);
- the Cedar importer's step in `external-engines` (its own module, `studio-api/importer/cedarcheck`, which downloads cedar-go 1.9.4).

A failure there is most likely the environment: a port published by a container, the pull of an image, or the time Keycloak takes to start. The scripts and tests themselves passed.

What is left in `TODO.md`:

1. **FEAT-009.2, a cloud identity provider.** Blocked: it needs the owner's account at a provider (a client with a redirect URI, PKCE and a roles claim). Keycloak and the session renewal are done (FEAT-009.11). Other providers usually need the `offline_access` scope for a refresh token; that is untested.
2. **FEAT-009.8, the benchmark on a dedicated Linux runner** with PostgreSQL on its own host. Needs that runner.
3. **FEAT-014.3 and FEAT-014.4, the release.** 014.3 is the owner's decision (see below); 014.4 follows it and FEAT-009.
4. **FEAT-015** only if wanted.

Settled on 2026-12-19, do not reopen:

- AuthZEN batch entries keep `context`, with no setting to leave it out. The 3 runner cases are counted separately (`spec/authzen.md`).
- The agent gateway is agentgateway (standalone), as a second mapping in the guardrail adapter. Its routes are under `/guardrail/agentgateway/`, a reject's body is the generic "Blocked by policy", and there is no masking. Reconsider LiteLLM's Generic Guardrail API only if tool-call checks become a requirement.
- Keycloak is tested locally first, not through pushes to main. Done that way.

## Where things stand (2026-12-20)

- **Verified against the real thing since 2026-12-19:** agentgateway (FEAT-009.3), Keycloak with the session renewal (FEAT-009.11). agentgateway 1.8.1 does not call the answer webhook for a streamed answer; the example configuration overrides `stream` to false, and `spec/guardrail-webhook.md` says what that costs.
- **The importer is built (FEAT-018):** DMN decision tables (`dmn/1`) and Cedar permit and forbid policies (`cedar/1`), through Studio, `dastur import --from dmn|cedar` and the Import page. Drafts only, in shadow mode. The subsets are `spec/import-dmn.md` and `spec/import-cedar.md`; the guide is `docs/import-export.md`. ADR-044 is still Proposed and ends with a note of what the build changed.
- **The command line reads `DASTUR_STUDIO_URL` and `DASTUR_STUDIO_TOKEN`** (were `POLICY_STUDIO_*`, no fallback). The components know these two names and ignore them.
- Four tests that the docs called "not yet run" pass in CI; the docs say so now.
- The website's "Project status" section is hand-written in `website/src/landing.html`: update it when a lane closes. It was updated on 2026-12-20.
- Earlier state that still holds: model management through stages 0 to 4 (ADR-046 to 048 Proposed), the `openai` and `kserve` adapters tested against stand-in servers only, FEAT-025 (fleet records per environment and instance).

## Open for the owner

- Accept or change the Proposed records: ADR-042, 043, 044 (with its note of 2026-12-20), 046 to 048, and ADR-019 amendment 1 (the session renewal).
- **Refresh tokens in the browser** (ADR-019 amendment 1): the tab's sessionStorage holds the refresh token. Should an operator be able to keep it out of the browser?
- **Importer.** Rego for simple boolean rules was in the owner's first slice and is not built: wanted now? The DMN hit policy `PRIORITY` is translated from the DMN specification and no engine at hand confirms it: keep it with its warning, or refuse it until an engine does? `defaultOutputEntry` is refused because Operaton ignores it: refuse, or follow the file?
- **FEAT-014.3 as written blocks the 0.1.0 release on a 1.0 decision** ("docs/embedding.md no longer says experimental"), while ADR-035 says the library is experimental until 1.0. Either write the 1.0 criteria into ADR-035 and keep the word, or freeze the API now.
- **Names.** `DASTUR_STUDIO_TOKEN` (what the command line sends) sits next to Studio's option `DASTUR_STUDIO_AUTH_TOKEN` (what Studio expects). `DASTUR_CLI_STUDIO_URL` and `DASTUR_CLI_STUDIO_TOKEN` would follow the component scheme, if the pair reads as confusing.
- OPA endpoint: a shadow-only policy answers deny today (the admission webhook allows). Allow everywhere, or per adapter?
- Existing adapters (AuthZEN, guardrail, ext_authz) still default to deny, deny, deny; move them to allow, error, error?
- Editing an approved external model drops its approval, so a change means declaring a new model. Confirmed in practice? (asked, not answered)
- Release prerequisites (FEAT-014): the `release` environment with reviewers, `NPM_TOKEN`, a PyPI trusted publisher, Go tags.

## Not proven, so do not claim it

- **Importers:** `PRIORITY`; the DMN 1.1 namespace; Cedar against the Rust reference engine (the comparison is with cedar-go); entity-valued attributes and the action hierarchy (outside the subset). The corpus values are chosen by hand.
- **Sign-in:** a cloud identity provider. `POST /v1/auth/refresh` is public and not rate-limited, like the code exchange; it has not been through a security review.
- **agentgateway:** mTLS to Verdict, an advisory policy through the gateway, the gateway on Kubernetes, other versions.
- **PostgreSQL:** the migrations run in CI's Postgres job and, for FEAT-025, once on a local PostgreSQL 16. Migrations are append-only; a test pins the shipped list.
- **Jev:** one call with `jev-1.14.0`. Not covered: 429, large states, images, `box`, other versions. The live test is `DASTUR_TEST_LIVE_JEV=1 go test ./evaluators -run TestSystemOneLive -v`, with `TYPESAFE_API_KEY` from the owner's shell profile; never print it.
- `operator.TestOperatorSurvivesAnAPIServerOutage` failed once on a busy machine and passed three times alone (`docs/development.md`, known limits).

## Working here

- Runners: one worktree per task, brief with the files it may touch, merge by hand, then run the whole suite. After merging parallel tasks always run `go test ./...` and `go test -race` on verdict, core, evaluators and studio-api.
- `studio-api/ui/dist` is generated and checked in; after any UI change run `cd studio-ui && npm run check` and commit the result. The browser tests need Playwright (`npm install --no-save playwright@1.49.1`) and, for the Keycloak one, Docker.
- **On the owner's Windows machine** there is no Go, and the checkout has CRLF line endings, so the bash scripts and the Go build run in a Linux container, from a copy of the tree with LF endings. On macOS, `bash .todo/check.sh` fails at `spec/validate.sh` with the system Ruby 2.6; CI passes it.
- A script that starts a container with `--network host` (`deploy/*/ci/*.sh`) needs a Linux host, or a container that shares the Docker host's network.
- Automated security reviews on commits are useful but noisy; most findings were real in some form. Answer each: fix, or say why it cannot happen.
