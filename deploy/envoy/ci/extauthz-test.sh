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
# Last, Envoy dials Verdict over TLS and mutual TLS (deploy/envoy/verdict-tls.yaml):
# a refused handshake is a 403 with failure_mode_allow false, and a pass with true.
#
#   bash deploy/envoy/ci/extauthz-test.sh
#
# Needs Go, curl, jq and Docker. ENVOY_IMAGE picks another Envoy.
set -euo pipefail
cd "$(dirname "$0")/../../.."

ENVOY_IMAGE=${ENVOY_IMAGE:-envoyproxy/envoy:v1.40.2}
FRONT=18000 UPSTREAM=18001 STUDIO=18081 GRPC=19000 HTTP=19080 MGMT=19090 ADMIN=19091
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

# TLS phase. Certificates are throwaway: a server CA (srv), a client CA (cli)
# with envoy (allowed) and other (same CA, not allowed), and a rogue CA. Each
# case starts its own Envoy, so its stats start at zero.
tls=$work/tls
mkdir -p "$tls"
make_ca() { # name
  openssl req -x509 -newkey rsa:2048 -nodes -keyout "$tls/$1.key" -out "$tls/$1.crt" -days 2 -subj "/CN=$1" \
    -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" 2>/dev/null
}
issue() { # name CN signing-ca extendedKeyUsage [subjectAltName]
  printf 'extendedKeyUsage=%s\n' "$4" >"$tls/$1.ext"
  [ -z "${5:-}" ] || printf 'subjectAltName=%s\n' "$5" >>"$tls/$1.ext"
  openssl req -newkey rsa:2048 -nodes -keyout "$tls/$1.key" -out "$tls/$1.csr" -subj "/CN=$2" 2>/dev/null
  openssl x509 -req -in "$tls/$1.csr" -CA "$tls/$3.crt" -CAkey "$tls/$3.key" -CAcreateserial -days 2 \
    -extfile "$tls/$1.ext" -out "$tls/$1.crt" 2>/dev/null
}
make_ca srv-ca; make_ca cli-ca; make_ca rogue-ca
issue srv verdict.example.internal srv-ca serverAuth DNS:verdict.example.internal
issue srv-wrongname other.example.internal srv-ca serverAuth DNS:other.example.internal
issue rogue-srv verdict.example.internal rogue-ca serverAuth DNS:verdict.example.internal
issue cli-envoy envoy cli-ca clientAuth
issue cli-other other cli-ca clientAuth
issue rogue-cli envoy rogue-ca clientAuth
# cli-expired: CN=envoy of cli-ca, valid for one day in 2020. OpenSSL 3.0 cannot
# set the dates of x509 -req, so openssl ca signs it.
db=$work/ca
mkdir -p "$db/newcerts"; : >"$db/index.txt"; echo 01 >"$db/serial"
cat >"$db/ca.cnf" <<EOF
[ ca ]
default_ca = CA_default
[ CA_default ]
database = $db/index.txt
new_certs_dir = $db/newcerts
serial = $db/serial
default_md = sha256
policy = policy_any
unique_subject = no
x509_extensions = client
[ policy_any ]
commonName = supplied
[ client ]
extendedKeyUsage = clientAuth
EOF
openssl req -newkey rsa:2048 -nodes -keyout "$tls/cli-expired.key" -out "$db/cli-expired.csr" -subj "/CN=envoy" 2>/dev/null
openssl ca -batch -config "$db/ca.cnf" -cert "$tls/cli-ca.crt" -keyfile "$tls/cli-ca.key" \
  -startdate 200101000000Z -enddate 200102000000Z -notext -in "$db/cli-expired.csr" -out "$tls/cli-expired.crt" 2>/dev/null
