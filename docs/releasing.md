# Releasing

A release is cut by hand from the Actions tab: the workflow [`.github/workflows/release.yml`](../.github/workflows/release.yml) has only the `workflow_dispatch` trigger. Nothing is published by a push or a tag. The SDKs are versioned with the product (ADR-037): the `VERSION` file is the one source, and `sdk/versions.sh` fails if an SDK says otherwise.

## Cut a release

1. Set `VERSION` (and the versions of the SDKs, which `bash sdk/versions.sh` checks), give the Unreleased section of `CHANGELOG.md` the heading `[<version>] - <date>`, read its release notes once more, and merge to `main`. Before that, look for known vulnerabilities, because no CI job does: run `govulncheck ./...` in each directory with a `go.mod`, and `npm audit` in each with a `package-lock.json`. Set the `toolchain` line of the root `go.mod` to the newest patch of its Go version; CI tests with that one, while the images build with the newest patch by themselves.
2. Do a **dry run**: Actions, Release, Run workflow, `version` = the content of `VERSION`, `publish` = false (the default).
3. Read the run. Jobs: `verify` (the version equals `VERSION`, then `bash .todo/check.sh`), `images` (the four images for linux/amd64 and linux/arm64 as OCI archives with SBOM and provenance), `sdks` (Python sdist and wheel, `npm pack`, the Java jar, the Go tag instructions), `bundle` (an SBOM of the source and `SHA256SUMS`). The artifact `release-bundle` holds all of it; the summary lists the checksums. A dry run pushes, signs and publishes nothing.
4. For the first release, check once more that the artifact names are free ([below](#names-before-the-first-publish)). Then run it again from `main` with `publish` = true. The run refuses to start if the environment `release` has no required reviewers, because nothing would then wait for an approval. When everything is built, three jobs wait for the reviewers of the environment; approve them together:
   - `publish-images` pushes `ghcr.io/<owner>/dastur-{verdict,studio,mirror,operator}:<version>` for both architectures, with the SBOM and provenance of BuildKit, and signs each digest keylessly with cosign (the identity is this workflow);
   - `publish-pypi` publishes the Python package to PyPI by trusted publishing;
   - `publish-npm` publishes the npm package with provenance.

   A published version cannot be published again. If one of the three fails, use "Re-run failed jobs", which repeats that one only. Maven Central is a marked TODO in the workflow (see below).
5. Tag the released commit for the Go modules (the artifact `sdk-packages` has `go/TAGS.txt`):
   `git tag v<version> && git tag sdk/go/v<version> && git push origin v<version> sdk/go/v<version>`. The workflow does not tag.
6. After the first release, correct the texts that say nothing is released: `sdk/README.md`, `docs/ecosystem.md`, `docs/development.md`, `SECURITY.md` (which versions get fixes) and `website/src/landing.html`.

## Set up once

| What | Where |
|---|---|
| Environment `release` with required reviewers | Settings, Environments. GitHub creates a missing environment by itself, without any rule, so the workflow checks that reviewers are set. Restrict it to the `main` branch. If you start the run and approve it yourself, leave "Prevent self-review" off. Created on 2026-12-25 with the owner as the reviewer, for `main` only. |
| Secret `NPM_TOKEN` | The environment `release`: a [granular access token](https://docs.npmjs.com/creating-and-viewing-access-tokens) of npm with "Read and write (publish and stage)" and "Bypass two-factor authentication". For the first release it has to cover all packages, because `dastur` cannot be selected before it exists. It expires: create it shortly before the release. Afterwards, set up [trusted publishing](https://docs.npmjs.com/trusted-publishers) on npm and delete the token. |
| PyPI trusted publisher | On pypi.org, in the Publishing page of the account: a [pending publisher](https://docs.pypi.org/trusted-publishers/creating-a-project-through-oidc/) for the project `dastur`, owner `bassemZohdy`, repository `dastur`, workflow `release.yml`, environment `release`. The first publish creates the project. It does not reserve the name before that. No secret. |
| GHCR | `GITHUB_TOKEN` is enough (`packages: write`). After the first push, set the packages public if the images are public. |
| Maven Central | Not part of 0.1.0 (owner, 2026-12-22), and not automated yet: the group `dev.dastur` must be verified in the Central Portal (proof of control of `dastur.dev`). Then add the secrets `MAVEN_CENTRAL_USERNAME`, `MAVEN_CENTRAL_PASSWORD`, `MAVEN_GPG_PRIVATE_KEY`, `MAVEN_GPG_PASSPHRASE`, the sources and javadoc jars and the signing and publishing plugins to `sdk/java/pom.xml`, and replace the TODO block in the workflow. Until then, build with `mvn -B package` in `sdk/java` and upload by hand. |

Verify a published image:

```bash
cosign verify ghcr.io/<owner>/dastur-verdict@<digest> \
  --certificate-identity-regexp '^https://github.com/<owner>/dastur/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Names, before the first publish

ADR-014 and ADR-045 make these checks a condition of the first publish. After it the Go module, the Maven group and the CRD group cannot be renamed.

- **Trademarks:** done. The UAE and the Saudi registers were searched (software classes 9 and 42, and class 45), and Dastra (France, EU) and M.N. Dastur & Company (India, class 42) were looked at again. With the results below, the owner decided on 2026-12-25 to keep the name.
- **Artifact names:** on the day of the first release, check once more that the names are free on GHCR, PyPI, Maven Central and npm. Maven Central is checked although 0.1.0 does not publish there, because the Java package name is fixed with the first release.

| Checked | Result |
|---|---|
| Artifact names, 2026-12-24 | Free: `dastur` on npm and on PyPI (404), nothing under the group `dev.dastur` on Maven Central, no package `dastur-{verdict,studio,mirror,operator}` under the owner on GHCR. A name is free only until somebody takes it, so check again on the day of the release. |
| Saudi register, 2026-12-25 | Searched in the [register itself](https://ipsearch.saip.gov.sa/), all classes, exact words. No result for `dastur`, `dustur`, `dastour`, `dostour`, `dastra` and الدستور. One for دستور: "Dstoor / دستور", TM-01-00-26490-26, registered 2026-09-08 in class 3 (perfumes and cosmetics). |
| UAE register, 2026-12-25 | Searched in the copy of the [WIPO Global Brand Database](https://branddb.wipo.int/), which has the UAE register up to 2026-12-01 (it does not have the Saudi one). No mark `dastur` in any class, and no international registration for the UAE in classes 9 and 42. Of the 51 marks that sound like it, two are in class 9, 42 or 45: "DISTAR" (033367, class 9, term ended in 2008) and "DESTER" (236564, class 42, term ended on 2025-07-01). The same "Dstoor / دستور" as in Saudi Arabia is registered in class 3 (484852, 2026-10-12). No other mark has دستور or الدستور as a word of its own; the search misses an Arabic word that the database joins to a Latin one, as it does for this mark. |
| Dastra, 2026-12-25 | Unchanged: two French marks (4652990 and 5186537) and the international registration 1886830, classes 42 and 45. The last one covers the EU, the UK and Switzerland, not the UAE or Saudi Arabia. |
| M.N. Dastur & Company, 2026-12-25 | Unchanged: `dastur` (2446666) and `D DASTUR` (3074494) in India, class 42, shown as registered. Their terms ended on 2022-12-21 and 2025-10-09 in the copy of WIPO, which can be behind; a renewal was not checked. No mark `dastur` in class 9 in any register of that database. |

The Saudi search finds exact words only; the UAE one also looked for marks that sound like the name. Neither is a legal opinion on whether a similar mark is a problem. The [official UAE inquiry](https://www.moet.gov.ae/en/w/trademark-inquiry) (AED 350) searches the register itself.

## The npm name

The TypeScript SDK publishes as `dastur` (ADR-045). The name was looked up read-only on 2026-12-16 (`registry.npmjs.org` answered 404, so it is free), but a name is only yours once it is published: check it again with `npm view dastur` just before the first release, and publish with `--access public`, which the workflow already passes. If somebody has taken it by then, the fallback is the scope `@dastur/` (the npm organization `dastur` was free on the same day); change `name` in `sdk/typescript/package.json`, the README and the install lines of the docs.

## Roll back

A published version cannot be replaced. Roll forward with a new patch version where you can.

- **Before the approval**: reject it in the environment prompt, or cancel the run. Nothing was published.
- **Images**: point users and manifests back to the previous tag or digest. Delete the bad tag in the GHCR package settings if it must not be pulled; the signature belongs to the digest, so the previous release stays verifiable.
- **PyPI**: yank the release (it stays installable by exact pin, and is skipped by resolvers).
- **npm**: `npm deprecate <name>@<version> "use <next>"`. `npm unpublish` works only within 72 hours and is not for released versions in use.
- **Go**: the module proxy keeps tags forever; add the `retract` directive to `go.mod` of the module and release a new version.
- **Maven Central**: a release cannot be removed; publish a fixed version.
- **The tags**: if the tags were pushed for a release that is withdrawn, do not move them: release the next version.
