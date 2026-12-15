# ADR-045: Project name

- Status: Proposed
- Date: 2026-12-15
- Decision ID: D41
- Related: ADR-014, ADR-033, ADR-035, ADR-039
- Settled by: FEAT-019

## Context

The owner is revisiting the name "Policy Manager" from scratch before anything is published. This record prepares that decision. It decides nothing and renames nothing. Every figure below was measured on 2026-12-15 on the commit this record is part of.

### What the name must do

- One name for the product. Studio (control plane) and Verdict (decision runtime) stay the component names in prose (ADR-014).
- A short CLI name. It is `pm` today (`cli/cmd/pm/main.go`).
- Artifact names that are free and consistent: Go module, PyPI, npm, Maven group, container images, CRD group, domain.
- Easy to say and spell, not generic, no trademark collision that is visible from a registry search. This is not a trademark clearance.

### What depends on the current name

Counts are lines (files) from `git grep -I -E`, excluding this record.

| Pattern | Total | Main areas |
|---|---|---|
| `policy-manager` | 511 (200 files) | Go module path and imports, `studio-api` 72, `core` 69, `verdict` 63, `e2e` 42, `cli` 33, `spec` 27, `deploy` 26, `docs/adr` 25, `operator` 21, `bench` 20 |
| `github.com/bassemZohdy/policy-manager` (the Go import path; most `policy-manager` and `bassemZohdy` hits are this string) | 376 (160 files) | every Go package: `core`, `studio-api`, `verdict`, `e2e`, `cli`, `operator`, `spec` tests, `bench`, `embedded`, `mirror`, `sdk/go` |
| `bassemZohdy` | 377 (160 files) | almost entirely the same import path; it changes with the module path, and also if the GitHub owner changes |
| `PM_` env prefix | 759 (112 files), 212 distinct variables | `docs/configuration.md` 167, `verdict` 110, `deploy` 106, `e2e` 81, `studio-api` 80, `config` 64, `operator` 33, `mirror` 17, `bench` 16 |
| `policymanager` (CRD group, Java and Go SDK package, API versions) | 107 (36 files) | `spec` 42, `sdk/go` 25, `sdk/java` 13, `deploy` 9, `operator` 3, `docs` 8 |
| `dev.bassem` (Java package and Maven group) | 21 (17 files) | `sdk/java` 13 (11 files, one directory level per package part), `docs`, `sdk/check.sh` |
| `bassem.dev` (CRD group `policymanager.bassem.dev`, Maven group basis) | 25 (14 files) | `deploy/kubernetes` (`crd.yaml`, `operator.yaml`, `example-policy.yaml`, `operator-patch-policy.yaml`, `ci/test.sh`), `operator/kube.go`, `operator/names_test.go`, `docs/kubernetes.md`, `docs/ecosystem.md`, `docs/releasing.md` |
| "Policy Manager" in prose | 51 (41 files) | `studio-ui` 12 (page titles), ADRs 7, SDK READMEs and manifests, `spec`, `deploy`, `docs/diagrams` (2 SVG), `README.md` |
| `pm` binary | 1 directory | `cli/cmd/pm/`; the name is also in `docs`, `deploy/demo` and `e2e` scripts |

Published names that carry the name today: `go.mod` and `sdk/go/go.mod`, `sdk/typescript/package.json` (`policy-manager`), `sdk/python/pyproject.toml` (`policy-manager`), `sdk/java/pom.xml` (group `dev.bassem.policymanager`), the images `policy-manager-<component>` (ADR-014), the CRD group `policymanager.bassem.dev` (ADR-039) and the GitHub repository `bassemZohdy/policy-manager` (the CI link in `README.md`).

### What a rename costs per area

