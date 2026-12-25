# Run Dastur on one machine

One command starts the whole system with three demo policies loaded. You need
Docker with Compose and nothing else. From a fresh clone to a first decision
takes under ten minutes, most of it the first image build.

## Quickstart

**1. Start everything**

```bash
cd deploy
```

```bash
docker compose up -d --build
```

This starts the Registry database, Studio, Verdict, and a loader that publishes
the demo policies once and exits.

**2. Watch the demo policies decide**

```bash
docker compose run --rm demo try
```

It sends ten requests to Verdict and prints each decision, ending with
`10 of 10 demo requests answered as expected`. The requests are in
[`demo/requests.yaml`](demo/requests.yaml).

**3. Ask for a decision yourself**

```bash
curl -s http://127.0.0.1:8080/v1/decide \
  -H "Authorization: Bearer dev-only-verdict-api-key" \
  -H "Content-Type: application/json" \
  -d '{"policy":"records-access","input":{"action":"read","user":"dana","resource":{"owner":"sam"}}}'
```

The answer is `DENY` with the reason `No rule allows this access`, and a trace
showing that no rule applied and the default was used.

**4. Change a policy and see it take effect**

Open <http://127.0.0.1:8081> and sign in with the token `dev-only-studio-token`.
Open `records-access`, add or change a rule, try it in the **Test** tab, then
choose **Save and publish**. Verdict picks up the new version within two
seconds; repeat step 3 to see the new answer and the new version in the trace.

**5. Look at the decisions**

In Studio choose **Decisions**. Every request of steps 2 and 3 is there a few
seconds after it was answered. Filter by policy, outcome or time, and choose
**Trace** on a row to see the input, the answer and the rules that were
evaluated. The demo keeps decisions for seven days
(`DASTUR_DEMO_DECISION_RETENTION`).

**6. Stop**

```bash
docker compose down
```

Add `-v` to also delete the database volume.

## The three demo policies

All three run on the same engine. They differ only in their content, which is
data in [`demo/policies`](demo/policies):

| Policy | Purpose | What it shows |
| --- | --- | --- |
| `records-access` | Security rule | Nothing is allowed unless a rule says so: the default is `DENY`, and a failure also denies |
| `agent-tool-guardrail` | Guardrail | A deny wins over any other match; what no rule mentions is allowed; an unreadable input fails closed |
| `transfer-fee` | Business rule | The answer is a number computed from the input, not an allow or deny |

The loader only publishes policies Studio does not have yet, so your edits
survive a restart. To get the originals back, run `docker compose down -v` and
start again.

## What runs

| Service | Address on your machine | What it is |
| --- | --- | --- |
| `studio` | <http://127.0.0.1:8081> | Web UI, management API, and the bundle endpoint Verdict reads |
| `verdict` | <http://127.0.0.1:8080> | Decision API (`POST /v1/decide`) |
| `verdict` | <http://127.0.0.1:9090> | `/healthz`, `/readyz`, `/metrics` |
| `registry-db` | `127.0.0.1:5432` | PostgreSQL holding policies and their versions |
| `seed` | none | Publishes the demo policies, then exits |

Studio and Verdict run as a non-root user from images with no shell, on a
read-only file system. Verdict keeps answering from its last good bundle while
Studio is stopped: try `docker compose stop studio` and repeat step 3.

Useful commands:

```bash
docker compose ps
```

```bash
docker compose logs -f verdict
```

## Settings

Copy the template to change anything; Compose reads `.env` from this folder.

```bash
cp .env.example .env
```

