# Benchmarks and spikes

| Path | What it is |
| --- | --- |
| [`BASELINE.md`](BASELINE.md) | The measured Phase 1 baseline against the targets of README section 5.10 |
| `bench.go`, `analytics.go`, `examples.go`, `cmd/dasturbench` | The benchmark harness that produced it |
| [`run-round3.sh`](run-round3.sh) | Round 3 on a dedicated runner: analytics over 1,000,000 decision records and rule indexing with the example policies |
| [`language-spike.md`](language-spike.md), `spike/` | The condition-language comparison behind ADR-009 |
| [`cedar-spike.md`](cedar-spike.md), `cedar-spike/` | The cedar-go maturity and conformance spike behind ADR-017 |

## Running the benchmark

From the repository root:

```bash
go run ./bench/cmd/dasturbench -duration 10s -hardware "name the machine here" > tables.md
```

It prints the three result tables as Markdown and exits with status 1 when a
target is missed, listing the misses. A full run with the defaults takes about
five minutes.

| Option | Default | Meaning |
| --- | --- | --- |
| `-rules` | `10,100,1000` | Rules per policy |
| `-duration` | `10s` | Measured time per case |
| `-warmup` | `2s` | Warm-up before each case |
| `-callers` | `32` | Concurrent callers in the load runs |
| `-reload` | `500ms` | How often the bundle is replaced during the load runs |
| `-profiles` | off | Folder for CPU profiles of cases that miss a p99 target |

What it measures, each reported separately (NFR-14, NFR-15):

1. **In-process**, one goroutine: request decoding, input validation and
   conversion, the whole decision, and response encoding, for every
   registered engine. The policy is the worst case for its size: only the
   last rule matches, so every rule is evaluated and traced.
2. **Each interface with one caller** (HTTP, gRPC). Subtracting the in-process
   decision gives the latency the interface adds.
3. **Each interface under load**, while the bundle is replaced twice a second:
   throughput, tail latency, and whether any request failed during a reload.

Percentiles come from every recorded sample, never from averages.

When a target is missed, profile before drawing a conclusion (ADR-017): run
with `-profiles <folder>` and read the result with
`go tool pprof -top <file>`. Record the outcome in `BASELINE.md`.

CI runs the harness for a fraction of a second per case to keep it working.
Those numbers mean nothing; only a run on named hardware goes in
`BASELINE.md`.

## More scenarios

`-scenario` chooses what runs; the default, `load`, is everything above.

| Scenario | What it does |
| --- | --- |
| `analytics` | Seeds `-records` decision records (default 1,000,000) into the PostgreSQL store when `DASTUR_BENCH_DATABASE_URL` is set, else the memory store (which keeps 100,000 at most), and times `GET /v1/policies/{id}/analytics` over several windows and the 50,000-record read cap, `-reps` times each. Reports p50, p99, and the rows read. |
| `interfaces` | Every adapter of Verdict beside HTTP and gRPC (NFR-15, ADR-016 decision 5): HTTP and gRPC over a Unix domain socket, AuthZEN, the guardrail webhook, the OPA-compatible endpoint, the Kubernetes admission webhook and Envoy `ext_authz`. Each case answers the same rules with the same decision, with one caller, and each row reports what its interface adds against the HTTP row of the same policy size. Every reply is checked for the decision. Uses `-rules`, `-duration` and `-warmup`. |
| `examples` | Loads every policy of `-examples-dir` with its test inputs, decides with and without the rule index, and reports ns per decision and per rule traced. Scales each policy that can be scaled to `-examples-rules` rules by cloning rules with distinct ids and constants. Exits 1 if indexed and scanned answers differ. |

The `interfaces` scenario is the adapters' cost over HTTP. Each adapter reads
the transfer in its own input shape (AuthZEN nests it under `context`, admission
under `object`, Envoy gives the transfer as strings), so its policy has the same
rules over that shape; the Envoy case compares strings, which costs a little less
than the numbers of the others. Differences under about a millisecond are noise
on a shared machine: measure with `-duration 5s` or more, and read the numbers of
`BASELINE.md` for a laptop run, which are for comparison and not for sizing.

```bash
go run ./bench/cmd/dasturbench -scenario interfaces -rules 10,100,1000 -duration 5s -warmup 1s -hardware "name the machine here" > interfaces.md
```

`run-round3.sh` runs both with the defaults and writes the tables to a folder.
The numbers of a run on a laptop are in `BASELINE.md`, round 3.
