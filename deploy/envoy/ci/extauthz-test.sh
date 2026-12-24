#!/usr/bin/env bash
# Verdict as the external authorization service of a real Envoy
# (spec/ext-authz.md, FEAT-009.3). Builds Studio and Verdict from this
# checkout, publishes three policies, starts Envoy (a container, host
# network) with deploy/envoy/envoy.yaml, and checks what a client sees
# through Envoy: allowed, denied with the policy's reason, a request body
# that reaches the policy, an advisory policy, an unknown policy, the dynamic
# metadata in Envoy's access log, the decision records, and Verdict down.
# With failure_mode_allow false and true, a refused key and a check that runs
# out of time are denials (503), never a pass. With failure_mode_allow true a
# request goes through when Envoy gets no answer; spec/ext-authz.md, "When
# Envoy gets no answer", lists those cases.
#
#   bash deploy/envoy/ci/extauthz-test.sh
#
# Needs Go, curl, jq and Docker. ENVOY_IMAGE picks another Envoy.
set -euo pipefail
cd "$(dirname "$0")/../../.."

ENVOY_IMAGE=${ENVOY_IMAGE:-envoyproxy/envoy:v1.33.14}
FRONT=18000 UPSTREAM=18001 STUDIO=18081 GRPC=19000 HTTP=19080 MGMT=19090
STUDIO_TOKEN=ci-only-studio-token BUNDLE_KEY=ci-only-bundle-key API_KEY=ci-only-ext-authz-key
work=$(mktemp -d)
pids=() envoy=""
cleanup() {
  [ -n "$envoy" ] && docker rm -f "$envoy" >/dev/null 2>&1 || true
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  rm -rf "$work"
}
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; [ -n "$envoy" ] && docker logs "$envoy" 2>&1 | tail -30 >&2; tail -30 "$work/verdict.log" >&2 || true; exit 1; }
eventually() { # what, command...
  local what=$1; shift
  for _ in $(seq 1 100); do "$@" >/dev/null 2>&1 && return 0; sleep 0.2; done
  fail "timed out waiting for $what"
}

go build -o "$work/studio" ./studio-api/cmd/studio
go build -o "$work/verdict" ./verdict/cmd/verdict

DASTUR_STUDIO_REGISTRY_STORE=memory DASTUR_STUDIO_AUTH_TOKEN=$STUDIO_TOKEN \
DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:$STUDIO DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY=$BUNDLE_KEY \
  "$work/studio" >"$work/studio.log" 2>&1 &
