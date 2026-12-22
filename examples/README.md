# Example policies

Fifteen small, working policies in JSON for the most common cases. Each is a
policy document exactly as Studio accepts it (valid against
[spec/policy.schema.json](../spec/policy.schema.json), without a `version`,
which Studio assigns) with its saved test cases beside it, in the format of
[spec/test-cases.schema.json](../spec/test-cases.schema.json). Every example
has at least three test cases, with edge cases such as invalid input.

One file, [all-examples.export.json](all-examples.export.json), holds fourteen of
them with their test cases in the export format of [Studio's Import](../docs/import-export.md).

A Go test, [examples_test.go](examples_test.go), validates, compiles and runs
all of them on every `go test ./...`, and checks that the export file still
matches the files, so they stay true.

## Index

| Policy file | Test cases | What it shows | Key concept |
|---|---|---|---|
| [rbac-document-access.policy.json](rbac-document-access.policy.json) | [tests](rbac-document-access.policy.tests.json) | Which role may read, write or delete documents | Role-based access, `first-match`, default DENY |
| [abac-owner-department.policy.json](abac-owner-department.policy.json) | [tests](abac-owner-department.policy.tests.json) | Owner, department manager, department colleague | Attribute-based access, nested input, `has()` for optional fields |
| [agent-tool-guardrail.policy.json](agent-tool-guardrail.policy.json) | [tests](agent-tool-guardrail.policy.tests.json) | Block or gate the tool calls of an AI agent | `deny-overrides`, `MODIFY`, obligations, default ALLOW |
| [pii-secret-guardrail.policy.json](pii-secret-guardrail.policy.json) | [tests](pii-secret-guardrail.policy.tests.json) | Screen agent output for secrets and personal data | Classifier evaluator leaf, thresholds, `standIns` in tests |
| [business-hours.policy.json](business-hours.policy.json) | [tests](business-hours.policy.tests.json) | Allow only Monday to Friday, 08:00 to 17:59 UTC | Time window on input (policies read no clock), boundaries |
| [approval-escalation.policy.json](approval-escalation.policy.json) | [tests](approval-escalation.policy.tests.json) | Small amounts pass, huge ones fail, in between a person decides | `onIndeterminate: escalate`, status `ESCALATE` |
| [transfer-fee.policy.json](transfer-fee.policy.json) | [tests](transfer-fee.policy.tests.json) | Fee computed from the amount, with a minimum | Value outcome, `outcomeExpr` |
| [discount-tiers.policy.json](discount-tiers.policy.json) | [tests](discount-tiers.policy.tests.json) | Discount percent by tier and order total | Decision table, hit policy `first`, `rule` expectations on rows |
| [feature-rollout.policy.json](feature-rollout.policy.json) | [tests](feature-rollout.policy.tests.json) | Feature on for staff, beta users, enterprise in launch countries | Feature flag by attribute rules (no percentages: the caller sends a bucket) |
| [rate-limit.policy.json](rate-limit.policy.json) | [tests](rate-limit.policy.tests.json) | Daily quota and per-minute burst limit by plan | Counters in the input, `THROTTLE`, `fail-open` |
| [company-guardrail.policy.json](company-guardrail.policy.json) | [tests](company-guardrail.policy.tests.json) | The company-wide base rules for agent tools | The policy that others refer to |
| [project-guardrail.policy.json](project-guardrail.policy.json) | [tests](project-guardrail.policy.tests.json) | A project policy that asks `company-guardrail`, then adds its own rule | Composition: `kind: policy`, `use: rules` |
| [shadow-stricter-email.policy.json](shadow-stricter-email.policy.json) | [tests](shadow-stricter-email.policy.tests.json) | A candidate rule evaluated and logged without a verdict | `mode: shadow` |
| [shared-outcome-type.policy.json](shared-outcome-type.policy.json) | [tests](shared-outcome-type.policy.tests.json) | A policy that names the shared outcome type `decision` | `outcomeType.ref`, see the note below |
| [log-redaction.policy.json](log-redaction.policy.json) | [tests](log-redaction.policy.tests.json) | Keep an e-mail address and ticket text out of the decision log | `log.redact` |

Read the `description` of each policy: it says what the policy is for.

## File layout

```
NAME.policy.json         the policy document
NAME.policy.tests.json   its saved test cases ({ "tests": [ ... ] })
```

The pairing is the one `dastur` uses: the test cases of `NAME.policy.json` are
read from `NAME.policy.tests.json` beside it (`dastur test`, `dastur publish`,
`dastur sync`; see [cli/README.md](../cli/README.md)). `dastur sync` reads every
`.json`, `.yaml` and `.yml` file under the directory that is not a
`*.tests.*` file, so the folder is a valid input for it as it stands. Other
files, like this README, are passed over. A reference to another policy is
looked up among the files of the same directory, which is why
`project-guardrail` finds `company-guardrail` here.

## Use them

### Studio

**Import everything at once:** choose **Import** in Studio and pick
[`all-examples.export.json`](all-examples.export.json): every example below
with its test cases, as drafts (nothing is published). Studio checks the file
first and shows what would be created. Then publish the ones you want.
`project-guardrail` is not in the file because it refers to `company-guardrail`:
publish that one first, then import `project-guardrail.policy.json` on its own
(Import accepts a single policy file).

**One at a time:** choose **Import** and pick a `*.policy.json` file. That
creates the draft without the test cases; to bring them along, use the export
file above, or add them in the **Test** tab, or use `dastur publish`, which saves
`NAME.policy.tests.json` with the policy. A reference to another policy
resolves to the version that is active in the same environment.

### `dastur`, the command line

```
go build -o dastur ./cli/cmd/dastur

./dastur validate examples/*.policy.json          # schema, rules, expressions, references
./dastur test examples/rbac-document-access.policy.json   # runs rbac-document-access.policy.tests.json
./dastur test --json examples/transfer-fee.policy.json    # the same, as JSON

export DASTUR_CLI_STUDIO_URL=http://127.0.0.1:8081   # your Studio
export DASTUR_CLI_STUDIO_TOKEN=...
./dastur publish examples/transfer-fee.policy.json   # one policy, with its test cases
./dastur sync --dry-run examples/                    # what would change, nothing sent
./dastur sync examples/                              # publish the whole folder, referenced policies first
```

`dastur publish` and `dastur sync` need a running Studio. `dastur sync` is meant for a
folder you own: it publishes every policy in it, so copy the examples you
want into your own policy repository rather than syncing this folder into a
real environment. See [docs/gitops.md](../docs/gitops.md).

### Try a decision with curl

After an example is published and active in an environment that a Verdict
serves (see the [quickstart](../deploy/README.md)), ask Verdict for a decision.
The default API key below is the quickstart's.

```
curl -s http://127.0.0.1:8080/v1/decide \
  -H "Authorization: Bearer dev-only-verdict-api-key" \
  -H "Content-Type: application/json" \
  -d '{"policy":"transfer-fee","input":{"amount":10000,"tier":"standard"}}'
```

The answer has `status: FIRED` and `outcome: 10`, with the rule in the trace.
Take the input of any test case in the `.tests.json` file as the `input` of
a request. A decision of any status, `ESCALATE` and `INDETERMINATE`
included, is a successful HTTP response.

## Notes

- **Test cases check what the policy computes.** `shadow-stricter-email` is
  in shadow mode, so Verdict answers `NOT_APPLICABLE` for it; its test cases
  show what it would have decided, which is what the decision log records.
- **Evaluator leaves.** `pii-secret-guardrail` names the classifier
  `content-classifier`. Where it runs is configuration of the runtime (see
  [spec/evaluator-protocol.md](../spec/evaluator-protocol.md)); Verdict
  refuses to load a bundle that names an evaluator it does not have. The
  test cases carry `standIns`, the scores the classifier would return, so the
  policy is testable without it. A case without a stand-in for an empty text
  shows that the classifier is not asked then.
- **Shared outcome type.** `shared-outcome-type` has `outcomeType.ref:
  "decision"` with the definition written next to the name, which is how a
  published version carries it and what `dastur` needs, because the registry is in
  Studio. In Studio, register the type `decision` first (values `ALLOW` and
  `DENY`, closed `DENY`, open `ALLOW`); a definition that differs from the
  registered one gives the warning `OUTCOME_TYPE_REPLACED`.
- **Escalation.** In `approval-escalation`, a missing `approvedBy` makes a
  condition fail to evaluate. That is what turns the request into
  `ESCALATE`; invalid input does the same.
- **Time and counters.** Evaluation has no clock and no state, so the hour
  and the request counters in `business-hours` and `rate-limit` come from the
  caller.
