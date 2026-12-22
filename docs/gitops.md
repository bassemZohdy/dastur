# GitOps: policies from a Git repository

Keep the policy files in a repository, review changes as pull requests, and let the pipeline bring what was merged into Studio (FR-6.7, [ADR-038](adr/038-gitops-sync.md)).

One command does it:

```bash
dastur sync policies/
```

It needs the address of Studio in `DASTUR_CLI_STUDIO_URL` (or `--studio`) and a token in `DASTUR_CLI_STUDIO_TOKEN`.

## What it does

1. **Reads every policy file under the directory**, in subdirectories too: each `.yaml`, `.yml` or `.json` file that is not a test-cases file (`NAME.tests.yaml`). A file that is not a policy document stops the run, and so does an id that two files define. Names that start with a dot are passed over.
2. **Validates and tests all of them** with the same Core that Studio and Verdict run. The test cases of `fee.yaml` are in `fee.tests.yaml` beside it. If one file is invalid or one case fails, nothing is sent for any file.
3. **Compares each with Studio** and prints what differs, as the same structural diff as `dastur diff`.
4. **Publishes what differs**, a policy after the ones it refers to: the draft is saved with its test cases, and Studio is asked to publish with the commit as the note. Test cases belong to a version ([ADR-041](adr/041-choices-made-without-a-record.md)): a version is published with them and keeps them, so a change to `fee.tests.yaml` alone is published as a new version.
5. **Changes nothing for what is the same**, document and test cases. Run it again and it prints `nothing to do` and writes nothing, not even to the audit log.

`--dry-run` stops after step 3. `--json` prints the result as one JSON document.

```
$ dastur sync --dry-run policies/

policies/fees/transfer-fee.yaml: transfer-fee differs from Studio (version 3)
  ~ /body/rules/large/when: "input.amount > 10000" -> "input.amount > 5000"
policies/window.yaml: maintenance-window is unchanged at version 1
legacy-limits is in Studio and not in policies/: left alone (--prune retires it)

2 policies, 1 to bring into Studio, 0 to retire; nothing was changed (--dry-run)
```

## The same gates as a person

The command uses Studio's API with the token it is given. It can do what that identity may do, and no more:

- Studio validates the draft again and runs the saved test cases again.
- Namespace constraints, the rules for agents and every other check of a publish apply.
- **Where Studio requires a review, the sync ends in a request, not in a live policy.** The reviewer sees who asked (the pipeline's identity) and the note (the commit). The pipeline cannot approve its own request. Running the sync again while the request waits does nothing; a newer commit replaces the request.

If a pull request review in Git is your second pair of eyes and you do not want another in Studio, do not require review in Studio for those namespaces. That is a decision about your process, and Studio does not take it for you.

Exit codes: 0 when the command did its work, also when that ended in a review request or in nothing to do. 1 when a policy is invalid, a test case fails, or Studio refuses a policy. 2 when the command could not run.

## The note

`--note TEXT` is written to the audit entry of each publish (`details.comment`) and shown to the reviewer. Without it, and when the directory is in a Git checkout with `git` installed, the note is `commit <hash> <subject>`. If the directory has changes that are not committed, the note says so, because what is published is the files.

## A pipeline

```yaml
# .github/workflows/policies.yml
on:
  pull_request: { paths: ["policies/**"] }
  push: { branches: [main], paths: ["policies/**"] }
jobs:
  policies:
    runs-on: ubuntu-latest
    env:
      DASTUR_CLI_STUDIO_URL: ${{ vars.DASTUR_CLI_STUDIO_URL }}
      DASTUR_CLI_STUDIO_TOKEN: ${{ secrets.DASTUR_CLI_STUDIO_TOKEN }}
    steps:
      - uses: actions/checkout@v4
      # build or download dastur here
      - name: What this pull request would change
        if: github.event_name == 'pull_request'
        run: dastur sync --dry-run policies/
      - name: Bring main into Studio
        if: github.event_name == 'push'
        run: dastur sync policies/
```

The dry run needs a token that may read; the real run needs one that may write and publish (the roles `author` and `publisher`), and `releaser` too, for the namespace of the policy, when a change reaches a protected environment (`studio.protectedEnvironments`): publishing into a protected first environment, and `--prune` retiring a policy that is active in one. Give pull requests from forks neither.

To check files without any Studio, use `dastur validate` and `dastur test`.

## Models

Declarations of the models that policies use (`spec/models.md`) live next to the policies in `policies/models/*.yaml`, one file for each model, and `dastur sync` reads them from there. They are validated with the policies, before anything is sent, and put into Studio before the policies, so that a policy that uses a model is checked against its declaration: a question the declaration does not have (`MODEL_QUESTION`) or an external model without the approval of two people (`MODEL_EXTERNAL_APPROVAL`) refuses the publish. The file never carries `externalApproval` (Studio refuses it with `EXTERNAL_APPROVAL`): an external model is approved in Studio by a second person with `POST /v1/models/{name}/approve-external` and the body `{"version": N}` (the version that person read; a newer one is refused with `CONFLICT`), after `sync` has stored it, and a changed file is a new version that is approved again. A declaration that says what Studio already says changes nothing; a changed one is stored as the next version (Studio assigns the version, the `version` in the file is not used). The declarations reach an environment in the next bundle that is built for it, by a publish or a promotion. Where the model is and its credentials are not in the file: they are the node's binding. `dastur models put FILE`, `models get NAME` and `models list` do the same for one file. A model needs the permission `write` without a namespace limit. Sync never removes a model.

## What it does not do

- **It retires nothing unless you pass `--prune`.** A policy that is in Studio and not in the directory is reported and left alone, because one directory must not decide about policies it does not hold. With `--prune` it is retired after the publishes: it leaves the bundle of every environment at once, and its versions, draft and audit entries stay (ADR-038). A policy that another active policy still refers to is refused and reported; the run exits 1. `--dry-run --prune` says what would be retired. A retired policy that comes back to the directory is published again, as a new version. Retire in a pipeline only from the one directory that holds every policy you want live.
- **It publishes to the first environment only**, like every publish. Promotion to the next environment is a separate step (`dastur promote`, or the UI), with its own review where required.
- **It does not watch the repository.** It runs when the pipeline runs it. For a controller that keeps a cluster's objects in step with Studio, see the Kubernetes operator.
- **It is not a transaction.** Policies are published one after another. If Studio refuses the third, the first two are published; the run reports it and exits 1, and the next run picks up where this one stopped.
- **It does not merge.** A draft that somebody saved in Studio's editor for a policy of the directory is replaced, and the run says so. Keep one source of truth per policy: the repository, or the editor.
- **Shared outcome types and profiles** are not synchronised. A policy that names a shared outcome type must carry the definition, as for `dastur validate`.
- **It is not an export or import.** To move policies between Studios, or to take a copy of what a Studio holds, use `dastur export` and `dastur import` (drafts, no publishing): see [import-export.md](import-export.md).

## Retiring and review

Where a change to an environment needs a review (`studio.review.*`, ADR-025), retiring a policy does too: `dastur sync --prune` and the operator's deletion handling get a pending review of kind `retire` instead of a retirement, report it as waiting, and the policy leaves the bundles when a second person approves. Retiring is also refused while a gradual rollout is in progress in an environment the policy is active in, because it is not staged and would finish the rollout for the other policies.
