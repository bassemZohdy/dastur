#!/usr/bin/env bash
# The operator as a pod (TASK-017): build the images of Studio and the
# operator, start a kind cluster, install deploy/kubernetes with the built
# operator image next to a throwaway Studio and the admission policy that limits
# the operator to finalizers, create a Policy object and wait until its status
# is Published, then check the finalizer and that a spec patch made with the
# operator's identity is refused. Needs docker, kind and kubectl on the PATH.
#
#   bash deploy/kubernetes/ci/test.sh
#
# KEEP_CLUSTER=1 leaves the cluster in place; CLUSTER names it.
# NODE_IMAGE is the kind node image, and so the Kubernetes version, for
# example kindest/node:v1.36.1@sha256:... (the CI job runs one per version);
# unset, the default image of the kind in use.
# SKIP_BUILD=1 uses images already tagged policy-manager/studio:ci and policy-manager/operator:ci.
set -euo pipefail
cd "$(dirname "$0")/../../.."

CLUSTER=${CLUSTER:-pm-operator-ci}
NS=policies
STUDIO_IMAGE=policy-manager/studio:ci
OPERATOR_IMAGE=policy-manager/operator:ci
TOKEN=ci-only-studio-token
TIMEOUT=${TIMEOUT:-180s}
K="kubectl --context kind-$CLUSTER"

dump() {
  echo "=== failure: state of the cluster ===" >&2
  $K -n "$NS" get all,policies -o wide >&2 || true
  $K -n "$NS" get policies -o yaml >&2 || true
  $K -n "$NS" describe pods >&2 || true
  for d in studio policy-operator; do
    echo "--- logs of $d ---" >&2
    $K -n "$NS" logs "deploy/$d" --tail=200 >&2 || true
  done
}
cleanup() {
  status=$?
  [ "$status" -eq 0 ] || dump
  [ -n "${KEEP_CLUSTER:-}" ] || kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  exit "$status"
}
trap cleanup EXIT

[ -n "${SKIP_BUILD:-}" ] || docker build --file studio-api/Dockerfile --tag "$STUDIO_IMAGE" .
[ -n "${SKIP_BUILD:-}" ] || docker build --file operator/Dockerfile --tag "$OPERATOR_IMAGE" .

kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
kind create cluster --name "$CLUSTER" --wait 120s ${NODE_IMAGE:+--image "$NODE_IMAGE"}
kind load docker-image --name "$CLUSTER" "$STUDIO_IMAGE" "$OPERATOR_IMAGE"

$K version | sed "s/^/kubernetes: /" || true
$K apply -f deploy/kubernetes/crd.yaml
$K wait --for=condition=Established crd/policies.policymanager.bassem.dev --timeout="$TIMEOUT"
$K create namespace "$NS"
$K -n "$NS" create secret generic policy-studio --from-literal=token="$TOKEN"
$K apply -f deploy/kubernetes/ci/studio.yaml
$K -n "$NS" rollout status deploy/studio --timeout="$TIMEOUT"

# The admission policy that limits the operator's patch to finalizers.
$K apply -f deploy/kubernetes/operator-patch-policy.yaml

# The manifest as it is, with the image built here and Studio in the cluster.
sed -e "s#image: policy-manager/operator:latest.*#image: $OPERATOR_IMAGE\n          imagePullPolicy: IfNotPresent#" \
    -e "s#value: \"https://studio.example.com:8080\".*#value: \"http://studio.$NS.svc:8081\" }#" \
    deploy/kubernetes/operator.yaml | $K apply -f -
$K -n "$NS" rollout status deploy/policy-operator --timeout="$TIMEOUT"

$K apply -f deploy/kubernetes/example-policy.yaml
name=maintenance-window
deadline=$((SECONDS + 120))
phase=
while [ "$SECONDS" -lt "$deadline" ]; do
  phase=$($K -n "$NS" get policy "$name" -o jsonpath='{.status.phase}' 2>/dev/null || true)
  [ "$phase" = Published ] && break
  sleep 2
done
if [ "$phase" != Published ]; then
  echo "Policy $name did not reach Published, phase is '$phase'" >&2
  exit 1
fi
$K -n "$NS" get policy "$name"

# (a) With the admission policy in place the operator still adds its finalizer.
finalizers=$($K -n "$NS" get policy "$name" -o jsonpath='{.metadata.finalizers}')
case "$finalizers" in
  *policymanager.bassem.dev/retire-policy*) ;;
  *) echo "Policy $name has no operator finalizer: '$finalizers'" >&2; exit 1 ;;
esac

# (b) A spec patch made with the operator's identity is refused. The binding
# may take a moment to take effect, so try (as a server-side dry run, which
# changes nothing) until it is refused.
as=system:serviceaccount:$NS:policy-operator
refused=
for _ in $(seq 1 30); do
  if out=$($K --as="$as" -n "$NS" patch policy "$name" --type=merge --dry-run=server \
      -p '{"spec":{"document":{"id":"changed-by-the-operator"}}}' 2>&1); then
    sleep 2
  else
    refused=$out
    break
  fi
done
case "$refused" in
  *"may change only metadata.finalizers"*) echo "refused as expected: $refused" ;;
  *) echo "a spec patch with the operator's identity was not refused by the admission policy: '$refused'" >&2; exit 1 ;;
esac
# ... and a finalizer-only patch with that identity is allowed.
$K --as="$as" -n "$NS" patch policy "$name" --type=merge --dry-run=server \
  -p '{"metadata":{"finalizers":["policymanager.bassem.dev/retire-policy"]}}'
echo "OK: Policy $name is Published by the operator running as a pod, limited to finalizers"
