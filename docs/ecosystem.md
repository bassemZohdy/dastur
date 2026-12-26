# Scale and ecosystem: how the parts fit

Phase 5 added five parts around Studio and Verdict. None of them decides anything, and none of them is a second way to change a policy. This guide says what each is for, how they connect, and what has not been verified.

| Part | What it is for | Guide | Decision record |
| --- | --- | --- | --- |
| Bundle mirror | Runtimes in another region get bundles from a relay near them, and keep getting the last one while Studio is away. | [mirror.md](mirror.md) | [ADR-036](adr/036-bundle-mirror.md) |
| Client SDKs | An application asks a Verdict for a decision from Go, Python, TypeScript or Java. | [sdk/README.md](../sdk/README.md) | [ADR-037](adr/037-client-sdks.md) |
| GitOps | A directory of policies in Git is published by the pipeline with `dastur sync`. | [gitops.md](gitops.md) | [ADR-038](adr/038-gitops-sync.md) |
| Kubernetes operator | A `Policy` object in a cluster is published, and its status says what became of it. | [kubernetes.md](kubernetes.md) | [ADR-039](adr/039-kubernetes-operator.md) |
| Feedback analytics | Studio reports what the rules did, where shadow versions disagreed, and what people overrode. | [analytics.md](analytics.md) | [ADR-040](adr/040-feedback-analytics.md) |

All five decision records are Accepted.

## The picture

![Git, a Kubernetes Policy object and the editor all reach the Studio API; Studio makes a signed bundle for Verdict directly or through a mirror to Verdict in another region, and decision records and fleet reports flow back; Studio also reports analytics.](diagrams/ecosystem.svg)

## Three ways in, one path to a version

A policy reaches Studio from the editor, from Git, or from a Kubernetes object. All three use Studio's management API, so each change is validated, runs the saved test cases, meets the constraints of its namespace, and waits for review where review is required. The pipeline and the operator are identities with roles like any person, and neither can approve what it asked for.

An AI assistant can write a draft with `dastur mcp` ([agents.md](agents.md)). That is not a fourth way to a version: a person still publishes the draft in Studio.

Choose one source per policy. `dastur sync` and the operator both replace a draft that somebody saved in the editor, and say so. `dastur sync` retires a policy that is gone from the directory only with `--prune`; the operator retires the policy of a deleted object. Both publish to the first environment only; promotion is a separate step with its own review.

Use `dastur sync` when policies live in a repository and a pipeline runs on merge. Use the operator when a team keeps a policy next to the workload it guards and wants the result in `kubectl get policies`. They share one client package (`studioclient`) and behave the same way towards Studio.

## Two ways out to a runtime

A Verdict syncs from Studio, or from a mirror that syncs from Studio. The bundle is the same signed bundle either way; the mirror holds no signing key and cannot change it. Rollouts, change notifications, fleet reports and decision records pass through the mirror. While Studio is away the mirror serves the last bundle it kept, and decision records wait in the runtimes.

## One way to ask

An SDK sends a request to a Verdict over HTTP and returns the decision or an error, never both. It does not evaluate, cache or retry. All four SDKs run the policy conformance vectors against a running Verdict in one harness (`sdk/harness_test.go`). To decide inside a Go process without a network call, use the in-process library ([embedding.md](embedding.md)).

## The way back

Runtimes send decision records to Studio. From these, Studio shows single decisions, replays their inputs against another version, and reports per rule how often it decided. A person can record on a decision that somebody decided otherwise. The report is read by the people who write the policy. It changes nothing: a change goes in through one of the three ways above.

Analytics need decision records, so a region behind a mirror must leave the mirror's forwarding of records on, or ship records to Studio directly.

## Configuration at a glance

| Component | Prefix | Guide |
| --- | --- | --- |
| Studio | `DASTUR_STUDIO_*` | [configuration.md](configuration.md) |
| Verdict | `DASTUR_VERDICT_*` | [configuration.md](configuration.md) |
| Mirror | `DASTUR_MIRROR_*` | [configuration.md](configuration.md), [mirror.md](mirror.md) |
| Operator | `DASTUR_OPERATOR_*` | [configuration.md](configuration.md), [kubernetes.md](kubernetes.md) |

`dastur sync` takes the address of Studio and a token from its flags and environment ([cli/README.md](../cli/README.md)). The SDKs take the address of a Verdict and an optional API key in code.

## What was verified

`bash .todo/check.sh` runs all of the following except the browser tests of the UI (`npm run e2e` in `studio-ui`, CI job `ui`). Some need a tool to be present and are skipped without it; CI provides them.

