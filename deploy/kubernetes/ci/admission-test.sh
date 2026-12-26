#!/usr/bin/env bash
# Verdict as a validating admission webhook (FEAT-011.5, FEAT-042): start a kind
# cluster whose API server calls Verdict over TLS (an AdmissionConfiguration with
# a kubeconfig), install deploy/kubernetes/admission-webhook.yaml next to a
# throwaway Studio that holds three policies, then check that a pod with the
# label owner is admitted and a pod without it is refused with the policy's
# reason, that a server-side dry run gets the same answers, that an advisory
# policy shows as a kubectl warning, that an object over the listener's size
# limit is refused until the limit is raised, that the namespaces the webhook
# excludes are not asked, and that with Verdict stopped failurePolicy Fail
# refuses and Ignore admits. It also checks the caller in the decision log, that
# an autoscaling/v1 request reaches a webhook for autoscaling/v2 as v2, and that
# writes keep working through a certificate rotation, a rolling restart and a
# pod killed by force (the last one must recover within a bound, not stay
# error-free). With AUTH=jwt the API server reads its token from a file that is
# replaced during the run: an expired token is refused, then a new one admitted,
# with no restart of the API server.
# Needs docker (with buildx), kind, kubectl, openssl, curl, perl and base64.
#
#   bash deploy/kubernetes/ci/admission-test.sh
#
# AUTH=mtls (default) has the API server present a client certificate;
# AUTH=bearer has it send the token of its kubeconfig to Verdict's apiKey mode;
# AUTH=jwt has it send an RS256 token from a file (tokenFile) that Verdict
# checks against the key set in the verdict-tls secret.
# KUBECONFIG_USER=*.verdict-system.svc tries the wildcard form of the user name.
# KEEP_CLUSTER=1 leaves the cluster in place; CLUSTER names it; HOST_PORT is the
# local port of Studio (18081). NODE_IMAGE is the kind node image, as in test.sh.
# STUDIO_IMAGE and VERDICT_IMAGE name the images to build (or to use with SKIP_BUILD=1).
# SKIP_BUILD=1 uses images already tagged with those names.
set -euo pipefail
cd "$(dirname "$0")/../../.."

CLUSTER=${CLUSTER:-pm-admission-ci}
AUTH=${AUTH:-mtls}
HOST_PORT=${HOST_PORT:-18081}
STUDIO_IMAGE=${STUDIO_IMAGE:-dastur/studio:ci}
VERDICT_IMAGE=${VERDICT_IMAGE:-dastur/verdict:ci}
# The name of the user in the API server's kubeconfig: how it picks the
# credentials for the webhook's host. The exact host works; so does a wildcard.
KUBECONFIG_USER=${KUBECONFIG_USER:-verdict.verdict-system.svc}
STUDIO_TOKEN=ci-only-studio-token
BEARER=ci-only-apiserver-token-0123456789
ISSUER=dastur-ci-issuer
AUDIENCE=verdict-admission-ci
TIMEOUT=${TIMEOUT:-180s}
# What the API server says when Verdict answers with an error (here a 401 for a token).
REFUSAL="failed calling webhook"
# The replicas of the shipped manifest. Every step scales to this count, so the
# check runs the manifest's own configuration.
REPLICAS=$(tr -d '\r' <deploy/kubernetes/admission-webhook.yaml | awk '$1 == "replicas:" { print $2; exit }')
WRITERS=3
VERDICT_PORT=28443
K="kubectl --context kind-$CLUSTER"
VS="$K -n verdict-system"
work=$(mktemp -d)
pids=()
writer_pids=()

