# Handoff

Current state for the next session, nothing else. The tasks are in `TODO.md`, what shipped is in `CHANGELOG.md`, how things work is in `docs/`. Delete this file when the open items below are closed.

## Where things stand (2026-12-18)

- `main` is pushed and CI is green on it; the merged branch `claude/website` can be deleted. Project name Dastur (ADR-045), repo `bassemZohdy/dastur`, local folder still `policy-manager`.
- The website is live at `https://dastur.dev` (Cloudflare Pages, deployed by `.github/workflows/website.yml`; setup in `website/README.md`). It renders the markdown of this repository, so a docs change redeploys it. Its "Project status" section is hand-written in `website/src/landing.html`: update it when a lane closes.
- FEAT-025 is done (fleet records per environment and instance); its migration ran on a local PostgreSQL 16.
- Model management is done through stages 0 to 4 (FEAT-021, FEAT-022): declarations in Studio and the bundle, bindings on the node with reload, `onUnavailable`, the Jev adapter (run once against the real API), health in the poll, publish-time check, check now, the Models page, the builder picker. Guide: `docs/models.md`. ADR-046 to 048 are Proposed.
- FEAT-023 is done: the `openai` and `kserve` adapters, tested against stand-in servers only. Left in that lane: the Jev `box` question type, recorded samples for Studio test runs of data-only models.

## Open for the owner

- Accept or change ADR-042, 043, 044 (admission, OPA endpoint, importers) and 046 to 048 (models).
- OPA endpoint: a shadow-only policy answers deny today (the admission webhook allows). Allow everywhere, or per adapter?
- Existing adapters (AuthZEN, guardrail, ext_authz) still default to deny, deny, deny; move them to allow, error, error?
- Editing an approved external model drops its approval, so a change means declaring a new model. Confirmed in practice? (asked, not answered)
- Domain and Maven group: `dastur.dev` is now owned by the owner (bought on Cloudflare 2026-12-16), so `dev.dastur` and the `dastur.dev` CRD group can use it; the website (`website/`) is ready but not yet connected to Cloudflare Pages. Docker Hub `dastur` is taken (images go to GHCR).
- Release prerequisites (FEAT-014): the `release` environment with reviewers, `NPM_TOKEN`, a PyPI trusted publisher, Go tags; FEAT-014.3 (1.0 criteria for the embedded library).

## Not proven, so do not claim it

- Postgres: nothing here has a Postgres, so the `dastur_models` and `dastur_runtimes.models` migrations ran only in CI's Postgres job. Migrations are append-only (two were found edited or inserted in the middle; a test now pins the shipped list).
- Jev: one call with `jev-1.14.0`. Not covered: 429, large states, images, `box`, other versions. Run the live test with `DASTUR_TEST_LIVE_JEV=1 go test ./evaluators -run TestSystemOneLive -v`; the key `TYPESAFE_API_KEY` is in the owner's `~/.zprofile`, so use a login shell (`zsh -lc`) and never print it.
- `bash .todo/check.sh` fails locally at `spec/validate.sh` on macOS Ruby 2.6 (passes in CI). FEAT-024 is done: `TestOperatorAtScale` failed because the stand-in counted list pages as lists, not because of the operator.

## Working here

- Runners: one worktree per task, brief with the plan path and the files it may touch, merge by hand, then run the whole suite. After merging parallel tasks always run `go test ./...` and `go test -race` on verdict, core, evaluators and studio-api: a deadlock between two tasks (a second store view inside a transaction) appeared only after both were merged.
- `studio-api/ui/dist` is generated and checked in; after any UI merge run `cd studio-ui && npm run check` and commit the result. Playwright for the e2e files: `studio-ui/node_modules`, or `NODE_PATH` of another checkout.
- Automated security reviews on commits are useful but noisy; most findings were real in some form (self-approval, version binding, migration order). Answer each: fix, or say why it cannot happen.
- Backlog not started: FEAT-009.2 (Keycloak), 009.3 (agentgateway: the mapping at `/guardrail/agentgateway/{request,response}` (ADR-034 amendment 1) and `deploy/agentgateway/ci/guardrail-test.sh` are written; the script has not run against the real gateway, because cr.agentgateway.dev is not yet allowed here. The owner asked for a local run before the CI job is pushed. Envoy and the AuthZEN interop decisions are done: CI jobs `envoy`, `authzen`), 009.8 (benchmark on a Linux runner), FEAT-014.4 (release notes), FEAT-018 (importer, needs decomposing). Done this round: FEAT-020 (`auth.mtls.allowedSubjects`), FEAT-013 (decision tables as CSV, in the CLI and the UI).
