# Import and export of policies and rules

Policies move between Studios, and between a Studio and a file, as plain
JSON. Studio's API, the `dastur` command line and the Studio UI do the same
thing; this page is the guide.

An import never publishes. It creates **drafts**, and everything that
guards a draft applies to them: the validation, the namespaces, the saved
test cases that run before a publish, and the review. Treat the file as
untrusted input: what it holds is checked as if somebody had typed it in
the editor.

## The export file

```json
{
  "format": "dastur.export/v1",
  "exportedAt": "2026-12-14T09:00:00Z",
  "policies": [
    { "source": "draft", "document": { "id": "transfer-fee", "...": "..." }, "tests": [ { "name": "...", "input": {}, "expect": {} } ] }
  ],
  "outcomeTypes": [
    { "name": "decision", "description": "Allow or deny", "definition": { "kind": "enum", "values": ["ALLOW", "DENY"], "closed": "DENY", "open": "ALLOW" } }
  ],
  "profiles": [ { "id": "routing", "name": "Routing rule", "description": "...", "template": { "...": "..." } } ],
  "namespaces": [ { "id": "security", "constraints": { "modes": ["enforce"] } } ],
  "environments": ["dev", "staging", "prod"]
}
```

- **Which document is exported.** Per policy: the **draft** if there is
  one, else the **latest published version** (without the `version` that a
  publish adds). `source` says which: `draft` or `version N`. It is
  informational and ignored on import. To export a published version when a
  draft exists, discard or publish the draft first, or read the version with
  `GET /v1/policies/{id}/versions/{n}`.
- **Test cases** are the saved ones of that same state (the draft's, or the
  version's).
- **Shared outcome types** are the ones that the exported documents name with
  `outcomeType.ref`, so that another Studio can register them.
- **Custom profiles** (`profiles`) are stored data, kept in the Registry, so
  they travel like policies. They are the profile documents of `PUT
  /v1/profiles/{id}`. The built-in profiles and those of the profiles
  directory are not exported: every Studio has them. An export of all
  policies includes the custom profiles; an export of named policies only
  when asked (`profiles=true`, `dastur export --profiles`). The member is left
  out when there is none.
- **Model declarations** (`models`) are stored data too (see
  [models.md](models.md)). An export of all policies has the latest version
  of every declaration; an export of named policies has those that the
  policies name. The member is left out when there is none, and a reader that
  does not know it ignores it.
- **Namespaces and environments** are configuration, not stored data: they
  come from files and settings (`studio.namespaces.file`,
  `studio.environments`), not from the Registry, and **an import never
  writes them**. The file carries them (`namespaces`, `environments`, in
  every export) only for information, like `source`, so that another Studio
  can compare them with its own configuration; see *Warnings* below.
- **Not exported:** the publishing history, the audit log, reviews,
  deployments and anything about runtimes.

**Compatibility.** The format stays `dastur.export/v1`. A reader
ignores members of the file's top level that it does not know (the first
release of this reader rejected them; that was relaxed together with
`profiles`, `namespaces` and `environments`, so that later members do not need a new format). A file
without `profiles`, `namespaces` and `environments`, as older Studios wrote
it, imports as before. A reader older than these members rejects a file that
has them.

The schema is `ExportEnvelope` in
[spec/studio-api.openapi.yaml](../spec/studio-api.openapi.yaml).

## Studio API