- Mirror: with a real Studio and real Verdicts in one process, and against a steerable upstream.
- SDKs: each SDK's own tests, and the conformance vectors through every SDK against a running Verdict (`DASTUR_SDK_REQUIRE=all` makes a missing toolchain a failure).
- GitOps: `dastur sync` against a real Studio, including a publish that goes through review, and the commit as the note.
- Operator: against a stand-in for the API server, and against a real `kube-apiserver` 1.37 with etcd when `DASTUR_TEST_KUBE_APISERVER` and `DASTUR_TEST_ETCD` name the binaries.
- Evaluators: against a real Open Policy Agent (`TestAgainstOPA`, CI job `external-engines`), and against a classifier that runs as its own process (`TestAgainstClassifierProcess`, runs everywhere `go` does). The DMN mapping has a test against a real engine (`TestAgainstCamunda`, `DASTUR_TEST_DMN`, CI job `external-engines-dmn`, Operaton 2.2.2 as a stand-in for Camunda 7 because its Docker Hub image is gone); the job runs and passes, so the mapping is tested against a real engine that keeps the Camunda 7 REST API, not against Camunda 7 itself.
- Evaluators, `systemone` (Jev of TypeSafe AI): written from the official documentation, tested against a stand-in server (`TestSystemOne*`) and, on 2026-12-16, against the real API (`TestSystemOneLive`, opt-in with `DASTUR_TEST_LIVE_JEV=1` and `TYPESAFE_API_KEY`; one call with `jev-1.14.0`, the probe, yes-no, choice and score answers all mapped as documented). Run it in shadow mode before enforcing; rate limits and other models are not exercised.
- Analytics: with the memory store and PostgreSQL, and in the browser test of the UI against a real Verdict that ships its records.

The [CI run on `main`](https://github.com/bassemZohdy/dastur/actions/runs/50712403823)
of 2026-12-21 passed all fourteen jobs. The `quickstart` job built and started the Compose
stack, ran the demo requests, and verified that Studio and Verdict ran as
non-root users. The `kubernetes` job tested the operator against a real
Kubernetes API server and etcd. The two container smoke jobs built the mirror
and operator images, checked their non-root users, and ran them far enough to
confirm the documented errors when no upstream is configured.

## What remains unverified

- **The operator as a pod** runs in the CI job `kubernetes-pod`, in a kind cluster with the images of the Dockerfiles, and brings a `Policy` object to Published. Only Kubernetes 1.36 and 1.37 were tested.
- **The mirror has not run across real regions** or behind a real load balancer. `e2e/mirror_regions_test.go` runs two regions, two mirrors behind a round-robin proxy, a chained mirror and a long outage in one process, with fault-injecting reverse proxies for the links; real latency, health checks, separate machines and outages of days remain untested (see [mirror.md](mirror.md#what-is-not-verified)).
- **No SDK is published to a package registry.** The Java package and Maven group are `dev.dastur`, the CRD group is `dastur.dev`, and the SDKs take the version in the `VERSION` file.
- **No benchmark ran on dedicated hardware.** The decision figures come from a shared cloud VM and a laptop. The analytics report was measured on a laptop against PostgreSQL with 1,000,000 records: 0.9 to 1.3 s at p50 when it reads its limit of 50,000 records ([bench/BASELINE.md](../bench/BASELINE.md)). There is no latency target for it. A known limit since 2026-12-22 (owner); `bench/run-round3.sh` is ready for the day a dedicated Linux machine is at hand.
- **The importers are checked against one engine each.** DMN drafts are compared with Operaton 2.2.2, which does not support the hit policy `PRIORITY`, so that mapping rests on the DMN specification alone. Cedar drafts are compared with cedar-go 1.9.4, not with the Rust reference engine, and entity-valued attributes and the action hierarchy are outside the subset. Rego drafts are compared with Open Policy Agent 1.23.2 on a chosen corpus, and most of the language is outside the subset ([import-export.md](import-export.md)).
- **Sign-in is verified against Keycloak only.** No cloud identity provider (Entra ID, Google, Okta, Auth0) has been tried; the session renewal there usually needs the `offline_access` scope, which is untested. A known limit since 2026-12-22 (owner): it needs an account with a registered client.
- **The `openai` and `kserve` model adapters** ran against llama.cpp's server and Seldon MLServer, by hand and not in CI; OpenAI itself, vLLM, KServe and Triton have not been tried. `systemone` ran once against the real API ([models.md](models.md#7-what-is-not-verified)).
- **Records of older runtimes** do not name the rule that decided; the report attributes them only when one rule fired.

## Owner's decisions (2026-12-13)

Each decision record ends with the owner's decisions on its open points. The ones that affect how the parts fit:

- Studio gets an operation to retire a policy, which `dastur sync --prune` and deleting a `Policy` object drive (TASK-021).
- A decision carries an id that the caller receives, so that a system outside Studio can record an override (TASK-019).
- The Java package and Maven group are `dev.dastur` and the CRD group is `dastur.dev`, and the SDKs take the version in the `VERSION` file (TASK-020). Nothing is published.
- Leader election for more than one operator replica: not now.