# Refused for its date and nothing else: it chains to cli-ca, and only the clock fails it.
out=$(openssl verify -CAfile "$tls/cli-ca.crt" -purpose sslclient -no_check_time "$tls/cli-expired.crt" 2>&1 || true)
grep -q ': OK$' <<<"$out" || fail "cli-expired does not chain to cli-ca: $out"
out=$(openssl verify -CAfile "$tls/cli-ca.crt" -purpose sslclient "$tls/cli-expired.crt" 2>&1 || true)
grep -q 'certificate has expired' <<<"$out" || fail "cli-expired is not refused for its date: $out"
chmod 644 "$tls"/*

# tls_verdict CERT MODE: Verdict with TLS on its gRPC interface, the server
# certificate $tls/CERT.crt, and auth mode MODE (apiKey, or mtls for envoy only).
tls_verdict() {
  kill "$verdict_pid" 2>/dev/null || true
  wait "$verdict_pid" 2>/dev/null || true
  local mtls=()
  [ "$2" = apiKey ] || mtls=(DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MTLS_CLIENT_CA_FILE="$tls/cli-ca.crt" DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MTLS_ALLOWED_SUBJECTS=envoy)
  start_verdict DASTUR_VERDICT_INTERFACES_GRPC_TLS_ENABLED=true DASTUR_VERDICT_INTERFACES_GRPC_TLS_CERT_FILE="$tls/$1.crt" \
    DASTUR_VERDICT_INTERFACES_GRPC_TLS_KEY_FILE="$tls/$1.key" DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE="$2" "${mtls[@]}"
}
# render_tls NAME CLIENT FAILURE_MODE_ALLOW: envoy.yaml with the verdict cluster's
# TLS transport socket (presenting the certificate CLIENT, or none) and an admin listener.
render_tls() {
  local certs="s#__CLIENT_CERT__#/etc/envoy/tls/$2.crt#;s#__CLIENT_KEY__#/etc/envoy/tls/$2.key#"
  [ "$2" = none ] && certs='/tls_certificates:/,/private_key:/d'
  sed -e "/^    - name: verdict\$/r deploy/envoy/verdict-tls.yaml" deploy/envoy/envoy.yaml |
    sed -e "s/__FRONT_PORT__/$FRONT/g; s/__UPSTREAM_PORT__/$UPSTREAM/g; s/__VERDICT_PORT__/$GRPC/g; s/__API_KEY__/$API_KEY/g" \
      -e "s#__SERVER_CA__#/etc/envoy/tls/srv-ca.crt#" -e "$certs" \
      -e "s/failure_mode_allow: false/failure_mode_allow: $3/" >"$tls/envoy-$1.yaml"
  printf 'admin:\n  address: { socket_address: { address: 127.0.0.1, port_value: %s } }\n' "$ADMIN" >>"$tls/envoy-$1.yaml"
}
start_tls_envoy() { # NAME: a fresh Envoy container of render_tls NAME
  [ -n "$envoy" ] && docker rm -f "$envoy" >/dev/null 2>&1 || true
  envoy=$(docker run -d --network host -v "$tls:/etc/envoy/tls:ro" "$ENVOY_IMAGE" -c "/etc/envoy/tls/envoy-$1.yaml" \
    --log-level warn --file-flush-interval-msec 100)
  eventually "Envoy $1" curl -sf -o /dev/null http://127.0.0.1:$ADMIN/ready
  eventually "Envoy $1 listening" curl -s -o /dev/null $F/public
}
records() { grep -c '"interface":"ext_authz"' "$work/verdict.log" || true; }
envoy_stats() { curl -s "http://127.0.0.1:$ADMIN/stats?format=json"; }
envoy_stat() { envoy_stats | jq -r --arg n "$1" '[.stats[] | select(.name == $n) | .value] | add // 0'; }
tls_failures() { envoy_stats | jq -r '[.stats[] | select((.name // "") | test("^cluster[.]verdict[.]ssl[.](fail_verify|connection_error)")) | .value] | add // 0'; }
# tls_expect LABEL CODE PATTERN curl-args...: expect, with the case in the ok line.
tls_expect() {
  local label=$1; shift
  expect "$@" | sed "s|^ok: |ok: $label, |"
}
# tls_no_answer LABEL CODE PATTERN curl-args...: Envoy answers alone. Verdict wrote
# no decision record, Envoy counted an ext_authz error, and the TLS handshake failed.
tls_no_answer() {
  local label=$1 before
  shift
  before=$(records)
  tls_expect "$label" "$@"
  [ "$(records)" = "$before" ] || fail "$label: Verdict wrote a decision record"
  [ "$(envoy_stat http.front.ext_authz.error)" = 1 ] || fail "$label: Envoy counted no ext_authz error"
  [ "$(tls_failures)" -ge 1 ] || fail "$label: no TLS failure in the stats of the verdict cluster"
}

tls_verdict srv apiKey
render_tls a none false
start_tls_envoy a
before=$(records)
tls_expect "TLS a (server TLS, API key), GET" 200 "reached the upstream" $F/orders/7
tls_expect "TLS a (server TLS, API key), DELETE" 403 "Nothing allows this" -X DELETE $F/orders/7
[ "$(records)" -eq $((before + 2)) ] || fail "TLS a: the two checks did not each write a decision record"

tls_verdict srv mtls
render_tls b cli-envoy false
start_tls_envoy b
before=$(records)
tls_expect "TLS b (mutual TLS, envoy), GET" 200 "reached the upstream" $F/orders/7
tls_expect "TLS b (mutual TLS, envoy), DELETE" 403 "Nothing allows this" -X DELETE $F/orders/7
[ "$(records)" -eq $((before + 2)) ] || fail "TLS b: the two checks did not each write a decision record"
[ "$(grep '"interface":"ext_authz"' "$work/verdict.log" | tail -n 2 | grep -c '"caller":"mtls:envoy"')" -eq 2 ] \
  || fail "TLS b: the decision records do not name the caller mtls:envoy"

render_tls c1 none false
start_tls_envoy c1
tls_no_answer "TLS c1 (mutual TLS, no client certificate)" 403 "" $F/orders/7
render_tls c2 rogue-cli false
start_tls_envoy c2
tls_no_answer "TLS c2 (mutual TLS, client certificate of the rogue CA)" 403 "" $F/orders/7
render_tls c3 cli-other false
start_tls_envoy c3
tls_no_answer "TLS c3 (mutual TLS, client certificate CN=other)" 403 "" $F/orders/7
render_tls c4 cli-expired false
start_tls_envoy c4
tls_no_answer "TLS c4 (mutual TLS, client certificate CN=envoy, expired)" 403 "" $F/orders/7

render_tls d cli-envoy false
tls_verdict rogue-srv mtls
start_tls_envoy d
tls_no_answer "TLS d1 (Verdict certificate of the rogue CA)" 403 "" $F/orders/7
tls_verdict srv-wrongname mtls
start_tls_envoy d
tls_no_answer "TLS d2 (Verdict certificate with another name)" 403 "" $F/orders/7

tls_verdict srv mtls
render_tls e cli-other true
start_tls_envoy e
tls_no_answer "TLS e (failure_mode_allow, client certificate CN=other), DELETE" 200 "reached the upstream" -X DELETE $F/orders/7
render_tls e2 cli-expired true
start_tls_envoy e2
tls_no_answer "TLS e2 (failure_mode_allow, expired client certificate), DELETE" 200 "reached the upstream" -X DELETE $F/orders/7
render_tls e-control cli-envoy true
start_tls_envoy e-control
before=$(records)
tls_expect "TLS e control (failure_mode_allow, correct certificate), DELETE" 403 "Nothing allows this" -X DELETE $F/orders/7
[ "$(records)" -eq $((before + 1)) ] || fail "TLS e control: the check did not write a decision record"

echo "PASS: Envoy $(docker exec "$envoy" envoy --version 2>/dev/null | sed -n 's/.*version: [^/]*\/\([^/]*\)\/.*/\1/p') with Verdict as its ext_authz service"
