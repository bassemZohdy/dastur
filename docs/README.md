# Documentation

| Read this | For |
| --- | --- |
| [../README.md](../README.md) | The product: concepts, architecture, requirements, roadmap and decisions |
| [../deploy/README.md](../deploy/README.md) | Quickstart with Docker Compose, signed bundles, sign-in and roles |
| [configuration.md](configuration.md) | Every setting (generated from `config/config.schema.json`; do not edit) |
| [import-export.md](import-export.md) and [../examples/README.md](../examples/README.md) | Moving policies in and out, and ready-made examples |
| [agents.md](agents.md) | Letting an AI assistant write policy drafts with `dastur mcp` |
| [gitops.md](gitops.md), [kubernetes.md](kubernetes.md) | Publishing policies from Git with `dastur sync`, or from a `Policy` object |
| [opa-compatibility.md](opa-compatibility.md) | Calling Dastur's decision endpoint from an existing OPA client: what it covers, how to turn it on, and what changes |
| [models.md](models.md) | Declaring a model in Studio, binding it on a node, what a leaf does when it is unavailable, reload and drift |
| [adapter-behavior.md](adapter-behavior.md) | What an adapter answers for a shadow-only policy, INDETERMINATE and ESCALATE, and who sets it |
| [mirror.md](mirror.md), [ecosystem.md](ecosystem.md) | The bundle mirror, and how all the Phase 5 parts fit together |
| [embedding.md](embedding.md), [../sdk/README.md](../sdk/README.md) | Deciding in a Go process, and the client SDKs |
| [analytics.md](analytics.md), [tracing.md](tracing.md) | Feedback analytics, and OpenTelemetry tracing |
| [security-review.md](security-review.md) | Findings of the control plane and bundle review, and what fixed them |
| [../spec/README.md](../spec/README.md) | The contracts: policy, output, decision API, adapters, conformance vectors |
| [adr/README.md](adr/README.md) | Decision records |
| [diagrams/README.md](diagrams/README.md) | Sources of the SVG diagrams |
| [releasing.md](releasing.md) | Cutting a release: the manual workflow, its dry run and approval gate, secrets, the npm name, rollback |
| [development.md](development.md) | Running tests, generated code, the demo without Docker, known limits and ideas not scheduled |
| [../CHANGELOG.md](../CHANGELOG.md) | What each phase added |
