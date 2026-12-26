# The Kubernetes admission adapter

The Kubernetes API server can ask a validating webhook whether it may store
an object before it does so. Verdict can be that webhook: a policy answers
for a write to the cluster, with code written for Dastur nowhere in
the cluster (FEAT-011, ADR-042). The adapter is a mapping on top of the
decision service (ADR-016): the same policy, asked through `/v1/decide`
with the same input, gives the decision the adapter's answer is made from.

The adapter is validating only. It returns no patch, and a mutating
webhook is out of scope (ADR-042, open point 7).

## Endpoint

It is off by default. With `verdict.interfaces.http.adapters.admission` on,
the HTTP decision listener also serves `POST /admission/v1/review`. With the
flag off the route does not exist. Starting with the flag on and no default
policy (`verdict.interfaces.http.admission.policy`) is a configuration
error, as it is for the guardrail.

Only `admission.k8s.io/v1` is served. The TLS, the size limit and the request
timeout are those of the listener. The listener's size limit must be at
least the size of the largest object the API server sends, which is about
1.5 MiB with the default etcd limit. Checked in a kind cluster (FEAT-011.5): a
ConfigMap of 1.048 MB is over the default of 1 MiB and is refused with a 413
under `failurePolicy: Fail`, so the example manifest sets 4 MiB.

A caller over the rate limit (`verdict.limits.rate`, ADR-049) gets an HTTP
429 with `RATE_LIMITED` and a `Retry-After` header. The API server then applies
the webhook's `failurePolicy`: `Fail` refuses the write and `Ignore` lets it
through unchecked, so an operator who uses `Ignore` should set no limit or a
high one.

## Request

The API server sends an AdmissionReview. A minimal example, for a
Deployment created in the namespace `shop`:

```json
{
  "apiVersion": "admission.k8s.io/v1",
  "kind": "AdmissionReview",
  "request": {
    "uid": "705ab4f5-6393-11e8-b7cc-42010a800002",
    "kind": { "group": "apps", "version": "v1", "kind": "Deployment" },
    "resource": { "group": "apps", "version": "v1", "resource": "deployments" },
    "name": "web",
    "namespace": "shop",
    "operation": "CREATE",
    "userInfo": {
      "username": "alice",
      "uid": "9a1c…",
      "groups": ["platform", "system:authenticated"]
    },
    "object": {
      "apiVersion": "apps/v1",
      "kind": "Deployment",
      "metadata": { "name": "web", "namespace": "shop" },
      "spec": {
        "replicas": 2,
        "selector": { "matchLabels": { "app": "web" } },
        "template": {
          "metadata": { "labels": { "app": "web" } },
          "spec": {
            "containers": [
              { "name": "web", "image": "registry.example.com/shop/web:1.4.2",
                "securityContext": { "privileged": true } }
            ]
          }
        }
      }
    },
    "dryRun": false,
    "options": { "apiVersion": "meta.k8s.io/v1", "kind": "CreateOptions" }
  }
}
```

The request must be `admission.k8s.io/v1`. A request in any other version
is a 400 (`MALFORMED_REQUEST`), and the webhook configuration must set
`admissionReviewVersions: ["v1"]` so the API server sends v1.

## Input to the policy

The input of the policy is built from the AdmissionRequest. The adapter
passes these fields and no others:

| Field | Value |
|---|---|
| `kind` | The GroupVersionKind of the object in the request: `{ group, version, kind }` |
| `resource` | The GroupVersionResource: `{ group, version, resource }` |
| `subResource` | The subresource name (`exec`, `status`), or absent when the request is not for a subresource |
| `name` | The object's name. Empty on a CREATE that uses `generateName` |
| `namespace` | The object's namespace. Absent for a cluster-scoped resource |
| `operation` | `CREATE`, `UPDATE`, `DELETE` or `CONNECT` |
| `userInfo` | The authenticated user: `username`, `uid`, `groups`, and `extra` when the API server sends it |
| `object` | The incoming object. Absent on DELETE |
| `oldObject` | The stored object before the request. Absent on CREATE |
| `dryRun` | `true` for a server-side dry run |
| `options` | The create, update or delete options, as the API server sent them |

`uid` is not passed to the policy. The adapter keeps it and writes it back
in the response. `requestKind` is not passed either (see "What is not
verified").

The policy's `inputSchema` says what it uses. `object` is absent on DELETE
and `oldObject` on CREATE, so a policy that requires one of them must be
bound to the operations that send it in the webhook's rules (see
"Registering the webhook"). A request that does not match the input schema
is an indeterminate decision like any other.

## Which policy answers

