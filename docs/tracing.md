# Tracing

Verdict and Studio can export OpenTelemetry traces (NFR-9). Tracing is off by
default. With it off no exporter is created, no span is recorded, and the
request path is the one it was before tracing existed.

## Switch it on

The same three options exist for both components, as `verdict.tracing.*` and
`studio.tracing.*` (environment variables `PM_VERDICT_TRACING_*` and
`PM_STUDIO_TRACING_*`; see [configuration.md](configuration.md)):

| Option | Default | Meaning |
| --- | --- | --- |
| `enabled` | `false` | Export spans. |
| `endpoint` | `http://localhost:4318` | OTLP/HTTP endpoint of a collector. `/v1/traces` is added when the address has no path. |
| `timeout` | `5s` | How long one export may take before the batch is dropped. |

A change takes effect at a restart. A reload by SIGHUP or by editing the
config file logs that these options differ and keeps the running values.

```
PM_VERDICT_TRACING_ENABLED=true
PM_VERDICT_TRACING_ENDPOINT=http://otel-collector:4318
```

## What is traced

Spans continue the W3C trace context of the caller: the `traceparent` and
`tracestate` headers over HTTP, the same keys in gRPC metadata. A request
without context starts a trace. A caller that sampled its trace out keeps it
out.

| Service | Span | Notes |
| --- | --- | --- |
| `policy-manager-verdict` | `POST /v1/decide`, `POST /v1/decide/batch`, the AuthZEN and guardrail routes | HTTP. `verdict.policy` and `verdict.status` on a single decide. |
| `policy-manager-verdict` | `/policymanager.decision.v1.DecisionService/Decide` and the other gRPC methods | `rpc.grpc.status_code`; the same `verdict.*` attributes on a decide. |
| `policy-manager-studio` | the route, for example `POST /v1/policies/{id}/publish` | HTTP status in `http.response.status_code`. |
| `policy-manager-studio` | `studio.publish`, under the request | `studio.policy` and, when it succeeded, `studio.version`. A refused publish is an error span. A publish that waits for review has no such span until the approval carries it out. |

Span names follow the route, never the path, so a policy id does not make a
name of its own. A request no route answers shares one name (`GET unmatched`).

The input and the outcome of a decision are **not** in a span: a trace is read
by people who may not read the decision log, and `log.redact` does not apply
to traces. The probes and metrics on Verdict's operations interface are not
traced.

## Cost and failure

Spans leave in batches from a queue, off the request path. A slow or absent
collector costs a dropped batch and a line in the log of the exporter, never a
slower request. Shutdown sends what is queued, after the interfaces have
drained.

## Not verified

It has been tested against a collector stand-in that speaks OTLP/HTTP
(`telemetry/telemetrytest`), not against a collector product or a tracing
backend. There is no sampling option other than the caller's decision, no
OTLP/gRPC export, no export of metrics or logs, and the Verdict-to-Studio
calls (bundle pull, decision shipping) do not carry trace context.
