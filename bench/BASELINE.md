# Phase 1 benchmark baseline

The first measured baseline of Dastur against the performance targets
of [README section 5.10](../README.md#510-performance-targets). It was produced
by the harness in this folder; [README.md](README.md) explains how to run it and
what each figure means.

## Result

- **Policies of 10 and 100 rules meet every target**, in process and through
  both interfaces.
- **A 1,000-rule policy evaluated to its last rule misses** the in-process
  latency targets (p50 2.51 ms against 0.2 ms) and the throughput targets.
- **Both interfaces meet the added-latency target at every size.** HTTP and
  gRPC are close to each other; neither is the bottleneck.
- **No request failed** in more than 900,000 requests sent while the bundle
  was replaced twice a second (105 reloads).
- **The miss is in expression evaluation, not in the Go runtime.** The profile
  below does not meet the condition of ADR-017 for considering a second
  runtime.

The machine is a shared cloud VM with 4 virtual cores, and the load generator
ran on the same cores as Verdict. Treat the figures as a floor to compare later
runs against on the same machine, not as capacity numbers.

## Measurements

Run on 2026-12-11. Cloud VM, 4 vCPU Intel Xeon 2.10 GHz, 15 GB RAM, Linux 6.18. go1.26.0, linux/amd64, GOMAXPROCS 4.

Settings: 10s measured per case after 2s of warm-up; load runs use 32 callers on kept-alive connections and reload the bundle every 500ms; the decision log is on with a sink that discards.

### In-process evaluation, one core

Every rule of the policy is evaluated and traced (only the last one matches). "Decide" is the whole decision and includes "Input conversion".

| Engine | Rules | Decide p50 | Decide p99 | Decide p99.9 | Input conversion p50 | Request decode p50 | Response encode p50 | Response size | Decisions/s per core | p50 under 0.2 ms | p99 under 1 ms |
|---|---|---|---|---|---|---|---|---|---|---|---|
| cel-go (cel@1) | 10 | 12 µs | 61 µs | 268 µs | 1.4 µs | 2.7 µs | 1.9 µs | 753 B | 47,338 | met | met |
| cel-go (cel@1) | 100 | 103 µs | 488 µs | 948 µs | 1.7 µs | 3.5 µs | 11 µs | 4,983 B | 7,215 | met | met |
| cel-go (cel@1) | 1,000 | 2.51 ms | 4.26 ms | 7.05 ms | 4.1 µs | 13 µs | 110 µs | 47,283 B | 368 | **missed** | **missed** |
| scripted (scripted@1) | 10 | 2.0 µs | 9.7 µs | 40 µs | 0.9 µs | 2.4 µs | 1.8 µs | 753 B | 131,843 | met | met |
| scripted (scripted@1) | 100 | 9.5 µs | 33 µs | 142 µs | 1.0 µs | 2.8 µs | 11 µs | 4,983 B | 37,250 | met | met |
| scripted (scripted@1) | 1,000 | 67 µs | 180 µs | 469 µs | 1.3 µs | 4.3 µs | 98 µs | 47,283 B | 5,313 | met | met |

### Interface latency, one caller

Added latency is the interface percentile minus the in-process decide percentile for the same policy: what transport, framing and serialization cost on top of the decision.

| Interface | Rules | p50 | p99 | p99.9 | Added p99 | Added p99.9 | Added p99 under 5 ms | Added p99.9 under 10 ms |
|---|---|---|---|---|---|---|---|---|
| http | 10 | 218 µs | 631 µs | 1.64 ms | 570 µs | 1.38 ms | met | met |
| grpc | 10 | 188 µs | 518 µs | 2.76 ms | 457 µs | 2.49 ms | met | met |
| http | 100 | 662 µs | 1.27 ms | 2.95 ms | 780 µs | 2.00 ms | met | met |
| grpc | 100 | 639 µs | 1.18 ms | 2.34 ms | 692 µs | 1.39 ms | met | met |
| http | 1,000 | 3.38 ms | 5.36 ms | 8.19 ms | 1.10 ms | 1.14 ms | met | met |
| grpc | 1,000 | 3.68 ms | 7.06 ms | 10.23 ms | 2.80 ms | 3.18 ms | met | met |

### Interface under load, 32 callers, with bundle reloads

The load generator runs in the same process and shares the cores with Verdict, so these figures understate a dedicated instance.

| Interface | Rules | Requests/s | p50 | p99 | p99.9 | Requests | Errors | Bundle reloads | 10,000 requests/s | Error rate under 0.01 % |
|---|---|---|---|---|---|---|---|---|---|---|
| http | 10 | 35,584 | 782 µs | 2.95 ms | 5.08 ms | 355,863 | 0 | 19 | met | met |
| grpc | 10 | 26,399 | 940 µs | 6.72 ms | 14.55 ms | 264,035 | 0 | 19 | met | met |
| http | 100 | 13,540 | 2.07 ms | 7.69 ms | 13.55 ms | 135,417 | 0 | 19 | met | met |
| grpc | 100 | 12,644 | 2.20 ms | 7.91 ms | 12.33 ms | 126,470 | 0 | 19 | met | met |
| http | 1,000 | 1,067 | 26.01 ms | 89.19 ms | 161 ms | 10,692 | 0 | 14 | **missed** | met |
| grpc | 1,000 | 1,015 | 27.23 ms | 87.04 ms | 103 ms | 10,166 | 0 | 15 | **missed** | met |

## Against the targets

| Target (README 5.10) | 10 rules | 100 rules | 1,000 rules |
|---|---|---|---|
| In-process p50 under 0.2 ms | met (12 µs) | met (103 µs) | **missed** (2.51 ms) |
| In-process p99 under 1 ms | met (61 µs) | met (488 µs) | **missed** (4.26 ms) |
| 5,000 to 20,000 decisions per second per core | met (47,338) | met (7,215) | **missed** (368) |
| Interface adds p99 under 5 ms | met (HTTP 0.57 ms, gRPC 0.46 ms) | met (0.78 ms, 0.69 ms) | met (1.10 ms, 2.80 ms) |
| Interface adds p99.9 under 10 ms | met (1.38 ms, 2.49 ms) | met (2.00 ms, 1.39 ms) | met (1.14 ms, 3.18 ms) |
| 10,000 requests per second per instance | met (HTTP 35,584, gRPC 26,399) | met (13,540, 12,644) | **missed** (1,067, 1,015) |
| Error rate under 0.01 % | met (0) | met (0) | met (0) |
| A new bundle activates without failing requests | met | met | met |

## Where the cost is

Reported separately, as NFR-14 and NFR-15 ask:

- **Input conversion** (schema validation and conversion for the engine) is
  1.4 to 4.1 µs. It is 12 % of a 10-rule decision and under 1 % of a
  1,000-rule one. The engine boundary is not the dominant cost.
- **Request decoding** is 2.7 to 13 µs and **response encoding** 1.9 to 110 µs.
  Encoding grows with the trace: a 1,000-rule decision returns 47 kB because
  the trace lists every evaluated rule.
- **The interfaces** add about 0.2 ms at the median with one caller, at any
  policy size. gRPC is within 15 % of HTTP at the median; under load HTTP
  served more requests on this machine (35,584 against 26,399 per second at
  10 rules), and the two converge as the policy grows.
- **The core without an expression language** is fast at every size: the
  scripted engine, whose conditions are preset results, decides a 1,000-rule
  policy in 67 µs. The combinators, the trace and the output contract are not
  the bottleneck.
- **Expression evaluation is the cost that grows.** With cel-go a rule costs
  about 1 µs at 10 and 100 rules and 2.5 µs at 1,000 rules.

## Profile of the miss

The harness re-ran the 1,000-rule interface cases under the CPU profiler
(10 s each, one caller). Share of CPU time of the whole process, which
includes the caller:

| Where | HTTP run | gRPC run |
|---|---|---|
| Evaluating conditions in cel-go | 68 % | 65 % |
| of which cel-go's per-node cost accounting (`costTrackerFactory.Observe`) | 20 % | 18 % |
| Memory allocation | 12 % | 14 % |
| HTTP or gRPC serving, including serialization | 8 % | 5 % (plus 4 % protobuf decoding) |
| Garbage collector background work | 4 % | 3 % |

Reading:

1. The time goes to the expression engine walking 1,000 conditions one after
   another. That is work a different implementation language would also have
   to do; garbage collection is 4 % and serialization under 10 %.
2. A fifth of all CPU time is cel-go's cost accounting. The engine enables it
   so that a runaway expression is stopped (`COST_LIMIT` in the conformance
   vectors), and it makes cel-go observe every node of every expression. The
   conformance gate refuses the engine with the accounting turned off, as it
   should.
3. The per-rule cost more than doubles between 100 and 1,000 rules. The cause
   has not been isolated; candidates are cache misses across 1,000 separate
   compiled programs and allocation per evaluation.

## What this means

- **ADR-017, decision 4:** the trigger for considering a second runtime is a
  missed p99 target *where the profile points at the runtime itself*. The
  target is missed for 1,000-rule policies, but the profile points at
  expression evaluation and its cost accounting. The condition is not met.
- **The 1,000-rule target is not reachable by evaluating every rule.** Meeting
  0.2 ms needs 200 ns per rule including its trace entry. Even the scripted
  engine, which evaluates nothing, takes 67 µs. Large policies need the rule
  indexing planned for Phase 5 (FEAT-008), so that most rules are never
  evaluated, or a target stated per rule evaluated. This is a question for the
  owner and is recorded in README section 5.10.
- **Candidates to try before Phase 5,** in order of expected gain: skip
  runtime cost accounting for expressions whose worst-case cost is known at
  compile time to be under the limit; find the cause of the per-rule growth at
  1,000 rules; offer a shorter trace for large policies.

## How this run was made

```bash
go build -o dasturbench ./bench/cmd/dasturbench
```

```bash
./dasturbench -duration 10s -warmup 2s -profiles profiles -hardware "Cloud VM, 4 vCPU Intel Xeon 2.10 GHz, 15 GB RAM, Linux 6.18" > tables.md
```

The profiles are not committed; the command above reproduces them.

Limits of this run: one machine, shared virtual cores, load generator and
Verdict in one process, 10 s per case, policies whose conditions are all of
one shape, the decision log writing to a sink that discards, no TLS and no
authentication. A run on dedicated reference hardware with a separate load
generator is still to be done before the figures are used for sizing.

## Cheaper speed fixes before rule indexing (TASK-026, 2026-12-14)

Two of the candidates listed above were tried.

**1. Skip runtime cost accounting when the worst case is under the limit.**
`Compile` now asks cel-go for the static worst-case cost (`Env.EstimateCost`,
with no size estimates for `input`). If the maximum is under `CostLimit`, the
program is built without `cel.CostLimit`, so cel-go does not observe each node.
An expression whose cost depends on an input size (comprehensions over
`input.*`, string functions on input strings) has an unbounded estimate and
keeps the runtime accounting, so `COST_LIMIT` still fires. Tests:
`core/engine/celgo/celgo_cost_test.go`. The conformance vectors pass unchanged.

**2. Per-rule growth past 100 rules: partly explained, not fully isolated.**
`BenchmarkRulesScan` (celgo package) evaluates N distinct compiled conditions
in turn with no trace, no allocation in the caller and no core code. After fix
1 it measured 121 ns/rule at 10 rules, 140 at 100, 206 at 1,000 and 956 at
10,000. The per-rule cost rises with the number of distinct programs even when
nothing else grows, so the growth is in walking many separate compiled
programs (working set larger than the CPU caches, plus garbage collector scan
work), not in the trace, the combinators or serialization. It was not tested
with hardware counters, so cache misses are the best-supported cause, not a
proven one. The fix would be fewer or shared programs (rule indexing), not a
cheaper expression.

### Before and after, in-process, one core

Run with `-duration 3s -warmup 1s -rules 10,100,300,1000`, same machine, the
"before" binary built from the commit before this change and the "after" from
this one, run one after the other. **Caveat:** an Apple M5 laptop, 10 cores,
24 GB, macOS, shared with other work (load average about 7.5), go1.26.4,
darwin/arm64. This is not the machine of the 2026-12-11 baseline above, so only
the before and after pair is comparable, and one run each is not a precise
measurement. The interface and load tables of those runs were too noisy to use
(p99.9 of 100 ms or more even at 10 rules) and are not recorded.

| Rules | Decide p50 before | Decide p50 after | p99 before | p99 after | Decisions/s before | Decisions/s after | µs per rule after |
|---|---|---|---|---|---|---|---|
| 10 | 5.5 µs | 2.7 µs | 36 µs | 23 µs | 96,126 | 121,356 | 0.27 |
| 100 | 48 µs | 18 µs | 232 µs | 127 µs | 14,064 | 23,527 | 0.18 |
| 300 | 164 µs | 54 µs | 809 µs | 344 µs | 3,398 | 9,040 | 0.18 |
| 1,000 | 785 µs | 221 µs | 5.74 ms | 1.16 ms | 644 | 2,660 | 0.22 |

The 1,000-rule policy still misses 0.2 ms at p50 and 1 ms at p99, as expected
(the scripted engine takes 43 to 49 µs here for the trace alone), but the
per-rule figure is now about 0.2 µs against the 3 µs target, and a policy of
1,000 rules with a simple condition shape is within about 1 ms at p99 on this
machine. The conditions in this benchmark are all of one simple shape; real
policies with comprehensions keep cost accounting and will see less gain.

## Rule indexing (TASK-015)

Rule sets with at least 8 rules whose conditions contain an equality between
an input field and a constant (`input.tier == "gold" && ...`) are indexed when
the policy is compiled (`core/index.go`). A decision looks up the input's
values and does not run the conditions of the rules they rule out; it still
appends the same NOT_APPLICABLE trace entry for each, so outputs and traces
are identical to a scan (checked by `TestRuleIndexAgreesWithScan*` over random
inputs and by every conformance vector).

Not indexed, always evaluated: conditions with `||`, function calls or other
forms the engine cannot describe as a conjunction of comparisons; table rows;
references and evaluator leaves. A missing field, a null or a value of another
kind than the constant rules nothing out, so INDETERMINATE decisions are
unchanged. The harness policy above uses `(... && ...) || ...` conditions and
so is not indexed: its figures in the tables above are unchanged and are the
"old" figures.

Go benchmark `BenchmarkDecide1000` (`core/index_bench_test.go`): 1,000 rules
`input.tier == "tN" && input.amount >= 10.0`, first-match, the input matching
the last rule, so the scan evaluates all 1,000 and the trace lists all 1,000.
In-process, one decision, cel-go, no HTTP.

| | Scanned (old) | Indexed (new) |
|---|---|---|
| ns per decision | 580,623 | 31,250 |
| allocations per decision | 8,181 | 43 |
| bytes per decision | 630,941 | 159,423 |
| conditions evaluated | 1,000 | 1 |

About 18 times faster. The remaining 31 µs is the 1,000 trace entries, which
the output contract still requires; a policy of this shape is now under the
3 µs per rule evaluated target by a wide margin and the 0.2 ms p50 target is
met at 1,000 rules in process.

Limits: one run on a laptop (Apple M5, darwin/arm64, Go benchmark with
`-benchtime 2s`, other processes running), not comparable with the Linux VM
figures above, and one policy shape. The old and new figures are from the same
run on the same machine. The `dasturbench` harness was not re-run for this.

## Round 3: analytics and indexing with the example policies

**This machine is a laptop, not the dedicated Linux runner this task asks for
(FEAT-009.4). The figures below are real measurements, but they are not the
final baseline.** They show the shape of the cost and find the problems of the
harness; the p50 and p99 against dedicated hardware are still to be taken with
`bench/run-round3.sh` (see the end of this section).

### Machine and conditions

```
$ uname -a
Darwin DDA500553LMAC 25.5.0 Darwin Kernel Version 25.5.0: Mon Apr 27 20:39:29 PDT 2026; root:xnu-12377.121.6~2/RELEASE_ARM64_T8142 arm64
$ sysctl -n hw.ncpu machdep.cpu.brand_string
10
Apple M5
```

24 GB RAM (`sysctl -n hw.memsize` 25769803776), 10 cores (4 performance, 6 efficiency), macOS, go1.26.4 darwin/arm64. The laptop was in use for
other work during every run: load average 14 to 18 on 10 cores, plus other
Docker containers. Run to run noise is therefore large (tens of percent for
the small cases; the p99 of 30 samples is the slowest sample). The PostgreSQL
used for the analytics run was `postgres:16-alpine` in Docker Desktop (a Linux
VM with 8 CPUs and 8 GB), default configuration, reached over the loopback
interface, so its disk and CPU are shared with the macOS host.

### Analytics over 1,000,000 decision records

Scenario `analytics`: seeds N records of one policy (10 rules traced, one rule
decided, one record in ten answered by the default, one in fifty a shadow
record), spread evenly over the last 7 days, straight into the store; then
times `GET /v1/policies/bench/analytics?environment=prod&from=...` through the
HTTP handler of a Studio instance (in process, no network between caller and
handler) 30 times per window after one warm-up. "Rows read" is the number of
decisions the report counted. The report reads at most 50,000 decisions
(`MaxAnalyticsDecisions`, docs/analytics.md) and sets `truncated` beyond that.

Commands:

```bash
docker run -d --name dasturbench-pg-r3 -e POSTGRES_USER=dastur -e POSTGRES_PASSWORD=bench-only -e POSTGRES_DB=dasturbench -p 127.0.0.1:55432:5432 postgres:16-alpine
go build -o dasturbench ./bench/cmd/dasturbench
DASTUR_BENCH_DATABASE_URL='postgres://dastur:bench-only@127.0.0.1:55432/dasturbench?sslmode=disable' ./dasturbench -scenario analytics -records 1000000 -reps 30 -hardware laptop
```

**PostgreSQL, 1,000,000 records seeded** (11 min 54 s to seed through
`AddDecisions`, 1,161 MB with indexes):

| Window | Stored in window | Rows read | Truncated | p50 | p99 | max | Response |
|---|---|---|---|---|---|---|---|
| last 1 hour | 5952 | 5953 | false | 107 ms | 513 ms | 513 ms | 1 KB |
| last 6 hours | 35712 | 35715 | false | 1168 ms | 1993 ms | 1993 ms | 1 KB |
| last 24 hours | 142848 | 50000 | true | 1309 ms | 2818 ms | 2818 ms | 1 KB |
| last 7 days | 999936 | 50000 | true | 880 ms | 1760 ms | 1760 ms | 1 KB |
| no window (all stored) | 1000000 | 50000 | true | 1158 ms | 2341 ms | 2341 ms | 1 KB |

**Memory store** (`./dasturbench -scenario analytics -hardware laptop`, no
`DASTUR_BENCH_DATABASE_URL`). The memory store keeps at most 100,000 decision
records (`MaxMemoryDecisions`), so only 100,000 of the 1,000,000 requested were
stored, and the windows hold a tenth of the PostgreSQL ones. These are not
PostgreSQL figures:

| Window | Stored in window | Rows read | Truncated | p50 | p99 | max | Response |
|---|---|---|---|---|---|---|---|
| last 1 hour | 595 | 595 | false | 4.30 ms | 11.94 ms | 11.94 ms | 1 KB |
| last 6 hours | 3570 | 3571 | false | 25.20 ms | 33.24 ms | 33.24 ms | 1 KB |
| last 24 hours | 14280 | 14285 | false | 96.64 ms | 144 ms | 144 ms | 1 KB |
| last 7 days | 99960 | 50000 | true | 375 ms | 661 ms | 661 ms | 1 KB |
| no window (all stored) | 100000 | 50000 | true | 499 ms | 2247 ms | 2247 ms | 1 KB |

Reading:

- The cost is about the number of rows read, not the size of the store. The
  one-hour window (5,953 rows) took 107 ms at p50 on PostgreSQL; the three
  windows that reach the 50,000-row cap took 0.9 to 1.3 s at p50 and 1.8 to
  2.8 s at the slowest of 30. A store of 1,000,000 records does not make a
  capped report slower than a store of 150,000 (24 hours: 142,848 records).
- On the memory store the same 50,000 rows cost 0.4 to 0.5 s, so the JSON
  decoding of each record in `Analyze` is about 7 to 10 µs per row of that and
  PostgreSQL adds roughly the rest (about 18 to 26 µs per row in all). The
  report is computed when asked (docs/analytics.md): a capped report is a
  second of work.
- **Against README section 5.10:** the section states p50 and p99 targets for a
  decision (in process, under 0.2 ms and 1 ms up to 100 rules; interface adds
  under 5 ms at p99). It states none for the analytics report, and the
  figures above are not decisions, so no target is met or missed here. The
  analytics report is an operator query, not on the decision path. If it needs
  a target, the owner has to set one; with these figures a capped report
  would miss anything under about 1 s at p50 on this machine.
- The 1 KB response says the answer is small whatever the store holds.
- Not measured: concurrent reports, a store being written to at the same
  time, the `version` filter (it reads rows and discards the others after the
  fetch, so it costs the same as no filter), and a database on a separate host.

### Rule indexing with the policies of examples/

Scenario `examples`: loads every `examples/*.policy.json` and the inputs of its
`*.policy.tests.json`, compiles it twice (rule index on and off,
`core.Options.NoRuleIndex`), checks that both answer every input identically
(they did; the command exits 1 otherwise), and times `Policy.Evaluate` over all
the policy's test inputs for 500 ms per case. The figures are means over those
inputs, not percentiles, so they are not a p50 or p99. Rules traced is the
average number of trace entries per decision; ns/rule is ns per decision over
that number (a rule the index rules out is still traced, as NOT_APPLICABLE, so
the trace is the same with and without the index).

Scaling: a policy is scaled to 10, 100, 1,000 and 10,000 rules by cloning its
own rules that are conjunctions with an equality against a string constant
(`input.action == "read" && ...`) with distinct ids (`<id>-clone-NNNNN`) and a
distinct constant (`"read~c17"`), placed in front of the policy's own rules so
every decision passes all of them, and so the clones never match the test
inputs. Policies with no such rule (a decision table, an evaluator leaf, a
reference, or only `||`, `in` or field-to-field conditions) are measured as
shipped only. The distinct constants are what a real large policy with a rule
per tenant, product or country looks like; clones with the same constant would
all land in one bucket.

Command:

```bash
./dasturbench -scenario examples -examples-time 500ms -hardware laptop
```

| Policy | Rules | Scaled | Rules traced | Indexed ns/decision | Scanned ns/decision | Indexed ns/rule | Scanned ns/rule | Indexed vs scanned |
|---|---|---|---|---|---|---|---|---|
| abac-owner-department | 3 | no | 2.0 | 4767 | 4151 | 2383 | 2075 | 0.87x |
| abac-owner-department | 10 | yes | 7.8 | 9066 | 9778 | 1157 | 1248 | 1.08x |
| abac-owner-department | 100 | yes | 82.8 | 50275 | 51902 | 607 | 627 | 1.03x |
| abac-owner-department | 1000 | yes | 832.8 | 454475 | 984799 | 546 | 1182 | 2.17x |
| abac-owner-department | 10000 | yes | 8332.8 | 10801707 | 9353134 | 1296 | 1122 | 0.87x |
| agent-tool-guardrail | 3 | no | 2.1 | 1241 | 1542 | 579 | 719 | 1.24x |
| agent-tool-guardrail | 10 | yes | 8.1 | 1323 | 2461 | 163 | 302 | 1.86x |
| agent-tool-guardrail | 100 | yes | 85.3 | 5436 | 16967 | 64 | 199 | 3.12x |
| agent-tool-guardrail | 1000 | yes | 856.7 | 34429 | 170243 | 40 | 199 | 4.94x |
| agent-tool-guardrail | 10000 | yes | 8571.0 | 1019645 | 11978011 | 119 | 1398 | 11.75x |
| approval-escalation | 3 | no | 1.7 | 3117 | 3783 | 1870 | 2270 | 1.21x |
| business-hours | 1 | no | 0.9 | 2779 | 2495 | 2779 | 2495 | 0.90x |
| company-guardrail | 2 | no | 1.8 | 1546 | 1078 | 859 | 599 | 0.70x |
| company-guardrail | 10 | yes | 9.8 | 1300 | 2957 | 133 | 302 | 2.28x |
| company-guardrail | 100 | yes | 99.8 | 6318 | 19817 | 63 | 199 | 3.14x |
| company-guardrail | 1000 | yes | 999.8 | 62442 | 509948 | 62 | 510 | 8.17x |
| company-guardrail | 10000 | yes | 9999.8 | 569656 | 8341658 | 57 | 834 | 14.64x |
| discount-tiers | 5 | no | 2.9 | 2270 | 2911 | 795 | 1019 | 1.28x |
| feature-rollout | 3 | no | 2.0 | 2657 | 2230 | 1328 | 1115 | 0.84x |
| feature-rollout | 10 | yes | 7.8 | 3636 | 7681 | 464 | 981 | 2.11x |
| feature-rollout | 100 | yes | 82.8 | 7363 | 53776 | 89 | 649 | 7.30x |
| feature-rollout | 1000 | yes | 832.8 | 37539 | 187925 | 45 | 226 | 5.01x |
| feature-rollout | 10000 | yes | 8332.8 | 291445 | 6914134 | 35 | 830 | 23.72x |
| log-redaction | 1 | no | 0.8 | 2495 | 2344 | 2495 | 2344 | 0.94x |
| pii-secret-guardrail | 2 | no | 1.9 | 1769 | 1668 | 953 | 898 | 0.94x |
| pii-secret-guardrail | 10 | yes | 9.9 | 5005 | 5147 | 508 | 522 | 1.03x |
| pii-secret-guardrail | 100 | yes | 99.9 | 7853 | 26494 | 79 | 265 | 3.37x |
| pii-secret-guardrail | 1000 | yes | 999.9 | 68416 | 289202 | 68 | 289 | 4.23x |
| pii-secret-guardrail | 10000 | yes | 9999.9 | 533291 | 5793031 | 53 | 579 | 10.86x |
| project-guardrail | 2 | no | 1.5 | 5828 | 9089 | 3886 | 6059 | 1.56x |
| rate-limit | 2 | no | 1.5 | 2778 | 2290 | 1852 | 1526 | 0.82x |
| rate-limit | 10 | yes | 4.2 | 3158 | 3242 | 758 | 778 | 1.03x |
| rate-limit | 100 | yes | 34.2 | 10406 | 15061 | 305 | 441 | 1.45x |
| rate-limit | 1000 | yes | 334.2 | 109030 | 95791 | 326 | 287 | 0.88x |
| rate-limit | 10000 | yes | 3334.2 | 3414515 | 4949797 | 1024 | 1485 | 1.45x |
| rbac-document-access | 3 | no | 2.0 | 2774 | 2743 | 1387 | 1371 | 0.99x |
| rbac-document-access | 10 | yes | 7.8 | 5585 | 8024 | 713 | 1024 | 1.44x |
| rbac-document-access | 100 | yes | 82.8 | 71305 | 60403 | 861 | 729 | 0.85x |
| rbac-document-access | 1000 | yes | 832.8 | 608339 | 531938 | 730 | 639 | 0.87x |
| rbac-document-access | 10000 | yes | 8332.8 | 10127445 | 12761533 | 1215 | 1531 | 1.26x |
| shadow-stricter-email | 1 | no | 0.8 | 1580 | 1669 | 1580 | 1669 | 1.06x |
| shared-outcome-type | 1 | no | 0.7 | 1230 | 955 | 1230 | 955 | 0.78x |
| transfer-fee | 2 | no | 1.2 | 1967 | 1558 | 1686 | 1336 | 0.79x |
| transfer-fee | 10 | yes | 6.5 | 2482 | 5865 | 382 | 902 | 2.36x |
| transfer-fee | 100 | yes | 66.5 | 9420 | 23263 | 142 | 350 | 2.47x |
| transfer-fee | 1000 | yes | 666.5 | 24564 | 151484 | 37 | 227 | 6.17x |
| transfer-fee | 10000 | yes | 6666.5 | 236824 | 6564448 | 36 | 985 | 27.72x |

Reading:

- **As shipped (1 to 5 rules), indexing does nothing**: the index is only built
  from 8 indexable rules (`minIndexedRules`), so the two columns are the same
  code and differ only by noise (0.70x to 1.56x on this loaded machine). A
  ratio under 1.0 or over 1.0 in those rows means nothing.
- **Where indexing starts to pay: at about 10 rules the first gain shows, at
  100 rules it is clear, from 1,000 it is large.** For the policies whose
  equalities are indexed (agent-tool-guardrail, company-guardrail,
  feature-rollout, pii-secret-guardrail, transfer-fee): 10 rules 1.0x to 2.4x
  (noisy), 100 rules 2.5x to 7.3x, 1,000 rules 4.2x to 8.2x, 10,000 rules 10.9x
  to 27.7x. With indexing a decision at 10,000 rules costs 0.23 to 1.0 ms and
  a scan 5.8 to 12 ms.
- **Policies whose conditions the index cannot use gain nothing**:
  rbac-document-access, abac-owner-department and rate-limit stay at 0.85x to
  1.45x at every size (noise), except one 2.17x for abac at 1,000 rules that
  its neighbouring sizes do not repeat, and cost 0.5 to 1.5 µs per rule. Their
  conditions use `in` over a list or a role list, an equality between two input
  fields, or a ternary. The index description covers conjunctions of
  comparisons against constants only (`core/index.go`); that these forms are
  the reason was read from the code, not checked with a profile.
- **Against README section 5.10 (above 100 rules, under 3 µs per rule
  evaluated; up to 100 rules, p50 under 0.2 ms):** every policy at every size
  is under 3 µs per rule traced, with or without the index (scan: 0.2 to 1.5
  µs per rule; indexed: 0.03 to 1.3 µs). Up to 100 rules every mean decision
  is under 0.2 ms (largest 71 µs, rbac-document-access scaled to 100). These
  are means on a loaded laptop, so they say the targets are not near the limit
  for these policy shapes, not that the p50 and p99 are met.
- **A finding about the target itself:** the per-rule target is easy to meet by
  tracing a rule without evaluating it. A 10,000-rule indexed decision takes
  35 to 120 ns per rule traced, and a decision of 10,000 rules can still cost
  0.2 to 1 ms, which is over the 0.2 ms that applies up to 100 rules. The per-rule figure does not bound the decision.
- No bug was found: indexed and scanned answers were identical for every
  policy and size.

### What still needs a dedicated Linux runner

The owner closed this as a known limit on 2026-12-22: no such machine is at hand,
and the figures above stand as a comparison, not as sizing.

- All figures above: p50 and p99 of a decision for these policies against
  README 5.10 need percentiles on quiet, dedicated hardware (the examples
  scenario reports a mean today; percentiles per decision would need a
  per-decision timer, which costs more than the smallest decisions).
- Analytics against PostgreSQL on a separate host with its own disk, with
  `shared_buffers` and `work_mem` set as in a deployment, and the 1,000,000
  record seed repeated with the database on the runner (seeding took 12 minutes
  through a Docker VM on this laptop).
- A target for the analytics report, if the owner wants one.

To run it: `DASTUR_BENCH_DATABASE_URL=postgres://... bench/run-round3.sh [folder]`.
It builds `dasturbench`, runs both scenarios with the defaults used here (1,000,000
records, 30 requests per window, 500 ms per examples case) and writes
`analytics.md`, `examples.md` and `machine.txt` to the folder (default
`bench/round3-out`). Without `DASTUR_BENCH_DATABASE_URL` the analytics part runs on
the memory store and says so.

## Interfaces beside HTTP and gRPC (2026-12-22)

Not a sizing result. These figures compare the interfaces of Verdict with
each other on one machine: the cost each adapter adds over the HTTP row of the
same policy size (NFR-15, ADR-016 decision 5). They say nothing about how many
decisions a deployment serves, and they do not change the figures above.

- **Machine:** a Linux container (Docker on Windows) on a laptop, 16 vCPU
  reported, 9.9 GB of memory, shared with the other containers of the machine
  and with the load of the operating system.
- **Date:** 2026-12-22. Go 1.26.12. The command:
  `go run ./bench/cmd/dasturbench -scenario interfaces -rules 10,100,1000 -duration 5s -warmup 1s -hardware "container on a laptop, 16 vCPU"`.
- **Reading the table:** the rows of one policy size run one after another,
  each with one caller, in one shared container. At 1,000 rules every adapter
  reads faster than the HTTP row, which an adapter cannot do, so that row
  carries run-order and container noise of about a millisecond. At 10 and 100
  rules no adapter adds more than about 0.07 ms at the median over HTTP. Read the
  table as the order of magnitude of each interface's cost, not as its exact value.
- **Policies:** every case answers the same rules and the same decision for
  the same transfer. The adapters that send the transfer in their own input
  shape (AuthZEN nests it under `context`, admission under `object`, Envoy gives
  strings) run the same rules over that shape; the Envoy case compares strings,
  so its rules cost a little less than the numeric comparisons of the other cases.
- **Checks:** each reply is checked for the decision (`"outcome":"DENY"`,
  `"decision":false`, `"action":"block"`, `"result":"DENY"`, `"allowed":false`,
  and a non-OK status for the Envoy check). Zero errors in every case.

### Interfaces, one caller

Every row answers the same policy for the same transfer. "vs HTTP" is the difference from the HTTP row of the same policy size: what the interface adds.

| Interface | Rules | p50 | p99 | p99.9 | p50 vs HTTP | p99 vs HTTP | p99.9 vs HTTP | Requests | Errors |
|---|---|---|---|---|---|---|---|---|---|
| http | 10 | 257 µs | 605 µs | 1.29 ms | reference | reference | reference | 18,400 | 0 |
| grpc | 10 | 297 µs | 725 µs | 1.64 ms | +40 µs | +121 µs | +357 µs | 15,833 | 0 |
| http (unix socket) | 10 | 244 µs | 543 µs | 1.19 ms | -13 µs | -62 µs | -100 µs | 19,705 | 0 |
| grpc (unix socket) | 10 | 221 µs | 603 µs | 1.12 ms | -36 µs | -1.5 µs | -171 µs | 21,193 | 0 |
| authzen | 10 | 263 µs | 605 µs | 1.12 ms | +5.6 µs | +0.2 µs | -169 µs | 18,095 | 0 |
| guardrail | 10 | 247 µs | 524 µs | 1.19 ms | -9.6 µs | -80 µs | -93 µs | 19,424 | 0 |
| opa | 10 | 248 µs | 544 µs | 1.13 ms | -8.6 µs | -61 µs | -158 µs | 19,303 | 0 |
| admission | 10 | 277 µs | 677 µs | 1.75 ms | +20 µs | +73 µs | +464 µs | 16,923 | 0 |
| ext_authz | 10 | 311 µs | 834 µs | 2.00 ms | +54 µs | +229 µs | +718 µs | 14,894 | 0 |
| http | 100 | 373 µs | 1.13 ms | 2.35 ms | reference | reference | reference | 11,733 | 0 |
| grpc | 100 | 436 µs | 1.28 ms | 2.28 ms | +63 µs | +152 µs | -63 µs | 10,320 | 0 |
| http (unix socket) | 100 | 359 µs | 1.06 ms | 2.12 ms | -14 µs | -72 µs | -227 µs | 12,349 | 0 |
| grpc (unix socket) | 100 | 385 µs | 1.40 ms | 4.72 ms | +12 µs | +270 µs | +2.38 ms | 11,013 | 0 |
| authzen | 100 | 348 µs | 1.32 ms | 3.62 ms | -25 µs | +189 µs | +1.27 ms | 12,023 | 0 |
| guardrail | 100 | 323 µs | 918 µs | 1.69 ms | -50 µs | -214 µs | -656 µs | 13,895 | 0 |
| opa | 100 | 323 µs | 943 µs | 1.68 ms | -50 µs | -189 µs | -663 µs | 14,019 | 0 |
| admission | 100 | 332 µs | 951 µs | 1.83 ms | -41 µs | -181 µs | -520 µs | 13,494 | 0 |
| ext_authz | 100 | 395 µs | 1.26 ms | 2.68 ms | +22 µs | +128 µs | +334 µs | 10,942 | 0 |
| http | 1,000 | 2.32 ms | 4.97 ms | 11.43 ms | reference | reference | reference | 2,060 | 0 |
| grpc | 1,000 | 2.59 ms | 5.43 ms | 12.25 ms | +273 µs | +463 µs | +819 µs | 1,807 | 0 |
| http (unix socket) | 1,000 | 2.27 ms | 4.64 ms | 9.14 ms | -45 µs | -327 µs | -2.29 ms | 2,132 | 0 |
| grpc (unix socket) | 1,000 | 2.45 ms | 4.90 ms | 13.63 ms | +126 µs | -69 µs | +2.20 ms | 1,967 | 0 |
| authzen | 1,000 | 1.71 ms | 3.93 ms | 5.98 ms | -605 µs | -1.04 ms | -5.45 ms | 2,731 | 0 |
| guardrail | 1,000 | 1.85 ms | 4.12 ms | 6.76 ms | -470 µs | -855 µs | -4.67 ms | 2,631 | 0 |
| opa | 1,000 | 1.45 ms | 4.30 ms | 9.23 ms | -873 µs | -667 µs | -2.20 ms | 3,108 | 0 |
| admission | 1,000 | 1.54 ms | 4.37 ms | 7.44 ms | -778 µs | -601 µs | -3.99 ms | 2,823 | 0 |
| ext_authz | 1,000 | 1.41 ms | 3.84 ms | 5.39 ms | -914 µs | -1.13 ms | -6.04 ms | 3,150 | 0 |
