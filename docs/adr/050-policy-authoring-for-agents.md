# ADR-050: AI agents write policy drafts through `dastur mcp`, and only people publish

- Status: Proposed (2026-12-23)
- Date: 2026-12-23
- Decision ID: D46
- Related: ADR-003, ADR-016, ADR-019, ADR-024, ADR-025, ADR-041
- Settled by: FEAT-035

## Context

People ask an AI assistant to write a policy for them. Today they copy the text between the assistant and Studio, and the assistant cannot see whether what it wrote is valid or what it decides.

The Model Context Protocol (MCP) is the common way to give an assistant tools. ADR-016 did not adopt it for decisions, because a tool that an agent chooses to call is not enforcement (ADR-003), and left it open as a way to write policies.

An assistant can be wrong, and it can be misled by text it reads, including the text of a policy. What it writes must therefore not take effect without a person.

What was checked on 2026-12-23: the current MCP specification is 2026-07-28. It removed the start-up handshake and the sessions that earlier versions have, so a server that serves old and new assistants has to speak both. The official Go SDK (`github.com/modelcontextprotocol/go-sdk`, 1.9.1, Apache 2.0 and MIT) does, for every version since 2024-11-05. A trial server with one tool, built into the command line, answered an assistant of 2025-06-18 and one of 2026-07-28.

## Decision (proposed)

- **A command, not a service.** `dastur mcp` is a new command of the command line. The assistant starts it on the user's machine and talks to it over standard input and output. It opens no port, and Studio gets no new interface.
- **It is a client of Studio** like the rest of the command line: the address and the token come from `DASTUR_CLI_STUDIO_URL` and `DASTUR_CLI_STUDIO_TOKEN`. Studio checks the token, the role and the namespace of every call and writes its audit log, as for any other client. The token is never part of an answer or a log line.
- **Nothing it offers takes effect.** The tools read, check and write drafts. There is no tool to publish, promote, roll back, retire, discard a draft, approve a review or change a model, and none to read the audit log or the stored decisions, which hold the inputs of real requests. A person publishes in Studio: the History tab compares the draft with a published version, and the Test tab has its test cases.
- **The tools:**

  | Tool | What it does | Permission |
  | --- | --- | --- |
  | `policy_format` | The schema of a policy and an example, so that the assistant does not guess | none |
  | `list_policies` | The policies, by text or namespace | `read` |
  | `get_policy` | The draft or a version, with its test cases and the policies that refer to it | `read` |
  | `check_policy` | Validates a document and, with inputs, shows what it decides; stores nothing | `read` |
  | `save_draft` | Creates a policy as a draft, or replaces its draft, and its test cases | `write` |
  | `run_tests` | Runs the saved test cases of the draft, with the rules they never reach | `read` |

- **It does not overwrite a person's work by accident.** `save_draft` needs the revision that was read, as Studio does. Replacing a draft that this process did not write also needs `replace: true`, and the answer lists what changed.
- **The recommended token has the role `author`,** which cannot publish. A token with more rights gives the assistant no more tools, but an assistant that can also run commands could read it and call Studio directly. Only the role stops that. Roles need `auth.mode: oidc`; the shared token always acts as an administrator (ADR-019), and the documentation says so where it shows the setup.
- **The token can come from a file,** `DASTUR_CLI_STUDIO_TOKEN_FILE`, which is read again for every call. A token of an identity provider expires after minutes, and the environment of a running program cannot change. Keeping the file current is left to the user's own sign-in tool.
- **An error of Studio is an answer the assistant can act on** (`isError`, with the code, the message and the findings), not a failure of the protocol.
- **One call at a time,** which limits what an assistant can ask of Studio.
- **The official Go SDK is used** instead of writing the protocol by hand. It is a new dependency of the command line only: Verdict, Studio and the in-process library do not import it.

## Consequences

- An assistant can go from a sentence to a tested draft by itself, and a person decides whether it runs.
- Where review is required (ADR-025), a second person is still needed. The draft counts as written by the owner of the token, so that person cannot approve it.
- With the shared token the audit log cannot tell the assistant from people, and nothing but the list of tools keeps it from publishing. A token of its own, from the identity provider, solves both.
- Studio does not mark a draft as written by an assistant. The person who publishes has to look at the comparison; Studio does not make them.
- The text of a policy can try to mislead an assistant that reads it. The worst result through these tools is a bad draft.
- It needs Studio. An assistant that works in a Git checkout can already run `dastur validate` and `dastur test` on the files.

## Alternatives considered

- **Tools that publish, behind a confirmation of the assistant's program:** the protocol leaves the confirmation to that program, so Dastur could not rely on it.
- **An MCP endpoint in Studio over HTTP:** works without an installed command, but adds a public interface with its own sign-in flow. It can be added later with the same tools.
- **The protocol written by hand:** a small server for one version is short. Serving the old and the new versions is not, and they still change.
- **A tool for decisions:** rejected in ADR-016 and unchanged.

## Open points for the owner

- Whether this is built now. Until this record it was listed as not planned.
- Whether the official Go SDK may become a dependency of the module. In the trial the command line grew from 15.2 to 17.1 MB and linked nine more modules: the SDK, `google/jsonschema-go`, `segmentio/encoding` and `segmentio/asm`, `yosida95/uritemplate`, and `oauth2`, `sync`, `sys` and `time` of `golang.org/x`. No package of Verdict, Studio or Core reached the SDK.
