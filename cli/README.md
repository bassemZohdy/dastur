# dastur, the command line

`dastur` validates, tests, compares and publishes policy files (FR-6.1). It uses
the same Core as Studio and Verdict, so a file that passes here passes there.
It is made for CI: every command reports through its exit code.

```
go build -o dastur ./cli/cmd/dastur
```

## Commands

| Command | What it does | Needs Studio |
|---|---|---|
| `dastur validate [--json] FILE...` | Checks each file against the schema and the semantic rules, and compiles every expression. Reports every file, then fails if any is invalid. A reference to another policy is looked up among the policy files in the same directory; a shared outcome type needs its definition written next to the name, because the registry is in Studio. | no |
| `dastur test [--json] [--tests FILE] POLICY` | Validates the policy, then runs its test cases. | no |
| `dastur diff [--json] OLD NEW` | Lists the differences between two policy documents. | only for `studio:` references |
| `dastur publish [--tests FILE] [--note TEXT] [--studio URL] POLICY` | Validates and tests locally, then saves the draft and the test cases in Studio and publishes. | yes |
| `dastur sync [--dry-run] [--prune] [--note TEXT] [--json] [--studio URL] DIRECTORY` | Brings every policy file under DIRECTORY into Studio: validates and tests them all, shows what differs, publishes what differs; with `--prune` retires the policies DIRECTORY no longer has. See [docs/gitops.md](../docs/gitops.md). | yes |
| `dastur promote --policy ID --version N --to ENVIRONMENT [--studio URL]` | Makes a published version active in an environment (ADR-020). `publish` already makes a new version active in the first environment. | yes |
| `dastur export [-o FILE] [--profiles] [--studio URL] [ID...]` | Writes the policies of Studio (every policy the token may read without IDs), with their test cases and the shared outcome types they name, as an export file. The file also lists Studio's namespaces and environments, for comparison, and the custom profiles (always with no IDs; `--profiles` with IDs). See [docs/import-export.md](../docs/import-export.md). | yes |
| `dastur import [--on-existing fail\|skip\|replace] [--profiles] [--dry-run] [--json] [--studio URL] FILE` | Imports an export file, a policy document (JSON or YAML) or an array of them as **drafts**; never publishes. All or nothing: prints the report per policy and exits 1 if a policy conflicts or is invalid. `--profiles` also creates or replaces the custom profiles of the file (needs `configure`). Namespaces and environments are never imported; when the file's differ from Studio's, a `warning:` line names each difference (exit code unchanged). | yes |
| `dastur import --from dmn [--namespace NS] [--on-existing fail\|skip\|replace] [--dry-run] [--json] [--studio URL] FILE` | Imports a DMN decision table file as **drafts**, one per decision, through the same import; never publishes. Prints a `warning:` line per translation warning and a `refused: <id>:` line per decision outside the subset. Exits 1 when a decision is refused, conflicts or is invalid; a refused decision does not stop the others, so 1 does not always mean nothing was imported. `--namespace` gives the drafts their namespace. See [docs/import-export.md](../docs/import-export.md#importing-from-dmn). | yes |
| `dastur import --from cedar --policy-id ID [--mapping FILE] [--namespace NS] [--on-existing fail\|skip\|replace] [--dry-run] [--json] [--studio URL] FILE` | Imports a Cedar policy set (subset `cedar/1`) as **one draft** with the id `ID` (or the `policyId` of the mapping file, JSON or YAML); never publishes. Prints the warnings and refusals as for DMN. Exits 1 when the set is refused, conflicts or is invalid; 2 for a usage error, such as `--policy-id` and the mapping's `policyId` that differ. See [docs/import-export.md](../docs/import-export.md#importing-from-cedar). | yes |
| `dastur import --from rego [--namespace NS] [--on-existing fail\|skip\|replace] [--dry-run] [--json] [--studio URL] FILE` | Imports a Rego module (subset `rego/1`) as **drafts**, one per rule, named `<package>.<rule>`; never publishes. The module names its own policies, so `--policy-id` and `--mapping` are refused with a message. Prints the warnings and refusals as for DMN. Exits 1 when a rule is refused, conflicts or is invalid; a refused rule does not stop the others. A syntax error is refused with its line and column, and stores nothing. See [docs/import-export.md](../docs/import-export.md#importing-from-rego). | yes |
| `dastur rules export [-o FILE] [--studio URL] POLICY` | Writes the rules of the policy's top level rule set (`dastur.rules/v1`), from its draft or latest version. | yes |
| `dastur rules import [--replace] [--studio URL] POLICY FILE` | Adds the rules of the file to the end of the policy's draft, or replaces its rules; a clashing rule id gets a numeric suffix. Starts a draft from the latest version when there is none; lists errors of the saved draft; never publishes. | yes |
| `dastur table export [-o FILE] [--studio URL] POLICY` | Writes the rows of the policy's decision table as CSV, from its draft or latest version. See [docs/import-export.md](../docs/import-export.md). | yes |
| `dastur table import [--studio URL] POLICY FILE` | Replaces the rows (and columns) of the policy's decision table with those of the CSV file, in its draft. Starts a draft from the latest version when there is none; lists errors of the saved draft; never publishes. | yes |
| `dastur models list [--json] [--studio URL]` | Lists the model declarations Studio holds. | yes |
| `dastur models get [--studio URL] NAME` | Prints the latest declaration of the model NAME. | yes |
| `dastur models put [--studio URL] FILE` | Stores the declaration of a model from a YAML or JSON file as its next version; a declaration that says what Studio already says changes nothing. An external model still needs approval by a second person in Studio. See [docs/gitops.md](../docs/gitops.md). | yes |
| `dastur mcp [--studio URL]` | Serves the Model Context Protocol on standard input and output, so that an AI assistant can read, check and write policy **drafts** (ADR-050); it has no tool that publishes. The assistant starts it. See [docs/agents.md](../docs/agents.md). | yes |
| `dastur keygen --out FILE` | Makes an Ed25519 key pair for signing bundles (ADR-018). The private key is written to FILE, readable only by its owner; the public key is printed. | no |
| `dastur version` | Prints the version of the command line. | no |

Flags come before file names. A policy file is YAML or JSON.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The command did its work and found nothing wrong. For `diff`: no differences. |
| 1 | The policy is invalid, a test case failed, Studio refused the publish for either reason or because of the state of the policy, Studio refused a promotion because the version was never active in the environment before, or (for `diff`) the documents differ. |
| 2 | The command could not do its work: wrong usage, a file that cannot be read, a test file that is not well formed, the network, or any other answer from Studio. |

## Test cases

The test cases of `policy.yaml` are read from `policy.tests.yaml` beside it
(`.tests.yml` and `.tests.json` also work), or from the file `--tests` names.
The format is `spec/test-cases.schema.json`:

```yaml
tests:
- name: night is frozen
  input: { hourUtc: 23 }
  expect: { status: FIRED, outcome: HOLD }
- name: day is open
  input: { hourUtc: 12 }
  expect: { status: NOT_APPLICABLE }
```

`expect` names the parts of the output that must match; a part that is left
out is not checked. The parts are `status`, `outcome`, `reason`,
`obligations`, `defaultApplied`, `onIndeterminateApplied`, and `rule` (a rule
or table row that must have fired). Numbers compare by value.

A policy without test cases passes `dastur test`: there is nothing to fail.

After the summary line, `dastur test` says which rules the cases reach:

```
window.yaml: 3 test cases, 0 failed
rules reached: 1 of 2; never fired: r2
```

A rule is reached when a case fires it, whether or not that case passes.
The rules are the rules, table rows, evaluator leaves and references of the
policy itself. A rule set is not counted, and neither are the rules of a
policy it refers to. The line is information only: it does not fail the run,
and `publish` and `sync` do not print it. `--json` puts the same numbers in
`report.coverage`: `rules`, `covered` and `uncovered` (the ids, in order).

## Diff

`OLD` and `NEW` are files, or references into Studio: `studio:ID@3` is
published version 3 of the policy, `studio:ID@draft` is its draft.

```
dastur diff policies/fee.yaml studio:transfer-fee@draft
~ /body/rules/large/when: "input.amount > 10000" -> "input.amount > 5000"
+ /body/rules/vip: {"id":"vip","then":{"outcome":0},"when":"input.tier == \"vip\""}
```

The comparison is structural: the order of the keys of an object does not
count, YAML and JSON are the same, and the `version` field is ignored. Rules,
table rows and columns are matched by id, so a rule keeps its path when
another is inserted before it; a rule whose position changed is `moved`.

## Publish

`dastur publish` needs the address of Studio, from `--studio` or the environment
variable `DASTUR_CLI_STUDIO_URL`, and reads the token from `DASTUR_CLI_STUDIO_TOKEN`.
The token has no flag, so it does not show in process lists.
`DASTUR_CLI_STUDIO_TOKEN_FILE` names a file to read the token from instead;
setting both is an error. This holds for every command that calls Studio.

1. The file is validated and its test cases run locally. On a failure
   nothing is sent.
2. The draft is created or replaced in Studio, with the test cases: they
   belong to the draft and are frozen with the version it becomes
   (ADR-041).
3. Studio publishes: it validates again and runs the draft's test cases
   again, and refuses the publish if either fails.

Publishing a file that is already the latest version, with the same test
cases, changes nothing and exits 0. If only the test cases differ, the
result is a new version, because the test cases of a published version are
frozen. It is safe to run on every build of the main branch.

Where Studio requires a review (FR-2.15), publishing stores a request and
the command says so: the policy is not live until a reviewer approves, and
the exit code is 0 because the command did its work. `--note` is the comment
the reviewer sees; it is also written to the audit entry of the publish.

A draft that someone else is editing in Studio is replaced by the file. Keep
one source of truth per policy: the repository or the Studio editor.

## In CI

```yaml
- run: go build -o dastur ./cli/cmd/dastur
- run: ./dastur validate policies/*.yaml
- run: for f in policies/*.yaml; do case "$f" in *.tests.yaml) ;; *) ./dastur test "$f" || exit 1 ;; esac; done
- run: ./dastur sync policies/          # every policy of the directory; see docs/gitops.md
  if: github.ref == 'refs/heads/main'
  env:
    DASTUR_CLI_STUDIO_URL: ${{ vars.DASTUR_CLI_STUDIO_URL }}
    DASTUR_CLI_STUDIO_TOKEN: ${{ secrets.DASTUR_CLI_STUDIO_TOKEN }}
```