# dump prints the state of the cluster and the last writes when a check fails.
# The logs are read by label, because one pod of two would not show a failure
# that happened on the other.
dump() {
  echo "=== failure: state of the cluster ===" >&2
  $K get pods -A -o wide >&2 || true
  $VS describe pods >&2 || true
  $VS logs -l app.kubernetes.io/name=verdict --all-containers --prefix --tail=100 >&2 || true
  $K get validatingwebhookconfiguration -o yaml >&2 || true
  if [ -s "$work/writes.log" ]; then tail -n 20 "$work/writes.log" >&2; fi
}
cleanup() {
  status=$?
  touch "$work/stop" 2>/dev/null || true
  [ "$status" -eq 0 ] || dump
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  [ -n "${KEEP_CLUSTER:-}" ] || kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
case "$AUTH" in mtls | bearer | jwt) ;; *) fail "AUTH must be mtls, bearer or jwt, not '$AUTH'" ;; esac
now() { date +%s%3N; }
# expect_refused "what" "text that must be in the message" cmd...
expect_refused() {
  local what=$1 text=$2 out
  shift 2
  if out=$("$@" 2>&1); then fail "$what was admitted: $out"; fi
  case "$out" in *"$text"*) echo "refused as expected ($what): $out" ;; *) fail "$what: refused, but the message lacks '$text': $out" ;; esac
}
# eventually "what" cmd...: retry for WAIT seconds (90 by default)
eventually() {
  local what=$1 deadline=$((SECONDS + ${WAIT:-90}))
  shift
  until "$@" >/dev/null 2>&1; do
    [ "$SECONDS" -lt "$deadline" ] || fail "timed out: $what"
    sleep 2
  done
}
# settled: the rollout has finished and the old pods are gone (a terminating pod
# is still listed, so the count is the replicas only when none is left). Until
# then the old pod may still answer on connections that were open.
settled() {
  $VS rollout status deploy/verdict --timeout="$TIMEOUT" >/dev/null
  local deadline=$((SECONDS + 120))
  until [ "$($VS get pods -l app.kubernetes.io/name=verdict -o name | wc -l)" -eq "$REPLICAS" ]; do
    [ "$SECONDS" -lt "$deadline" ] || fail "the old Verdict pods are still there"
    sleep 1
  done
}
# caller_seen "caller": the decision log of the Verdict pods names this caller.
caller_seen() {
  $VS logs -l app.kubernetes.io/name=verdict --all-containers --prefix --tail=-1 >"$work/decisions.log" 2>/dev/null || true
  grep -q "\"caller\":\"$1\"" "$work/decisions.log"
}
# apiserver_id: the container of the API server, which must not change while the
# token file is replaced. A restart would change the container id.
apiserver_id() {
  $K -n kube-system get pods -l component=kube-apiserver \
    -o jsonpath='{.items[0].metadata.uid} {.items[0].status.containerStatuses[0].containerID} {.items[0].status.containerStatuses[0].restartCount}'
}
# verdict_pod_states: the names and restart counts of the Verdict pods, before and after a rotation.
verdict_pod_states() {
  $VS get pods -l app.kubernetes.io/name=verdict \
    -o jsonpath='{range .items[*]}{.metadata.name}={.status.containerStatuses[0].restartCount} {end}'
}