pids+=($!)
eventually Studio curl -sf http://127.0.0.1:$STUDIO/healthz
for p in orders-access orders-advisory orders-slow; do
  curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" -H 'Content-Type: application/json' \
    --data "{\"document\": $(cat deploy/envoy/ci/$p.policy.json)}" http://127.0.0.1:$STUDIO/v1/policies >/dev/null
  curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" http://127.0.0.1:$STUDIO/v1/policies/$p/publish >/dev/null
  echo "published $p"
done

start_verdict() { # [VAR=value...]: settings for this start only
  env DASTUR_VERDICT_SYNC_URL=http://127.0.0.1:$STUDIO/v1/bundles/latest DASTUR_VERDICT_SYNC_API_KEY=$BUNDLE_KEY \
  DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true DASTUR_VERDICT_SYNC_INTERVAL=1s \
  DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:$HTTP DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:$MGMT \
  DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true DASTUR_VERDICT_INTERFACES_GRPC_LISTEN=127.0.0.1:$GRPC \
  DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY=$API_KEY \
  DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true \
    "$@" "$work/verdict" >>"$work/verdict.log" 2>&1 &
  verdict_pid=$!
  pids+=($verdict_pid)
  eventually "Verdict to load the bundle" curl -sf http://127.0.0.1:$MGMT/readyz
}
start_verdict

# Envoy sends at most 768 KiB of a body, 256 KiB below Verdict's 1 MiB
# maxRequestBytes (spec/ext-authz.md, "When Envoy gets no answer"). The example
# configuration sends only the first 1 KiB, which would hide the slow body.
sed -e "s/__FRONT_PORT__/$FRONT/g" -e "s/__UPSTREAM_PORT__/$UPSTREAM/g" -e "s/__VERDICT_PORT__/$GRPC/g" -e "s/__API_KEY__/$API_KEY/g" \
  -e "s/max_request_bytes: 1024/max_request_bytes: 786432/" deploy/envoy/envoy.yaml >"$work/envoy.yaml"
chmod 644 "$work/envoy.yaml"
envoy=$(docker run -d --network host -v "$work/envoy.yaml:/etc/envoy/envoy.yaml:ro" "$ENVOY_IMAGE" -c /etc/envoy/envoy.yaml --log-level warn --file-flush-interval-msec 100)
docker exec "$envoy" envoy --version 2>/dev/null | sed -n 's/.*version: [^/]*\/\([^/]*\)\/.*/envoy: \1/p' || true
eventually "Envoy" curl -s -o /dev/null http://127.0.0.1:$FRONT/public

# expect CODE BODY-PATTERN curl-args...: the status and body a client sees.
expect() {
  local code=$1 pattern=$2; shift 2
  local out got
  out=$(curl -s -w '\n%{http_code}' "$@" || true)
  got=${out##*$'\n'}
  out=${out%$'\n'*}
  local args="$*"
  args=${args:0:200}
  [ "$got" = "$code" ] || fail "$args answered $got, want $code: $out"
  grep -q -- "$pattern" <<<"$out" || fail "$args answered \"$out\", want it to contain \"$pattern\""
  echo "ok: $code $args"
}
F=http://127.0.0.1:$FRONT
expect 200 "reached the upstream" $F/orders/7                                  # internal-reads: GET, tier from the route
expect 200 "reached the upstream" $F/healthz
expect 403 "Nothing allows this" -X DELETE $F/orders/7                          # the default, with its reason
expect 200 "reached the upstream" -X DELETE -H 'x-role: admin' $F/orders/7      # a header reaches the policy
expect 403 "Refunds go through review" -X POST -H 'x-role: admin' --data '{"refund": true}' $F/orders/7   # so does the body
expect 200 "reached the upstream" -X POST -H 'x-role: admin' --data '{"note": "ok"}' $F/orders/7
expect 200 "reached the upstream" -X DELETE $F/advisory/7                       # advisory: says no, does not bind
expect 403 "" $F/unknown/7                                                      # a policy that is not in the bundle
expect 200 "reached the upstream" -X DELETE $F/public/7                         # a route without the filter

# Envoy put the dynamic metadata of the answers in its access log.
sleep 1
log=$(docker logs "$envoy" 2>/dev/null | grep '^{' || true)
meta() { jq -c --arg p "$1" --arg c "$2" 'select(.path == $p and .code == ($c|tonumber))' <<<"$log" | head -1; }
m=$(meta /orders/7 403); [ -n "$m" ] || fail "no access log line for the denied DELETE: $log"
[ "$(jq -r .policy <<<"$m")" = orders-access ] && [ "$(jq -r .status <<<"$m")" = FIRED ] && [ "$(jq -r .outcome <<<"$m")" = DENY ] \
  || fail "the metadata of a denial: $m"
m=$(meta /advisory/7 200)
[ "$(jq -r .policy <<<"$m")" = orders-advisory ] && [ "$(jq -r .advice <<<"$m")" = deny ] || fail "the metadata of the advisory policy: $m"
echo "ok: the access log has the dynamic metadata (policy, status, outcome, advice)"

# Every check that reached a policy is a decision record of interface ext_authz.
n=$(grep -c '"interface":"ext_authz"' "$work/verdict.log" || true)
[ "$n" -eq 7 ] || fail "$n decision records of interface ext_authz, want 7 (none for the unknown policy and the route without the filter)"
grep '"interface":"ext_authz"' "$work/verdict.log" | grep -q '"path":"/orders/7"' || fail "the records do not hold the request"
echo "ok: $n decision records of interface ext_authz"

# A wrong key is refused by Verdict, and Envoy denies with the neutral 503:
# the end user is not told about Verdict's keys.
sed -i "s/$API_KEY/wrong-key/" "$work/envoy.yaml"
docker restart "$envoy" >/dev/null
eventually "Envoy after the restart" curl -s -o /dev/null $F/public
expect 503 "could not be checked" $F/orders/7

# With Verdict down, Envoy denies (failure_mode_allow: false).
sed -i "s/wrong-key/$API_KEY/" "$work/envoy.yaml"
docker restart "$envoy" >/dev/null
eventually "Envoy after the restart" curl -s -o /dev/null $F/public
expect 200 "reached the upstream" $F/orders/7
kill "$verdict_pid"; wait "$verdict_pid" 2>/dev/null || true
expect 403 "" $F/orders/7

# failure_mode_allow: true. A refused key and a check that runs out of time
# are denials, as they are with false; spec/ext-authz.md, "When Envoy gets no
# answer", lists the cases that let a request through.
restart_envoy() {
  docker restart "$envoy" >/dev/null
  eventually "Envoy after the restart" curl -s -o /dev/null $F/public
}
stop_verdict() { kill "$verdict_pid"; wait "$verdict_pid" 2>/dev/null || true; }
sed -i "s/failure_mode_allow: false/failure_mode_allow: true/" "$work/envoy.yaml"
start_verdict
sed -i "s/$API_KEY/wrong-key/" "$work/envoy.yaml"
restart_envoy
expect 503 "could not be checked" -X DELETE $F/orders/7   # the policy would deny it; the upstream is not reached
sed -i "s/wrong-key/$API_KEY/" "$work/envoy.yaml"
restart_envoy
expect 403 "Nothing allows this" -X DELETE $F/orders/7    # a denial of the policy stays a denial

# A check that runs out of time: Verdict is started with a 1 ms request
# timeout, and the slow policy takes longer than that. With the default
# timeout the same body reaches the rule, which does not match, so the
# default denies.
head -c 700000 /dev/zero | tr '\0' a >"$work/big.body"
stop_verdict
start_verdict DASTUR_VERDICT_INTERFACES_GRPC_REQUEST_TIMEOUT=1ms
restart_envoy
expect 503 "did not finish within the request timeout" -X POST --data-binary "@$work/big.body" $F/slow/orders
stop_verdict
start_verdict
restart_envoy
expect 403 "Nothing allows this" -X POST --data-binary "@$work/big.body" $F/slow/orders

# A client cannot reach Verdict's size limit: Envoy cuts a larger body at
# 768 KiB (it allows partial messages), and that with a long query, which is in
# the check twice, stays inside what Verdict accepts. The policy denies it; the
# library would refuse it, and the request would go through.
head -c 1048000 /dev/zero | tr '\0' a >"$work/huge.body"
query=$(head -c 50000 /dev/zero | tr '\0' q)
expect 403 "Nothing allows this" -X DELETE --data-binary "@$work/huge.body" "$F/orders/7?q=$query"

# With Verdict stopped, failure_mode_allow: true lets the request through.
# The denials above show that this is not a pass for every failure.
stop_verdict
expect 200 "reached the upstream" -X DELETE $F/orders/7
echo "ok: with Verdict stopped and failure_mode_allow true the request reaches the upstream"
echo "PASS: Envoy $(docker exec "$envoy" envoy --version 2>/dev/null | sed -n 's/.*version: [^/]*\/\([^/]*\)\/.*/\1/p') with Verdict as its ext_authz service"