| Variable | Default | Purpose |
| --- | --- | --- |
| `DASTUR_DEV_BIND_ADDRESS` | `127.0.0.1` | Host address the published ports bind to |
| `DASTUR_STUDIO_HTTP_PORT` | `8081` | Host port for Studio |
| `DASTUR_VERDICT_HTTP_PORT` | `8080` | Host port for Verdict decisions |
| `DASTUR_VERDICT_MANAGEMENT_PORT` | `9090` | Host port for Verdict health and metrics |
| `DASTUR_REGISTRY_DB_PORT` | `5432` | Host port for PostgreSQL |
| `DASTUR_REGISTRY_DB_USER` | `dastur` | PostgreSQL user |
| `DASTUR_REGISTRY_DB_PASSWORD` | `dev-only-registry-db-password` | PostgreSQL password (letters, digits, `-`, `_`) |
| `DASTUR_REGISTRY_DB_NAME` | `dastur` | Database name |
| `DASTUR_DEMO_STUDIO_TOKEN` | `dev-only-studio-token` | Sign-in token for the Studio UI and API |
| `DASTUR_DEMO_BUNDLE_KEY` | `dev-only-bundle-key` | Key Verdict presents to Studio for bundles |
| `DASTUR_DEMO_VERDICT_API_KEY` | `dev-only-verdict-api-key` | Key callers present to Verdict |
| `DASTUR_DEMO_SYNC_INTERVAL` | `2s` | How often Verdict asks Studio for a new bundle |
| `DASTUR_DEMO_DECISION_RETENTION` | `168h` | How long Studio keeps decisions |

These names belong to this Compose file. Inside the containers the components
read only their own `DASTUR_STUDIO_*` and `DASTUR_VERDICT_*` settings, listed in
[`docs/configuration.md`](../docs/configuration.md).

**The defaults are not secrets.** They are published in this repository so the
quickstart needs no setup. Ports bind to loopback for that reason. Before you
change `DASTUR_DEV_BIND_ADDRESS` or run this anywhere other people can reach, set
your own password, token and keys, and note that this file serves plain HTTP
and that Verdict's health and metrics port has no authentication.

## Health and metrics over TLS

The operations port serves plain HTTP unless you turn TLS on for it with
`DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_ENABLED=true`, a certificate in
`DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_CERT_FILE` and a key in
`DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_KEY_FILE` (the same options as the
decision listeners; see [`docs/configuration.md`](../docs/configuration.md)).
TLS encrypts the port; it does not authenticate it, so the acknowledgment
for a non-loopback address still applies. Every caller must then use HTTPS:

- Kubernetes probes: set `scheme: HTTPS` on each `httpGet` probe. The kubelet
  does not verify the certificate of a probe.
- Prometheus: `scheme: https` with a `tls_config` that trusts the certificate.
- Curl and scripts: `https://` and `--cacert` with the certificate's authority.

The manifests in this directory and the Compose file use plain HTTP, which
stays the default. Changing one of them to HTTPS requires turning TLS on for
the same port.

The operator's health port takes the same options, `DASTUR_OPERATOR_INTERFACES_TLS_ENABLED`,
`..._TLS_CERT_FILE` and `..._TLS_KEY_FILE`. A renewed certificate and key are
used from their files without a restart, within a second of the change, on
every TLS listener of the stack; a pair that does not load keeps the one in
use and is logged. Restart only to change a client CA for mutual TLS, which is
read at start.

## Changing the log level without a restart

Verdict and Studio read their configuration again when they get `SIGHUP`,
and when their config file changes (they look every five seconds). The log
level is then the one the configuration gives, and the change is logged:

```bash
kill -HUP "$(pidof verdict)"                          # a process on this machine
docker compose -f deploy/compose.yaml kill -s HUP verdict   # the Compose demo
```

A level given in an environment variable is fixed for the life of the
process, because the environment of a running process does not change; put
`log.level` in a config file to change it later. The rate limit of Verdict
(next section) changes in the same way. Every other setting keeps
the value the process started with. A reload logs a warning for each one
that differs, and a configuration that is not valid changes nothing.

## A rate limit per caller

Verdict can limit how many decisions one caller asks for, so that one busy
client does not slow down the others (ADR-049). It is off by default. Turn
it on in the config file:

```yaml
verdict:
  limits:
    rate:
      requestsPerSecond: 200   # over time, for each caller; 0 is off
      burst: 400               # at once after a pause; 0 is the same as requestsPerSecond
```

