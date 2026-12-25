# The Envoy ext_authz adapter

Verdict can be the external authorization service of an Envoy proxy, so
that a policy answers for a route without code written for Dastur
(FR-6.5, FR-8.14, ADR-034). The adapter is a mapping on top of the decision
service (ADR-016): the same policy, asked through `/v1/decide` with the
same input, gives the output the adapter's answer is made from.

It is off by default. With `verdict.interfaces.grpc.enabled` and
`verdict.interfaces.grpc.adapters.extAuthz` on, the gRPC decision listener
also serves `envoy.service.auth.v3.Authorization/Check`. With the flag off
the service does not exist (`UNIMPLEMENTED`). Authentication, TLS and the
request timeout are those of the listener. Only the gRPC form of ext_authz
is served, not the HTTP form.

## Check to input

Which policy answers:

1. the context extension `policy` of the route, when it has one;
2. otherwise `verdict.interfaces.grpc.extAuthz.policy`.

A check with neither is denied.

The input of the policy is what Envoy says about the request:

```json
{
  "request": {
    "id": "8f1c…", "method": "GET", "path": "/orders/7?expand=lines", "host": "orders.internal",
    "scheme": "https", "query": "expand=lines", "protocol": "HTTP/2", "size": 0,
    "headers": { ":authority": "orders.internal", "x-role": "admin" },
    "body": "…"
  },
  "source":      { "address": "10.0.0.7", "port": 51000, "principal": "spiffe://cluster/ns/web/sa/frontend", "service": "" },
  "destination": { "address": "10.0.1.3", "port": 8443, "principal": "", "service": "" },
  "context":     { "policy": "api-access", "tier": "public" }
}
```

- Header names are lower case. A rule that reads a header that may be
  absent has to check for it first (`"x-role" in input.request.headers`),
  or the decision is indeterminate and the request is denied.
- `body` is present only when the Envoy filter is configured to send it
  (`with_request_body`), and only as text.
- `context` holds the context extensions of the route, all strings.
- `certificate` is present on a peer when Envoy sends it.

Envoy does not verify a token for the adapter. A policy that needs the
caller's identity reads what an earlier filter established (a header the
JWT filter set, the peer's principal), not a raw `authorization` header.

## Output to answer

| The policy answers | Answer | HTTP status the client sees |
|---|---|---|
| `FIRED` with the `open` decision of its outcome type, or the value `true` | OK | the upstream's |
| `FIRED` with any other outcome | denied, `PERMISSION_DENIED` | 403, the reason as the body |
| `NOT_APPLICABLE`, `INDETERMINATE`, `ESCALATE` | denied, `PERMISSION_DENIED` | 403 |
| A policy that only has a shadow version | denied, `PERMISSION_DENIED` | 403 |
| An advisory policy, whatever it says | OK | the upstream's |
| No policy is mapped, or the mapped policy is not in the bundle | denied, `NOT_FOUND` | 403 |
| No bundle is loaded, or the check could not be evaluated in time | denied, `UNAVAILABLE` | 503 |
| Verdict refuses the API key or the token that Envoy sent | denied, `UNAUTHENTICATED` | 503 |
| Verdict refuses Envoy's client certificate (`auth.mode: mtls`) | none, the TLS handshake fails | 403, or unchecked: see [below](#when-envoy-gets-no-answer) |

A check that cannot be evaluated is never OK. A caller over the rate limit
(`verdict.limits.rate`, ADR-049) gets a denied response of status 429 with a
`retry-after` header.

Wrong credentials are Envoy's, not the end user's, so the answer is 503 and
its body says only that the request could not be checked. The reason is in
`status.message` of the response, and
`verdict_request_errors_total{interface="ext_authz"}` counts the refusals and
the timeouts by code.

Every answer that comes from a policy carries dynamic metadata under the
namespace `dastur`: `policy`, `version`, `mode`, `status`, `bundle`, and
`outcome` and `reason` when there are any. For an advisory policy it also
has `advisory: true` and `advice: allow` or `deny`, which is what the
policy would have answered had it been enforcing. An access log or a later
filter can read it.

## When Envoy gets no answer

Every denial above is a response and not a gRPC error, so Envoy's
`failure_mode_allow` does not apply to it. The setting applies when Envoy gets
no answer from the adapter. Leave it off for a policy that protects something.
With it on, a request goes through unchecked in these cases:

- **Verdict cannot be reached,** or the adapter is switched off.
- **The TLS handshake fails.** With `auth.mode: mtls` Verdict checks Envoy's
  certificate in the handshake, before there is a check to answer. A
  certificate that is missing, expired, of another authority or not in
  `auth.mtls.allowedSubjects` therefore lets every request through, where a
  wrong API key or token denies them. The same happens when Envoy does not
  accept Verdict's certificate. Watch the expiry of both. Envoy counts these
  in `cluster.<name>.ssl.connection_error`, `ssl.fail_verify_error` and
  `ssl.fail_verify_san`; Verdict does not log them.
