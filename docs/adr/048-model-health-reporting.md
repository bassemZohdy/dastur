# ADR-048: Nodes report model health through the existing poll, Studio shows it and warns at publish; a check is a flag on the poll answer

- Status: Accepted (decided by the owner on 2026-12-22, with two changes of the text)
- Date: 2026-12-16
- Decision ID: D44
- Related: ADR-002, ADR-005, ADR-021, ADR-022, ADR-031, ADR-036, ADR-046, ADR-047
- Settled by: FEAT-021

## Context

Studio does not call nodes, and nodes pull and report (ADR-002, ADR-005, ADR-021). Some models are reachable only from the data plane, so Studio cannot test them itself. A publish can therefore send a bundle that a node will refuse, or that a node will run while its model is failing, and nobody sees either before it happens.

The owner wants Studio to show which models work where, and wants a publish that uses an unbound or unhealthy model to be seen before it goes out. The health view must not change any decision (ADR-007): a decision must not differ between two nodes with the same bundle and the same model behaviour because of what Studio said about health.

## Decision

Owner's decisions (2026-12-16):

- Studio shows which models work where: nodes report the binding and health of each model, and node status and health tell which models work.
- A check from Studio is the lightest kind. Studio never opens a channel to a node. A "check now" sets a flag on the environment; the node sees it in the answer to its next poll, runs a light probe for each bound model, and reports the result with its next poll. Nothing about a model's inputs or outputs is sent to Studio.
- A publish that uses an unbound or unhealthy model is warned by default. An environment may switch to blocking.

Proposals (from "My calls", accepted by the owner on 2026-12-22):

- The health summary is carried in the existing poll, not in a new connection. The bundle request's headers carry the count of unhealthy models and, when a bundle is refused, the names of the missing models (the refusal names are stage 1).
- A small periodic report of per-model detail (bound or not, result of calls, the identity or version the binding reports, latency) goes to Studio in a header of the poll, with the same credential. This is stage 2.
- Studio aggregates each model per environment as `healthy`, `degraded`, `unreachable`, `unbound` or `unknown`, with a count of nodes for each. A node whose binding reports a version other than the pin is `drifted`.
- Reports are claims by a holder of the bundle key. They are an operations aid and not security input (ADR-021).
- The light probe is per protocol. For Jev it is `GET /v1/models`, which is cheap and does not run a test case.
- Publish-time checks: no report from any node, or reports older than three poll intervals, is a warning and never a block. Blocking is an environment setting.
- Studio test runs of a data-only model with recorded sample answers stored with the declaration are later work. The probe checks reachability and does not run a test case.
- Health is observed, never an input to a decision.

## Consequences

- A publish warning shows the models and nodes at risk before the bundle reaches the nodes. A node that refuses a bundle still reports why (ADR-031).
- The poll stays the only channel from node to Studio. The extra per-model detail travels in a header of the poll, so no new endpoint and no new traffic direction is added.
- Health data is stale by up to two poll intervals after a "check now". The Studio view says so.
- A node that is slow to report shows `unknown`, never a healthy state.
- Storing health history and its retention are part of stage 2 and are not decided.

## Alternatives considered

- Studio probes each model itself: rejected because a model may be reachable only from the data plane, and Studio would then need a route into a network it does not belong to.
- A persistent connection from each node to Studio for health: rejected because it adds a new traffic direction, which the model work is not allowed to add.
- Blocking every publish with an unhealthy model: rejected as the default, because a transient failure would stop policy changes that do not depend on the model in question. Blocking stays an environment choice.

## Open points for the owner

- The wire format and size limits of the health summary and the per-model report are left to the builder.
- The probe interval, and how often a node probes a model that has not failed.
- Retention and display of health in Studio, including the fleet view column (stage 2 and stage 3).
- Whether a "check now" should wait for the next poll or be answered by a push notification (ADR-021 treats notification as a hint only, so this is a design choice, not a requirement).

## Owner's decision (2026-12-22)

Accepted with two changes of the text above: the per-model detail travels in a header of the poll, as built, where the text had a separate endpoint, and recorded sample answers for data-only models are later work.