- `verdict.interfaces.http.admission.policy` is the default. It answers
  every resource that the map does not name.
- `verdict.interfaces.http.admission.policies` maps resources to policies,
  as `key=policy` entries separated by commas:
  `deployments.apps=deploy-guard,pods=pod-guard`.

A key is a resource named the way `kubectl` names it: `pods` for the core
group, `deployments.apps` for a named group. A key has no version, because
one policy answers the same object in every version. A subresource is
keyed as `resource/subresource`, for example `pods/exec=exec-guard`. A
request for a subresource with no key of its own uses the policy of its
resource.

The order is: the `resource/subresource` key, then the `resource` key, then
the default. A policy named by a key that is not in the loaded bundle
answers `POLICY_NOT_FOUND` (404).

The adapter always asks the active version of the policy, as the guardrail
does. A policy change is a publish in Studio.

## Answer

The answer is an AdmissionReview with the `response` block. The HTTP status
is 200 whenever there is an answer, including a deny: the refusal is in
`response.allowed` and `response.status.code`, not in the HTTP status.

| The policy answers | AdmissionReview `response` |
|---|---|
| `FIRED` with the `open` decision of its outcome type, or the value `true` | `allowed: true` |
| `FIRED` with any other outcome | `allowed: false`, `status: { code: 403, message: <reason> }` |
| `NOT_APPLICABLE` | `allowed: false`, `status: { code: 403, message: "No rule of the policy applies" }` |
| An advisory policy, whatever it says | `allowed: true`, `warnings: ["advice: <its reason>"]` |
| A policy that only has a shadow version | Set by `onShadowOnly`; allowed and logged by default (see "Behavior settings") |
| `INDETERMINATE`, `ESCALATE` | Set by `onIndeterminate` and `onEscalate`; an HTTP error by default (see "Behavior settings") |

The response always carries the request's `uid`, the same `apiVersion` and
`kind` as the request, and no `patch` or `patchType`.

### Allow

```json
{
  "apiVersion": "admission.k8s.io/v1",
  "kind": "AdmissionReview",
  "response": {
    "uid": "705ab4f5-6393-11e8-b7cc-42010a800002",
    "allowed": true
  }
}
```

### Deny, with status message and code 403

The message is the policy's reason. It is the only part of the outcome the
caller sees; the outcome itself is in the decision record.

```json
{
  "apiVersion": "admission.k8s.io/v1",
  "kind": "AdmissionReview",
  "response": {
    "uid": "705ab4f5-6393-11e8-b7cc-42010a800002",
    "allowed": false,
    "status": {
      "status": "Failure",
      "code": 403,
      "message": "Container \"web\" may not run privileged"
    }
  }
}
```

### Allow with warnings

An advisory policy answers allowed, and what it would have answered goes
into `warnings`. The API server shows warnings to the client (`kubectl`
prints them), and they do not block the write.

```json
{
  "apiVersion": "admission.k8s.io/v1",
  "kind": "AdmissionReview",
  "response": {
    "uid": "705ab4f5-6393-11e8-b7cc-42010a800002",
    "allowed": true,
    "warnings": ["advice: Image tag \"latest\" is not pinned to a digest"]
  }
}
```

### HTTP error

When Verdict cannot give a decision, the answer is not an AdmissionReview.
It is an HTTP error with a body of the one error model
(`error.schema.json`), and the API server applies the webhook's
`failurePolicy`. The example is an `INDETERMINATE` result, the default for
`onIndeterminate`:

```http
HTTP/1.1 500 Internal Server Error
Content-Type: application/json

{
  "error": {
    "code": "INDETERMINATE",
    "message": "The policy could not decide this request"
  }
}
```

`INDETERMINATE` and `ESCALATE` are 500. The other errors are those of the
one error model: `MALFORMED_REQUEST` (400, including a non-v1 request),
`UNAUTHENTICATED` (401), `POLICY_NOT_FOUND` (404), `NO_BUNDLE` (503) and
`TIMEOUT` (504). Verdict being unreachable is the same to the API server:
a failed call. `INDETERMINATE` and `ESCALATE` are in `error.schema.json` since FEAT-011.3.

## Behavior settings

Three settings say what the adapter answers in cases the policy does not
decide cleanly.

| Setting | Applies to | Values | Default |
|---|---|---|---|
| `onShadowOnly` | A policy that has only a shadow version | `allow` (allowed, the answer it would have given is logged), `deny`, `error` (an HTTP 500, `INTERNAL`) | `allow` |
| `onIndeterminate` | `INDETERMINATE` | `error` (an HTTP error, so `failurePolicy` decides), `deny` (`allowed: false`, 403), `allow-with-warning` (`allowed: true` with a warning) | `error` |
| `onEscalate` | `ESCALATE` | `error`, `deny`, `allow-with-warning` | `error` |

