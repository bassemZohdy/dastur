# Kubernetes: policies as cluster objects

A policy can be kept in a cluster as a `Policy` object. The operator brings every such object into Studio and writes to the object what became of it (FR-6.8, [ADR-039](adr/039-kubernetes-operator.md)).

```yaml
apiVersion: dastur.dev/v1alpha1
kind: Policy
metadata:
  name: maintenance-window
  namespace: policies
spec:
  document:            # the policy document, as Studio takes it, without a version
    id: maintenance-window
    scope: { kind: deployment }
    # ...
  tests:               # optional: the test cases of the version it publishes
    - name: night is frozen
      input: { hourUtc: 23 }
      expect: { status: FIRED, outcome: HOLD }
```

```
$ kubectl -n policies get policies
NAME                 POLICY               PHASE       VERSION   AGE
maintenance-window   maintenance-window   Published   3         2d
```

## What the operator is

A client of two APIs. It lists and watches `Policy` objects, asks Studio to publish what each says through the same calls a person's publish makes, and patches the status of the object. It evaluates nothing, signs nothing, holds no state, and serves nothing but `/healthz` and `/readyz`.

The CI image smoke test starts the container without a Studio URL. It must
exit with `operator.studio.url is required: the operator has nowhere to bring policies to`.

Decisions do not pass through it and do not depend on it. Verdict gets its bundles from Studio as always. If the operator is down, objects are not brought into Studio until it is back; nothing that is already published changes.

## Install

```bash
kubectl apply -f deploy/kubernetes/crd.yaml
```

```bash
kubectl create namespace policies
```

```bash
kubectl -n policies create secret generic policy-studio --from-literal=token=<a Studio token>
```

Set the address of Studio and the image in `deploy/kubernetes/operator.yaml` (build the image with `docker build -f operator/Dockerfile -t dastur/operator .`), then:

```bash
kubectl apply -f deploy/kubernetes/operator.yaml
```

```bash
kubectl apply -f deploy/kubernetes/example-policy.yaml
```

Then limit what the operator's identity can patch (see [Security](#security)):

```bash
kubectl apply -f deploy/kubernetes/operator-patch-policy.yaml
```

The token belongs to an identity in Studio that may write and publish (the roles `author` and `publisher`). When an environment listed in `studio.protectedEnvironments` is affected, the identity also needs the role `releaser` for the policy's namespace. Publishing into a protected first environment needs it for that namespace too. Deleting an object whose policy is active in a protected environment needs it too (see the deletion note below). A refusal is shown in the status of the object with the permission, the environment and the namespace; the operator tries again after a pause that grows up to the resync interval.

