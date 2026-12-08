---
status: proposed
---

# Agent mail tools: one-call send, reply and forward, with an optional msgvault archive

The MCP tools of `godwit mcp` are built for an agent that reads and edits a draft step by step: `create_draft`, then `update_draft`, then `send_draft`. Agents that only want to send a mail, answer one or hand one on take three or four calls for that, and they must rebuild the quote, the recipients and the sending address themselves. Some users run a separate MCP server for this (mail-send-mcp, a Python server that drove Godwit through its MCP tools and read old mail from msgvault, a local mail archive). It had its own sender rules, its own copy of the SimpleLogin key, its own drafts and a ledger that tags mail for an assistant's follow-ups. Two servers that write the same drafts disagree about revisions, and the second server cannot use the access scope ([0045](0045-mcp-access-scope.md)) or the send setting ([0023](0023-mcp-send-setting.md)).

We build those tools into Godwit.

## Decision

The logic is in core, as Local API methods that the `mcp` and `full` roles may call. `mcpserver` adds thin tools on top of them.

| core method | MCP tool | what it does |
| --- | --- | --- |
| `AgentMailSend` | `send_email` | A new mail in one call: recipients, subject, plain-text body, file attachments, sender. |
| `AgentMailReply` | `reply_to_email` | A reply to a message given by Godwit's ID, its Message-ID or its msgvault ID, with `reply_all`. |
| `AgentMailForward` | `forward_email` | A forward of an archived message, with its attachments under their names. |
| `AgentMailEditDraft` | `update_draft` (merged) | The sender of an existing draft, and attachments to add or remove. |
| `AgentMailDeleteDraft` | `delete_draft` | Deletes a draft that a program made. |
| `AgentMailAccounts` | `list_accounts` (merged) | Each account with the name and addresses that `from_account` takes. |

The tools do not replace the step-by-step tools. They make a draft with the same core calls (`NewDraft`, `SaveDraft`, `AddAttachmentAt`, `RequestMCPSend`), so the user sees an ordinary draft, the draft view works on it and the drafts carry `FromProgram`.

The argument names and result fields are those of mail-send-mcp (`status`, `draft_id`, `from`, `from_source`, `threaded`, `via_alias`, `notes`, …). Agents and skills written for it keep working after the user removes it.

### Sending

`send_immediately` asks Godwit to send through `RequestMCPSend`. The Send through MCP setting decides, as for `send_draft`: off fails before a draft is made, confirm waits for the user, direct sends. There is no second switch. Without `send_immediately` the draft opens in a compose window, or stays saved when no window can open. A send that cannot happen now (no UI to confirm, the draft is open in a composer, a send is already waiting) leaves the draft open with a note. It does not fail.

### Replies

When Godwit has the message, the reply is Godwit's own reply or reply-all: threaded, quoted and addressed as the reader's Reply button would do it. When only the archive has it, the planner from mail-send-mcp builds the reply:

- **Recipients.** The original's Reply-To, unless `respect_reply_to` is false, else its sender. `reply_all` adds everyone else except the user's own addresses.
- **Sender.** The address that the original was sent to (To, Cc, Delivered-To), then the archive's own account, then the default account. A mail that came through a SimpleLogin alias is answered from the alias, through the existing SimpleLogin client and key. `from_source` and `via_alias` say which rule picked it.
- **Threading.** When Godwit finds the original by its Message-ID, the reply is threaded. Otherwise it is a new mail with `Re:` and the quote, `threaded: false`, and a note says so. Godwit's draft has no field for `In-Reply-To` on a new mail. We prefer an honest unthreaded mail to a header that Godwit cannot keep.

`forward_email` works only from the archive. The `mcp` role still may not call `NewDraft` in forward mode, because that would copy a stored message's attachments into a draft without the scope check that a forward needs.

### The msgvault archive

The archive is optional. Two settings point at it: the path of `msgvault.db` on this computer (read-only, through Godwit's own SQLite), or an ssh host that runs msgvault. This fork starts with the host `personal`, where msgvault runs, as mail-send-mcp did; an empty host and an empty path turn the archive off. The ssh path keeps mail-send-mcp's behaviour exactly:

- **Commands.** `msgvault-tool sqlite-ro` serves the queries, and `msgvault export-attachment HASH -o -` streams each file.
- **Connection.** One shared connection: `ControlMaster auto`, `ControlPath ~/.ssh/cm-godwit-msgvault-%C`, `ControlPersist 10m`, `BatchMode yes`.
- **Environment.** `SSH_AUTOMATION=1` and `PERSONAL_NO_TS_GUARD=1`.
- **Retry.** One retry after 3 s on an authentication failure, before the first answer only.
- **Errors.** ssh's stderr goes to an unlinked temporary file, never to a pipe that could fill and block ssh.

The host must be a plain ssh destination: no leading `-`, no space, no shell syntax. Each archive read over ssh writes an audit row that names the host before it connects.

### Scope and errors

The archive holds every account's mail, so an `mcp` call reaches it only while the access scope is off. A scoped call fails with `ErrAgentMailScoped` and can still reply to mail that Godwit has. Godwit's own lookups (`FindMessagesByMessageID`, `GetDraft`) keep their scope checks, so out-of-scope IDs answer as missing ones do. Errors never repeat `from_account`, a Message-ID or a session ID. A pasted secret does not come back in an error.

### Attachments

The tools attach any readable file on this computer by its path, as files, not inline. `add_draft_image` takes only images. This widens what the `mcp` role can do: an agent can put a local file in a draft. The file goes no further than the draft unless the send setting lets it, and the user sees it in the compose window. A user who does not want this can set Send through MCP to off and keep the drafts, or limit the role with the access scope.

### Deleting drafts

`delete_draft` deletes only a draft whose `FromProgram` is set. A draft that the user wrote returns `ErrNotProgramDraft`. The deletion is audited like other `mcp` draft writes. This is the only delete in the `mcp` role.

### Follow-ups

A call to `send_email`, `reply_to_email` or `forward_email` may name a Hermes session (`hermes_session`, which Hermes fills in itself). When the name is valid and follow-ups are on, Godwit puts a random 16-hex token in an `X-Ref-Token` header field of the draft ([0060](0060-draft-header-fields.md)) and appends one JSON line to the ledger, in the format of mail-send-mcp's `followups.py`. The default ledger is `~/.local/state/hermes-followups/ledger.jsonl`. The header carries no session data. A ledger that cannot be written loses the follow-up, not the mail, and a note says so.

### Settings

| setting | default | meaning |
| --- | --- | --- |
| `MsgvaultDB` | "" | Path of `msgvault.db` on this computer; used first. |
| `MsgvaultHost` | `personal` | ssh host that runs msgvault; "" for none. |
| `AgentMailFollowups` | true | Tag and record mail that names a Hermes session. |
| `AgentMailLedger` | "" (the default path) | The follow-up ledger. |

The paths must be full (`/` or `~/`). A program that points the tools at an archive or a ledger through `SetSettings` writes an audit row, as it does when it widens the send setting.

## Alternatives

- **Keep mail-send-mcp as a separate server.** It works, but it bypasses the scope and the send setting, keeps a second copy of the SimpleLogin key and writes drafts that Godwit did not expect.
- **Only the step-by-step tools, with a skill that strings them together.** Every agent would rebuild the reply rules (Reply-To, the sender, the quote), and none of them could read the archive.
- **A threaded reply to archived mail by setting `In-Reply-To` on a new draft.** Godwit's draft model takes the thread from `SourceMessageID`. A free header would thread in some clients and not in others, and it would be lost when the user changed the draft.
