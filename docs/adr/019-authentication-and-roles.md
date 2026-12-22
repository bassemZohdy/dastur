# ADR-019: Authentication modes and Studio roles

- Status: Accepted (2026-12-13 by the owner; written 2026-12-11 under FEAT-005.7)
- Date: 2026-12-13
- Decision ID: D15
- Related: ADR-007, ADR-016, ADR-018, FR-2.6, FR-2.13, FR-2.14, FR-8.5, FR-8.6, NFR-7, NFR-11
- Settled by: FEAT-005.7

## Context

Phase 1 has one shared token for the Studio API and a static API key for Verdict's decision interfaces. Neither can tell two people or two services apart, so the audit log (FR-2.13) records every change as `api-token`. FR-2.14 asks for OIDC sign-in and five roles in Studio; FR-8.6 asks for mTLS and JWT on the decision interfaces. The requirements name the mechanisms and leave open what a token must carry, where roles come from, what each role may do, and how the browser signs in.

Forces:

- No external service may be required beyond what the operator already runs (NFR-11): an identity provider is the operator's, and Studio must not depend on one particular product.
- A decision must not wait on the network. Checking a credential has to work from keys Verdict already holds.
- Roles must be testable: "least privilege" (NFR-7) is only a claim until each operation is checked against a table.
- Settings are flat strings, numbers and booleans (ADR-007); there are no lists in the configuration.

## Decision

### One token verifier for both components

Verdict (mode `jwt`) and Studio (mode `oidc`) accept a JSON Web Token as bearer credential and check it the same way (`core/authn`):

- The signature, with an asymmetric algorithm only: RS256/384/512, PS256/384/512, ES256/384, EdDSA. Shared-secret algorithms and `none` are refused, which closes the algorithm-confusion attacks.
- `iss` equals the configured issuer, `aud` contains the configured audience, `exp` is present and in the future, `nbf` is respected. Thirty seconds of clock difference are tolerated.
- Keys come from a JWKS file, a JWKS URL, or the `jwks_uri` of the issuer's OpenID Connect discovery document, in that order of precedence. Keys from a URL are fetched at the first token, cached, and fetched again when a token names an unknown key id, at most once a minute. A file is read once at startup and needs no network.

Signature checking itself is delegated to `github.com/golang-jwt/jwt/v5`; the project does not implement JOSE.

When the keys cannot be fetched and none are cached, requests are refused with `UNAUTHENTICATED` and a log line says why. Known keys keep working through an outage of the issuer.

### Decision interfaces: `jwt` and `mtls`

Each decision interface (HTTP, gRPC) chooses its own mode, as before.

- `jwt`: any token that passes the checks above is accepted. There are no scopes or roles on the decision interfaces: a caller may ask for any policy in the bundle, as with an API key. The audience is the control: use one that names this Verdict.
- `mtls`: the listener requires a client certificate that chains to `auth.mtls.clientCaFile`. The TLS handshake enforces it, so a client without a valid certificate never reaches a route. Every certificate from that CA is accepted unless `auth.mtls.allowedSubjects` lists the common names, DNS names or URI names that may call (added later, FEAT-020); without the list the CA should be dedicated to callers of Verdict.

The decision log's `caller` becomes `jwt:<sub>` or `mtls:<common name>`.

### Studio: `oidc` and five roles

In mode `oidc` the Studio API accepts tokens of one identity provider. The user's roles are read from a claim (`rolesClaim`, default `roles`; a dotted path reaches nested claims), and the name recorded in the audit log from another (`actorClaim`, default `sub`). Studio stores no users and no role assignments: the provider is the one place where access is granted and removed.

What each role may do is data, in `spec/roles.yaml`, and Studio enforces that file:

| Permission | viewer | author | reviewer | publisher | admin |
| --- | --- | --- | --- | --- | --- |
| `read`: see policies, drafts, versions, tests, differences, profiles; validate and test-run | yes | yes | yes | yes | yes |
| `write`: create a policy, save or discard a draft, replace test cases, restore a version as the draft | | yes | | | yes |
| `publish`: publish a draft as the next version, promote a version to another environment | | | | yes | yes |
| `audit`: read the audit log | | | yes | | yes |
| `configure`: add, replace and remove custom profiles | | | | | yes |

Every operation of the management API names the one permission it needs (`x-permission` in the OpenAPI document). A user may hold several roles. A valid token whose roles lack the permission gets `FORBIDDEN`; a user with none of the five roles may do nothing. Writing and publishing are separate on purpose: an author cannot put a change into effect alone, unless given both roles.

The modes `token` and `none` stay, for development and for automation on a trusted network. Both act as `admin`, and the startup log warns about each.

### Sign-in from the browser

The UI uses the authorization code flow with PKCE as a public client. The browser navigates to the provider and back; Studio redeems the code at the provider's token endpoint (`POST /v1/auth/token`) and returns the ID token, which the UI then presents as bearer token and keeps in session storage for the tab. Consequences of this shape:

- The provider needs no cross-origin configuration and Studio's content security policy stays `default-src 'self'`.
- No client secret is needed. One can be configured for providers that demand it.
- There is no server-side session and no cookie, so no cross-site request forgery surface is added.
- The UI presents the ID token, so `audience` is the client id and the roles claim must be in the ID token.
- There is no refresh: when the token expires the user signs in again. Removing a role at the provider takes effect when the current token expires.

