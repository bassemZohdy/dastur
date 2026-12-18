#!/usr/bin/env bash
# Verdict as a validating admission webhook (FEAT-011.5): start a kind cluster
# whose API server calls Verdict over mTLS (an AdmissionConfiguration with a
# kubeconfig), install deploy/kubernetes/admission-webhook.yaml next to a
# throwaway Studio that holds two policies, then check that a pod with the
# label owner is admitted and a pod without it is refused with the policy's
# reason, that a server-side dry run gets the same answers, that an advisory
# policy shows as a kubectl warning, that an object over the listener's size
# limit is refused until the limit is raised, that the namespaces the webhook
# excludes are not asked, and that with Verdict stopped failurePolicy Fail
# refuses and Ignore admits. Needs docker, kind, kubectl, openssl, curl.
#
#   bash deploy/kubernetes/ci/admission-test.sh
#
# KUBECONFIG_USER=*.verdict-system.svc tries the wildcard form of the user name.
# AUTH=mtls (default) has the API server present a client certificate;
# AUTH=bearer has it send the token of its kubeconfig to Verdict's apiKey mode.
# KEEP_CLUSTER=1 leaves the cluster in place; CLUSTER names it.
# NODE_IMAGE is the kind node image, as in test.sh.
# SKIP_BUILD=1 uses images already tagged dastur/studio:ci and dastur/verdict:ci.
set -euo pipefail
cd "$(dirname "$0")/../../.."

CLUSTER=${CLUSTER:-pm-admission-ci}
AUTH=${AUTH:-mtls}
# The name of the user in the API server's kubeconfig: how it picks the
# credentials for the webhook's host. The exact host works; so does a wildcard.
KUBECONFIG_USER=${KUBECONFIG_USER:-verdict.verdict-system.svc}
STUDIO_IMAGE=dastur/studio:ci
VERDICT_IMAGE=dastur/verdict:ci
STUDIO_TOKEN=ci-only-studio-token
BEARER=ci-only-apiserver-token-0123456789
TIMEOUT=${TIMEOUT:-180s}
K="kubectl --context kind-$CLUSTER"
VS="$K -n verdict-system"
work=$(mktemp -d)
pf_pid=

dump() {
  echo "=== failure: state of the cluster ===" >&2
  $K get pods -A -o wide >&2 || true
  $VS describe pods >&2 || true
  $VS logs deploy/verdict --tail=100 >&2 || true
  $K get validatingwebhookconfiguration -o yaml >&2 || true
}
cleanup() {
  status=$?
  [ "$status" -eq 0 ] || dump
  [ -z "$pf_pid" ] || kill "$pf_pid" 2>/dev/null || true
  [ -n "${KEEP_CLUSTER:-}" ] || kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
# expect_refused "what" "text that must be in the message" cmd...
expect_refused() {
  local what=$1 text=$2 out
  shift 2
  if out=$("$@" 2>&1); then fail "$what was admitted: $out"; fi
  case "$out" in *"$text"*) echo "refused as expected ($what): $out" ;; *) fail "$what: refused, but the message lacks '$text': $out" ;; esac
}
# eventually "what" cmd...: retry for 90 s
eventually() {
  local what=$1 deadline=$((SECONDS + 90))
  shift
  until "$@" >/dev/null 2>&1; do
    [ "$SECONDS" -lt "$deadline" ] || fail "timed out: $what"
    sleep 2
  done
}

[ -n "${SKIP_BUILD:-}" ] || docker build --file studio-api/Dockerfile --tag "$STUDIO_IMAGE" .
[ -n "${SKIP_BUILD:-}" ] || docker build --file verdict/Dockerfile --tag "$VERDICT_IMAGE" .

# Certificates: one CA signs the serving certificate of Verdict (for the name
# of its Service) and the client certificate of the API server.
cd "$work"
openssl req -x509 -newkey rsa:2048 -nodes -keyout ca.key -out ca.crt -days 2 -subj "/CN=verdict-ci-ca" \
  -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" 2>/dev/null