`onShadowOnly: allow` means the write is allowed and the answer the shadow
version would have given is in the decision record. It is not in the
response. This follows the owner's decision of 2026-12-15, which replaces
the shadow answer of ADR-034 in ADR-042's table.

The three settings are set in two places:

1. **Studio**, per policy or per namespace, stored with the policy and
   carried in the bundle.
2. **Platform configuration**, which wins when it sets a value.

Without either, the default above applies. So the order is: platform
configuration, then Studio, then the default. Verdict logs the effective
value at start, and the decision record and the fleet view carry it
(ADR-007, amended 2026-12-15). A setting never changes what the policy
decides, so replay and shadow comparison still hold. The mechanism is
built in FEAT-017.

## Authentication

The API server's call is authenticated by the listener's authentication
mode, set in platform configuration only. A credential is not stored in
Studio. The modes are:

- **`mtls` (recommended).** The listener needs TLS and accepts only clients
  whose certificate chains to the CA in the listener's `mtls.clientCaFile`.
  The API server presents a client certificate through its admission
  configuration (see "AdmissionConfiguration for mTLS").
- **`bearer`.** The listener's `apiKey` mode, which expects
  `Authorization: Bearer <key>`. The API server sends a token only if the
  kubeconfig it reads has one. Checked in a kind cluster (FEAT-011.5): the
  `token` of the kubeconfig user is sent and accepted.
- **`jwt`.** The API server sends a JWT from an issuer that Verdict trusts,
  in the same way as `bearer`. Name it as `tokenFile` in the kubeconfig: the
  API server reads the file again about once a minute, so a new token needs
  no restart. Checked in a kind cluster (FEAT-042).
- **`none`.** No authentication. Verdict refuses this mode on a
  non-loopback address unless the acknowledgment of ADR-041 is set. It is
  for local tests only.

The API server sends no credentials on its own. A webhook configuration
gives only a service or URL, a CA bundle and a timeout, so the credential
has to come from the admission configuration described below.

## Registering the webhook

A `ValidatingWebhookConfiguration` in the cluster names the service and
the rules. Verdict's own configuration names the policy. The example below
uses placeholder values; the port, namespace and selector label were
checked against a cluster in FEAT-011.5 (see `deploy/kubernetes/admission-webhook.yaml`,
which the CI job installs).

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: verdict-admission
webhooks:
  - name: admission.verdict.example.com
    clientConfig:
      service:
        name: verdict
        namespace: verdict-system
        path: /admission/v1/review
        port: 443          # the port of the Service, which maps it to Verdict's 8443
      caBundle: "<base64-encoded CA certificate that signed the Verdict serving certificate>"
    rules:
      - apiGroups: ["apps"]
        apiVersions: ["v1"]
        operations: ["CREATE", "UPDATE"]
        resources: ["deployments"]
        scope: "Namespaced"
      - apiGroups: [""]
        apiVersions: ["v1"]
        operations: ["CREATE", "UPDATE"]
        resources: ["pods"]
        scope: "Namespaced"
    failurePolicy: Fail          # Fail: a Verdict outage refuses the matched writes
    timeoutSeconds: 10           # must be longer than Verdict's own request timeout
    namespaceSelector:
      matchExpressions:
        - key: kubernetes.io/metadata.name
          operator: NotIn
          values: ["kube-system", "verdict-system"]
    sideEffects: None            # see "Dry run"
    admissionReviewVersions: ["v1"]
```

The namespace selector excludes `kube-system`, and Verdict's own namespace,
so that the cluster can restart Verdict once it is down (ADR-042,
Consequences). `failurePolicy: Fail` refuses the matched writes when Verdict
gives no answer; `Ignore` admits them. `timeoutSeconds` is 10 by default and
at most 30.

A policy whose yes depends on `object` must be bound to rules that send it:
`CREATE` and `UPDATE` carry `object`, and `DELETE` does not.

### AdmissionConfiguration for mTLS

The API server reads its admission plugins from a file given to
`--admission-control-config-file`. The webhook client certificate goes in
the kubeconfig that the plugin configuration names:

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
# /etc/kubernetes/admission/verdict-kubeconfig.yaml
apiVersion: v1
kind: Config
clusters:
  - name: verdict
    cluster:
      server: https://verdict.verdict-system.svc:8443
      certificate-authority: /etc/kubernetes/admission/verdict-ca.pem
users:
  - name: "*.verdict-system.svc"
    user:
      client-certificate: /etc/kubernetes/admission/apiserver-client.pem
      client-key: /etc/kubernetes/admission/apiserver-client-key.pem
contexts:
  - name: verdict
    context:
      cluster: verdict
      user: "*.verdict-system.svc"
current-context: verdict
```