# issue name ext: a serving certificate of the CA, for the key name.key, with the
# extensions of the file ext. The serial comes from the CA's serial file, so a
# second certificate has another serial.
issue() {
  openssl req -newkey rsa:2048 -nodes -keyout "$work/$1.key" -out "$work/$1.csr" -subj "/CN=$1" 2>/dev/null
  openssl x509 -req -in "$work/$1.csr" -CA "$work/ca.crt" -CAkey "$work/ca.key" -CAserial "$work/ca.srl" \
    -CAcreateserial -days 2 -extfile "$work/$2" -out "$work/$1.crt" 2>/dev/null
}
# tls_secret cert key: the verdict-tls secret, with the CA and, for AUTH=jwt, the
# key set that Verdict checks tokens against. Rotation replaces the secret the
# same way, so the key set is never dropped.
tls_secret() {
  local args=(--from-file=tls.crt="$1" --from-file=tls.key="$2" --from-file=ca.crt="$work/ca.crt")
  if [ "$AUTH" = jwt ]; then args+=(--from-file=jwks.json="$work/jwks.json"); fi
  $VS create secret generic verdict-tls "${args[@]}" --dry-run=client -o yaml | $VS apply -f -
}
# served_serial port: the serial of the certificate that the pod behind a local
# port serves. s_client may exit non-zero after the certificate, so its status is
# not checked; an empty answer means the pod does not answer yet.
served_serial() {
  openssl s_client -connect "127.0.0.1:$1" -servername verdict.verdict-system.svc \
    -cert "$work/client.crt" -key "$work/client.key" </dev/null 2>/dev/null \
    | openssl x509 -noout -serial 2>/dev/null || true
}
# rotate: a new serving certificate of the same CA in verdict-tls. It waits until
# each pod serves it, and no pod has restarted.
rotate() {
  issue server-rotated server.ext
  local expect before i=0 port ports=() pod
  expect=$(openssl x509 -in "$work/server-rotated.crt" -noout -serial)
  before=$(verdict_pod_states)
  tls_secret "$work/server-rotated.crt" "$work/server-rotated.key"
  for pod in $($VS get pods -l app.kubernetes.io/name=verdict -o name); do
    i=$((i + 1)); port=$((28500 + i)); ports+=("$port")
    $VS port-forward "$pod" "$port:8443" >"$work/pf-$i.log" 2>&1 &
    pids+=($!)
  done
  local deadline=$((SECONDS + 180))
  for port in "${ports[@]}"; do
    until [ "$(served_serial "$port")" = "$expect" ]; do
      [ "$SECONDS" -lt "$deadline" ] || fail "a pod on port $port does not serve the new certificate ($expect)"
      sleep 2
    done
    echo "port $port serves the new certificate at $(now): $expect"
  done
  [ "$(verdict_pod_states)" = "$before" ] || fail "a Verdict pod restarted during the rotation: $before -> $(verdict_pod_states)"
}

# The writes: labelled dry-run creates, in parallel, for the whole disruption.
# Each attempt is one line in writes.log: its time in ms, then ok or fail and the
# message; mark lines name the windows that are checked.
writer() {
  local i=0 out
  while [ ! -e "$work/stop" ]; do
    i=$((i + 1))
    if out=$($K -n demo run "w$1-$i" --labels=owner=alice --image=registry.k8s.io/pause:3.10 --dry-run=server -o name 2>&1); then
      echo "$(now) ok" >>"$work/writes.log"
    else
      echo "$(now) fail $(echo "$out" | tr '\n' ' ')" >>"$work/writes.log"
    fi
  done
}
writers_start() {
  rm -f "$work/stop"
  : >"$work/writes.log"
  local n
  for n in $(seq "$WRITERS"); do
    writer "$n" &
    writer_pids+=($!)
    pids+=($!)
  done
}
writers_stop() {
  touch "$work/stop"
  local p
  for p in "${writer_pids[@]}"; do wait "$p" || true; done
}
mark() { echo "$(now) mark $1" >>"$work/writes.log"; }
# window_counts name: "attempts refused" of the writes between the marks name-start
# and name-end. Each refusal is printed on stderr with its message.
window_counts() {
  awk -v s="$1-start" -v e="$1-end" '
    $2 == "mark" { if ($3 == s) on = 1; else if ($3 == e) on = 0; next }
    on && $2 == "ok" { n++ }
    on && $2 == "fail" { n++; bad++; print "refused (" s "): " substr($0, index($0, "fail") + 5) > "/dev/stderr" }
    END { print n + 0, bad + 0 }' "$work/writes.log"
}
# check_window name minimum: the writes in the window ran at least minimum times and none was refused.
check_window() {
  local attempts refused
  read -r attempts refused <<<"$(window_counts "$1")"
  echo "$1: $attempts writes, $refused refused"
  [ "$refused" -eq 0 ] || fail "$1: $refused writes were refused (the lines above)"
  [ "$attempts" -ge "$2" ] || fail "$1: only $attempts writes; expected at least $2"
}
# recovery kill_ms: "ms successes" from the kill to the last refused write after
# it (0 when none), and the successes after that write.
recovery() {
  awk -v k="$1" '
    $2 == "fail" && $1 >= k { last = $1; okafter = 0 }
    $2 == "ok" && $1 >= k { okafter++ }
    END { printf "%d %d\n", (last == "" ? 0 : last - k), okafter + 0 }' "$work/writes.log"
}

