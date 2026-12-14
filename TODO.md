# Active Backlog

## 🌳 Task Tree

- [ ] **TASK-013** · P2 · low · CI builds and starts the mirror and operator images
  - Done when: a CI job builds the images of the mirror and the operator from their Dockerfiles, starts each container far enough to answer its health endpoint or fail on its missing upstream with the documented message, and checks that each runs as a non-root user; `bash .todo/check.sh`
- [ ] **TASK-014** · P2 · mid · OpenTelemetry tracing for Verdict and Studio (NFR-9)
  - Done when: with tracing switched on by configuration, a decision and a publish each produce a span that carries the incoming trace context, exported over OTLP to a collector stand-in in a test; with it off nothing is exported and no decision changes; `bash .todo/check.sh`
- [ ] **TASK-016** · P2 · mid · Stand-in answers for evaluator leaves in Studio test runs, saved test cases and replay (ADR-030 open point)
  - Done when: a test run, a saved test case and a replay of a policy with an evaluator leaf can name the answer the leaf gives, so that such a policy is testable in Studio without the evaluator; `bash .todo/check.sh`
- [ ] **TASK-017** · P2 · mid · The operator runs as a pod in a CI cluster
  - Done when: a CI job starts a local cluster, installs the manifests of deploy/kubernetes with the built image, and a created Policy object reaches the status Published against a Studio in the cluster; `bash .todo/check.sh`
  - Links: Depends: TASK-013
- [ ] **TASK-018** · P1 · mid · Verdict refuses unsigned bundles by default (ADR-018)
  - Done when: a Verdict without trusted keys refuses an unsigned bundle with a clear message unless a setting such as verdict.sync.allowUnsigned allows it, the Compose quickstart sets it and says why, docs/security-review.md finding 2 and ADR-018 are updated, and ADR-018 is Accepted; `bash .todo/check.sh`
- [ ] **TASK-019** · P2 · low · Return the decision id to the caller (ADR-040)
  - Done when: a decide answer over HTTP, gRPC and the in-process library carries the id of its decision record, the output schema and the proto have the field, the vectors still pass, and ADR-040 is Accepted; `bash .todo/check.sh`
- [ ] **TASK-020** · P2 · mid · Java SDK and CRD names under bassem.dev, SDKs versioned with the product (ADR-037, ADR-039)
  - Done when: the Java package and Maven group are dev.bassem.policymanager, the CRD group is policymanager.bassem.dev, the SDKs take the product's version, the docs name them, and ADR-037 and ADR-039 are Accepted; `bash .todo/check.sh`
- [ ] **TASK-021** · P2 · mid · Retire a policy in Studio, driven by `pm sync --prune` and by deleting a Policy object (ADR-038, ADR-039)
  - Done when: a retired policy leaves every environment's bundle and keeps its history and audit entries, pm sync --prune retires policies missing from the directory, and deleting a Policy object retires its policy; `bash .todo/check.sh`
- [ ] **TASK-022** · P2 · low · A classifier gets its text with the policy's redaction paths applied (ADR-032)
  - Done when: a value under a redaction path of the policy reaches no classifier, a vector or test shows it, and the evaluator protocol documents it; `bash .todo/check.sh`
- [ ] **TASK-023** · P2 · mid · A namespace can limit the evaluators its policies name and forbid enforcing agents (ADR-024, ADR-030, ADR-033)
  - Done when: a draft that names an evaluator its namespace does not allow, or enforces an agent leaf where the namespace forbids it, is invalid and cannot be published; `bash .todo/check.sh`
- [ ] **TASK-024** · P2 · low · Changing a shared outcome type lists the policies that use it (ADR-028)
  - Done when: the Studio API and UI show the policies and versions that name a shared outcome type before a change to it is saved; `bash .todo/check.sh`
- [ ] **TASK-025** · P2 · mid · Review required only in chosen environments (ADR-025)
  - Done when: review can be required for named environments only, a publish or promotion into one waits for an approval and into another does not, and the docs say that switching review off in configuration is not in Studio's audit log; `bash .todo/check.sh`
- [ ] **TASK-026** · P2 · mid · Cheaper speed fixes for large policies before rule indexing (README 5.10)
  - Done when: runtime cost accounting is skipped for expressions whose worst-case cost is known at compile time to be under the limit with every vector still passing, the cause of the per-rule growth past 100 rules is found or ruled out, and bench/BASELINE.md records the new figures; `bash .todo/check.sh`
- [ ] **TASK-027** · P2 · mid · Saved test cases belong to a version (ADR-041)
  - Done when: a published version keeps the test cases it was published with, a new draft starts with them, the publish check runs the draft's own cases, a rollback brings back the older version's cases, and the Studio API, pm sync and the docs say so; `bash .todo/check.sh`
- [ ] **TASK-028** · P2 · low · A non-loopback operations interface needs the acknowledgment (ADR-041)
  - Done when: Verdict refuses to start with an unauthenticated operations interface on a non-loopback address unless verdict.interfaces.management.allowUnauthenticatedNonLoopback is true, the deploy files that need it set it, and docs/configuration.md and docs/security-review.md say so; `bash .todo/check.sh`
- [ ] **TASK-029** · P2 · mid · A rule set can give a stated outcome for a child that cannot decide (ADR-041, amends ADR-011)
  - Done when: onChildIndeterminate accepts propagate, skip or an outcome in every combinator, an outcome that does not fit the outcome type is invalid, the trace marks the child and the outcome used, the validator warns, and conformance vectors cover each combinator; `bash .todo/check.sh`
- [ ] **TASK-015** · P2 · high · Rule indexing for large policies (NFR-1, NFR-2), once a real policy needs it
  - Done when: a policy of 1,000 rules whose conditions compare input fields with constants is decided without evaluating every rule, every conformance vector still passes with identical outputs and traces, and bench/BASELINE.md records the new figures next to the old; `bash .todo/check.sh`
  - Links: Depends: TASK-026
