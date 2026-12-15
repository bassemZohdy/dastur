# Working on the project

Run `bash .todo/check.sh` from the repository root: backlog lint, all Go tests, the SDKs' own tests and spec validation. Set `PM_TEST_DATABASE_URL` to a scratch PostgreSQL database to include the PostgreSQL adapter of the Registry; without it those tests are skipped. Narrower runs:

```
go test ./core/conformance/ -v         # both vector layers on the built-in engines
go test ./verdict/ -v                  # Verdict, including vectors through HTTP and gRPC
go test ./studio-api/ -v               # Studio, including vectors through the test run
go test ./e2e/ ./deploy/... -v         # the components together, and the demo
go run ./config/cmd/configdoc          # regenerate docs/configuration.md
go run ./bench/cmd/pmbench -h          # the benchmark (bench/README.md)
```

**UI.** `cd studio-ui && npm ci && npm run check`. After changing anything under `studio-ui/src`, run `npm run build` and commit `studio-api/ui/dist` with it; CI fails when they differ. `npm run e2e` drives a real Studio in Chromium and needs Playwright (see `studio-ui/README.md`).

**Generated code.** `spec/decisionpb` is generated with `protoc` 29.3 and the Go plugins; the command is at the top of `spec/decision-api.proto`. `docs/configuration.md` is generated from the configuration schema and is not edited by hand. The diagrams are drawn from `docs/diagrams/*.archgram.yaml` ([diagrams/README.md](diagrams/README.md)).

**The demo without Docker.** Build `studio`, `verdict` and `pmdemo`, start Studio with `PM_STUDIO_REGISTRY_STORE=memory` and a token, start Verdict against it with the settings of `deploy/compose.yaml`, then run `pmdemo seed` and `pmdemo try`.

**Backlog.** Add a task to `TODO.md` before working on it; the lint in `.todo/todo-lint.sh` keeps the tree valid, and a finished task becomes a line of `CHANGELOG.md`.

## Known limits

- The mirror has not run across regions; [ecosystem.md](ecosystem.md#what-remains-unverified) lists this and the other unverified parts.
- The benchmark ran on a shared 4-core cloud VM with the load generator in the same process. It is a baseline to compare against, not a sizing figure.
- Namespace limits are not rechecked when a referenced policy changes, a configuration change that switches review off is not in the audit log, and the operator's role can patch `Policy` objects ([security-review.md](security-review.md)).
- `spec/validate.sh` fails on macOS system Ruby 2.6 for `single-rule-no-default.yaml`; CI passes it.
- `operator.TestOperatorGoesThroughReview` failed once under load with an expired token. If it returns, look at the lifetime of the test issuer's tokens.
- Importing a policy that refers to another needs the other one published in the target Studio first ([import-export.md](import-export.md)).

## Not scheduled

- Authoring layers per purpose (decision tables for analysts, Rego for engineers) compiled to the generic model.
- Whether classifier-based guardrails need a different trace shape than rule-based ones.
- Evaluating a visual editor library against the in-house one.
- Coverage metrics for rules and table rows.
- Rate limiting and quotas on the decide API.
- Asynchronous decide over a message bus for batch and audit work, never on the interactive decision path (ADR-016).
- An MCP interface for authoring policies from agents, not for decisions, because a tool the agent chooses to call is not enforcement (ADR-003, ADR-016).
- Runtime reload of interface flags (only `log.level` reloads today).