# A token signed with the CI key (kid ci-1): token sub aud exp.
b64url() { base64 -w0 | tr '+/' '-_' | tr -d '='; }
token() {
  local h p
  h=$(printf '{"alg":"RS256","typ":"JWT","kid":"ci-1"}' | b64url)
  p=$(printf '{"iss":"%s","aud":"%s","sub":"%s","exp":%s}' "$ISSUER" "$2" "$1" "$3" | b64url)
  printf '%s.%s.%s' "$h" "$p" "$(printf '%s.%s' "$h" "$p" | openssl dgst -sha256 -sign "$work/jwt.key" | b64url)"
}
good_token() { token ci-apiserver "$AUDIENCE" "$(($(date +%s) + 3600))"; }
# set_token sub aud exp: the token file of the API server, replaced in one step.
set_token() {
  token "$@" >"$work/admission/.verdict-token.tmp"
  chmod 644 "$work/admission/.verdict-token.tmp"
  mv -f "$work/admission/.verdict-token.tmp" "$work/admission/verdict-token"
}
# apiserver_refuses text: the API server's call to Verdict fails with this text.
apiserver_refuses() {
  local out
  out=$($K -n demo run tokprobe --labels=owner=alice --image=registry.k8s.io/pause:3.10 --dry-run=server -o name 2>&1) && return 1
  case "$out" in *"$1"*) return 0 ;; *) return 1 ;; esac
}
# status_with token: the HTTP status that Verdict answers a direct call with the token.
status_with() {
  local body
  body='{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","request":{"uid":"direct","kind":{"group":"","version":"v1","kind":"Pod"},"resource":{"group":"","version":"v1","resource":"pods"},"name":"direct","namespace":"demo","operation":"CREATE","userInfo":{"username":"ci"},"object":{"metadata":{"name":"direct","labels":{"owner":"alice"}}},"dryRun":true}}'
  curl -s -o /dev/null -w '%{http_code}' --cacert "$work/ca.crt" \
    --resolve "verdict.verdict-system.svc:$VERDICT_PORT:127.0.0.1" \
    -H "Authorization: Bearer $1" -H 'Content-Type: application/json' --data "$body" \
    "https://verdict.verdict-system.svc:$VERDICT_PORT/admission/v1/review"
}

[ -n "${SKIP_BUILD:-}" ] || docker build --file studio-api/Dockerfile --tag "$STUDIO_IMAGE" .
[ -n "${SKIP_BUILD:-}" ] || docker build --file verdict/Dockerfile --tag "$VERDICT_IMAGE" .

# Certificates: one CA signs the serving certificate of Verdict (for the name
# of its Service) and the client certificate of the API server.
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$work/ca.key" -out "$work/ca.crt" -days 2 -subj "/CN=verdict-ci-ca" \
  -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" 2>/dev/null
cat >"$work/server.ext" <<'X'
subjectAltName=DNS:verdict.verdict-system.svc,DNS:verdict.verdict-system.svc.cluster.local
extendedKeyUsage=serverAuth
X
printf 'extendedKeyUsage=clientAuth\n' >"$work/client.ext"
issue server server.ext
issue client client.ext

# The signing key of the tokens and its key set (JWKS), for AUTH=jwt. The
# modulus is the key's n in base64url; 65537, the exponent, is AQAB.
if [ "$AUTH" = jwt ]; then
  openssl genrsa -out "$work/jwt.key" 2048 2>/dev/null
  n=$(openssl rsa -in "$work/jwt.key" -noout -modulus | cut -d= -f2 | perl -ne 'chomp; print pack("H*", $_)' | b64url)
  printf '{"keys":[{"kty":"RSA","kid":"ci-1","alg":"RS256","use":"sig","n":"%s","e":"AQAB"}]}' "$n" >"$work/jwks.json"
fi

