# Writing policies with an AI assistant

`dastur mcp` lets an AI assistant such as Claude write policies in Studio for you, as drafts. You describe the rule in your own words; the assistant writes it, checks it, tries it with inputs and saves it with test cases. You compare the draft and publish it in Studio ([ADR-050](adr/050-policy-authoring-for-agents.md)).

**Nothing the assistant does through it takes effect.** It has no tool to publish, promote, roll back, retire, discard a draft or approve a review, and none to read the audit log or the stored decisions.

It speaks the Model Context Protocol (MCP), which most assistants support. The assistant starts the command on your machine and talks to it over standard input and output, so it opens no port. It is for writing policies, not for asking for decisions: a tool that an agent chooses to call is not enforcement ([ADR-003](adr/003-policy-contract-and-decision-enforcement-separation.md)).

## Before you start: the token

The command calls Studio with a token, and Studio allows what the token's role allows.

> **Do not use the shared token outside a trial.** With `auth.mode: token` every holder is an administrator. The tools still cannot publish, but an assistant that can also run commands on your machine could read the token and call Studio directly.

For real use, sign Studio in with your identity provider ([Sign-in and roles](../deploy/README.md#sign-in-and-roles)) and make an account for the assistant:

- Give it the role `author`, which writes drafts and cannot publish. `author@payments` limits it to the namespace `payments`.
- What it saves then stands under its own name in the audit log.
- The token is one that Studio's UI would accept: an ID token for Studio's client, with the roles in it. How to get one for an account without a browser depends on the provider.
- With this role Studio refuses a publish even if the assistant calls it directly. This was tested with Keycloak.

Put the token in a file that only you can read, and name the file in `DASTUR_CLI_STUDIO_TOKEN_FILE`. Such a token expires, often after a few minutes. The file is read again for every call, so whatever renews the token only has to write the file. The command does not renew it.

## Set it up

Build the command line, as [cli/README.md](../cli/README.md) shows, and note its full path.

**Claude Code:**

```bash
claude mcp add --env DASTUR_CLI_STUDIO_URL=https://studio.example.com --env DASTUR_CLI_STUDIO_TOKEN_FILE=/home/me/.dastur/token --transport stdio dastur -- /usr/local/bin/dastur mcp
```

**Other assistants** usually take the same settings as JSON:

```json
{
  "mcpServers": {
    "dastur": {
      "command": "/usr/local/bin/dastur",
      "args": ["mcp"],
      "env": {
        "DASTUR_CLI_STUDIO_URL": "https://studio.example.com",
        "DASTUR_CLI_STUDIO_TOKEN_FILE": "/home/me/.dastur/token"
      }
    }
  }
}
```

`DASTUR_CLI_STUDIO_TOKEN` holds the token itself instead of a file. It then stands in the assistant's settings in plain text, so do not commit that file. Setting both variables is an error.

Then ask for a policy, for example: *"Write a policy for transfers: more than 10,000 needs a manager, a blocked country is refused. Add test cases for both and for a normal transfer."*

## The tools

| Tool | What it does | Permission it needs |
| --- | --- | --- |
| `policy_format` | Returns the schema of a policy and of test cases, with an example | none |
| `list_policies` | Lists the policies, by text or namespace | `read` |
| `get_policy` | Returns the draft or a version, its test cases, and the policies that refer to it | `read` |
| `check_policy` | Validates a policy and shows what it decides for up to 20 inputs. Stores nothing | `read` |
| `save_draft` | Creates a policy as a draft, or replaces its draft, with its test cases | `write` |
| `run_tests` | Runs the saved test cases and names the rules that none of them reached | `read` |

The calls run one at a time.

**A policy that asks a model or another evaluator:** `check_policy` and `run_tests` really ask it, as the Test tab in Studio does, unless the call or the test case has a stand-in answer.

## Someone else's draft

`save_draft` needs the revision that the assistant read, so a change made in the meantime is refused and not overwritten. Two things are replaced only when the assistant asks for that explicitly, with `replace`:

- a draft that was not written in the same session; the refusal lists what would change
- test cases that somebody else changed in the assistant's draft

A session is one run of the command. After a restart, the assistant's own draft from before counts as somebody else's. Most assistants ask you before they run such a tool. Read what they show you.

## Before you publish

- **Compare.** The History tab in Studio compares the draft with a published version. Studio does not make you look, and does not mark a draft as written by an assistant.
- **Read the test cases too.** The assistant wrote them for the same understanding of your request as the policy. If it misunderstood you, both are wrong together and the cases pass.
- **Start in shadow mode** when the policy is new: it is evaluated and logged, and changes no answer.
- **Ask for review** where a mistake is costly: with `studio.review.required` a second person has to approve ([ADR-025](adr/025-review-and-approval.md)).

An assistant can be misled by text it reads, and the text of a policy is such text. The worst result through these tools is a bad draft, which is why the publish stays with a person.

## When something does not work

| What you see | What it means |
| --- | --- |
| The server stops at once with exit code 2 | No Studio address, or both token variables are set. The message on standard error says which |
| `401 UNAUTHENTICATED` in an answer | The token is missing, wrong or expired |
| `403 FORBIDDEN` | The role does not allow it in this namespace |
| `409 CONFLICT` on `save_draft` | The draft changed since it was read. The assistant reads it again and decides anew |
