# ADR-014: Component names

- Status: Accepted (the `policy-manager-` artifact prefix is superseded by ADR-045 on 2026-12-16: published artifacts use `dastur-`; the short component names stay)
- Date: 2026-12-09
- Decision ID: D10
- Related: ADR-002
- Settled by: TASK-001.8

## Context

The README uses working names: **Studio** (control plane), **Verdict** (decision runtime), **Core** (shared evaluation library) and **Registry** (storage). Names appear in package names, container images, API paths and documentation, so they are cheap to change now and expensive later.

## Options

| Option | Notes |
|---|---|
| Keep Studio, Verdict, Core, Registry | Short and easy to say. These are common words, so they may collide with existing products and packages. |
| Descriptive names (policy-studio, policy-runtime, policy-core) | Clear and unlikely to collide, a little longer. |
| Prefixed artifact names (`policy-manager-studio`, `policy-manager-verdict`) with the short names kept in prose | Avoids collisions in packages and images while keeping the short names in documentation. |

## Decision

**Option 3: short names in prose, `policy-manager-` prefixed artifact names.** Keep Studio, Verdict, Core and Registry as the names used in documentation and conversation. Prefix every published artifact (images, packages, binaries, Helm charts) with `policy-manager-`, so no artifact name depends on the short words being unique. A final brand, if one is wanted, can be chosen later without touching the architecture.

Before publishing any image or package, check that the chosen artifact names are free under the final publishing namespace.

## Consequences

- Artifact names are longer than the names used in prose.
- The README and ADRs keep using the short names.

## Confirmation (2026-12-09)

- Keep the short names for documentation, with prefixed artifact names: accepted (TASK-001.8).
- Artifact names verified free on 2026-12-09 for `policy-manager-studio`, `policy-manager-verdict`, `policy-manager-core` and `policy-manager-registry`: no package by those names on the npm registry (404 for each), no exact-name repository on Docker Hub under the `bassemzohdy` or `policy-manager` namespaces (404 for each), and no GitHub user, organisation or `bassemZohdy` repository with those names (404 for each). This is a registry-availability check, not a trademark clearance.
- The check is repeated under the final publishing namespace before the first publish, as the Decision requires.

## Re-check (2026-12-15)

Every name in this ADR's scope was re-checked on 2026-12-15. Read-only lookups only (no publish, login or registration). Names come from ADR-014, `sdk/typescript/package.json`, `sdk/python/pyproject.toml`, `sdk/java/pom.xml`, `go.mod` and `sdk/go/go.mod`. The Dockerfiles (`studio-api`, `verdict`, `operator`, `mirror`, `deploy/demo`) set no image name, so the Docker Hub names below are derived from the component names.

| Registry | Name | Result | HTTP status |
|---|---|---|---|
| npm | `policy-manager` (TypeScript SDK, `sdk/typescript/package.json`) | **taken**: an unrelated third-party React JSON viewer, last version 1.0.2 | 200 |
| npm | `policy-manager-studio` | free | 404 |
| npm | `policy-manager-verdict` | free | 404 |
| npm | `policy-manager-core` | free | 404 |
| npm | `policy-manager-registry` | free | 404 |
| PyPI | `policy-manager` (Python SDK, `sdk/python/pyproject.toml`) | free | 404 |
| PyPI | `policy-manager-studio` | free | 404 |
| PyPI | `policy-manager-verdict` | free | 404 |
| PyPI | `policy-manager-core` | free | 404 |
| PyPI | `policy-manager-registry` | free | 404 |
| Maven Central | group `dev.bassem.policymanager`, artifact `policy-manager` | free in the search index (0 artifacts in the group) | 200 (search) |
| Go module | `github.com/bassemZohdy/policy-manager` (`go.mod`) | owned by this project, not a conflict; the module proxy answers, with no tagged versions listed | 200 (proxy); 404 on pkg.go.dev (not indexed yet) |
| Go module | `github.com/bassemZohdy/policy-manager/sdk/go` | owned by this project, not a conflict | 200 (proxy) |
| Docker Hub | `bassemzohdy/policy-manager-studio` | free | 404 |
| Docker Hub | `bassemzohdy/policy-manager-verdict` | free | 404 |
| Docker Hub | `bassemzohdy/policy-manager-core` | free | 404 |
| Docker Hub | `bassemzohdy/policy-manager-registry` | free | 404 |
| Docker Hub | `bassemzohdy/policy-manager-operator` (derived) | free | 404 |
| Docker Hub | `bassemzohdy/policy-manager-mirror` (derived) | free | 404 |
| Docker Hub | `bassemzohdy/policy-manager-demo` (derived) | free | 404 |
| Docker Hub | namespace `policy-manager` | exists with 0 repositories, so the exact names are free | 200 |
| GHCR | all names above | **unclear**: not checked, because the registry API needs authentication for anonymous lookups | not checked |
| Domain | `bassem.dev` (basis of the Maven group) | **unclear**: not checked, it is the owner's domain | not checked |

Names that are not free, and what the owner must decide:

1. **npm `policy-manager`** is taken by an unrelated package. The TypeScript SDK cannot publish under that name as it stands. Decide whether to use a scoped name (for example `@<owner-scope>/policy-manager`) or a different unscoped name such as `policy-manager-sdk`, then update `sdk/typescript/package.json` and the SDK README. Nothing was renamed in this check.
2. **GHCR** was not checked. Run the check under the final publishing namespace before the first publish.
3. **Maven group `dev.bassem.policymanager`** is free in the index, but Maven Central requires proof of ownership of `bassem.dev` before a group can be claimed. The owner must confirm that the domain is controlled before the first publish.

The four prefixed names remain free on npm, PyPI and Docker Hub. The check is repeated under the final publishing namespace before the first publish, as the Decision requires. This is a registry-availability check, not a trademark clearance.