# The API server's side: the admission configuration and the kubeconfig it
# names. The user is named for the webhook's Service host, <service>.<namespace>.svc,
# and the files are mounted into the API server's static pod.
mkdir "$work/admission"
cp "$work/ca.crt" "$work/admission/verdict-ca.pem"
cat >"$work/admission/admission.yaml" <<'X'
apiVersion: apiserver.config.k8s.io/v1
kind: AdmissionConfiguration
plugins:
  - name: ValidatingAdmissionWebhook
    configuration:
      apiVersion: apiserver.config.k8s.io/v1
      kind: WebhookAdmissionConfiguration
      kubeConfigFile: /etc/kubernetes/admission/verdict-kubeconfig.yaml
X
case "$AUTH" in
  mtls)
    cp "$work/client.crt" "$work/admission/apiserver-client.pem"
    cp "$work/client.key" "$work/admission/apiserver-client-key.pem"
    creds='client-certificate: /etc/kubernetes/admission/apiserver-client.pem
      client-key: /etc/kubernetes/admission/apiserver-client-key.pem' ;;
  bearer) creds="token: $BEARER" ;;
  # client-go re-reads a tokenFile about once a minute, so the token can be replaced while the API server runs.
  jwt)
    set_token ci-apiserver "$AUDIENCE" "$(($(date +%s) + 3600))"
    creds='tokenFile: /etc/kubernetes/admission/verdict-token' ;;
esac
cat >"$work/admission/verdict-kubeconfig.yaml" <<X
apiVersion: v1
kind: Config
users:
  - name: "$KUBECONFIG_USER"
    user:
      $creds
X
chmod -R a+rX "$work/admission"
cat >"$work/kind.yaml" <<X
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
kubeadmConfigPatches:
  - |
    kind: ClusterConfiguration
    apiServer:
      extraArgs:
        admission-control-config-file: /etc/kubernetes/admission/admission.yaml
      extraVolumes:
        - name: admission
          hostPath: /etc/kubernetes/admission
          mountPath: /etc/kubernetes/admission
          readOnly: true
          pathType: DirectoryOrCreate
nodes:
  - role: control-plane
    extraMounts:
      - hostPath: $work/admission
        containerPath: /etc/kubernetes/admission
X

kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
kind create cluster --name "$CLUSTER" --wait 120s --config "$work/kind.yaml" ${NODE_IMAGE:+--image "$NODE_IMAGE"}
kind load docker-image --name "$CLUSTER" "$STUDIO_IMAGE" "$VERDICT_IMAGE"
$K version | sed "s/^/kubernetes: /" || true

# Studio, with the three policies published.
$K create namespace policies
$K -n policies create secret generic policy-studio --from-literal=token="$STUDIO_TOKEN"
sed "s#image: dastur/studio:ci#image: $STUDIO_IMAGE#" deploy/kubernetes/ci/studio.yaml | $K apply -f -
$K -n policies rollout status deploy/studio --timeout="$TIMEOUT"
$K -n policies port-forward svc/studio "$HOST_PORT:8081" >"$work/pf.log" 2>&1 &
pids+=($!)
eventually "the port-forward to Studio" curl -sf "http://127.0.0.1:$HOST_PORT/healthz"
for p in pod-guard config-advice hpa-probe; do
  curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" -H 'Content-Type: application/json' \
    --data "{\"document\": $(cat "deploy/kubernetes/ci/admission-$p.policy.json")}" "http://127.0.0.1:$HOST_PORT/v1/policies" >/dev/null
  curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" "http://127.0.0.1:$HOST_PORT/v1/policies/$p/publish" >/dev/null
  echo "published $p"
done

# Verdict and the webhook registration, from the example manifest. The
# Deployment's pods are in verdict-system, which the webhook leaves out. The
# manifest's replicas stay as they are.
$K create namespace verdict-system
tls_secret "$work/server.crt" "$work/server.key"
$VS create secret generic verdict-sync --from-literal=api-key=ci-only-bundle-key
ca_bundle=$(base64 <"$work/ca.crt" | tr -d '\n')
sed -e "s#image: dastur/verdict:latest#image: $VERDICT_IMAGE#" \
    -e "s#__CA_BUNDLE__#$ca_bundle#" \
    -e 's#^\( *\)- { name: DASTUR_VERDICT_SYNC_TRUSTED_KEYS.*#\1- { name: DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED, value: "true" }  \# the CI Studio does not sign#' \
    deploy/kubernetes/admission-webhook.yaml | $K apply -f -
# The listener's authentication, and the admission policies: the pods are
# answered by pod-guard, the ConfigMaps by config-advice and the horizontal pod
# autoscalers by hpa-probe. One change, so the Deployment rolls out once.
envs=(DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICIES="configmaps=config-advice,horizontalpodautoscalers.autoscaling=hpa-probe")
case "$AUTH" in
  bearer)
    envs+=(DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="$BEARER" \
      DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_CLIENT_CA_FILE-) ;;
  jwt)
    envs+=(DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=jwt DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_ISSUER="$ISSUER" \
      DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_AUDIENCE="$AUDIENCE" DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_JWKS_FILE=/tls/jwks.json \
      DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_CLIENT_CA_FILE-) ;;
  mtls)
    # The CA above also signed the server's certificate, so name the one client
    # that may call: the API server's certificate has the common name "client".
    envs+=(DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_ALLOWED_SUBJECTS=client) ;;