or with `DASTUR_VERDICT_LIMITS_RATE_REQUESTS_PER_SECOND` and
`DASTUR_VERDICT_LIMITS_RATE_BURST`, or the flags of the same options. A
change in the config file takes effect within five seconds, without a
restart. A value from an environment variable is fixed until a restart.

A caller over the limit gets `RATE_LIMITED`: HTTP 429 with `Retry-After`, or
`RESOURCE_EXHAUSTED` over gRPC. A batch costs one for each of its entries.
`verdict_request_errors_total{code="RATE_LIMITED"}` counts the refusals, and
the log names the caller, at most once a minute.

Before you choose a number:

- **Who counts as one caller depends on the sign-in.** With `jwt` it is the
  subject of the token, with `mtls` the name in the certificate. With
  `apiKey` or `none` Verdict cannot tell callers apart, and everybody on that
  listener shares one limit.
- **A gateway is one caller.** When Envoy or an agent gateway asks for all
  its users, the limit has to fit all of its traffic.
- **The limit is per instance.** Behind a load balancer with three
  instances, a caller can get up to three times the number.
- **Check what your gateway does when it gets no answer.** With
  `failurePolicy: Ignore` on a Kubernetes webhook, or an agent gateway that
  fails open, a request over the limit goes through unchecked. Use a limit
  only where the caller fails closed. Envoy is the exception: Verdict answers
  it with a denial (429), so `failure_mode_allow` does not apply.

## Signed bundles

Verdict requires bundle signatures by default. The local quickstart has no
signing key, so Compose explicitly sets `DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true`.
For a signed deployment ([ADR-018](../docs/adr/018-bundle-signing.md)):

1. Make a key pair. The private key goes to the file; the public key is
   printed.

   ```bash
   go run ./cli/cmd/dastur keygen --out studio-signing.pem
   ```

2. Give Studio the private key as a file:
   `DASTUR_STUDIO_SIGNING_PRIVATE_KEY_FILE=/path/to/studio-signing.pem`.
3. Give every Verdict the printed public key:
   `DASTUR_VERDICT_SYNC_TRUSTED_KEYS=ed25519:...`.
4. Remove `DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED` from the deployment. With trusted
   keys configured, Verdict always verifies signatures.

Both components report their signing configuration at startup. Verdict rejects
an unsigned or wrongly signed bundle and keeps deciding with the one it has.
The rejection is logged and counted as a `rejected` sync in the metrics. A
bundle loaded from a file needs its signature next to it, in `<bundle file>.sig`.

To rotate, list the old and the new public key in
`DASTUR_VERDICT_SYNC_TRUSTED_KEYS`, switch Studio to the new private key, then
remove the old public key.

A Verdict that verifies signatures also refuses a bundle that is older than
the one it has ([ADR-022](../docs/adr/022-bundle-sequence-and-rollback-protection.md)),
so a copy of an old bundle cannot bring back rules that were withdrawn. To
keep that across restarts, let Verdict save its bundle
(`DASTUR_VERDICT_SYNC_BUNDLE_FILE` with `DASTUR_VERDICT_SYNC_SAVE_BUNDLE=true`).
After restoring the Registry from a backup, set
`DASTUR_VERDICT_SYNC_ACCEPT_OLDER_BUNDLES=true` until every Verdict has the
restored bundle, then remove it. When upgrading from a build without bundle
sequences, upgrade the Verdicts before Studio: an older Verdict does not
read the bundles the new Studio builds.

## Rolling a change out in steps

By default a publish or a promotion reaches every runtime of the
environment. To let a change reach a share first, list the environment
with its first share:

```bash
DASTUR_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE=prod=10
```

A change to `prod` then goes to 10 percent of its runtimes, chosen by
their instance id (`DASTUR_VERDICT_SYNC_REPORT_INSTANCE_ID`, by default the
host name); the others keep the bundle they have. The Runtimes page of
Studio shows the rollout, with one button to raise the share, one to give
the bundle to all, and one to roll back. The same steps over the API:

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{"share": 50}' "$STUDIO/v1/environments/prod/rollout"
```

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" "$STUDIO/v1/environments/prod/rollback"
```

