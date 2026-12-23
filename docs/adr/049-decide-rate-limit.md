# ADR-049: Verdict can limit how many decisions one caller asks for, per instance and off by default

- Status: Accepted (2026-12-23)
- Date: 2026-12-23
- Decision ID: D45
- Related: ADR-007, ADR-016, ADR-019, ADR-034, ADR-042, ADR-043, FR-7.9, NFR-12
- Settled by: FEAT-034

## Context

One client that asks without pause can use all of a Verdict instance and slow down everybody else. Nothing in Verdict stops it: the size of a request, the size of a batch and the time of a request are limited, but the number of requests is not.

Verdict knows a caller only by its credentials (ADR-019). Mode `jwt` gives the subject of the token and mode `mtls` the name in the certificate. Mode `apiKey` has one key for each listener and mode `none` has no name at all, so everybody on such a listener looks the same. A gateway that signs in as itself is one caller, however many users stand behind it.

Several callers of Verdict have a setting for what happens when it gives no answer: Envoy's `failure_mode_allow`, the `failurePolicy` of a Kubernetes webhook, the failure mode of an agent gateway. A refusal must not become a way to switch enforcement off.

## Decision

Owner's decisions (2026-12-23):

- The limit is per caller and off by default.
- Callers that cannot be told apart share one limit, and the documentation says so.
- It is configured from outside, like every operational setting (ADR-007).

Settled while building it:

- **Two settings.** `verdict.limits.rate.requestsPerSecond` is how many decisions a caller may ask for each second over time; 0 switches the limit off. `verdict.limits.rate.burst` is how many it may ask for at once after a pause; 0 means the same number as `requestsPerSecond`. Both can be set in the config file, by environment variable or by flag, and both change in a running process (FR-7.9), because a limit is adjusted when there is a problem and a restart is then unwelcome.
- **A caller is a name on a listener.** The HTTP and the gRPC listener count apart. They can have different API keys, and the users of one key must not use up the allowance of the other.
- **The cost is one for each decision, not for each call.** A batch of 50 costs 50. A call is accepted when the caller has some allowance left, and what it costs beyond that is owed and paid back before the next call. A batch larger than the burst is therefore answered and never refused for good, and the rate over time still holds.
- **The check comes after authentication and before the body is read,** so a refused request costs little. A request with wrong credentials gets `UNAUTHENTICATED` as before and is not counted.
- **The answer is `RATE_LIMITED`:** HTTP 429 with `Retry-After`, gRPC `RESOURCE_EXHAUSTED`, and the seconds to wait in the error. It is an error of the one error model and never a decision (NFR-12), so there is no decision record. It is counted in `verdict_request_errors_total`, and the log names the caller at most once a minute.
- **Envoy gets a denial, not an error.** The ext_authz adapter answers a limited check with a denied response of status 429. An error of the call would fall under `failure_mode_allow`, and a client could then open the gate by asking too often.
- **The other adapters answer 429** in their own error envelope, as they answer every request that cannot be served. What the caller does with it is its own failure setting.
- **The limit is per instance and in memory.** Three instances allow a caller up to three times the rate. A shared counter would put a network call on the decision path.
- **The operations interface has no limit,** so health checks and metrics always answer.

## Consequences

- Off by default means that nothing changes for an existing installation.
- With `failurePolicy: Ignore` or a gateway that fails open, a request that is over the limit goes through unchecked. Operators who fail open should not set a limit on that Verdict, or should set it well above normal traffic. The [deployment guide](../../deploy/README.md#a-rate-limit-per-caller) says this.
- A limit for a Verdict behind one gateway has to fit all the traffic of that gateway.
- Requests with wrong credentials still cost the check of the credentials. Protection against a flood of them belongs in front of Verdict.
- Verdict keeps a small record for each caller seen in about the last minute. Only names that passed authentication get one.

## Alternatives considered

- **One limit for the whole server:** protects the instance but not the callers from each other; one busy client would still block everybody.
- **A limit for each source address:** behind a gateway or a load balancer all requests come from the same address.
- **Limits for named callers:** a different number for each caller. Left out until somebody needs it; it can be added beside the two settings.
- **Quotas for a day or a month:** they need a counter that survives a restart and is shared by all instances. A quota that is a business rule belongs in a policy, with the counter in the input ([examples/rate-limit.policy.json](../../examples/rate-limit.policy.json)).
- **`golang.org/x/time/rate`:** refuses a request larger than the burst for good, and would be a new dependency for a few lines of arithmetic.