| Area | Cost now (nothing is published) | Cost after the first publish |
|---|---|---|
| Go module path | Mechanical: one `go.mod` line plus about 376 import lines, then `go build ./...`. | Breaking for every importer; a Go module cannot be un-published from the proxy. |
| Env prefix `PM_` | Mechanical but wide: 212 variables in code, config, deploy files, docs and e2e tests. Needs a decision whether the prefix follows the name or stays `PM_`. | Breaking for every operator; needs a deprecation period reading both prefixes. |
| CRD group | Low: 5 manifests, `operator/kube.go` and its test, docs. | High: renaming a CRD group is a new API; stored objects must be migrated. |
| Java package and Maven group | Low: 11 files moved and renamed; the group also needs a domain the owner controls. | High: a Maven coordinate cannot be changed. |
| PyPI, npm | Trivial: two manifests and READMEs (FEAT-014.5 is already waiting on this). | A new package name, and the old one must be kept or deprecated. |
| Container images, Helm values | Low: Dockerfiles set no image name; names are in `deploy/`, the release workflow and docs. | New image names; the old tags stay pullable. |
| CLI binary | Low: one directory and its mentions in docs and scripts. Needs a choice, since `pm` is short but also the common abbreviation of several package managers and project tools. | Users' scripts break unless the old name stays as an alias for a time. |
| Docs, UI titles, diagrams | Prose and 2 SVGs by hand review. ADRs are not rewritten: accepted records keep the old name and a note links here. | Same. |
| GitHub repository | A repository rename redirects old URLs; the CI link in `README.md` needs an update. | Same. |

The cheapest moment for any rename is now. After the first publish the Go module path, the Maven coordinates and the CRD group are effectively permanent.

## Options

| Option | Notes |
|---|---|
| A. Keep "Policy Manager" | No work and no rename risk. See the section on this option below. |
| B. Rename to a coined name (the candidates below) | One-time cost, listed above, paid while nothing is published. Gives a name that can be owned on every registry. |
| C. Keep the name and change only the owner-specific parts (domain, module path, Maven group) | Removes the dependence on `bassem.dev` and `bassemZohdy` without changing the product name. Keeps the descriptive but generic name. |

### Keep "Policy Manager": cost and risk

- Cost: zero rename work. The npm name `policy-manager` is taken (an unrelated React JSON viewer, ADR-014 re-check, HTTP 200), so the TypeScript SDK needs a scoped name (`@<scope>/policy-manager`) or a different name such as `policy-manager-sdk`. That is one manifest and one README change (FEAT-014.5). PyPI `policy-manager` was free on 2026-12-15 (404). The four prefixed artifact names are free (ADR-014).
- Risk: the name is generic, so search results, mentions and a future domain are crowded; "policy manager" is a descriptive term used by many products (a trademark on a purely descriptive name is weak and hard to defend, and the name gives no protection against confusion). The name says what the thing does, but not what it is: the product decides, it does not manage. It is long for a CLI (`pm` is a short name that other tools also use). The Go module path, the CRD group and the Maven group are tied to the owner's handle and domain, not to the product.
- Not verified: no search of existing commercial products called "Policy Manager" was done beyond registry lookups.

## Candidates

Nine coined names, chosen to be short, pronounceable and not an existing well-known product. Real dictionary words that I tried first (polity, precept, tenet, gavel, ordinal, praetor, charta, tessera, canonic, mandato, provision, dictio) were rejected because npm, PyPI or GitHub already hold them with real projects. Names with a visible near-collision are marked.