A rollback makes the versions from before active again and gives them to
every runtime in a new bundle, within the poll interval or about a second
with notification. Without a rollout in progress it undoes the newest
change to the environment. Both steps need the permission `publish`
without a namespace limit and are in the audit log
([ADR-027](../docs/adr/027-gradual-rollout-and-environment-rollback.md)).
Keep instance ids stable across restarts, and note that a runtime with
reporting switched off waits for the end of a rollout.

## Environments

The quickstart has one environment. To keep, say, dev and prod apart
([ADR-020](../docs/adr/020-environments-and-promotion.md)):

1. Give Studio the list, in promotion order: `DASTUR_STUDIO_ENVIRONMENTS=dev,prod`.
2. Tell each Verdict which one it belongs to:
   `DASTUR_VERDICT_SYNC_ENVIRONMENT=dev` or `=prod`. The bundle URL stays the same.

A publish then reaches the Verdicts of dev only. To move a version on, use
"Promote to prod" in the History tab of the policy, or:

```bash
go run ./cli/cmd/dastur promote --policy maintenance-window --version 3 --to prod
```

Studio refuses a version that was never active in the environment before, and
a Verdict refuses a bundle built for another environment. To put prod back to
an earlier version, promote that version again.

One bundle key opens the bundle of every environment. To give an environment
a key that is good for nothing else, list it in
`DASTUR_STUDIO_INTERFACES_BUNDLES_ENVIRONMENT_KEYS` (or the `_FILE` form), for
example `dev=<key of dev>,prod=<key of prod>`, and give each Verdict the key
of its environment in `DASTUR_VERDICT_SYNC_API_KEY`. An environment listed there
no longer takes the general key. To rotate, list the environment twice, with
the old and the new key, move the Verdicts, then remove the old entry.

## Faster updates, the fleet view and Unix sockets

By default a Verdict learns of a new bundle at its next poll, every 10
seconds. To have it pull at once
([ADR-021](../docs/adr/021-fleet-view-and-bundle-notification.md)):

1. On Studio: `DASTUR_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true`.
2. On each Verdict: `DASTUR_VERDICT_SYNC_PUSH_ENABLED=true`.

Verdict then keeps a notification stream open to Studio and still polls, so
a lost stream only costs time. `verdict_bundle_push_connected` on
`/metrics` says whether the stream is open. A proxy in between must pass a
long-lived response without buffering it.

The **Runtimes** page of Studio lists every Verdict that asked for a bundle
in the last day: its environment, the bundle it runs, when it last asked and
whether its last synchronization failed. Verdict sends this with its bundle
request; `DASTUR_VERDICT_SYNC_REPORT_ENABLED=false` switches it off, and
`DASTUR_VERDICT_SYNC_REPORT_INSTANCE_ID` names the instance (default: the host
name). The same list is at `GET /v1/runtimes`.

For a sidecar, Verdict can listen on a Unix domain socket instead of a port:

```bash
DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=unix:/run/verdict/http.sock
DASTUR_VERDICT_INTERFACES_SOCKET_MODE=0660
curl --unix-socket /run/verdict/http.sock http://verdict/v1/decide -d '{"policy":"maintenance-window","input":{}}'
```

The file mode decides which local users may call. The same form works for
the gRPC and management interfaces and for Studio.

## Sign-in and roles

The quickstart uses one shared token for Studio and one API key for Verdict.
Both are for trying things out: every holder of the token is `admin`, and the
audit log cannot tell people apart. For real use
([ADR-019](../docs/adr/019-authentication-and-roles.md)):

**Studio with your identity provider (OpenID Connect).**

| Setting | Value |
| --- | --- |
| `DASTUR_STUDIO_AUTH_MODE` | `oidc` |
| `DASTUR_STUDIO_AUTH_OIDC_ISSUER` | The provider's issuer URL, exactly as in its tokens |
| `DASTUR_STUDIO_AUTH_OIDC_AUDIENCE` | The client id you registered for Studio |
| `DASTUR_STUDIO_AUTH_OIDC_CLIENT_ID` | The same client id; lets the UI start a sign-in |
| `DASTUR_STUDIO_AUTH_OIDC_ROLES_CLAIM` | The claim that lists roles, `roles` by default (`realm_access.roles` for Keycloak realm roles) |
| `DASTUR_STUDIO_AUTH_OIDC_ACTOR_CLAIM` | The claim shown in the audit log, `sub` by default (`preferred_username` or `email` read better) |

