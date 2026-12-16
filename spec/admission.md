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
1.5 MiB with the default etcd limit (to verify against a cluster in
FEAT-011.5).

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
a failed call. **INDETERMINATE and ESCALATE were not in `error.schema.json` (added by FEAT-011.3)
yet; the schema needs them before the adapter is built (to verify in
FEAT-011.3).**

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
  kubeconfig it reads has one (to verify, see "What is not verified").
- **`jwt`.** The API server sends a JWT from an issuer that Verdict trusts,
  in the same way as `bearer`. A kubeconfig token is static, so the cluster
  owner must rotate it (to verify in FEAT-011.5).
- **`none`.** No authentication. Verdict refuses this mode on a
  non-loopback address unless the acknowledgment of ADR-041 is set. It is
  for local tests only.

The API server sends no credentials on its own. A webhook configuration
gives only a service or URL, a CA bundle and a timeout, so the credential
has to come from the admission configuration described below.

## Registering the webhook

A `ValidatingWebhookConfiguration` in the cluster names the service and
the rules. Verdict's own configuration names the policy. The example below
uses placeholder values; the port, namespace and selector label are to
verify against a cluster in FEAT-011.5.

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
        port: 8443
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
    sideEffects: None            # see "Dry run": Verdict writes a decision record on a dry run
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
credentials to the webhook host; the wildcard form is to verify (FEAT-011.5).

## Dry run

A request with `dryRun: true` gets the same answer as any other request,
with the same HTTP status. Its decision record carries `dryRun: true`. The
record is written even though no object is stored (ADR-042, open point 6;
the owner left this draft standing). Because a record is
written, `sideEffects: None` may be the wrong value; `NoneOnDryRun` is the
value that describes a webhook that writes on a dry run. The example uses
`None` as the brief asked, and the value is to verify against the API
server's dry-run rules (FEAT-011.5).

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

- **No real cluster.** Nothing in this contract has run against a Kubernetes
  API server. The adapter is not built yet, and its tests use recorded
  AdmissionReview JSON. The kind CI job of FEAT-011.5 is the first check.
- **The request field name.** ADR-042 lists `requestKind` among the input
  fields, and the owner's brief lists `kind`. This contract passes `kind`
  only, which is the AdmissionRequest field for the object's kind. Whether
  `requestKind` is also needed (for a request converted by `matchPolicy`)
  is to verify in FEAT-011.3.
- **Error codes.** `INDETERMINATE` and `ESCALATE` are used here as ADR-042
  maps them, but `error.schema.json` does not list them yet.
- **The kubeconfig user name** that matches the webhook host in
  `kubeConfigFile`, and whether a kubeconfig `token` is accepted for the
  `bearer` and `jwt` modes. To verify in FEAT-011.5.
- **`sideEffects`.** `None` or `NoneOnDryRun`, given the decision record on
  a dry run. To verify (see "Dry run").
- **The `namespaceSelector` label.** `kubernetes.io/metadata.name` is the
  name label the API server sets on namespaces, and the example depends on
  it. To verify.
- **The service port and path** of the example, and the size limit of
  about 1.5 MiB. To verify.
- **How `kubectl` shows the status message and the warnings.** To verify
  in FEAT-011.5.
- **The mode names.** `bearer` is the listener's `apiKey` mode, and the
  setting names of FEAT-011.3 may differ. This contract uses the names of
  the owner's brief.