esac
$VS set env deploy/verdict "${envs[@]}"
$VS rollout status deploy/verdict --timeout="$TIMEOUT"
settled
direct_ok() { [ "$(status_with "$(good_token)")" = 200 ]; }
if [ "$AUTH" = jwt ]; then
  # The direct calls below carry tokens, so they go to the Service through a port-forward.
  $VS port-forward svc/verdict "$VERDICT_PORT:443" >"$work/pf-verdict.log" 2>&1 &
  pids+=($!)
  eventually "Verdict to answer the good token with 200 through the port-forward" direct_ok
fi

$K create namespace demo
ns_labels=$($K get namespace demo -o jsonpath='{.metadata.labels}')
case "$ns_labels" in *'"kubernetes.io/metadata.name":"demo"'*) echo "namespace label is set by the API server: $ns_labels" ;; *) fail "no name label on the namespace: $ns_labels" ;; esac

pod() { # name, then labels as a YAML flow map
  printf 'apiVersion: v1\nkind: Pod\nmetadata:\n  name: %s\n  labels: %s\nspec:\n  containers:\n    - { name: c, image: registry.k8s.io/pause:3.10 }\n' "$1" "$2"
}
hpa_v1() { # name: an autoscaling/v1 horizontal pod autoscaler
  printf 'apiVersion: autoscaling/v1\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: %s\n  labels: { owner: alice }\nspec:\n  scaleTargetRef: { apiVersion: apps/v1, kind: Deployment, name: none }\n  maxReplicas: 2\n' "$1"
}
# refused_v2: the probe's refusal names autoscaling/v2 (a dry run, so nothing is stored).
refused_v2() {
  local out
  out=$(hpa_v1 probe | $K -n demo apply --dry-run=server -f - 2>&1) && return 1
  case "$out" in *"reached the webhook as autoscaling/v2"*) return 0 ;; *) return 1 ;; esac
}

# The bundle takes up to a poll interval to arrive; until it has, Verdict has no
# policy and the webhook refuses everything. Wait until a labelled pod is admitted.
eventually "the policy to be active" $K -n demo run probe --labels=owner=alice --image=registry.k8s.io/pause:3.10 --dry-run=server -o name