| Name | Rationale |
|---|---|
| **Decreta** | Latin plural of "decree" (things decided): the product's output is a decision, and the name reads well with Verdict. |
| **Statutum** | Latin "statute": written, versioned, binding rules. Distinctive, a little formal. |
| **Ordane** | From "ordain" and "ordinance": short, easy to say, no meaning that fights the product. |
| **Edicta** | Plural of "edict": short and brandable. Near-collision: the GitHub organisation `edictum-ai` ships `edictum`, an AI guardrail project, which sits in the same market. |
| **Rulenest** | Plain and descriptive: rules nest (composites are rules too, README section 2). Two ordinary English words, so weaker as a brand. |
| **Arbitry** | From "arbiter" and "arbitrary": the thing that decides. Risk: "arbitrary" has a negative sense for deterministic decisions. |
| **Rulary** | Like "rule" plus a place suffix (library, notary): a home for rules. Possible confusion with "rule" plus "-ary" words; npm name taken. |
| **Decidium** | "Decide" plus "-ium": reads as a technical name. Docker Hub user is taken. |
| **Nomik** | From Greek "nomos", law. Short and easy to say. Docker Hub user and 330 GitHub name matches. |
| **Hukm** | Suggested by the owner (2026-12-15). Arabic *hukm*, a ruling or judgment; the same root means "command" or "law" in Hindi, Urdu, Persian, Turkish and Indonesian. Four letters, so a short CLI name, and it fits Verdict. Risks: English speakers may say it "hook-um"; in Islamic jurisprudence *hukm* is a ruling on what is allowed or forbidden, which some audiences will read first; "command" can sound authoritarian. The GitHub user and the Docker Hub user `hukm` already exist. |
| **Krar** | Suggested by the owner (2026-12-15). Arabic *qarar* (قرار), a decision or resolution, written in the Latin letters the owner chose; the closest meaning to the product's output. Four letters, short CLI name. Risks: a *krar* is also an Ethiopian and Eritrean lyre, so searches mix both meanings; the spelling hides the Arabic *q*, so Arabic readers may not see the word; the GitHub user and the Docker Hub user `krar` already exist. |
| **Qarar** | Suggested by the owner (2026-12-15). The correct Latin spelling of Arabic *qarar* (قرار), a decision or resolution; the same meaning as Krar without losing the Arabic *q*. Risks: the PyPI name `qarar` is taken by a decision-model library ("Arabic-first typed-decision models", version 1.0.2), which is the same field; the GitHub user and the Docker Hub user `qarar` exist; English readers may not know how to say the *q*. |

## Availability

All lookups were read-only and made on 2026-12-15 from one machine. Nothing was registered, created or logged into.

| Name | npm | PyPI | GitHub search `in:name` (count; top three, stars) | Docker Hub user / org | DNS NS `.com` | `.dev` | `.io` |
|---|---|---|---|---|---|---|---|
| decreta | 404 free | 404 free | 17; `danilat/decretazo` 2, `federicogrecobarragan-prog/decretando-disney-preview` 1, `bizranker/decreta` 0 | 404 / 404 free | taken (`ns2.dan.com`) | none | none |
| statutum | 404 free | 404 free | 0 | 404 / 404 free | taken (`ns19.domaincontrol.com`) | none | none |
| ordane | 404 free | 404 free | 35; `bytefolk/ordane` 1, `niaragorn7/Ordane` 0, `kingletas/ordane` 0 | 404 / 404 free | taken (`summer.ns.cloudflare.com`) | none | taken (`ns-cloud-d1.googledomains.com`) |
| edicta | 404 free | 404 free | 12; `vgonkivs/edicta` 1, `asiagenawi/edictai` 1, `B-Mustansir/EdictAI_Hackout` 1 | 404 / 404 free | taken (`ns2.sedoparking.com`, parked) | none | taken (`ns-572.awsdns-07.net`) |
| rulenest | 404 free | 404 free | 2; `RithipUnicare/RuleNest` 0, `ak4676813-alt/rulenest` 0 | 404 / 404 free | taken (`dns2.registrar-servers.com`) | none | none |
| arbitry | 404 free | 404 free | 9; `mkbeh/rin-bitshares-arbitry-bot` 9, `riccardotesta88/ArbitryumTST` 0, `creativeportfolio-ios/Arbitryum` 0 | 404 / 404 free | taken (`liv.ns.cloudflare.com`) | none | none |
| rulary | 200 taken | 404 free | 0 | 404 / 404 free | taken (`karina.ns.cloudflare.com`) | none | none |
| decidium | 404 free | 404 free | 5; `vlad-sitnikov/decidium` 1, `ChyamyIG/Decidium` 0, `K-eet/decidium` 0 | **200 taken** / 308 | taken (`ns2.afternic.com`, for sale) | none | none |
| nomik | 404 free | 404 free | 330; `willFreed1/nomik` 23, `cppdecl/Nomikai` 20, `d3tourrr/NomiKin-Discord` 9 | **200 taken** / 308 | taken (`ns53.domaincontrol.com`) | taken (`dns1.registrar-servers.com`) | none |
| hukm | 404 free (`@hukm/cli` also 404) | 404 free | 84; `NoorBayan/Hukm` 16, `ahmedio3/HukmAi` 1, `hukmaram28/hukmaram28.github.io` 1 | **200 taken** / 308 (GitHub user `hukm` also exists) | taken (`ns1.namefind.com`) | taken (`ns1.rmrf.network`) | none (probably free, unconfirmed) |
| krar | 404 free (`@krar/cli` also 404) | 404 free | 271 (mostly longer names that contain it); `MasiaVittorio/krarkulator` 6, `mpope9/krarup` 6, `slash-mnt/helm-krar` 3 | **200 taken** / 308 (GitHub user `krar` also exists) | taken (`ns50.domaincontrol.com`) | none (probably free, unconfirmed) | none (probably free, unconfirmed) |
| qarar | 404 free (`@qarar/cli` also 404) | **200 taken** (a decision-model library, 1.0.2) | 168; `MrGolden1/Inja-qarar-nemigirad` 48, `abuwalid1998/QARAR` 1, `arahmanyasin099-ops/qarar` 1 | **200 taken** / 308 (GitHub user `qarar` also exists, created 2012) | taken (`ns2.sawsells.com`) | none (probably free, unconfirmed) | taken (`dns1.registrar-servers.com`) |

