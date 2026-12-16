# ADR-037: Client SDKs are thin HTTP clients, held to one rule by a shared harness

- Status: Accepted (written 2026-12-11 under FEAT-008.2; decided by the owner on 2026-12-13; accepted when TASK-020 landed; the Java group and package are renamed `dev.dastur` by ADR-045 on 2026-12-16)
- Date: 2026-12-11
- Decision ID: D33
- Related: ADR-003, ADR-012, ADR-016, ADR-018, ADR-035, FR-4.1, FR-6.6, NFR-1
- Settled by: FEAT-008.2 (Go, Python), FEAT-008.3 (TypeScript, Java)

## Context

FR-6.6 asks for SDKs for common languages. Callers reach Verdict over HTTP today by writing the request themselves. The mistake that matters in such code is quiet: a timeout, a 401 or an HTML error page that is read as "no objection", so the thing that was asked about happens.

Forces:

- Four languages, one behaviour. A difference between SDKs is a difference in what is allowed.
- A caller's dependency tree is the caller's risk. An SDK that brings an HTTP stack with it is harder to adopt and to audit.
- The decision contract is small and versioned (ADR-003, ADR-012); the SDK must not grow a second opinion about it.

## Options considered

1. **Generate clients from the OpenAPI document.** Little to write, but generated clients differ per generator in exactly the place that matters (what a non-2xx answer becomes), bring dependencies, and expose the wire format as the API.
2. **An evaluating SDK per language** (the engine ported or compiled to each). Removes the network call, but makes four engines to keep conformant, and moves bundle verification into every language. The in-process library is Go only (ADR-035).
3. **Hand-written thin clients, tested by one harness against a real runtime.** Chosen.

## Decision

- An SDK is a client of Verdict's HTTP decision interface: a decide call, a batch call, and types for the request, the decision and the error. It evaluates nothing and holds no bundle.
- **Only a decision is a decision.** A call returns a decision the runtime made, or an error in the language's own way, never both. Transport failures, timeouts, non-2xx answers, and 2xx answers without the shape of a decision are errors. There is no default outcome and no option to add one.
- Errors carry the runtime's code (ADR-012) and the HTTP status. Two codes are added on the client side: `TRANSPORT` (no answer) and `BAD_RESPONSE` (an answer that is neither a decision nor an error of the runtime).
- No retries and no caching inside an SDK. Redirects are not followed, so a key is not sent to another host. An answer is read up to 16 MiB. The default deadline is 2 seconds.
- A helper compares the outcome so that a non-fired decision is never equal to anything, and typing differences of the language (Python's `True == 1`) do not leak in. Where a language lets a value be used as a condition and lets a type refuse that (Python), a decision refuses. Where the language has checked exceptions (Java), the error is one.
- Each SDK uses only its language's standard library at run time. For Java, which has no JSON in its standard library, the SDK carries a small strict JSON reader and writer; it is covered by the vectors and by its own tests.
- One harness (`sdk/harness_test.go`) starts a Verdict and runs the policy conformance vectors through every SDK by way of a driver program per SDK, over JSON lines on standard input and output. A driver may call a request not expressible in its types; the harness bounds how many.
- The Go SDK is a module of its own (`sdk/go`), so that importing it does not bring the dependencies of the product.
- SDK directories carry their version; publishing to registries is not part of this decision.

## Consequences

- A caller cannot get an allow out of a failure without writing that code themselves.
- Four hand-written clients must be kept in step when the decision contract changes. The harness is what notices; a new field in the trace does not break them, because the trace is handed on whole.
- No connection reuse guarantees are made; the Python SDK opens a connection per call. Callers with high rates use the batch call or the embedded library.
- A caller who wants retries writes them, and so decides whether a repeated decision is safe for them.
- gRPC callers generate a client from `spec/decision.proto`; there is no SDK for it.

## Open points for the owner

- Whether and where to publish (Go module path as is; PyPI, npm and Maven Central names are not reserved). The Java package and Maven group were `io.github.bassemzohdy` (the repository's address), easy to change before a first release and hard after; the owner chose names under his own domain (see the decisions below).
- Whether the SDKs should be versioned with the product or by themselves (settled below).
- Whether an asyncio client for Python is wanted.

## Owner's decisions (2026-12-13)

The owner settled the open points on 2026-12-13. The record was accepted when TASK-020 built what changed.

- Names follow the owner's domain, not the repository's address: the Java package and Maven group are `dev.bassem.policymanager`, renamed by TASK-020. Nothing is published.
- The SDKs are versioned with the product: the `VERSION` file at the repository root holds the version, and `sdk/versions.sh` (run by `sdk/check.sh`) fails when the Python, TypeScript or Java SDK declares another one. To bump, edit `VERSION` and the declarations together (`package.json`, `pyproject.toml`, `policy_manager/__init__.py`, `pom.xml`). The Go SDK has no declaration, because a Go module is versioned by its tags.
- An asyncio client for Python: not now.