# (0) AUTH=jwt: the API server re-reads its token file. Verdict refuses a token
# that has expired, and one for another audience, and admits the good one; a
# replaced token file is read by the API server without a restart.
if [ "$AUTH" = jwt ]; then
  expired=$(token ci-apiserver "$AUDIENCE" "$(($(date +%s) - 3600))")
  other=$(token ci-apiserver other-service "$(($(date +%s) + 3600))")
  [ "$(status_with "$expired")" = 401 ] || fail "Verdict admitted an expired token"
  [ "$(status_with "$other")" = 401 ] || fail "Verdict admitted a token for another audience"
  [ "$(status_with "$(good_token)")" = 200 ] || fail "Verdict refused the good token"
  echo "direct calls: expired 401, other audience 401, good 200"
  apiserver=$(apiserver_id)
  t0=$(now)
  set_token ci-apiserver "$AUDIENCE" "$(($(date +%s) - 3600))"
  WAIT=150 eventually "the API server to refuse the expired token" apiserver_refuses "$REFUSAL"
  echo "the API server read the expired token $(( $(now) - t0 )) ms after the file was replaced"
  expect_refused "a pod with an expired token" "$REFUSAL" \
    $K -n demo run tokprobe --labels=owner=alice --image=registry.k8s.io/pause:3.10 --dry-run=server
  t1=$(now)
  set_token ci-apiserver-2 "$AUDIENCE" "$(($(date +%s) + 3600))"
  WAIT=150 eventually "the API server to admit with the new token" $K -n demo run tokprobe --labels=owner=alice --image=registry.k8s.io/pause:3.10 --dry-run=server -o name
  echo "the API server admitted with the new token $(( $(now) - t1 )) ms after the file was replaced"
  [ "$(apiserver_id)" = "$apiserver" ] || fail "the API server restarted: $apiserver -> $(apiserver_id)"
  echo "the API server did not restart: $(apiserver_id)"
fi

# (a) A pod with the label is admitted, one without is refused with the policy's reason.
pod owned '{ owner: alice }' | $K -n demo apply -f -
$K -n demo get pod owned -o name
expect_refused "a pod without the label owner" 'admission webhook "admission.verdict.dastur.dev" denied the request: A pod must carry the label owner' \
  $K -n demo run unowned --image=registry.k8s.io/pause:3.10
if $K -n demo get pod unowned >/dev/null 2>&1; then fail "the refused pod exists"; fi
expect_refused "kubectl apply of a pod without the label" "A pod must carry the label owner" \
  bash -c "$(declare -f pod); pod unowned2 '{ app: x }' | $K -n demo apply -f -"
# The decision log names the caller: the client certificate, the API key, or the token's subject.
case "$AUTH" in
  mtls) caller=mtls:client ;;
  bearer) caller=apiKey ;;
  jwt) caller=jwt:ci-apiserver-2 ;;
esac
caller_seen "$caller" || fail "the decision log does not name the caller $caller"
echo "decision log names the caller $caller"
# (b) A server-side dry run gets the same answers (sideEffects: None allows it).
pod dry '{ owner: alice }' | $K -n demo apply --dry-run=server -f -
expect_refused "a dry-run pod without the label" "A pod must carry the label owner" \
  bash -c "$(declare -f pod); pod dry2 '{ app: x }' | $K -n demo apply --dry-run=server -f -"
# (c) An advisory policy admits and kubectl prints its advice as a warning.
out=$($K -n demo create configmap plain --from-literal=a=b 2>&1)
case "$out" in *"Warning: advice: A ConfigMap should carry the label owner"*) echo "warning shown: $out" ;; *) fail "no warning from the advisory policy: $out" ;; esac
$K -n demo get configmap plain -o name
# (d) The webhook does not ask for the namespaces it excludes.
$K -n kube-system run unowned-system --image=registry.k8s.io/pause:3.10
$K -n kube-system delete pod unowned-system --wait=false
# (e) Size: an object under Kubernetes' own 1 MiB limit is over the listener's
# limit once the limit is 1 MiB, and is admitted at the manifest's 4 MiB.
head -c 1048000 /dev/zero | tr '\0' x >"$work/big"
out=$($K -n demo create configmap big --from-file=data="$work/big" 2>&1) || fail "a 1.048 MB ConfigMap was refused at 4 MiB: $out"
$K -n demo delete configmap big
$VS set env deploy/verdict DASTUR_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES=1048576
$VS rollout status deploy/verdict --timeout="$TIMEOUT"
settled
eventually "the restarted Verdict to answer" $K -n demo create configmap small --dry-run=server --from-literal=a=b
expect_refused "a 1.048 MB ConfigMap at a 1 MiB listener limit" "failed calling webhook" \
  $K -n demo create configmap big --from-file=data="$work/big"
