# Working on the project

Run `bash .todo/check.sh` from the repository root: backlog lint, all Go tests, the SDKs' own tests and spec validation. Set `DASTUR_TEST_DATABASE_URL` to a scratch PostgreSQL database to include the PostgreSQL adapter of the Registry; without it those tests are skipped. Narrower runs:

```
go test ./core/conformance/ -v         # both vector layers on the built-in engines
go test ./verdict/ -v                  # Verdict, including vectors through HTTP and gRPC
go test ./studio-api/ -v               # Studio, including vectors through the test run
go test ./e2e/ ./deploy/... -v         # the components together, and the demo
go run ./config/cmd/configdoc          # regenerate docs/configuration.md
go run ./bench/cmd/dasturbench -h          # the benchmark (bench/README.md)
```

**UI.** `cd studio-ui && npm ci && npm run check`. After changing anything under `studio-ui/src`, run `npm run build` and commit `studio-api/ui/dist` with it; CI fails when they differ. `npm run e2e` drives a real Studio in Chromium and needs Playwright (see `studio-ui/README.md`).

**Generated code.** `spec/decisionpb` is generated with `protoc` 29.3 and the Go plugins; the command is at the top of `spec/decision-api.proto`. `docs/configuration.md` is generated from the configuration schema and is not edited by hand. The diagrams are drawn from `docs/diagrams/*.archgram.yaml` ([diagrams/README.md](diagrams/README.md)).

**The demo without Docker.** Build `studio`, `verdict` and `dasturdemo`, start Studio with `DASTUR_STUDIO_REGISTRY_STORE=memory` and a token, start Verdict against it with the settings of `deploy/compose.yaml`, then run `dasturdemo seed` and `dasturdemo try`.

**On Windows.** The scripts and the Go build need LF line endings and bash. A checkout with `core.autocrlf=true` has CRLF, so run them in a Linux container or WSL from a copy of the tree with LF endings.

**Scripts with containers.** `deploy/*/ci/*.sh` start containers with `--network host`: they need a Linux host, or a container that shares the Docker host's network.

**Tests against a live service.** `DASTUR_TEST_LIVE_JEV=1 go test ./evaluators -run TestSystemOneLive -v` calls the real Jev API with the key in `TYPESAFE_API_KEY`. Never print the key.

**Backlog.** Add a task to `TODO.md` before working on it; the lint in `.todo/todo-lint.sh` keeps the tree valid, and a finished task becomes a line of `CHANGELOG.md`.

**Running tasks with subagents.** Each leaf task is one unit for one runner:
- `Ref: tier=` says what the work needs: `cheap` for a record, a contract or a text change from a template; `mid` for code with a clear contract; `strong` for work that needs infrastructure or design. `files=` is where to start and `docs=` what to read first; a runner reads those and nothing wider.
- A runner takes a task whose `Depends:` are all done, works on its own branch, changes only the files it was given plus the tests and docs the task names, and stops when every command in `Done when` passes. It never edits `TODO.md` except to mark its own task.
- Tasks in different lanes (`security`, `verification`, `adapters`, `portability`, `release`) share no files, so one runner per lane can work at the same time. Inside a lane the order is the `Depends:` order.
- A task marked `State: next: decompose` is split into leaf tasks first; a runner does not start it.
- After merging tasks that ran in parallel, run `go test ./...` and `go test -race` on `verdict`, `core`, `evaluators` and `studio-api`.
- Nothing is published, pushed to a registry or merged without the owner's approval (FEAT-014.2 builds the workflow and stops there).

## Known limits

- The mirror has not run across regions; [ecosystem.md](ecosystem.md#what-remains-unverified) lists this and the other unverified parts.
- The benchmark ran on a shared 4-core cloud VM with the load generator in the same process. It is a baseline to compare against, not a sizing figure.
- The operator's role can patch `Policy` objects; a ValidatingAdmissionPolicy limits the patch to the finalizers on Kubernetes 1.30 or later. This and the other points recorded without a change are in [security-review.md](security-review.md).
- `spec/validate.sh` fails on macOS system Ruby 2.6 for `single-rule-no-default.yaml`; CI passes it.
- Importing a policy that refers to another needs the other one published in the target Studio first ([import-export.md](import-export.md)).

## Not scheduled

- Authoring layers per purpose (decision tables for analysts, Rego for engineers) compiled to the generic model.
- Whether classifier-based guardrails need a different trace shape than rule-based ones.
- Evaluating a visual editor library against the in-house one.
- Quotas for a day or a month on the decide API, and a different rate limit for named callers (ADR-049).
- Asynchronous decide over a message bus for batch and audit work, never on the interactive decision path (ADR-016).
- An MCP tool for decisions, because a tool the agent chooses to call is not enforcement (ADR-003, ADR-016). `dastur mcp` is for writing drafts only (ADR-050).
- Runtime reload of interface flags (only `log.level` and the rate limit of Verdict reload today; certificates and the evaluators file are read again when they change).
- A Kafka or NATS adapter, an OpenFeature provider, a Rust runtime or SDK, and a .NET SDK (formerly FEAT-015, dropped on 2026-12-22). Each needs an accepted decision record first ([ADR-017](adr/017-runtime-flavors-and-performance-budget.md) for a second runtime).