How to read it:

- npm: `https://registry.npmjs.org/<name>`; PyPI: `https://pypi.org/pypi/<name>/json`. 404 means free, 200 means taken.
- GitHub: `https://api.github.com/search/repositories?q=<name> in:name`, sorted by stars. It is a collision signal only, not a clearance.
- Docker Hub: the endpoint named in the task, `https://hub.docker.com/v2/repositories/<name>/`, answered 200 for every name including a made-up control (`zzqxnotexist9`), so it says nothing. The table uses `https://hub.docker.com/v2/users/<name>/` and `.../v2/orgs/<name>/` instead: 404 on both for a name that does not exist (the control gave 404), 200 for a user, 308 for an organisation redirect.
- DNS: `dig +short NS <name>.<tld>`. A nameserver answer means the domain is registered. "none" means probably free but unconfirmed: a domain can be registered without nameservers, reserved, or on hold. A registrar check is still required before anyone relies on a domain.

Not verified: GHCR (needs authentication), Maven Central group ownership (needs a domain), crates.io (not needed), the Homebrew formula namespace, other `.com` alternatives (`get<name>.com`, `<name>hq.com`), trademark registers (USPTO, EUIPO, WIPO), non-English meanings, and whether a name collides with a private or closed-source product. Search engines were not queried. The CLI binary names below were not checked for collisions on `PATH` of common distributions.

## Recommendation

This is a recommendation only. The owner decides.

1. **Decreta**: the strongest fit for a product whose output is a decision; free on npm, PyPI and Docker Hub with no GitHub project of note (17 matches, top one 2 stars), and `.dev` and `.io` show no nameservers. The `.com` is registered.
2. **Statutum**: the cleanest registry result (zero GitHub matches, free on npm, PyPI and Docker Hub, `.dev` and `.io` show no nameservers); formal and slightly harder to say.
3. **Ordane**: the shortest and easiest to say; free on npm, PyPI and Docker Hub with weak GitHub matches (35, top 1 star); `.dev` shows no nameservers, `.com` and `.io` are registered.

Not recommended: Edicta (near-collision with an AI guardrail product), Decidium and Nomik (Docker Hub users taken, Nomik also has a registered `.dev`), Rulary (npm taken), Arbitry (the negative sense of "arbitrary"), Rulenest (generic).

If the owner prefers no rename, option C (keep the name, move to a project-owned namespace) is the fallback with the smallest change; option A alone leaves the dependence on `bassem.dev` and `bassemZohdy` in the CRD group, Maven group and Go module.

### Rename plan for the chosen name

Written for a name `<name>`, a binary `<bin>` and a prefix `<PFX>`. Do it in one branch, in this order, with `bash .todo/check.sh` green after each step. Steps marked (script) are mechanical and can be done by one reviewed script; the others need a decision or a review of the text.