$VS set env deploy/verdict DASTUR_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES=4194304
$VS rollout status deploy/verdict --timeout="$TIMEOUT"
settled
eventually "the restarted Verdict to answer" $K -n demo create configmap small --dry-run=server --from-literal=a=b

# (4) matchPolicy Equivalent: a request for autoscaling/v1 reaches a webhook that
# is registered for autoscaling/v2 as v2. The probe policy refuses a v2 object,
# so its refusal names the version the webhook saw.
cat <<X | $K apply -f -
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: verdict-conversion-probe
webhooks:
  - name: conversion.verdict.dastur.dev
    clientConfig:
      service:
        name: verdict
        namespace: verdict-system
        path: /admission/v1/review
        port: 443
      caBundle: $ca_bundle
    rules:
      - apiGroups: ["autoscaling"]
        apiVersions: ["v2"]
        operations: ["CREATE"]
        resources: ["horizontalpodautoscalers"]
        scope: Namespaced
    failurePolicy: Fail
    timeoutSeconds: 10
    matchPolicy: Equivalent
    namespaceSelector:
      matchExpressions:
        - key: kubernetes.io/metadata.name
          operator: NotIn
          values: ["kube-system", "verdict-system", "policies"]
    sideEffects: None
    admissionReviewVersions: ["v1"]
X
eventually "the conversion probe to be active" refused_v2
expect_refused "an autoscaling/v1 horizontal pod autoscaler" "reached the webhook as autoscaling/v2" \
  bash -c "$(declare -f hpa_v1); hpa_v1 probe | $K -n demo apply --dry-run=server -f -"

# (5) Writes during disruption: failurePolicy Fail, labelled dry-run creates from
# several workers the whole time. A certificate rotation and a rolling restart
# refuse none; a pod killed by force only has to recover within a bound.
writers_start
mark rotation-start
rotate
mark rotation-end
check_window rotation 50
mark restart-start
$VS rollout restart deploy/verdict
settled
mark restart-end
check_window restart 50
victim=$($VS get pods -l app.kubernetes.io/name=verdict -o name | sed -n 1p)
kill_ms=$(now)
$VS delete "$victim" --grace-period=0 --force
settled
sleep 15
writers_stop
read -r recovered_ms ok_after <<<"$(recovery "$kill_ms")"
echo "killed $victim: the last refused write came $recovered_ms ms after the kill; $ok_after writes succeeded after it"
[ "$recovered_ms" -le 60000 ] || fail "writes were refused for $recovered_ms ms after the kill"
[ "$ok_after" -ge 10 ] || fail "only $ok_after writes succeeded after the kill"

# (f) Verdict stopped: Fail refuses, Ignore admits.
$VS scale deploy/verdict --replicas=0
$VS wait --for=delete pod -l app.kubernetes.io/name=verdict --timeout="$TIMEOUT"
expect_refused "a pod with Verdict stopped, failurePolicy Fail" "failed calling webhook" \
  bash -c "$(declare -f pod); pod outage '{ owner: alice }' | $K -n demo apply -f -"
$K patch validatingwebhookconfiguration verdict-admission --type=json -p '[{"op":"replace","path":"/webhooks/0/failurePolicy","value":"Ignore"}]'
pod outage-ignored '{ app: x }' | $K -n demo apply -f -
$K -n demo get pod outage-ignored -o name
$K patch validatingwebhookconfiguration verdict-admission --type=json -p '[{"op":"replace","path":"/webhooks/0/failurePolicy","value":"Fail"}]'
$VS scale deploy/verdict --replicas="$REPLICAS"
$VS rollout status deploy/verdict --timeout="$TIMEOUT"
settled
eventually "Verdict to answer again" $K -n demo run again --labels=owner=alice --image=registry.k8s.io/pause:3.10 --dry-run=server -o name
echo "OK: the API server admitted a pod with the label and refused one without (AUTH=$AUTH, $REPLICAS replicas), failurePolicy decided during an outage, and writes survived a rotation, a rolling restart and a killed pod"
