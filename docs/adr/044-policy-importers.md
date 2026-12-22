# ADR-044: Policy importers from Rego, Cedar, XACML and DMN decision tables

- Status: Accepted (decided by the owner on 2026-12-22, with one change of the text)
- Date: 2026-12-15
- Decision ID: D40
- Related: ADR-003, ADR-010, ADR-011, ADR-015, ADR-017, ADR-023, ADR-025, ADR-028, ADR-030, ADR-031, ADR-034, FR-1.8, FR-6.2
- Settled by: FEAT-013

## Context

Teams that move to Policy Manager usually already have policies: Rego modules for OPA, Cedar policy sets for application authorization, XACML policies in an older access system, and DMN decision tables in a Camunda or similar process stack. Writing all of that again by hand is the largest cost of adoption, and it is also where errors creep in, because each source language has its own combining rules.

The four sources are not the same kind of thing, and the model has to say which part of each one it can hold:

- **Rule sets with combinators** (Policy Manager, ADR-010 and the schema's combinators `deny-overrides`, `first-match`, `permit-overrides`, `priority`, `sum`, `max`). Cedar's policy set, XACML's rule and policy combining algorithms and Rego's rules with `else` chains all have a counterpart here.
- **Decision tables** (FR-1.8, hit policies `unique`, `first`, `priority`, `collect`). A DMN decision table has one.
- **Evaluator leaves** (ADR-030, reached over HTTP under ADR-031). A leaf is how a policy asks an external engine. OPA and a DMN decision service are already reachable this way, and Policy Manager does not have to translate them to keep them working.

What each source loses when it is mapped to our model:

- **Rego** is a general-purpose language: functions, comprehensions, partial rules, `data` documents, built-ins such as regular expressions and `http.send`. Rego's complete rules that give two different values for one input are an error, which no combinator of ours reproduces. Boolean rules with literal comparisons translate directly. Everything else does not.
- **Cedar** decides for a principal, an action and a resource, with forbid overriding permit and a default deny. Its entity hierarchy (the `in` operator) needs entity data that a policy file does not carry. Cedar also skips a policy whose condition fails and still answers, so a failing `forbid` yields Allow. ADR-017 records that this fail-open must not be copied into Verdict: an adapter turns Cedar's errors into INDETERMINATE (ADR-011).
- **XACML 3.0** has policy sets, targets, attribute categories, multi-valued attribute bags, XPath, obligations, advice and three kinds of Indeterminate. Its `only-one-applicable` algorithm has no counterpart. Obligations map to ours; advice does not have a field of its own.
- **DMN decision tables** use FEEL for their cells. FEEL has ranges, lists, date-time and duration types, and null rules that differ from CEL (ADR-009). The decision requirements graph (DRG) connects decisions through information requirements, which map to policy references (ADR-028) and not to anything inside one table. The hit policy `collect` with an aggregator (sum, min, max, count) is not the plain `collect` we have.

ADR-017 kept Cedar out of the runtime: no Cedar evaluator is planned, and if one is added it is an evaluator leaf for authorization-shaped policies (decision 3). A Cedar user who wants to move therefore has no path to run the same policy unless it is rewritten. That is the strongest argument for an importer; it is weaker for Rego and DMN, which already run as leaves.

Forces:

- A migrated policy must not decide differently from the source without anyone being told. A silent partial translation is worse than no translation, because it looks finished.
- Imports are untrusted input. docs/import-export.md already says an import creates drafts only, runs the same validation, namespace rules, saved tests and review as a draft typed in the editor, and never publishes.
- The importer lives in Studio. It does not change the runtime, the bundle or the decision contract (ADR-003, ADR-012), so it can be built and removed without touching the decision path.
- Equivalence cannot be checked by reading a translation. It can only be checked by running the source engine and the translated policy on the same inputs.

## Options considered

**1. No importer.** Keep the source engines where they are. Rego and DMN stay reachable as evaluator leaves over HTTP (ADR-031), with their leaf `timeout` and circuit breaker in the policy (ADR-030). Cedar users rewrite their policies by hand. Cost: nothing to build. The cost falls on the migrating team: rewriting Cedar and any Rego that is not kept as a leaf, with no help from the tool, and no check that the rewrite agrees with the source.

**2. A one-way, best-effort importer for a documented subset.** The importer reads one source file, checks it against a written subset of the source language, and produces drafts. It never publishes. A construct that the subset does not cover is reported, and a construct that changes a decision in a way we cannot state is refused. Each source has its own subset in the documentation, its own test corpus, and a differential test against the source engine. Cost: a parser per language with a pinned grammar version, a subset checker, a translator, a catalogue of warnings, and the differential tests, which need the source engines in CI. The work is continuing: each new language version or new construct in the subset is a change with its own tests.

**3. A full translator.** The importer aims to give the same decisions as the source for everything the source language can express. Cost: Rego alone is a large language whose semantics are defined by an evaluator with partial evaluation; a complete translation would have to implement a large part of it, or bring it into the runtime, which ADR-031 rules out. Cedar would need its entity model and schema; XACML its attribute categories and bags. CEL is not Turing complete (ADR-009), so some Rego built-ins and recursion have no translation at all, and the translator would have to refuse them anyway. Maintenance follows every upstream release. The result would still be a claim of equivalence that tests cannot fully support.

## Decision

Recommended: **option 2**, with a subset that is written down before any code is written, and with the scope below.

**What an import does.** A source file is translated to a draft. A draft is validated as any draft is (import-export.md), gets the namespace of the caller, and is subject to the review of ADR-025 before it can be published. The importer never publishes, never promotes and never writes to a runtime. The import is all or nothing per policy: a policy with any construct outside the subset is not imported; the report says which construct and where in the file.

**Warnings and refusals.** Two kinds of finding are kept apart.
- A **warning** is a difference the draft keeps and states. Examples: Cedar's skip-on-error becomes INDETERMINATE; annotations and comments are dropped; XACML advice is dropped; a Rego rule set's conflict error becomes the set's stated combinator. A draft with warnings is still imported, and the warnings are shown in the import report and in the review.
- A **refusal** is a construct the subset does not cover, or one whose effect on decisions cannot be stated. Examples: Rego functions and comprehensions, Cedar `in` on an entity hierarchy without entity data, XACML `only-one-applicable`, DMN `ANY` with outputs that differ, FEEL functions. A refusal fails that policy's import.

A translated draft is never described as equivalent. The import report and the draft say that equivalence was not checked and that the policy should be run in shadow mode (ADR-023) beside the source system before it is enforced.

**The first slice.** The first release supports:
- **DMN decision tables** with the hit policies `unique`, `first`, `priority` and plain `collect`, and FEEL cells limited to comparisons, literal lists, ranges, `not` and `-`. A decision requirement that refers to another decision becomes a policy reference, and the referenced policy must be published first (import-export.md).
- **Cedar permit and forbid policies** with scopes on principal, action and resource, and `when` and `unless` conditions that use comparisons and attribute access. The combinator is `deny-overrides`, the default outcome is DENY, and Cedar's error handling is a stated warning that the draft replaces with INDETERMINATE. Entity data is not imported; an attribute path has to be given to the importer by the owner in a mapping file.
- **Rego rules** whose bodies are boolean expressions over `input` with literal comparisons, and `default` rules. Rule sets whose complete rules give more than one value for one input are refused unless they use `else` (which maps to `first-match`).

**Not in the first release.** XACML. Its subset would have to cover targets, algorithms and obligations together, and no user has asked for it. It stays on the list and is taken up when a team needs it. Rego functions, comprehensions, partial rules and `data` documents are refused. Rego or DMN that is too complex stays as an evaluator leaf (ADR-031); the importer does not invent a leaf, because it cannot know the leaf's address or its required `timeout` (ADR-030).

**Import rules (docs/import-export.md, untrusted input).**
- The file is untrusted. The importer parses it with a size limit (`studio.limits.maxPolicyBytes`), a depth limit and a time limit. It never runs Rego, runs no `http.send`, loads no modules and calls no network address.
- The result is a draft, validated as any draft. Namespace constraints apply; an import into a namespace the caller may not write is refused as it is today.
- An import writes the audit entry `policy.import` (already in the export document), with the source language and the subset version as extra fields.
- Source test cases are not translated in the first slice. The owner writes test cases for the draft; the source's own tests are kept as a file for reference.

**Versioning.** The subset of each language is written in `spec/` with a version. A change to a subset is a new version of the importer, and each imported draft records the subset version it was made with.

## Consequences

- Teams with Cedar get a path to Policy Manager without a runtime for Cedar. Teams with Rego or DMN keep their engines through leaves, and can move a simple table or rule to native form when that helps.
- The importer is Studio-side. The runtime, the bundle format and the decision output do not change, and ADR-017 and ADR-031 stay as they are.
- The import report gains a list of warnings per policy. That is an addition to the report in `spec/studio-api.openapi.yaml`, not a change to what an import stores.
- A translated policy can be wrong in a way the importer did not catch. The protection is the review (ADR-025), the saved tests the owner writes, and shadow mode (ADR-023). The importer's own tests compare its translation with the source engine on a corpus; that comparison is the evidence for each subset, and it is run in CI for each language.
- The subsets are a maintained contract. Each one needs its source engine available in CI for the differential tests, which is a build cost to be kept.
- Refusing a construct is the normal outcome for complex Rego and XACML. A team that expects a full migration will be disappointed, and the documentation has to say so before the first import.

## Alternatives considered

- **Option 1 only.** Cheapest and honest about what can be migrated. It leaves Cedar users without a path and leaves every migration to hand work. Kept as the fallback if the owner does not want a Studio component to maintain.
- **Full translator (option 3).** Rejected. It implies an equivalence that cannot be tested in full, needs most of Rego's semantics, and would drift with each upstream release.
- **Import Rego and DMN into the runtime as evaluators.** Rejected by ADR-031: an embedded engine is a large dependency and a second authoring system inside Verdict.
- **Partial imports.** A policy with a refused construct imported with that construct left out. Rejected: a missing rule changes decisions silently, and a draft that looks complete is what the warnings are meant to prevent.
- **Imports that publish when clean.** Rejected by docs/import-export.md, which says an import never publishes.

## Open points for the owner

1. Whether an importer is wanted now. If no team is waiting to migrate, option 1 stays and this record is accepted as "no importer", with the subset text kept for later.
2. Which sources are in the first slice. This draft proposes DMN tables and Cedar permit and forbid policies, with Rego rules limited to boolean rules; XACML is left out.
3. Whether warnings block publication, or only appear in the review. This draft says they do not block and are shown in the review (ADR-025).
4. Whether the importer's warnings are added to the API report (`spec/studio-api.openapi.yaml`) or only to the CLI output of `pm import`.
5. How Cedar entity attributes and XACML attribute designators are given to the importer: a mapping file written by the owner, as proposed here, or a convention based on the input paths of the policy.
6. Whether DMN test cases (the TCK format) are translated to saved test cases of the draft. This draft leaves that out of the first slice.
7. The decision ID D40 is not yet in the decision table of README.md, and FEAT-013 is not yet in TODO.md. Both are to be added when the owner accepts or rejects this record.

## Owner's decisions (2026-12-15)

The owner accepted the record on 2026-12-22, with the notes below on what was built, and with one change: the DMN importer is checked against the Operaton engine, not with the DMN Technology Compatibility Kit (TCK), which was not run.

- **Importer wanted now (point 1):** yes, option 2, a one-way importer for a written subset that creates drafts and never publishes. The first slice is DMN decision tables and Cedar permit and forbid policies; Rego is limited to simple boolean rules; XACML is not in the first release.
- **Warnings (point 3):** shown in review next to the diff, they do not block a publish; the saved tests, validation and review still gate it.
- **Not asked, so the draft stands:** the warnings appear in `pm import` output and in the API report (point 4); entity and attribute mapping uses an owner-written mapping file (point 5); DMN TCK cases are not translated to saved tests in the first slice, and the importer's semantics are checked against the Operaton engine (point 6).

## Built on 2026-12-20 (FEAT-018)

The first slice is built for DMN and Cedar, and it differs from the text above in these points, which the owner accepted with the record:

- **Rego was not built then.** The owner's decisions put simple boolean Rego rules in the first slice; the backlog task covered DMN and Cedar only. It was built on 2026-12-22, see below.
- **A DMN decision that reads another decision is refused**, not turned into a policy reference. A decision table cannot hold a reference (`spec/policy.md`), so `dmn/1` refuses it with `REQUIRED_DECISION`.
- **`PRIORITY` is translated but not confirmed.** Operaton, the engine of the differential test, does not support it. The draft carries the warning `PRIORITY_COMPUTED`. The owner decided on 2026-12-22 to keep it so, and to keep refusing `defaultOutputEntry`, which Operaton ignores.
- **The engine corrected the DMN subset** in four places, listed in `spec/import-dmn.md`: an empty cell, the `= 7` form, `not()` with a missing input, and an untyped null.
- **The subset version is in the audit entry, not in the draft.** The policy schema has no member for a note, and it was not changed. `GET /v1/policies/{id}/import` reads the entry back for the review.
- **Cedar is compared with cedar-go**, the Cedar engine in Go, in a module of its own, not with the Rust command line. The main module does not depend on it.
- **`action in [...]` is refused** for Cedar, because the file does not show the action hierarchy.
- The warnings are in the API report, in the output of `dastur import`, and in the UI, on the Import page and next to the review, as points 3 and 4 decide.

## Rego built on 2026-12-22 (FEAT-026)

The subset is `rego/1` ([spec/import-rego.md](../../spec/import-rego.md)). With it the owner's first slice is complete.

- **One module is one file, and each rule name is one draft.** A rule outside the subset is refused alone; the other rules of the module are kept, as for a DMN decision.
- **`else` and `default` are kept.** The draft is a `first-match` rule set. Several definitions of one name must give the same value, otherwise the name is refused, because Rego reports such a conflict as an error when it evaluates.
- **A missing input is not an error in Rego**, so each condition first checks that its path exists. The draft then decides as Rego does for `not` on a missing value.
- **One difference is kept and stated.** Rego orders values of different types (a string is greater than a number). The draft answers INDETERMINATE there and carries the warning `TYPE_ORDER_NOT_KEPT`.
- **It is compared with Open Policy Agent 1.23.2**: on a grid of inputs for a corpus of modules, and with a second test that no draft is made from a file OPA rejects. The review of the first version found that a line break before `[` was read as part of the reference, which changed the answer; the second test and the layout rules in the spec come from that.
