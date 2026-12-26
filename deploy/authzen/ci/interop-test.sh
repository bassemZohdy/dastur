#!/usr/bin/env bash
# The OpenID AuthZEN interoperability tests, Todo scenario (FEAT-009.3).
# Fetches the published test files of openid/authzen at a pinned commit,
# checks them against their SHA-256, builds Studio and Verdict from this
# checkout, publishes deploy/authzen/ci/authzen-todo.policy.json, and asks
# Verdict's AuthZEN adapter every decision of the three spec versions, with
# the comparison of the official runner (run-decisions.mjs).
#
#   bash deploy/authzen/ci/interop-test.sh
#
# Needs Go, Node.js 18 or later, and curl.
set -euo pipefail
cd "$(dirname "$0")/../../.."

COMMIT=242df62c23d12455e28a6087d3f138ae0f72697e   # openid/authzen, 2026-12-16
BASE=https://raw.githubusercontent.com/openid/authzen/$COMMIT/interop/authzen-todo-backend/test
STUDIO=18181 HTTP=19180 MGMT=19190
STUDIO_TOKEN=ci-only-studio-token BUNDLE_KEY=ci-only-bundle-key API_KEY=ci-only-authzen-key
work=$(mktemp -d)
pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$work"; }
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; tail -20 "$work/verdict.log" >&2 || true; exit 1; }
eventually() { local what=$1; shift; for _ in $(seq 1 100); do "$@" >/dev/null 2>&1 && return 0; sleep 0.2; done; fail "timed out waiting for $what"; }

while read -r sum name; do
  curl -fsSL --retry 5 --retry-all-errors -o "$work/$name" "$BASE/$name"
  echo "$sum  $work/$name" | sha256sum -c --quiet - || fail "$name is not the file the test was written for"
done <<'SUMS'
0e39a9eff911edcd42f61b29164907beadec3773869956b7a2341603434dbb31 decisions-authorization-api-1_0-00.json
78465be47daeb494ed36fefcfc4d39c7511381be2df95a20f9a6a40fe4f63a3c decisions-authorization-api-1_0-01.json
26a066ebece7d6b48b56ae9dc53c14b628120d259b7247b5c94d9c547411aab7 decisions-authorization-api-1_0-02.json
SUMS

go build -o "$work/studio" ./studio-api/cmd/studio
go build -o "$work/verdict" ./verdict/cmd/verdict
DASTUR_STUDIO_REGISTRY_STORE=memory DASTUR_STUDIO_AUTH_TOKEN=$STUDIO_TOKEN \
DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:$STUDIO DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY=$BUNDLE_KEY \
  "$work/studio" >"$work/studio.log" 2>&1 &
pids+=($!)
eventually Studio curl -sf http://127.0.0.1:$STUDIO/healthz
curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" -H 'Content-Type: application/json' \
  --data "{\"document\": $(cat deploy/authzen/ci/authzen-todo.policy.json)}" http://127.0.0.1:$STUDIO/v1/policies >/dev/null
curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" http://127.0.0.1:$STUDIO/v1/policies/authzen-todo/publish >/dev/null

DASTUR_VERDICT_SYNC_URL=http://127.0.0.1:$STUDIO/v1/bundles/latest DASTUR_VERDICT_SYNC_API_KEY=$BUNDLE_KEY \
DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true \
DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:$HTTP DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:$MGMT \
DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=$API_KEY \
DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true DASTUR_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true \
DASTUR_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICY=authzen-todo DASTUR_VERDICT_DECISION_LOG_SINK=discard \
  "$work/verdict" >"$work/verdict.log" 2>&1 &
pids+=($!)
eventually "Verdict to load the bundle" curl -sf http://127.0.0.1:$MGMT/readyz

status=0
for v in 00 01 02; do
  node deploy/authzen/ci/run-decisions.mjs http://127.0.0.1:$HTTP "$work/decisions-authorization-api-1_0-$v.json" "Bearer $API_KEY" || status=1
done
[ $status = 0 ] && echo "PASS: the AuthZEN Todo interoperability decisions, openid/authzen at ${COMMIT:0:12}"
exit $status