## Options considered

| Option | Why not |
| --- | --- |
| Opaque tokens with introspection | A network call per request, and for Verdict a dependency in the decision path |
| Role assignments stored in Studio | A second place to grant and revoke access, and a user store to protect; revisit if providers that cannot issue role claims matter |
| A server-side session with a cookie | Needs CSRF protection and session storage; the bearer token keeps the API identical for the UI, the CLI and automation |
| The browser redeeming the code itself | Needs cross-origin access at the provider and a wider content security policy |
| Scopes or per-policy permissions on the decision interfaces | Not asked for by FR-8.6; a policy that needs caller identity can take it as input |
| An allow-list of certificate subjects for mTLS | Needs list-valued settings; a dedicated CA gives the same control |
| Implementing JWT verification in the project | Parsing and validation rules are where the known JWT vulnerabilities live; a maintained library is the smaller risk than one more dependency |

## Consequences

- The audit log names people in mode `oidc`.
- Studio and Verdict gain one dependency, `github.com/golang-jwt/jwt/v5`.
- Token revocation before expiry is not possible; short token lifetimes at the provider are the control.
- The operations interface of Verdict and the bundle endpoint of Studio are unchanged: the first has no authentication, the second its own API key.
- The `reviewer` role only reads until review and approval arrive in Phase 3.
- Open for FEAT-005.11 (security review): whether `token` and `none` should be refused on non-loopback addresses outright, a sign-out at the provider, and token refresh.

## Owner's decisions (2026-12-13)

The record was accepted on 2026-12-13. Its open points were settled as follows.

- Accepted as written: the role table, roles from an identity provider claim, and the `golang-jwt` dependency stand.

## Amendment 1 (2026-12-20): renewing the session

- Status: Accepted (decided by the owner on 2026-12-22)
- Related: FEAT-009.2

### Context

The ID token of the sign-in expires after a few minutes, and the UI then shows the sign-in screen. A person who is working in Studio has to sign in again every few minutes. Providers issue a refresh token with it, and the record above does not say what happens to it.

### Decision

- When the provider's token answer carries a refresh token, `POST /v1/auth/token` returns it in the session as `refreshToken`. The UI keeps it in the tab's sessionStorage, next to the ID token.
- `POST /v1/auth/refresh` takes `{"refreshToken": "..."}` and exchanges it at the provider's token endpoint with `grant_type=refresh_token`. The new ID token is verified as at sign-in, except that no nonce is checked: a refreshed ID token normally carries none (OIDC Core 12.2). When the request also carries a bearer token that still verifies, the new ID token must name the same subject. The answer is a session, like a sign-in's. A refusal is a 401 with one plain message; the provider's words are logged, not sent.
- The UI renews once, 60 seconds before the ID token expires, or at half of the time left when less than two minutes remain. A successful renewal replaces the stored token, expiry and refresh token, and schedules the next. A failed renewal changes nothing. The token in use then ends as before, and the next API call shows the sign-in screen.
- Sign-out and a 401 clear the stored refresh token and cancel the timer.
- Studio stays stateless. It keeps no session and no refresh token; the client sends the refresh token each time.

### Consequences

- A refresh token lives in sessionStorage of the tab and outlasts the ID token. Anyone who can run script in the page can read it, as they can read the ID token today. The exposure is the same class, but it lasts longer: a refresh token is worth more than a token that expires in minutes.
- Keycloak rotates the refresh token on each renewal, and Studio keeps the rotated one. A provider that does not rotate keeps the one sent.
- A provider that issues no refresh token changes nothing: the session ends at its expiry.
- Studio does not revoke sessions. Revocation stays with the provider, which refuses the refresh token once the session is ended there.
- The renewal adds one request to the provider per session every few minutes, and one more path that is public, like the code exchange.

### Alternatives considered

| Option | Why not |
| --- | --- |
| Server-side sessions with a cookie | Studio would keep state and need CSRF protection; the bearer token keeps the API the same for the UI, the CLI and automation (the reasons of the record above) |
| Silent re-authentication in a hidden iframe | Depends on third-party cookies and the provider's session check, which browsers block more each year; a failure looks like a sign-in redirect to the person |

### Settled by the owner

Should an operator be able to keep refresh tokens out of the browser? For example a setting that makes Studio refuse to return a refresh token, so that a session ends at the ID token's expiry, or one that keeps renewal to a server-side store. Either adds state to Studio, which this amendment avoids. The owner accepted the amendment as written on 2026-12-22: the browser keeps the refresh token the provider issued, and there is no such setting.

## Amendment 2 (2026-12-22): the permission `release` and the role `releaser`

- Status: Accepted (decided by the owner on 2026-12-22)
- Related: ADR-020, ADR-025, FEAT-030.3

There is a sixth role. `release` lets its holder make a change that reaches a protected environment (`studio.protectedEnvironments`). It is needed besides the permission that the operation needs, never instead of it. `releaser` holds `read`, `publish` and `release`; `admin` holds it too; `publisher` does not. `releaser@namespace` gives it for the policies of that namespace. `spec/roles.yaml` is the table that Studio enforces, as before.