At the provider: register a public client with the authorization code flow and
PKCE, the redirect URI `<Studio URL>/`, and put the roles into the ID token.
Give each person one or more of `viewer`, `author`, `reviewer`, `publisher`,
`releaser`, `admin`; [`spec/roles.yaml`](../spec/roles.yaml) says what each may do. A
person with none of them can sign in and do nothing. Browsers only sign in
over HTTPS or on `localhost`.

**Keycloak.** The settings above fit Keycloak with these choices:

- Roles reach the ID token through a mapper. Keycloak puts realm roles in the
  access token only, so without the mapper the ID token has no
  `realm_access`. Add a "User Realm Role" mapper to the client with token
  claim name `realm_access.roles`, multivalued, and "Add to ID token" on.
  [`studio-ui/e2e/keycloak/dastur-realm.json`](../studio-ui/e2e/keycloak/dastur-realm.json)
  is a realm that does this.
- `DASTUR_STUDIO_AUTH_OIDC_ROLES_CLAIM=realm_access.roles`,
  `DASTUR_STUDIO_AUTH_OIDC_ACTOR_CLAIM=preferred_username`, and the audience is
  the client id, which is the ID token's `aud`.
- The client is public, with PKCE set to S256 as the required challenge method.
- The session renews itself. Keycloak issues a refresh token to a public
  client, and Studio's UI renews the session before the ID token expires, as
  [ADR-019](../docs/adr/019-authentication-and-roles.md) (amendment 1)
  describes. The ID token lives as long as the realm's Access Token Lifespan.
  Once Keycloak refuses the refresh token, for example after the SSO session
  idle timeout, the user signs in again when the token expires.

Other providers usually issue a refresh token only when the client asks for
`offline_access`. Add it to `DASTUR_STUDIO_AUTH_OIDC_SCOPES` (for example
`openid profile offline_access`). Without a refresh token the session ends at
its expiry, as before.

Scripts and the `dastur` command line send a token of the same provider as
`DASTUR_CLI_STUDIO_TOKEN`.

**Verdict with tokens.** Per interface (`HTTP` or `GRPC`): set
`DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=jwt`, `..._AUTH_JWT_ISSUER` and
`..._AUTH_JWT_AUDIENCE`. Callers send `Authorization: Bearer <token>`. Choose
an audience that names this Verdict, so tokens issued for other services are
refused. `..._AUTH_JWT_JWKS_FILE` reads the keys from a file when Verdict
cannot reach the issuer.

**Verdict with client certificates.** Set `..._TLS_ENABLED=true` with
`..._TLS_CERT_FILE` and `..._TLS_KEY_FILE`, then `..._AUTH_MODE=mtls` and
`..._AUTH_MTLS_CLIENT_CA_FILE`. Every client certificate signed by that CA is
accepted, so use a CA that signs certificates for Verdict's callers only. A
refused certificate ends the TLS handshake, so the caller gets no answer at all: a
caller that fails open (Envoy with `failure_mode_allow: true`, a webhook with
`failurePolicy: Ignore`) then lets requests through unchecked.

## Without Docker

The same demo runs from source with Go installed. Start Studio
(`go run ./studio-api/cmd/studio`) and Verdict (`go run ./verdict/cmd/verdict`)
with the `DASTUR_STUDIO_*` and `DASTUR_VERDICT_*` settings shown in `compose.yaml`, then,
from the repository root:

```bash
DEMO_STUDIO_TOKEN=<token> go run ./deploy/demo/cmd/dasturdemo seed -studio http://127.0.0.1:8081
```

```bash
DEMO_VERDICT_API_KEY=<key> go run ./deploy/demo/cmd/dasturdemo try -verdict http://127.0.0.1:8080
```