cat >server.ext <<'X'
subjectAltName=DNS:verdict.verdict-system.svc,DNS:verdict.verdict-system.svc.cluster.local
extendedKeyUsage=serverAuth
X
printf 'extendedKeyUsage=clientAuth\n' >client.ext
for name in server client; do
  openssl req -newkey rsa:2048 -nodes -keyout "$name.key" -out "$name.csr" -subj "/CN=$name" 2>/dev/null
  openssl x509 -req -in "$name.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days 2 -extfile "$name.ext" -out "$name.crt" 2>/dev/null
done

# The API server's side: the admission configuration and the kubeconfig it
# names. The user is named for the webhook's Service host, <service>.<namespace>.svc,
# and the files are mounted into the API server's static pod.
mkdir admission
cp ca.crt admission/verdict-ca.pem
cat >admission/admission.yaml <<'X'
apiVersion: apiserver.config.k8s.io/v1
kind: AdmissionConfiguration
plugins:
  - name: ValidatingAdmissionWebhook
    configuration:
      apiVersion: apiserver.config.k8s.io/v1
      kind: WebhookAdmissionConfiguration
      kubeConfigFile: /etc/kubernetes/admission/verdict-kubeconfig.yaml
X
if [ "$AUTH" = mtls ]; then
  cp client.crt admission/apiserver-client.pem
  cp client.key admission/apiserver-client-key.pem
  creds='client-certificate: /etc/kubernetes/admission/apiserver-client.pem
      client-key: /etc/kubernetes/admission/apiserver-client-key.pem'
else
  creds="token: $BEARER"
fi
cat >admission/verdict-kubeconfig.yaml <<X
apiVersion: v1
kind: Config
users:
  - name: "$KUBECONFIG_USER"
    user:
      $creds
X
chmod -R a+rX admission
cat >kind.yaml <<X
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
cd - >/dev/null

kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
kind create cluster --name "$CLUSTER" --wait 120s --config "$work/kind.yaml" ${NODE_IMAGE:+--image "$NODE_IMAGE"}
kind load docker-image --name "$CLUSTER" "$STUDIO_IMAGE" "$VERDICT_IMAGE"
$K version | sed "s/^/kubernetes: /" || true

# Studio, with the two policies published.
$K create namespace policies
$K -n policies create secret generic policy-studio --from-literal=token="$STUDIO_TOKEN"
$K apply -f deploy/kubernetes/ci/studio.yaml
$K -n policies rollout status deploy/studio --timeout="$TIMEOUT"
$K -n policies port-forward svc/studio 18081:8081 >"$work/pf.log" 2>&1 &
pf_pid=$!
eventually "the port-forward to Studio" curl -sf http://127.0.0.1:18081/healthz
for p in pod-guard config-advice; do
  curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" -H 'Content-Type: application/json' \
    --data "{\"document\": $(cat deploy/kubernetes/ci/admission-$p.policy.json)}" http://127.0.0.1:18081/v1/policies >/dev/null
  curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" http://127.0.0.1:18081/v1/policies/$p/publish >/dev/null
  echo "published $p"
done

# Verdict and the webhook registration, from the example manifest. The
# Deployment's pods are in verdict-system, which the webhook leaves out.
$K create namespace verdict-system
$VS create secret generic verdict-tls --from-file=tls.crt="$work/server.crt" --from-file=tls.key="$work/server.key" --from-file=ca.crt="$work/ca.crt"
$VS create secret generic verdict-sync --from-literal=api-key=ci-only-bundle-key
ca_bundle=$(base64 <"$work/ca.crt" | tr -d '\n')
sed -e "s#image: dastur/verdict:latest#image: $VERDICT_IMAGE#" \
    -e "s#__CA_BUNDLE__#$ca_bundle#" \
    -e "s#^  replicas: 2#  replicas: 1#" \
    -e 's#^\( *\)- { name: DASTUR_VERDICT_SYNC_TRUSTED_KEYS.*#\1- { name: DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED, value: "true" }  \# the CI Studio does not sign#' \
    deploy/kubernetes/admission-webhook.yaml | $K apply -f -
if [ "$AUTH" = bearer ]; then
  $VS set env deploy/verdict DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey \
    DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="$BEARER" DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_CLIENT_CA_FILE-
else
  # The CA above also signed the server's certificate, so name the one client
  # that may call: the API server's certificate has the common name "client".
  $VS set env deploy/verdict DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_ALLOWED_SUBJECTS=client
fi
$VS rollout status deploy/verdict --timeout="$TIMEOUT"

$K create namespace demo
ns_labels=$($K get namespace demo -o jsonpath='{.metadata.labels}')
case "$ns_labels" in *'"kubernetes.io/metadata.name":"demo"'*) echo "namespace label is set by the API server: $ns_labels" ;; *) fail "no name label on the namespace: $ns_labels" ;; esac