1. Decide the open points below. Run a registrar check for the domain and a trademark search for the name. Reserve nothing before the owner has decided.
2. Go module path (script): change `module` in `go.mod` and `sdk/go/go.mod`, rewrite `github.com/bassemZohdy/policy-manager` in about 376 lines of 160 files, then `go build ./... && go vet ./...`. If the GitHub repository is renamed or moved, do it first so that the path is real.
3. CLI binary (script plus review): move `cli/cmd/pm` to `cli/cmd/<bin>`, update `deploy/demo`, `e2e`, docs and the release workflow. Keep `pm` as an alias for one release if anything was published (nothing is today).
4. Environment prefix (script): rename the 212 `PM_` variables to `<PFX>_`, in code, `config`, `deploy`, `docs/configuration.md`, `e2e` and `bench`. Decide first whether to keep `PM_` as a fallback; if nothing is published, do not.
5. CRD group (script plus review): `policymanager.bassem.dev` to a group under a domain the owner controls, in the 5 manifests under `deploy/kubernetes`, `operator/kube.go`, `operator/names_test.go`, `docs/kubernetes.md`, `docs/ecosystem.md` and `spec`. Regenerate any schema file that embeds it.
6. Java package and Maven group (script): move `sdk/java/src/*/java/dev/bassem/policymanager` to the new package, update `pom.xml`, `sdk/check.sh` and docs. Maven Central needs proof of the domain behind the group.
7. TypeScript and Python SDK names (manual, small): `sdk/typescript/package.json`, `sdk/python/pyproject.toml`, their READMEs, `sdk/versions.sh` and `docs/releasing.md`. This closes FEAT-014.5. Use the unscoped name if free, otherwise a scope.
8. Container images and Helm/chart names (script): `<name>-studio`, `<name>-verdict` and the other components in `deploy/`, the release workflow and docs; supersede the artifact prefix of ADR-014 with a new record.
9. Prose and UI (manual): "Policy Manager" in `README.md`, `studio-ui` titles (12), SDK READMEs, `spec`, `docs/diagrams` (2 SVGs, regenerate or edit by hand) and `CHANGELOG.md`. Accepted ADRs are not rewritten; add a note to ADR-014 that ADR-045 supersedes its prefix.
10. Record and verify: update ADR-014 to "Superseded by ADR-045" in the same commit that accepts this record, update the decision table in `README.md`, run `bash .todo/check.sh` and the full CI, and grep for the old strings (`policy-manager`, `policymanager`, `PM_`, `bassem.dev`, `dev.bassem`) to confirm none remain outside accepted ADRs and `CHANGELOG.md` history.
11. Deprecation of old names: none is needed while nothing is published. If any artifact was published before the rename, keep the old npm and PyPI package with a deprecation notice, keep the old image tags, and read both env prefixes for one release.

Steps 2, 4, 5, 6 and 8 are mechanical (`git grep -l` plus `sed`, with a compile and test run after each). Steps 1, 3, 7, 9 and 10 need judgement. The whole plan is estimated at one day of work plus review, mostly in step 9 and in the e2e and deploy checks.

## Decision

Not decided. The owner chooses between keeping the name (A), moving only the owner-specific parts (C) or renaming (B) and, for B, the name, the CLI binary and the prefix.

## Consequences

- Until this record is accepted, nothing is published and no artifact name is final; FEAT-014.5 stays blocked.
- Once accepted, ADR-014's `policy-manager-` prefix is superseded for artifact names; its short component names (Studio, Verdict, Core, Registry) stay unless the owner says otherwise.

## Alternatives considered

The options above. Descriptive, domain-specific names such as "policy-platform" were not proposed: they are generic and would repeat the problem of the current name.

## The owner has to confirm

1. Keep (A), move only the owner-specific parts (C), or rename (B)?
2. If renaming: which name, from the recommended three or another.
3. The CLI binary: `pm` stays, or a new short name (for example the first letters of the new name). Not checked for collisions.
4. The env prefix: `PM_` stays, or follows the name.
5. The domain and the GitHub owner that the CRD group, the Maven group and the Go module path will use.
6. Confirm the registrar and trademark checks before the first publish.
