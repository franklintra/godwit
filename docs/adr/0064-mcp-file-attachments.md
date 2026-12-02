---
status: proposed
---

# The `mcp` role attaches a file to a draft

`godwit mcp` writes drafts, but until now it could put only an image in a draft's body (`add_draft_image`, `AddAttachmentAt` with `inline`). `rpc.MCPAllowed` refused `AddAttachmentAt` without `inline`, so an agent that wrote a reply could not attach the PDF the user asked for. The user then had to open the draft and add the file by hand, or use a `full`-role program (`godwit call`) for the whole draft.

## Decision

- **`AddAttachmentAt` is allowed to the `mcp` role with `inline` false too.** The fourth parameter must still decode as a JSON boolean. `AddAttachment` (no revision) stays off the role.
- **A new tool, `add_draft_attachment(draft_id, revision, path)`,** calls `AddAttachmentAt(draft_id, revision, path, false)` and returns the draft as `get_draft` does. It does not change the body. `add_draft_image` is unchanged.
- **The name and the description state the worst case.** The tool reads any regular file that the user can read, at the path that the agent names, and stores it in the draft as it is: its name, its content and a type from its extension. The description tells the agent to attach only a file the user asked for. Nothing is fetched from a URL. Core's limits apply as for the user's own attachments: a regular file only (no directory, device or pipe) and the message size limit.
- **The scope rule does not change** ([0045](0045-mcp-access-scope.md)): the draft must be in the scope, else the call answers as for a missing draft.

## Egress

The tool causes no egress by itself: the file goes into a local draft. The file leaves the machine only when the draft is sent. For the `mcp` role that is `send_draft`, which the Send through MCP setting decides ([0023](0023-mcp-send-setting.md)): off refuses, confirm (the default) opens the draft in Godwit, where the user sees every attachment before Send, and direct sends at once. A user who chose direct already lets the agent send any text it can read, and the attachment widens that to any file the user can read. The ADR 0043 marker stays on the draft, so the draft list and the compose window show it as a program's draft.

## Considered options

- **Keep images only and let the agent use `godwit call` (`full` role).** The `full` role can do everything, sending included, so this pushes agents to a wider grant than they need.
- **Allow only files under a folder the user picks.** It limits what a prompt-injected agent can attach, but it needs a new setting and its UI, and the confirm step already shows the attachment. It stays open for a later change.
- **Ask in Godwit before each attachment.** It adds a prompt to every draft with a file, and the send confirmation already covers the same moment.

## Consequences

- `rpc/roles.go` documents the wider `AddAttachmentAt`; `TestMCPAllowedAttachmentAt` pins both forms.
- `TestMCPAddDraftAttachment` checks the file, its type, a stale revision and a directory.
- `rpcbind/scope_test.go` covers `AddAttachmentAt` without `inline` on a draft outside the scope.