pod() { # name, then labels as a YAML flow map
  printf 'apiVersion: v1\nkind: Pod\nmetadata:\n  name: %s\n  labels: %s\nspec:\n  containers:\n    - { name: c, image: registry.k8s.io/pause:3.10 }\n' "$1" "$2"
}

# The bundle takes up to a poll interval to arrive; until it has, Verdict has no
# policy and the webhook refuses everything. Wait until a labelled pod is admitted.
eventually "the policy to be active" $K -n demo run probe --labels=owner=alice --image=registry.k8s.io/pause:3.10 --dry-run=server -o name
# (a) A pod with the label is admitted, one without is refused with the policy's reason.
pod owned '{ owner: alice }' | $K -n demo apply -f -
$K -n demo get pod owned -o name
expect_refused "a pod without the label owner" 'admission webhook "admission.verdict.dastur.dev" denied the request: A pod must carry the label owner' \
  $K -n demo run unowned --image=registry.k8s.io/pause:3.10
if $K -n demo get pod unowned >/dev/null 2>&1; then fail "the refused pod exists"; fi
expect_refused "kubectl apply of a pod without the label" "A pod must carry the label owner" \
  bash -c "$(declare -f pod); pod unowned2 '{ app: x }' | $K -n demo apply -f -"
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
eventually "the restarted Verdict to answer" $K -n demo create configmap small --dry-run=server --from-literal=a=b
expect_refused "a 1.048 MB ConfigMap at a 1 MiB listener limit" "failed calling webhook" \
  $K -n demo create configmap big --from-file=data="$work/big"
$VS set env deploy/verdict DASTUR_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES=4194304
$VS rollout status deploy/verdict --timeout="$TIMEOUT"
eventually "the restarted Verdict to answer" $K -n demo create configmap small --dry-run=server --from-literal=a=b
# (f) Verdict stopped: Fail refuses, Ignore admits.
$VS scale deploy/verdict --replicas=0
$VS wait --for=delete pod -l app.kubernetes.io/name=verdict --timeout="$TIMEOUT"
expect_refused "a pod with Verdict stopped, failurePolicy Fail" "failed calling webhook" \
  bash -c "$(declare -f pod); pod outage '{ owner: alice }' | $K -n demo apply -f -"
$K patch validatingwebhookconfiguration verdict-admission --type=json -p '[{"op":"replace","path":"/webhooks/0/failurePolicy","value":"Ignore"}]'
pod outage-ignored '{ app: x }' | $K -n demo apply -f -
$K -n demo get pod outage-ignored -o name
$K patch validatingwebhookconfiguration verdict-admission --type=json -p '[{"op":"replace","path":"/webhooks/0/failurePolicy","value":"Fail"}]'
$VS scale deploy/verdict --replicas=1
$VS rollout status deploy/verdict --timeout="$TIMEOUT"
eventually "Verdict to answer again" $K -n demo run again --labels=owner=alice --image=registry.k8s.io/pause:3.10 --dry-run=server -o name
echo "OK: the API server admitted a pod with the label and refused one without (AUTH=$AUTH), and failurePolicy decided during an outage"
