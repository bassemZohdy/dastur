# Tracing

Verdict and Studio can export OpenTelemetry traces (NFR-9). Tracing is off by
default. With it off no exporter is created, no span is recorded, and the
request path is the one it was before tracing existed.

## Switch it on

The same four options exist for both components, as `verdict.tracing.*` and
`studio.tracing.*` (environment variables `PM_VERDICT_TRACING_*` and
`PM_STUDIO_TRACING_*`; see [configuration.md](configuration.md)):

| Option | Default | Meaning |
| --- | --- | --- |
| `enabled` | `false` | Export spans. |
| `endpoint` | `http://localhost:4318` | Endpoint of a collector. With `http`, `/v1/traces` is added when the address has no path. |
| `protocol` | `http` | `http` for OTLP/HTTP (protobuf), `grpc` for OTLP/gRPC. With `grpc` set the endpoint too, usually `http://otel-collector:4317`: the default is the HTTP port. An `http` address is sent without TLS. |
| `timeout` | `5s` | How long one export may take before the batch is dropped. |

A change takes effect at a restart. A reload by SIGHUP or by editing the
config file logs that these options differ and keeps the running values.

```
PM_VERDICT_TRACING_ENABLED=true
PM_VERDICT_TRACING_ENDPOINT=http://otel-collector:4318
```

For OTLP/gRPC:

```
PM_VERDICT_TRACING_PROTOCOL=grpc
PM_VERDICT_TRACING_ENDPOINT=http://otel-collector:4317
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

Verdict's calls to Studio send the trace context in a `traceparent` header
when tracing is on: the bundle pull is a client span `bundle.sync` and the
shipping of a batch of decisions is a client span `decisions.ship`, and
Studio's span for the request is their child. Both are root spans of their
own trace, since a timer starts them. A pull that finds nothing new (304) is a
span too, so with a short `sync.interval` expect one `bundle.sync` per poll.
With tracing off no header is added.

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

## Verified, and not

What ran:

- The unit tests against a stand-in collector (`telemetry/telemetrytest`) that
  speaks OTLP/HTTP and one that speaks OTLP/gRPC.
- `e2e/tracing_test.go`: Verdict and Studio in one process, both exporting to
  the stand-in, assert that Studio's `GET /v1/bundles/latest` and
  `POST /v1/decisions` spans are children of Verdict's `bundle.sync` and
  `decisions.ship` spans, in one trace.
- The CI job `tracing-collector` (`deploy/ci/tracing-collector.sh`) runs the
  same over a real `otel/opentelemetry-collector-contrib` container with a
  file exporter (Studio over OTLP/HTTP, Verdict over OTLP/gRPC) and asserts
  the spans of one trace in its output. The script was run once by hand
  against collector 0.116.1 and passed; the CI job itself has not run yet.

Not verified: a tracing backend (Jaeger, Tempo, a vendor). There is no
sampling option other than the caller's decision, and no export of metrics or
logs.