- **Envoy stops waiting first.** Its `timeout` for the service is 200 ms when
  none is set, and `verdict.interfaces.grpc.requestTimeout` is 2 s. Set
  Verdict's below Envoy's, so that a slow check ends as Verdict's denial.
- **The check is larger than `verdict.interfaces.grpc.maxRequestBytes`** (1 MiB
  by default). The gRPC library refuses it before the adapter sees it. The
  size of a body is the client's choice, so with `with_request_body` a client
  could reach this on purpose. Set Envoy's `max_request_bytes` at least
  256 KiB below Verdict's limit: the headers and the path are in the check
  too, the path more than once.

## What the mapping loses

- **Everything but yes and no.** A third decision (`STEP_UP`, a computed
  limit) is a denial. The outcome is in the dynamic metadata.
- **Obligations.** They are not sent. Envoy has nowhere to carry them out,
  so a policy whose yes depends on an obligation must not be used through
  this adapter. They are in the decision record.
- **The difference between no and no answer.** Both are 403 to the client;
  `status` in the dynamic metadata tells them apart.
- **Header changes.** The adapter adds, changes and removes no header, on
  the request or the response.
- **The trace.** It is in the decision record, which the adapter writes
  like every interface, with `interface: ext_authz`.
- **A version.** The adapter always asks the active version.

## Decision records hold the request

The record of a check holds its input: the path, the headers and the body
if Envoy sends it. Keep credentials out of it, either in the Envoy filter
(`allowed_headers`, no `with_request_body`), with `log.redact` in the
policy, or by leaving inputs out of the records
(`verdict.decisionLog.includeInput`).

## Envoy configuration

```yaml
http_filters:
  - name: envoy.filters.http.ext_authz
    typed_config:
      "@type": type.googleapis.com/envoy.extensions.filters.http.ext_authz.v3.ExtAuthz
      transport_api_version: V3
      failure_mode_allow: false
      grpc_service:
        envoy_grpc: { cluster_name: verdict }
        timeout: 0.25s   # longer than verdict.interfaces.grpc.requestTimeout, here 200ms
        initial_metadata:
          - { key: authorization, value: "Bearer <the listener's API key>" }
```

and per route, to name a policy:

```yaml
typed_per_filter_config:
  envoy.filters.http.ext_authz:
    "@type": type.googleapis.com/envoy.extensions.filters.http.ext_authz.v3.ExtAuthzPerRoute
    check_settings:
      context_extensions: { policy: orders-access }
```

For TLS to Verdict, give the cluster the transport socket of
[`deploy/envoy/verdict-tls.yaml`](../deploy/envoy/verdict-tls.yaml). Keep its
`match_typed_subject_alt_names`: with `trusted_ca` alone Envoy accepts any
certificate of that authority as Verdict's. For mutual TLS it also holds
Envoy's certificate, and `initial_metadata` with the API key is not needed.

## What is verified

The adapter is tested with a gRPC client built from Envoy's published
protocol definitions (`verdict/adapters_test.go`), and behind a running
Envoy: the CI job `envoy` runs `deploy/envoy/ci/extauthz-test.sh`, which
puts Envoy 1.33.14 and 1.40.2 with the configuration `deploy/envoy/envoy.yaml` in front
of an upstream, with Verdict and Studio built from the checkout. Through
Envoy it checks: a request allowed by the route's context and one by a
header, a denial with the policy's reason as the body, a request body that
reaches the policy (`with_request_body`), an advisory policy that says no and
lets the request through, a policy that is not in the bundle (403), a route
with the filter disabled, the dynamic metadata in Envoy's access log
(`%DYNAMIC_METADATA(envoy.filters.http.ext_authz:dastur:policy)%` and the
others), one decision record of interface `ext_authz` for each check that
reached a policy, and a denial both with a wrong API key and with Verdict
stopped (`failure_mode_allow: false`). With `failure_mode_allow: true` it
checks that a wrong API key and a check that runs out of time still deny, that
a body over Envoy's limit with a 50,000 character query is still decided by
the policy, and that a request goes through when Verdict is stopped.

Over TLS with an API key, and over mutual TLS with `allowedSubjects`, it checks
a request that is allowed and one that the policy denies, and that the decision
record names Envoy's certificate as the caller. With `failure_mode_allow: false`
a request the policy allows is denied (403) when Envoy sends no certificate, an
expired one, one of another authority or one with another name, and when Verdict's certificate is
of another authority or has another name. With `failure_mode_allow: true` and an
expired client certificate, or one with another name, a request the policy denies reaches the upstream.

Envoy 1.37.11 passed the same script by hand on 2026-12-25. Envoy 1.33 has had
no security fixes since January 2026; it stays in the check as the oldest version
known to work. Other versions were not run.