| Operation | What it does | Permission |
|---|---|---|
| `GET /v1/policies/{id}/export` | One policy, sent as the attachment `<id>.policy.json`. | `read` |
| `GET /v1/export?id=a&id=b` | The policies named; with no `id`, every policy the caller may read. Attachment `policies.export.json`. | `read` |
| `POST /v1/import` | Import a file as drafts. With `from=dmn`, a DMN file (see [Importing from DMN](#importing-from-dmn)); with `from=cedar`, a Cedar policy set (see [Importing from Cedar](#importing-from-cedar)); with `from=rego`, a Rego module (see [Importing from Rego](#importing-from-rego)). | `write` |
| `GET /v1/policies/{id}/import` | The latest import of the policy from another language: the language, the subset, the decision, who and when, the revision and the warnings. `204` with no body when there is none. | `read` |

A caller limited to a namespace (`role@namespace`) exports and imports only
that namespace: an export with no `id` leaves the others out, and naming a
policy outside it is `FORBIDDEN`.

### Import

The body is an export file, **or** one policy document (an object with `id`),
**or** a JSON array of documents. Query:

- `onExisting=fail|skip|replace`, default `fail`. A policy that already
  exists is a *conflict* (`fail`), is left as it is (`skip`), or has its
  draft replaced with the file's document and test cases (`replace`). With
  no draft, `replace` starts one from the latest version, so published
  versions never change. A policy's namespace cannot change: a file that
  moves one is reported as invalid.
- `dryRun=true`: report what would happen and store nothing.
- `includeProfiles=true`: also import the custom profiles of the file. Off by
  default: a profile shapes how others write policies, so it is a decision.
  The caller needs the permission `configure` without a namespace limit, as
  for `PUT /v1/profiles/{id}`. A profile is **created or replaced** (the
  same as that call), after the same check as there (the profile schema, and
  a template that is a valid policy); the new profile replaces the stored one
  with that id. A profile with the id of a built-in profile or one of the
  profiles directory cannot be replaced: it is `invalid`. Profiles do not
  publish anything and a draft does not apply to them. Without the option,
  the profiles of the file are left alone and a warning says so.

The import is **all or nothing**. Every policy is judged first, in one
transaction: the shared outcome types of the file are registered, each
document is validated exactly as a draft is saved and as publish demands
(including namespace constraints: a namespace this Studio does not know is
invalid), and the caller's `write` permission for the policy's namespace is
checked. If any policy conflicts or is invalid, nothing is stored. The
answer is always `200` with a report:

```json
{
  "dryRun": false,
  "applied": true,
  "policies": [ { "id": "transfer-fee", "action": "created", "tests": 3 } ],
  "outcomeTypes": [ { "name": "decision", "action": "created" } ],
  "profiles": [ { "name": "routing", "action": "created" } ],
  "warnings": [ "namespace 'pricing' is in the file but not configured here" ]
}
```

Per policy, `action` is `created`, `replaced`, `skipped`, `conflict` or
`invalid`; `invalid` carries the validation `issues` (a missing `write`
permission is an issue with the code `FORBIDDEN`). When `applied` is false,
the actions say what would have happened.

Outcome types: one that is missing here is registered, which needs the
permission `configure` without a namespace limit (`created`; otherwise
`forbidden`, and the import fails). One that exists stays as it is
(`exists`, or `differs` when its definition is another).

Per profile, `action` is `created`, `replaced`, `unchanged` (the stored one is
the same), `forbidden` (no `configure`) or `invalid`; the last two fail the
import. Each stored profile is written to the audit log as `profile.save`.

**Warnings.** When the file has `namespaces` or `environments` and they
differ from this Studio's configuration, the report lists each difference in
`warnings`: a namespace that only the file has, one that only this Studio
has, one that has the same id but another definition (description,
constraints, review), environments that only one side has, or another
order. A warning is not an error: it does not stop the import and does not
change `applied`. It tells the person that policies of the file may be
invalid here (a namespace this Studio does not know is rejected for each
policy) or behave differently, and the configuration is to be changed by the
operator, not by the import. A file without these members gives no such
warning.

Each created or replaced draft is written to the audit log as
`policy.import`; each registered outcome type as `outcome-type.save`. The
usual limits apply: a request is at most `studio.interfaces.maxRequestBytes`
(1 MiB by default, so a large export is imported in parts), a policy at most
`studio.limits.maxPolicyBytes`, and a file holds at most 500 policies.

**What an import cannot do.** A policy that refers to another policy
(`kind: policy`) validates against what is active here, so the policy it
refers to must be published in the target Studio first; import and publish
the referenced policy, then the one that refers to it. A draft that does not
validate in the source Studio cannot be imported: finish it there or fix it
in the file.

## Importing from DMN

`POST /v1/import?from=dmn` and `dastur import --from dmn` take a DMN file
(XML) and make a draft of each of its decision tables. The file is
translated by the DMN importer (ADR-044), and the translated policies then go
through the same import as an export file: the same validation as a saved
draft, the namespace and permission checks, `onExisting`, `dryRun`, and the
same all-or-nothing store. An import from DMN never publishes.

The options are those of the import, with two that are specific to DMN:

- `namespace=<id>` is the namespace of every draft. A DMN file does not name
  one, so without it the drafts have none. The caller needs `write` for that
  namespace, as for any policy of the file.
- `includeProfiles` does not apply, because a DMN file has no profiles.

**Refused decisions.** A decision that uses a construct outside the subset is
refused. Its entry in the report has `action: "refused"`, the `refusals` (a
code, a message and `at`, the element of the file it is about) and the id the
policy would have had. Nothing is stored for it. A refusal does not stop the
other decisions: their drafts are stored, unless one of them conflicts or is
invalid, which stops all the translated ones as it does for any import.

**Warnings.** A draft can keep a difference from the source and say so. Each
such difference is a `warnings` entry of its policy (a code, a message and
`at`). A warning does not stop the import. The importer always adds
`EQUIVALENCE_NOT_CHECKED`, because it does not check that a draft decides as
its source does.

The subset, and the codes of its warnings and refusals, are in
[spec/import-dmn.md](../spec/import-dmn.md). This page does not repeat them.

An import from DMN gives a report like this (shortened):

```json
{
  "dryRun": false,
  "applied": true,
  "source": { "language": "dmn", "subset": "dmn/1" },
  "policies": [
    {
      "id": "tier-discount", "action": "created", "tests": 0,
      "warnings": [
        { "code": "EQUIVALENCE_NOT_CHECKED", "message": "the draft is not checked against the decision it came from; run it in shadow mode beside the source (ADR-023)", "at": "tier-discount" }
      ]
    },
    {
      "id": "any-hits", "action": "refused", "tests": 0,
      "message": "the decision is outside the subset of the language and is not imported",
      "refusals": [
        { "code": "HIT_POLICY_ANY", "message": "the hit policy ANY is not in the subset", "at": "any-hits" }
      ]
    }
  ],
  "outcomeTypes": [], "profiles": [], "models": [], "warnings": []
}
```

**What a draft is.** The draft is in shadow mode (`mode: shadow`): Studio
evaluates it beside the source system (ADR-023) and it enforces nothing until
someone changes that. The importer does not run the DMN engine and does not
prove equivalence, so the draft must be run beside the source before it is
enforced, and the saved test cases and the review (ADR-025) gate its publish
as they do for any draft.

**Subset version.** Each draft is recorded in the audit log as `policy.import`
with `language: "dmn"`, `subset: "dmn/1"`, the id of the `decision` in the
file and its `warnings` (code, message and `at` for each). The policy document
does not carry the subset version: its schema has no member for it, and the
audit entry is the record. A reviewer reads an import's warnings there.

**Limits.** The file is read as XML only. A file that is not DMN, or that is
not well-formed, is refused with `MALFORMED_REQUEST` (400). A file over
`studio.limits.maxPolicyBytes` or over the request limit is refused with
`REQUEST_TOO_LARGE` (413). Nothing is stored in either case. A DMN file has
at most 100 decisions and 2000 rules.

## Importing from Cedar

`POST /v1/import?from=cedar` and `dastur import --from cedar` take one Cedar
policy set and make it one draft. A Cedar file names no policy, so the import
needs the id of the draft: `mapping.policyId`, or `--policy-id` on the command
line. The policy set is translated with the subset `cedar/1` (ADR-044), and the
draft goes through the same import as the other files: the same validation,
the namespace and permission checks, `onExisting`, `dryRun` and the store. An
import from Cedar never publishes.

The body is JSON. The policy set is the text of the file, and the mapping says
where the request is:

```json
{
  "source": "permit (principal, action == Action::\"read\", resource)\nwhen { principal has department && principal.department == \"sales\" };",
  "mapping": { "policyId": "sales-read" }
}
```

The mapping has three parts. `principal` and `resource` each give a dotted
path for their `type`, `id` and `attributes`; `action` gives the path of the
action's `id`; `context` gives the path of the context record. A path left out
takes the AuthZEN default (`subject.type`, `subject.id`, `subject.properties`,
`action.name`, `resource.type`, `resource.id`, `resource.properties` and
`context`). The full form of the mapping is in
[spec/import-cedar.md](../spec/import-cedar.md), section "Mapping".

Every draft carries three warnings, which the report and the audit entry list:

- `CEDAR_ERROR_SKIPPED`: Cedar skips a policy whose condition errors and may
  then answer Allow. The draft answers DENY there (fail-closed).
- `ENTITY_DATA_NOT_IMPORTED`: the file has no entity data, so an attribute is
  read as a plain value from the mapped path.
- `EQUIVALENCE_NOT_CHECKED`: the draft is not checked against Cedar's answers.

The draft is a `deny-overrides` rule set with default DENY, in shadow mode:
Studio evaluates it beside the source and enforces nothing until someone
changes that. A policy set outside the subset is refused as a whole: its entry
has `action: "refused"` and its `refusals`, and nothing is stored. A syntax
error is `MALFORMED_REQUEST` (400), with the line and the column. Nothing is
stored for either.

The audit entry of the draft is `policy.import` with `language: "cedar"`,
`subset: "cedar/1"` and the `warnings`. It has no `decision`, because the file
is one policy set. The origin (`GET /v1/policies/{id}/import`) reads the same.

## Importing from Rego

`POST /v1/import?from=rego` and `dastur import --from rego` take one Rego
module and make a draft of each of its rules. The module is translated by the
Rego importer with the subset `rego/1` (ADR-044). The translated policies then
go through the same import as the other files: the same validation, the
namespace and permission checks, `onExisting`, `dryRun` and the same
all-or-nothing store. An import from Rego never publishes.

The body is the module as text. Send it as `text/plain`: the body is read as
text, whatever its content type. The module names its own rules, so there is
no mapping and no policy id. Each rule is one draft, named `<package>.<rule>`.
Its id is that name in lower case, with each character outside a to z and 0 to
9 changed to a dash. So `authz.allow` becomes `authz-allow`.

The options are those of the import, with two that are specific to Rego:

- `namespace=<id>` is the namespace of every draft. A Rego module does not
  name one, so without it the drafts have none. The caller needs `write` for
  that namespace, as for any policy of the file.
- `includeProfiles` does not apply, because a Rego module has no profiles.

**Refused rules.** A rule that uses a construct outside the subset is refused.
Its entry in the report has `action: "refused"`, the `refusals` and the id the
draft would have had. Nothing is stored for it. A refusal does not stop the
other rules. When every rule is refused, nothing is applied.

**Warnings.** A draft can keep a difference from the module and say so. Each
such difference is a `warnings` entry of its policy. A warning does not stop
the import. The importer always adds `EQUIVALENCE_NOT_CHECKED`, because it does
not check that a draft decides as its module does.

The subset, and the codes of its warnings and refusals, are in
[spec/import-rego.md](../spec/import-rego.md). This page does not repeat them.

**What a draft is.** The draft is in shadow mode, as for DMN and Cedar. The
importer does not run Open Policy Agent, so the draft must be run beside the
module before it is enforced. The saved test cases and the review gate its
publish as they do for any draft.

**Subset version.** Each draft is recorded in the audit log as `policy.import`
with `language: "rego"`, `subset: "rego/1"`, the rule's name `<package>.<rule>`
in `decision`, and its `warnings`. The origin (`GET /v1/policies/{id}/import`)
reads the same.

**Limits.** A module that does not parse is refused with `MALFORMED_REQUEST`
(400), with the line and the column of the first token that is wrong. A module
with no rule is refused the same way. A module over `studio.limits.maxPolicyBytes`
or over the request limit is refused with `REQUEST_TOO_LARGE` (413). Nothing is
stored in any of these cases.

## The command line

```
dastur export [-o FILE] [--profiles] [ID...]
dastur import [--on-existing fail|skip|replace] [--profiles] [--dry-run] [--json] FILE
dastur import --from dmn [--namespace NS] [--on-existing fail|skip|replace] [--dry-run] [--json] FILE
dastur import --from cedar --policy-id ID [--mapping FILE] [--namespace NS] [--on-existing fail|skip|replace] [--dry-run] [--json] FILE
dastur import --from rego [--namespace NS] [--on-existing fail|skip|replace] [--dry-run] [--json] FILE
```

`--policy-id` is the id of the draft, and it is required for Cedar unless
`--mapping` gives a `policyId`. When both are given they must be equal; a
difference is a usage error (exit 2). `--mapping` is a JSON or YAML file with
the members of the mapping above. `--policy-id` and `--mapping` are for
`--from cedar` only: a Rego module names its own rules, so `--from rego`
refuses them as a usage error. `--namespace` is for `--from dmn`, `--from cedar`
and `--from rego`. The exit codes are those of `--from dmn`, below.

`dastur export` writes the file (to standard output without `-o`); with no ID, it
exports every policy the token may read (and the custom profiles; `--profiles` adds them to an export of named policies). `dastur import` prints the report,
one line per policy, and `--profiles` imports the custom profiles of the file too. Warnings are printed as `warning: ...` lines and do not change the exit code. It exits **1** when a policy conflicts or is invalid
(nothing is imported then), **2** when the command could not run. A YAML
file with one policy document is accepted too. See
[cli/README.md](../cli/README.md).

With `--from dmn`, `--from cedar` or `--from rego` the exit code has a different meaning for the refused
decisions. Each refused decision prints a `refused: <id>: ...` line and exits
**1**, but the other decisions of the file are still stored, so exit 1 does
not always mean that nothing was imported. The report then says
`Imported N draft(s); the refused decisions were not imported.` Exit **0**
means every decision of the file became a draft (or would, with `--dry-run`).

## Studio UI

- **Export** on the policy page downloads `<id>.policy.json`.
- **Import** beside *New policy* opens the Import page: choose a file or
  paste JSON, choose what to do with policies that exist, *Check the import*
  to see the report (nothing is stored), then *Import*. The checkbox *Include
  profiles* (shown when the file has some, and to people who may configure)
  imports the custom profiles; the warnings of the report are listed under
  the result. The button stays off
  until a check without a conflict or an error.
- The page takes a **Cedar policy set** (a name ending in `.cedar`, or pasted
  text that starts with `permit`, `forbid` or an annotation). It says which
  subset it reads, asks for the policy id of the draft (the same rule as a new
  policy), and takes an optional mapping as JSON. The Language field shows the
  detected language, and can be changed to JSON, DMN, Cedar or Rego when the
  detection is wrong.
- The same page takes a **DMN decision table file** (a name ending in `.dmn`
  or `.xml`, or XML text). It says which subset it reads, offers a namespace
  for the drafts (when Studio has namespaces), and lists each decision with
  its warnings; a refused decision does not stop the import. The drafts are
  in shadow mode and nothing is published.
- The page takes a **Rego module** (a name ending in `.rego`, or text that
  starts with a `package` line after its `#` comments). It says which subset
  it reads, offers a namespace for the drafts (when Studio has namespaces), and
  lists each rule with its warnings; a refused rule does not stop the import.
  The drafts are in shadow mode and nothing is published.
- A policy made from a DMN file, a Cedar policy set or a Rego module shows an **Imported from DMN** (or **Imported from Cedar**, or **Imported from Rego**) card in its
  History, next to the reviews and the diff, with the warnings of the import
  and who imported it when. A reviewer with `read` sees it without `audit`
  (`GET /v1/policies/{id}/import`). The card says when the draft was edited
  after the import, and it never blocks a publish. A policy that was never
  imported from another language shows no card: the origin answers `204`,
  and a browser does not log that as an error.

## Rules

The rules of a policy's top level rule set can be exported and imported
alone, to reuse a set of rules in another policy. A rule of a nested rule
set travels inside its rule set.

```json
{
  "format": "dastur.rules/v1",
  "combinator": "first-match",
  "rules": [ { "id": "night", "when": "input.hourUtc >= 22", "then": { "outcome": "HOLD" } } ]
}
```

An import adds the rules **at the end** or **replaces** the rules (the file's
`combinator`, when it has one, then becomes the set's; adding ignores it). An
imported rule whose id the policy already has, or an earlier rule of the file
has, gets a numeric suffix (`night` becomes `night-2`), and the person
importing is told which. The rules are then validated like any change.

- **UI, Edit tab:** the card *Export and import rules* above the form
  (visible when the body is a rule set). Import changes the document in the
  editor; nothing is stored until *Save draft*. A decision table has a card
  for CSV in its place; see below.
- **CLI:** `dastur rules export [-o FILE] POLICY` and
  `dastur rules import [--replace] POLICY FILE` work on the draft: they save a
  new revision of it, starting a draft from the latest version when there
  is none. Errors in the saved draft are listed; nothing is published.

## Decision tables as CSV

The rows of a decision table can be written as CSV, changed in a spreadsheet,
and read back. This is for a policy whose body is a table.

```
dastur table export [-o FILE] POLICY
dastur table import POLICY FILE
```

```csv
id,description,priority,when:tier,when:amount,outcome,outcomeExpr,reason,obligations
gold-any,,,"input.tier == ""gold""",,0,,Gold customers pay no fee,
standard-large,,,"input.tier == ""standard""",input.amount >= 1000.0,,input.amount * 0.002,0.2 percent from 1000,
```

One line is one row of the table.

| Column | What it holds |
|---|---|
| `id` | The id of the row. Required. |
| `description`, `reason` | Text. Empty leaves it out. |
| `priority` | A whole number, for a table with the hit policy `priority`. |
| `when:<column id>` | The expression of the row for that column of the table. Empty matches anything. |
| `outcome` | A JSON value (`0`, `true`, `{"fee": 2}`), or plain text for a string: `ALLOW`. A string that would read as another JSON value is written as JSON: `"12"`, `"true"`, and `""` for the empty string. |
| `outcomeExpr` | An expression that gives the outcome. A row has `outcome` or `outcomeExpr`, not both. |
| `obligations` | A JSON array. |

- **What is not in the file:** the hit policy, the description of the table and
  the labels of its columns. They stay with the policy.
- **Import replaces the rows.** The rows of the file take the place of the
  rows of the table. The columns of the table become the `when:` columns of
  the header, in that order; a column the table already has keeps its
  label, a new one has none, and one the header leaves out is removed.
  Columns may be in any order, and all but `id`, one `when:` column and an
  outcome may be left out. An unknown column name is an error, with the
  line of the first mistake, and then nothing is changed.
- **It works on the draft**, like the import of rules: it saves a new
  revision, starting a draft from the latest version when there is none.
  The expressions and outcomes are checked by the validation of the draft;
  its errors are listed, and nothing is published.
- **Formulas.** A spreadsheet runs a cell that starts with `=`, `+`, `-` or
  `@` as a formula. The export writes an apostrophe before such a cell, and
  before a cell that starts with an apostrophe; the import removes one
  leading apostrophe from every cell. So `-1` is exported as `'-1`, and both
  forms import as the number. To import text that starts with an apostrophe,
  write two.
- The file is UTF-8, with or without a byte order mark, and at most 10,000
  rows. Quote a cell that has a comma, a quote or a line break, as a
  spreadsheet does.

In the Studio UI, the Edit tab of a policy whose body is a table has the card
*Export and import the table as CSV*. It downloads `<id>.table.csv`, the
same file as `dastur table export`, and its import replaces the rows of the
document in the editor: the live validation checks them, and nothing is
stored until *Save draft*.