The client certificate must chain to the CA in the listener's
`mtls.clientCaFile`. The `users` name is how the API server matches the
credentials to the webhook host: `<service>.<namespace>.svc` for a service.
Checked in a kind cluster (FEAT-011.5): the exact name and the wildcard form
`*.verdict-system.svc` both work, and the kubeconfig needs only `users`.

## Dry run

A request with `dryRun: true` gets the same answer as any other request,
with the same HTTP status. Its decision record carries `dryRun: true`. The
record is written even though no object is stored (ADR-042, open point 6;
the owner left this draft standing). A decision record is a
log and not a change to cluster state, so `sideEffects: None` is the right
value (`NoneOnDryRun` is also accepted). Checked in a kind cluster
(FEAT-011.5): with `None` the API server sends `--dry-run=server` requests
to Verdict and gets the same answers.

## What the mapping loses

- **Everything but allow and deny.** A third decision (`STEP_UP`, `MODIFY`)
  is a deny. The outcome is in the decision record, and the status message
  carries only the policy's reason.
- **Obligations.** They are not sent. The adapter does not change objects,
  so a policy that says "allow, and remove the secret" cannot be carried out
  through this adapter. The decision record holds them.
- **Patches.** The adapter returns no patch and never sets `patchType`.
  A policy cannot change the object; it can only refuse it.
- **Traces.** They are in the decision record, which the adapter writes
  like every interface, with `interface: admission`. They are not in the
  answer.
- **Warnings for a shadow answer.** A shadow-only policy's answer is in the
  record, not in `warnings`, under the default `onShadowOnly: allow`.
- **A version.** The adapter always asks the active version.

## Decision records hold the object

The record of a request holds its input, which is the `object` and, on an
UPDATE, the `oldObject`. For a Secret that is its data. Use `log.redact` in
the policy for what must not be kept, or leave inputs out of the records
(`verdict.decisionLog.includeInput`).

## What is not verified

- **A real cluster.** The kind job of FEAT-011.5 and FEAT-042
  (`deploy/kubernetes/ci/admission-test.sh`, Kubernetes 1.36.1 and 1.37.0)
  runs the adapter against a real API server with two Verdict replicas:
  mTLS, bearer and JWT authentication, an admitted and a refused pod, a dry
  run, a warning, the size limit, `failurePolicy` with Verdict stopped, and
  writes during a certificate rotation, a rolling restart and the loss of a
  pod. It does not cover a managed cluster or more than one node.
- **The request field name.** ADR-042 lists `requestKind` among the input
  fields, and the owner's brief lists `kind`. This contract passes `kind`
  only, which is the AdmissionRequest field for the object's kind. Whether
  `requestKind` is also needed (for a request converted by `matchPolicy`)
  is to verify in FEAT-011.3. In the kind run (FEAT-011.5) the `kind` seen
  by the policy was the object's own (`Pod`, `v1`), as sent. A request
  converted through `matchPolicy: Equivalent` has the version of the rule in
  `kind` (checked in FEAT-042: `autoscaling/v1` sent, `v2` seen). Only
  `requestKind` holds the version the client sent, and the adapter does not
  pass it.
- **The kubeconfig user name** that matches the webhook host in
  `kubeConfigFile`: `<service>.<namespace>.svc` or the wildcard
  `*.<namespace>.svc`, both checked. A kubeconfig `token` is accepted for
  `bearer`, and a `tokenFile` for `jwt` (both checked).
- **`sideEffects`.** `None`, checked: the API server sends a dry run to the
  webhook and the answer is the same as for the real request.
- **The `namespaceSelector` label.** `kubernetes.io/metadata.name` is set by
  the API server on every namespace (checked on 1.36.1), and a pod in an
  excluded namespace is not sent to Verdict.
- **The service port and path** of the example (`443`, mapped to 8443, and
  `/admission/v1/review`), checked. The size limit: the default of 1 MiB is
  too small for a large object, the manifest sets 4 MiB (checked).
- **How `kubectl` shows the status message and the warnings.** A refusal
  prints `Error from server: admission webhook "<name>" denied the request:
  <reason>` (`error when creating "STDIN":` is added for `kubectl apply`),
  and a warning prints as `Warning: advice: <reason>`, before the object's
  `created` line.
- **The mode names.** `bearer` is the listener's `apiKey` mode, and the
  setting names of FEAT-011.3 may differ. This contract uses the names of
  the owner's brief.