Every setting is an option of the `operator` section of the configuration ([configuration.md](configuration.md#operator)), given to the pod as `DASTUR_OPERATOR_*` variables.

## The status

| `status.phase` | Meaning | `Ready` |
|---|---|---|
| `Published` | Studio's latest version of the policy is what the object says. `status.version` is that version. | `True` |
| `InReview` | Studio stored a request to publish and waits for a reviewer (`status.review`). Nothing is live yet. | `False` |
| `Refused` | The object cannot be published as it is: Studio found the policy invalid, a test case fails, another object owns the policy id, or the document carries a version. `status.message` says which. | `False` |
| `Error` | Studio could not be asked. The operator tries again, with growing pauses. | `False` |

`status.observedGeneration` is the generation of the object the status is about. Wait for a change to arrive with:

```bash
kubectl -n policies wait --for=condition=Ready policy/maintenance-window --timeout=60s
```

## The same gates as a person

- Studio validates the document and runs the saved test cases. The CRD checks only that there is a document with a well-formed id; it does not know the policy format.
- **Where Studio requires a review, the object is `InReview` until a person approves in Studio.** The reviewer sees the operator's identity and the note `Kubernetes Policy <namespace>/<name>, generation <n>`. The operator cannot approve its own request.
- Every publish is in Studio's audit log with that note.

**Whoever may create or change a `Policy` object in a watched namespace can ask Studio to publish, with the operator's identity.** So:

- The shipped manifest watches one namespace, with a `Role`. Give write access to that namespace as carefully as you would give the `publisher` role in Studio.
- Watching every namespace (`kubernetes.namespace` empty) needs a `ClusterRole` that you write yourself, and makes every namespace's writers publishers. The operator warns at startup.
- If that is more trust than you want to give the cluster, require review in Studio.

## How objects and policies relate

- **The policy id is `spec.document.id`**, not the name of the object. The Kubernetes namespace means nothing to Studio; Studio's namespace is `spec.document.namespace`.
- **One policy has one object.** When two objects name the same policy id, the older one owns it and the other is `Refused`, so that two objects never take turns publishing. When the owner is deleted, the other takes over.
- **The cluster is the source.** At every pass (`operator.resync`, 5 minutes by default) the operator compares each object with Studio. A change made in Studio's editor to a policy that an object defines is replaced by the object's document, as a new version.
- **Deleting an object retires its policy.** Every object the operator manages carries the finalizer `dastur.dev/retire-policy`, so a deletion waits until the operator has asked Studio to retire the policy: it leaves every bundle, and its versions, draft and audit entries stay. If another object still defines the same policy id, nothing is retired and that object takes over. While Studio cannot be asked, or refuses (for example because another policy still refers to this one), the object stays in `Terminating` with the reason in its status and the operator tries again; to give up, remove the finalizer by hand. Retiring takes the policy out of every environment, so where the policy is active in an environment listed in `studio.protectedEnvironments`, the deletion also needs the role `releaser` for the policy's namespace. Without it Studio answers `FORBIDDEN`, the object stays in `Terminating` with that refusal in its status, the finalizer stays, and the operator tries again after a pause that grows up to the resync interval. Grant the role and the deletion goes on; nothing is retired in the meantime. The operator needs `patch` on `policies` to add and remove the finalizer; RBAC cannot restrict that to metadata (see [Security](#security)). A policy that was retired comes back when an object defines it again (a publish brings it back).
- **The group was renamed, and nothing migrates.** The group is `dastur.dev`; it changed twice before the project had a release, the last time with the project name (ADR-045). A `Policy` object of the old group is not read by the operator and its finalizer is not removed: delete it (and the old CRD) and apply it again under the new group.
- **The first environment only.** Like every publish, the operator's makes the version active in Studio's first environment. Promotion is done in Studio or with `dastur promote`.
- A policy that refers to another policy is refused until the other is published; the next pass tries again, so the order in which objects are created does not matter in the end.

## Security

The operator's `Role` grants `patch` on `policies`, because it adds and removes its finalizer, and RBAC cannot limit a patch to `metadata.finalizers`. Without more, the operator's identity could also change a `Policy` spec. `deploy/kubernetes/operator-patch-policy.yaml` holds a `ValidatingAdmissionPolicy` and its binding that deny an update made by the service account `system:serviceaccount:policies:policy-operator` when anything but `metadata.finalizers` (and `resourceVersion`, `managedFields`) differs from the stored object. Updates of the status subresource are not matched and stay allowed. Install it next to `operator.yaml` (the command is in [Install](#install)); if you rename the service account or its namespace, change the user name in the file.

`ValidatingAdmissionPolicy` is generally available from Kubernetes 1.30. A cluster older than that cannot enforce the policy (the apply is refused or the policy does nothing), and there the operator's role can still patch a spec: grant it only in the namespaces it watches. `deploy/kubernetes/ci/test.sh` checks that, with the policy installed, the operator still adds its finalizer and publishes the example, and that a spec patch made with `kubectl --as=system:serviceaccount:policies:policy-operator` is refused.

## Verdict as an admission webhook

Verdict can be the validating webhook of the cluster: the API server asks it whether it may store a pod (or any object), and a policy answers (FEAT-011, [ADR-042](adr/042-kubernetes-admission-adapter.md), contract in [spec/admission.md](../spec/admission.md)). `deploy/kubernetes/admission-webhook.yaml` is the example: the namespace `verdict-system`, a Verdict `Deployment`, its `Service`, and the `ValidatingWebhookConfiguration`. `deploy/kubernetes/ci/admission-test.sh` installs exactly that file in a kind cluster, and the policies it uses are `deploy/kubernetes/ci/admission-pod-guard.policy.json` (a pod must carry the label `owner`) and `admission-config-advice.policy.json` (the same rule, advisory, for ConfigMaps).

```
$ kubectl -n demo run unowned --image=registry.k8s.io/pause:3.10
Error from server: admission webhook "admission.verdict.dastur.dev" denied the request: A pod must carry the label owner
$ kubectl -n demo run owned --labels=owner=alice --image=registry.k8s.io/pause:3.10
pod/owned created
$ kubectl -n demo create configmap plain --from-literal=a=b      # an advisory policy
Warning: advice: A ConfigMap should carry the label owner
configmap/plain created
```

The text after `denied the request:` is the policy's reason, and a warning of an advisory policy is printed by `kubectl` as it is.

### Install

1. Publish the policies the adapter maps to (here `pod-guard` and `config-advice`) in Studio, so that Verdict's bundle has them. Verdict is configured with the policy for every resource that the map does not name (`verdict.interfaces.http.admission.policy`) and a map for the others (`verdict.interfaces.http.admission.policies`, for example `configmaps=config-advice`).
2. Make the certificates (below) and the secrets `verdict-tls` and `verdict-sync` in `verdict-system`.
3. Replace the image, the Studio URL and `__CA_BUNDLE__` in `admission-webhook.yaml` (the base64 of `ca.crt`), and apply it.
4. For mTLS, give the API server the admission configuration (below). The cluster has to be started with it, or its API server restarted: it is read only at start.

### Registration

- **Service and path.** `clientConfig.service` names the `Service` and the path `/admission/v1/review`. `port` is the port of the Service (443 is the default, and the Service maps it to Verdict's 8443); the API server always calls over HTTPS and checks the serving certificate against `<service>.<namespace>.svc` and the `caBundle`.
- **Rules.** `pods` and `configmaps` on `CREATE` and `UPDATE`, scope `Namespaced`. A policy whose answer depends on `object` must not be bound to `DELETE`, which does not send it. `matchPolicy: Equivalent` makes the API server convert a request in another version of a matched resource, and `admissionReviewVersions: ["v1"]` is required: Verdict answers `admission.k8s.io/v1` only.
- **`namespaceSelector`.** `kubernetes.io/metadata.name NotIn [kube-system, verdict-system, ...]`. The API server puts that label on every namespace (checked on 1.36.1), so no label has to be added. Leave out `kube-system` and Verdict's own namespace, and the namespace of Studio if it is in the cluster: if Verdict is down, the cluster must still be able to start it again, and a webhook that has to admit its own pods deadlocks.
- **`sideEffects: None`.** A server-side dry run is sent to the webhook only when `sideEffects` is `None` or `NoneOnDryRun`; with `Some` or `Unknown` the API server refuses the dry run. Verdict writes a decision record on a dry run (marked `dryRun: true`), which is a log and not a change to any cluster state, so `None` is the right value. A server-side dry run gets the same answer as the real request (checked).
- **`timeoutSeconds`.** 10, and the API server allows at most 30. It must be longer than Verdict's own `requestTimeout` (default 2 s).

### failurePolicy and an outage

When Verdict cannot give an answer (it is stopped, unreachable, too slow, or answers an HTTP error such as `INDETERMINATE` with the default `onIndeterminate: error`), the API server applies the webhook's `failurePolicy`:

| `failurePolicy` | Verdict is down | Choose it when |
|---|---|---|
| `Fail` | Every matched write is refused: `failed calling webhook "...": failed to call webhook: ... connection refused` (an `InternalError`). The pods that exist go on running; nothing new can be created, and a controller that needs a pod waits. | The policy is a control that must not be skipped. Run at least two replicas, keep the `preStop` pause of the manifest (below), and keep Verdict's namespace out of the selector. |
| `Ignore` | The writes are admitted, as if there were no webhook, and the policy is not applied. | The policy is advice, or a gap of a few minutes is better than a stopped cluster. |

Both were checked: with Verdict scaled to zero a pod with the label was refused under `Fail` and a pod without it was admitted under `Ignore`. `onIndeterminate`, `onEscalate` and `onShadowOnly` (see [configuration](configuration.md)) set what Verdict itself answers when a policy cannot decide, so that `deny` or `allow-with-warning` can replace the HTTP error and the `failurePolicy`.

**A rolling update needs the `preStop` pause and the drain.** They cover two different calls, and both are on in the manifest:

- **New connections.** The cluster can still send calls to a pod for a moment after it is told to stop. If Verdict has closed its listeners by then, those writes are refused under `Fail` with `connection refused`: without a pause that happened in 4 of 7 rolling restarts with two replicas, one to three writes each. The manifest therefore has `lifecycle.preStop.sleep.seconds: 5`. The `sleep` action is on by default from Kubernetes 1.30; an older cluster does not accept it. Keep it when you write a manifest of your own.
- **Connections that are kept open.** The API server sends its calls over connections that it keeps, and a call that is on its way when Verdict closes one fails with `EOF` or `broken pipe`; the API server does not send it again. So Verdict first drains: for up to `interfaces.http.drainTimeout` (default 5 s) it goes on answering and closes each connection after its answer, and only then does it stop. It stops earlier when no connection is left.

Measured with about 40,000 writes per restart, on Kubernetes 1.36.1 and 1.37.0, both with the `preStop` pause: without the drain (`0s`) 19 of 20 restarts refused writes, one to eight each; with it, none of 20. A connection that carries no call during the whole drain and gets one in the instant Verdict stops can still fail, so this is a very small chance and not a guarantee.

The pause, the drain and the stop itself (at most 10 s) have to fit in the pod's `terminationGracePeriodSeconds`. The defaults add up to 20 s of the 30 s that Kubernetes gives; raise it when you raise one of them.

### Certificates

The webhook needs a serving certificate for `verdict.verdict-system.svc` (the name of the Service, with `.svc` and `.svc.cluster.local` as subject alternative names) and a CA the API server trusts, which goes base64 into `caBundle`. The script makes them with `openssl req -x509` for the CA and `openssl x509 -req -extfile` for the certificate (extended key usage `serverAuth`); in a cluster use cert-manager or your own CA, and rotate the certificate before it expires: an expired certificate is a failed call, so `failurePolicy` decides. Verdict reads the certificate and key again when the files change, so a rotation needs no restart: the renewed pair is served from the next handshake, within a second. A pair that does not load keeps the old one, and Verdict logs why. A new CA is different: the `caBundle` of the webhook configuration changes with it, and `auth.mtls.clientCaFile` is read only at start.

### Authentication

The API server sends no credentials unless its admission configuration says so. The listener's `auth.mode` decides what Verdict accepts; the script runs all three against a real API server.

- **`mtls` (recommended).** The API server presents a client certificate that chains to `auth.mtls.clientCaFile`. The decision record's caller is `mtls:<certificate CN>`. Any certificate that chains to that CA may call the webhook unless `auth.mtls.allowedSubjects` names the ones that may: a certificate whose common name, DNS names and URI names are all absent from the list is refused in the TLS handshake. Set it to the name in the API server's admission client certificate, or give the listener a CA that signs nothing else. The CI cluster reuses one CA for the server and the client, and allows the subject `client`. Keep port 8443 reachable only from the control plane where the cluster's network policy can express it.
- **`apiKey` (bearer).** The kubeconfig of the API server gives the user a `token`, and the API server sends it as `Authorization: Bearer`. Verdict accepts it in `apiKey` mode. The token is static, so rotating it means editing the file and restarting the API server.
- **`jwt`.** The same header, with a signed token from an issuer Verdict trusts. Give it to the API server as `tokenFile`, not as `token`: the API server reads the file again about once a minute (51 to 55 s in the test), so whatever issues the token only has to replace the file before the old one expires, and the API server is not restarted. A token that has expired is a failed call (401), so `failurePolicy` decides. The caller in the decision record is `jwt:<sub>`.

All three need the API server to read an `AdmissionConfiguration` file, given to `kube-apiserver` as `--admission-control-config-file`, with the plugin `ValidatingAdmissionWebhook` and a `kubeConfigFile`:

```yaml
apiVersion: apiserver.config.k8s.io/v1
kind: AdmissionConfiguration
plugins:
  - name: ValidatingAdmissionWebhook
    configuration:
      apiVersion: apiserver.config.k8s.io/v1
      kind: WebhookAdmissionConfiguration
      kubeConfigFile: /etc/kubernetes/admission/verdict-kubeconfig.yaml
```

```yaml
apiVersion: v1
kind: Config
users:
  - name: "verdict.verdict-system.svc"      # <service>.<namespace>.svc; "*.verdict-system.svc" works too
    user:
      client-certificate: /etc/kubernetes/admission/apiserver-client.pem
      client-key: /etc/kubernetes/admission/apiserver-client-key.pem
      # token: <bearer token>               # instead, for apiKey mode
      # tokenFile: /etc/kubernetes/admission/verdict-token   # instead, for jwt mode
```

The kubeconfig needs only `users`: no `clusters` or `contexts` (the address comes from the webhook). The user name is how the API server picks the credentials, by the host of the webhook (`<service>.<namespace>.svc` for a service, `host[:port]` for a URL); the files must be readable inside the API server's container. The script's kind configuration mounts a directory into the node and adds it to the API server pod with a kubeadm `extraVolumes` patch. A managed cluster usually does not let you set `--admission-control-config-file`; there the API server sends no credentials, so limit who may reach Verdict with a network policy or a mesh, or use `none` only on an address you have acknowledged (ADR-041).

### Size

The API server sends the whole object, and on an `UPDATE` the old one too. Verdict's `interfaces.http.maxRequestBytes` defaults to 1 MiB: a ConfigMap of 1.048 MB (under Kubernetes' own limit of 1 MiB) is over it, Verdict answers 413, and the API server shows `the server responded with the status code 413` under `failurePolicy: Fail`. The manifest sets 4 MiB, which covers an object at etcd's limit of about 1.5 MiB and an `UPDATE` with its old object; both were checked at 4 MiB and 1 MiB.

### Verified here

`deploy/kubernetes/ci/admission-test.sh` ran with the images of the Dockerfiles and the two replicas of the manifest: `AUTH=mtls` on Kubernetes 1.36.1, `AUTH=jwt` and `AUTH=bearer` on 1.37.0. The wildcard user name was checked earlier, on 1.36.1. It checks: a pod with `owner` admitted, one without refused with the policy's message (`kubectl run` and `kubectl apply`), the same answers for `--dry-run=server`, the warning of an advisory policy, the refusal at the size limit and the admission after raising it, the excluded namespace not asked, `Fail` refusing and `Ignore` admitting with Verdict stopped, the caller in the decision log, and with `jwt` a token file replaced under a running API server.

It also writes all the time, several times a second under `Fail`, while three things happen. The serving certificate is replaced, until both pods serve the new one: no write refused and no pod restarted. The Deployment is restarted: no write refused, with the pause and the drain described above. One pod is killed without a grace period: writes have to work again within 60 s, and no refusal was seen.

The CI job `admission` runs it with `mtls` on Kubernetes 1.36.1 and with `jwt` on 1.37.0.

A policy sees the object in the version the rule names, whatever version the client used: an `autoscaling/v1` autoscaler reaches a rule for `autoscaling/v2` as `v2` (checked). The original version is in `requestKind`, which the adapter does not pass.

Not verified: a cluster where the API server is not started with the admission configuration (managed clusters); replicas on more than one node; replacing the client certificate of the API server, or the CA, without a restart.

## Limits

- **One replica.** There is no leader election. Two replicas would each ask Studio for the same thing; Studio answers the second that nothing changed, but this is not a tested way to run it.
- No Kubernetes `Event` objects are written and there are no metrics. The status and the log are what there is.
- No admission webhook: a `kubectl apply` of an invalid policy succeeds, and the object then becomes `Refused`. Check policies before applying with `dastur validate` and `dastur test`.
- No Helm chart.
- Shared outcome types and profiles are not objects; a policy that names a shared outcome type must carry the definition.
- The API version is `v1alpha1`: the shape of the object may still change. The group name, `dastur.dev`, is settled (ADR-045).

## What was verified, and what was not

Verified by tests in this repository (`go test ./operator/`):

- Against a stand-in for the API server: publish on create and change, the status and its condition, nothing written when nothing changed, refusals, two objects for one policy, a change made in Studio, Studio being away, the rotation of the service account token, a watch that has to start over, deletion, one watched namespace, and review.
- **Against a real `kube-apiserver` (v1.37.4) with etcd**, when `DASTUR_TEST_KUBE_APISERVER` and `DASTUR_TEST_ETCD` name the binaries (CI does): Kubernetes accepts the CRD as a structural schema and every object of `operator.yaml` with strict field validation; it refuses objects the schema should refuse; the operator, authenticated as its service account and with only the `Role` of the manifest, publishes the example, sees generations as Kubernetes counts them, and is denied everything outside that role; `kubectl get` would print the columns above.

Scale and restart, on the stand-ins (`operator/scale_test.go`, `operator/outage_test.go`):

- **2,000 objects created at once** (stand-in API server and a stand-in Studio that answers only the calls of the studio client): every one reaches `Published` in about 2.2 s (about 1.1 ms an object) on an Apple M-series laptop; 4.0 requests to Studio an object (the ceiling in the test is 12), 2.0 writes to the API server an object (a finalizer and a status; ceiling 4), one list; with everything `Published` the operator makes no request at all in the next 3 s; the heap of the whole test process (operator, both stand-ins) is 32 MiB after a GC. The time is linear: 500 objects take about 0.65 s, 1,000 about 1.1 to 1.5 s, 2,000 about 2.2 s (`TestOperatorScaleIsLinear` runs the three sizes and fails when 2,000 take 6 times as long as 500 or more; linear is 4, measured 2.8 to 4.3 in ten runs). Before, `Runtime.owner` parsed the document of every cached object for each object it reconciled, so a pass over *n* objects cost *n* squared (500: 1.4 s; 1,000: 5.9 s; 2,000: 16 s); the operator now keeps an index from policy id to the objects that name it, kept up as objects are added, changed and deleted and rebuilt on every full list, and `owner` looks only at those.
- **The same count against the real Studio** (in-memory store) was started once and stopped by hand: 1,741 of 2,000 were `Published` after 4 m 23 s. Studio's publish builds and compiles a bundle under the store's lock (about 46 ms and 0.6 MiB of heap per policy at 500 policies, more for each further one), so that run measures Studio and not the operator; `DASTUR_TEST_SCALE_REAL_STUDIO=1` runs it that way, `DASTUR_TEST_SCALE=n` changes the count.
- **An API server that goes away for 5 s** (the watch is dropped and connections are refused, then the address is served again): the operator reconnects with pauses of 1 s, 2 s, 4 s, and everything is in place about 2 s after the server is back. An edit, a new object and a deletion made during the outage are all taken up (the edit is version 2 in Studio, the new object is published, the deleted object's policy is retired and the object released); the other 18 objects are not written to and not published again. The same when the first watch afterwards is answered "too old" and the operator lists everything again.

Run locally (kind on Docker Desktop, arm64), the script `deploy/kubernetes/ci/test.sh` with `SKIP_BUILD=1` and stand-in images (the Go binaries cross-built on the host, a `FROM scratch` base instead of distroless): **Kubernetes 1.36.1** with kind v0.32.0 (`kindest/node:v1.36.1@sha256:3489c767...`) and **Kubernetes 1.37.0** with kind v0.33.0 (`kindest/node:v1.37.0@sha256:a1ed56cf...`). Both passed: the operator ran as a pod from the manifest of `deploy/kubernetes/operator.yaml` (security context, probes, mounted token, in-cluster API discovery), the example `Policy` reached `Published` against Studio in the cluster, the finalizer was in place, and a spec patch made as the operator's service account was refused by the admission policy. The node image comes from `NODE_IMAGE`; the CI job `kubernetes-pod` runs one cluster for each of those two.

The scale test against a real `kube-apiserver`: `TestOperatorAtScaleAgainstKubernetes` (2,000 objects, with the API server's own metrics counting the operator's writes) runs in the CI job `kubernetes` next to `TestAgainstKubernetes`, against `kube-apiserver` 1.37.4 with etcd, and passes with the ceilings that were set from the stand-in run.

Not verified:

- **A restart or partition of a real API server.** The outage test uses the stand-in; a real `kube-apiserver` was not stopped and started under the operator.
- **Kubernetes 1.38.** There is no kind node image for it yet (kind v0.33.0, the latest, publishes 1.37.0 and 1.36.4 as its newest). kind v0.32.0 publishes only 1.36.1 of the 1.36 to 1.38 range; the 1.37.0 row of the CI matrix therefore uses kind v0.33.0. Add 1.38 to the matrix when a kind release lists an image.
- The Dockerfiles themselves (the local runs used stand-in images built from the same binaries); the CI job builds them.
- More than 2,000 objects, more than one watched namespace at that size, and a slow Studio (every object is asked about in turn, so a slow Studio slows the whole pass).
- Managed clusters with their own admission policies (Pod Security levels, image policies).
