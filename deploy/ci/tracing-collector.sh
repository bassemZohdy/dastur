#!/usr/bin/env bash
# FEAT-009.5: tracing against a real OpenTelemetry Collector. Starts the
# contrib collector with a file exporter, runs Studio (OTLP/HTTP) and Verdict
# (OTLP/gRPC) with tracing to it, makes a publish and a decision in one
# trace, and checks the collector's file holds the spans of that trace from
# both services, and that Studio's bundle and decision-shipping spans are
# children of Verdict's client spans.
#
# Needs: docker, go, curl, jq. Run from the repository root:
#   bash deploy/ci/tracing-collector.sh
set -euo pipefail

collector_image=otel/opentelemetry-collector-contrib:0.116.1
work=$(mktemp -d)
pids=()
cleanup() {
  for p in "${pids[@]:-}"; do kill "$p" 2>/dev/null || true; done
  docker rm -f pm-tracing-collector >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

mkdir "$work/out"
chmod 777 "$work/out" # the collector image runs as a non-root user
cat >"$work/collector.yaml" <<'YAML'
receivers:
  otlp:
    protocols:
      http: { endpoint: 0.0.0.0:4318 }
      grpc: { endpoint: 0.0.0.0:4317 }
exporters:
  file:
    path: /out/traces.json
    flush_interval: 1s
service:
  pipelines:
    traces: { receivers: [otlp], exporters: [file] }
YAML
docker run -d --name pm-tracing-collector -p 127.0.0.1:4317:4317 -p 127.0.0.1:4318:4318 \
  -v "$work/collector.yaml:/etc/otelcol/config.yaml:ro" -v "$work/out:/out" \
  "$collector_image" --config /etc/otelcol/config.yaml >/dev/null

wait_for() { # description, command...
  local what=$1
  shift
  for _ in $(seq 1 60); do
    "$@" >/dev/null 2>&1 && return 0
    sleep 1
  done
  echo "timed out waiting for: $what" >&2
  docker logs pm-tracing-collector >&2 || true
  return 1
}

go build -o "$work/studio" ./studio-api/cmd/studio
go build -o "$work/verdict" ./verdict/cmd/verdict

studio=127.0.0.1:18081
verdict=127.0.0.1:18080
token=ci-only-studio-token-0123456789
bundlekey=ci-only-bundle-key-0123456789
verdictkey=ci-only-verdict-api-key-0123456789

wait_for "the collector" bash -c 'exec 3<>/dev/tcp/127.0.0.1/4318'

DASTUR_STUDIO_REGISTRY_STORE=memory DASTUR_STUDIO_AUTH_TOKEN=$token \
  DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY=$bundlekey DASTUR_STUDIO_INTERFACES_LISTEN=$studio \
  DASTUR_STUDIO_DECISIONS_ENABLED=true \
  DASTUR_STUDIO_TRACING_ENABLED=true DASTUR_STUDIO_TRACING_ENDPOINT=http://127.0.0.1:4318 \
  "$work/studio" >"$work/studio.log" 2>&1 &
studio_pid=$!
pids+=("$studio_pid")
wait_for "Studio" curl -sf "http://$studio/healthz"

DASTUR_VERDICT_SYNC_URL=http://$studio/v1/bundles/latest DASTUR_VERDICT_SYNC_API_KEY=$bundlekey \
  DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true DASTUR_VERDICT_SYNC_INTERVAL=1s \
  DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=$verdict DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:19090 \
  DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=$verdictkey \
  DASTUR_VERDICT_DECISION_LOG_SINK=discard \
  DASTUR_VERDICT_DECISION_LOG_SHIP_ENABLED=true DASTUR_VERDICT_DECISION_LOG_SHIP_INTERVAL=500ms \
  DASTUR_VERDICT_TRACING_ENABLED=true DASTUR_VERDICT_TRACING_PROTOCOL=grpc DASTUR_VERDICT_TRACING_ENDPOINT=http://127.0.0.1:4317 \
  "$work/verdict" >"$work/verdict.log" 2>&1 &
verdict_pid=$!
pids+=("$verdict_pid")

# One trace for the publish and the decision.
trace=4bf92f3577b34da6a3ce929d0e0e4736
tp="00-$trace-00f067aa0ba902b7-01"

jq '{document: .}' examples/agent-tool-guardrail.policy.json |
  curl -sf -X POST "http://$studio/v1/policies" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' -d @- >/dev/null
curl -sf -X POST "http://$studio/v1/policies/agent-tool-guardrail/publish" \
  -H "Authorization: Bearer $token" -H "traceparent: $tp" >/dev/null

wait_for "Verdict ready" curl -sf "http://127.0.0.1:19090/readyz"
curl -sf -X POST "http://$verdict/v1/decide" -H "Authorization: Bearer $verdictkey" \
  -H 'Content-Type: application/json' -H "traceparent: $tp" \
  -d '{"policy":"agent-tool-guardrail","input":{"tool":"send_email","recipientDomain":"external.com"}}' >/dev/null
wait_for "the decision in Studio's store" bash -c \
  "curl -sf -H 'Authorization: Bearer $token' http://$studio/v1/decisions | jq -e '.decisions | length >= 1'"

# SIGTERM sends what is queued; then the collector writes its file.
kill -TERM "$verdict_pid" "$studio_pid"
wait "$verdict_pid" "$studio_pid" || true
pids=()
sleep 3
docker stop pm-tracing-collector >/dev/null
out=$work/out/traces.json
test -s "$out" || { echo "the collector wrote no spans" >&2; exit 1; }

# One flat line per span: service, name, trace, span, parent.
jq -r '.resourceSpans[] | (.resource.attributes[] | select(.key=="service.name") | .value.stringValue) as $svc
  | .scopeSpans[].spans[] | [$svc, .name, .traceId, .spanId, (.parentSpanId // "")] | @tsv' "$out" >"$work/spans.tsv"
cat "$work/spans.tsv"

has() { awk -F'\t' -v s="$1" -v n="$2" -v t="$3" '$1==s && $2==n && $3==t {f=1} END {exit !f}' "$work/spans.tsv"; }
has dastur-studio "POST /v1/policies/{id}/publish" "$trace" || { echo "no Studio publish span in trace $trace" >&2; exit 1; }
has dastur-verdict "POST /v1/decide" "$trace" || { echo "no Verdict decide span in trace $trace" >&2; exit 1; }

# Studio's request span is the child of Verdict's client span.
# The client span may be written after its child: read the spans twice.
linked2() { cat "$work/spans.tsv" "$work/spans.tsv" | linked_stdin "$1" "$2"; }
linked_stdin() {
  awk -F'\t' -v c="$1" -v s="$2" '
    $1=="dastur-verdict" && $2==c {cli[$3 SUBSEP $4]=1}
    $1=="dastur-studio" && $2==s && (($3 SUBSEP $5) in cli) {f=1}
    END {exit !f}'
}
linked2 bundle.sync "GET /v1/bundles/latest" || { echo "no Studio bundle span is a child of a Verdict bundle.sync span" >&2; exit 1; }
linked2 decisions.ship "POST /v1/decisions" || { echo "no Studio decisions span is a child of a Verdict decisions.ship span" >&2; exit 1; }
echo "tracing-collector: ok"
