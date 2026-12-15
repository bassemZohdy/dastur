# Releasing

A release is cut by hand from the Actions tab: the workflow [`.github/workflows/release.yml`](../.github/workflows/release.yml) has only the `workflow_dispatch` trigger. Nothing is published by a push or a tag. The SDKs are versioned with the product (ADR-037): the `VERSION` file is the one source, and `sdk/versions.sh` fails if an SDK says otherwise.

## Cut a release

1. Set `VERSION` (and the versions of the SDKs, which `bash sdk/versions.sh` checks), update `CHANGELOG.md`, and merge to `main`.
2. Do a **dry run**: Actions, Release, Run workflow, `version` = the content of `VERSION`, `publish` = false (the default).
3. Read the run. Jobs: `verify` (the version equals `VERSION`, then `bash .todo/check.sh`), `images` (the four images for linux/amd64 and linux/arm64 as OCI archives with SBOM and provenance), `sdks` (Python sdist and wheel, `npm pack`, the Java jar, the Go tag instructions), `bundle` (an SBOM of the source and `SHA256SUMS`). The artifact `release-bundle` holds all of it; the summary lists the checksums. A dry run pushes, signs and publishes nothing.
4. Run it again with `publish` = true. The job `publish` waits for the required reviewers of the environment `release`. After the approval it:
   - pushes `ghcr.io/<owner>/policy-manager-{verdict,studio,mirror,operator}:<version>` for both architectures, with the SBOM and provenance of BuildKit, and signs each digest keylessly with cosign (the identity is this workflow);
   - publishes the Python packages to PyPI by trusted publishing, and the npm package with provenance;
   - leaves Maven Central as a marked TODO in the workflow (see below).
5. Tag the released commit for the Go modules (the artifact `sdk-packages` has `go/TAGS.txt`):
   `git tag v<version> && git tag sdk/go/v<version> && git push origin v<version> sdk/go/v<version>`. The workflow does not tag.

## Set up once

| What | Where |
|---|---|
| Environment `release` with required reviewers | Settings, Environments. Without reviewers there is no gate: set them before the first run with `publish` true. Restrict it to the `main` branch. |
| Secret `NPM_TOKEN` | The environment `release`: an npm automation token that may publish the package. |
| PyPI trusted publisher | On pypi.org, for the project: this repository, workflow `release.yml`, environment `release`. No secret. |
| GHCR | `GITHUB_TOKEN` is enough (`packages: write`). After the first push, set the packages public if the images are public. |
| Maven Central | Not automated yet: the group `dev.bassem.policymanager` must be verified in the Central Portal (proof of control of `bassem.dev`). Then add the secrets `MAVEN_CENTRAL_USERNAME`, `MAVEN_CENTRAL_PASSWORD`, `MAVEN_GPG_PRIVATE_KEY`, `MAVEN_GPG_PASSPHRASE`, the sources and javadoc jars and the signing and publishing plugins to `sdk/java/pom.xml`, and replace the TODO block in the workflow. Until then, build with `mvn -B package` in `sdk/java` and upload by hand. |

Verify a published image:

```bash
cosign verify ghcr.io/<owner>/policy-manager-verdict@<digest> \
  --certificate-identity-regexp '^https://github.com/<owner>/policy-manager/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## The npm name: the owner decides

`policy-manager` on npm is taken by an unrelated project (ADR-014, re-check of 2026-12-15), so the TypeScript SDK cannot publish under it. The package is **not renamed yet**. Both candidates were looked up read-only on 2026-12-15 (`registry.npmjs.org` answered 404, so both are free):

- `@bassemzohdy/policy-manager`: a scope of the owner's own, which nobody else can take. Needs the scope to exist (the npm user or organization `bassemzohdy`) and `--access public`, which the workflow already passes. This is the proposal.
- `policy-manager-sdk`: unscoped and short, but a name anyone could have taken before the first publish, and it reads as the SDK of a package that does not exist.

When decided, change `name` in `sdk/typescript/package.json`, the README and the install lines of the docs. Until then the job `publish` stops at the step "The npm name is free" before it pushes anything, so a run with `publish` true cannot publish the wrong name by accident.

## Roll back

A published version cannot be replaced. Roll forward with a new patch version where you can.

- **Before the approval**: reject it in the environment prompt, or cancel the run. Nothing was published.
- **Images**: point users and manifests back to the previous tag or digest. Delete the bad tag in the GHCR package settings if it must not be pulled; the signature belongs to the digest, so the previous release stays verifiable.
- **PyPI**: yank the release (it stays installable by exact pin, and is skipped by resolvers).
- **npm**: `npm deprecate <name>@<version> "use <next>"`. `npm unpublish` works only within 72 hours and is not for released versions in use.
- **Go**: the module proxy keeps tags forever; add the `retract` directive to `go.mod` of the module and release a new version.
- **Maven Central**: a release cannot be removed; publish a fixed version.
- **The tags**: if the tags were pushed for a release that is withdrawn, do not move them: release the next version.
