# An identity can show as a mailbox; a group's mail through it is not the user's

A 发件身份 (ADR 0048) is often a shared address: `contact@company` as a
Google Group whose members include the user, or a team alias the user
answers as. Two things went wrong with such an address.

The user cannot see its mail apart. Mail to `contact@` lands in the
account's inbox with the rest; Godwit has no row for it.

Godwit takes the group's mail for the user's own. Google Groups rewrites
the sender of a message from a domain with a strict DMARC policy:
`From: 'Qonto' via Contact <contact@company>`, with the real sender in
`Reply-To: Qonto <support@qonto.com>` and `List-ID: <contact.company>`.
Since the identity's address counts as the user's (ADR 0048), the
conversation listed no sender, 回复状态 called it the user's mail waiting
for an answer, the security scanner skipped it, and its senders never
became contacts. Gmail makes it worse: a message From a verified send-as
address is filed in Sent as well as INBOX, so it read as read, showed in
Sent, and every "is it in Sent" test called it the user's.

## Decision

**Mail is the user's own by `mail.FromSelf`, everywhere.** A message whose
From is the account's address or one of its identities' is the user's only
if its Reply-To is empty or one of those addresses too. The reply code
already decided this way (ADR 0048); the conversation list (its sender, and
"read because it is in Sent"), the conversation (`GetThread`'s `\Seen` on
Sent copies), 回复状态 and saved views (`mailPeople.mine`, the aliases
learnt from Sent, who the user wrote to), the security scanner's own-mail
check, contacts (the user's mail "to" someone), quick replies and subject
threading (the Reply-To is the real participant) now do too. A message From
one of the user's addresses with someone else's Reply-To is *rewritten*:
it is that person's, and Gmail's Sent label on it is ignored. Sent lists
and counts it only when it is not also in the inbox, and an action taken
from Sent (a whole conversation deleted there) leaves it alone
(`MessageSummary.ListMail`). The security scanner looks at mail in Sent
that is in an inbox too; sync no longer marks a list's mail it first finds
in Sent as checked, and mail an older version marked so is queued again
once per set of the user's addresses (meta `security_list_mail`), the
user's own verdicts kept. A group whose List-ID is one of the user's
identity addresses (`contact.company` for `contact@company`) is not "a
list" to 回复状态, so its mail can wait for the user's answer when it is
addressed to the group; mail only copied to the group stays like any Cc,
which 回复状态 never counts. A reply picks its identity from the original
From only for the user's own mail; a list's mail is answered from the
address it was sent to (To, then Cc), then from the identity whose group
it came through (List-ID).

**An identity can show as a mailbox.** `identities.mailbox` is `off` (the
default), `also` or `only`. When it is not off, the sidebar shows a row
under the account's inbox, named by the address's local part
(`contact@`), with its unread count (`MailboxUnread`). Its view,
`View{Unified: "identity:<id>"}` (`IdentityView`), is the account's
conversations with a message in the inbox that was sent to the identity's
address (To or Cc, the exact address) or came through its group (List-ID
equal to the address with `@` as `.`, as Google Groups names it), in the
inbox too. An address counts only as a whole recipient: not inside
another's display name (`"Accounts <contact@company>" <billing@x>`). A conversation belongs to the mailbox as a whole: the answer the
other side sends to the user alone stays with it. Archive, read, star and
the rest act as from the inbox. With `only`, those conversations leave the
account's inbox view (`ListThreads`, `ListMessages`, 全部已读) and its
unread count (`ListFolders`' `Unread`); with `also` they stay there too.

**The unified inbox keeps them.** 全部收件箱 shows every inbox's mail,
including an `only` mailbox's, and counts it: `ListFolders` moves the
inbox's unread mail of `only` identities from `Folder.Unread` to
`Folder.MailboxUnread`, which the unified count, the app badge and the
tray add back, so they agree. An `only` mailbox is then the same thing as an
attached account (ADR 0054) from the sidebar's point of view: its own row,
out of its parent's inbox, in the unified inbox.

**A reply keeps the group in the loop.** When a reply or reply-all is sent
as an identity whose mailbox is not off, its address goes into Cc unless
To or Cc has it, so the group's other members see the answer; mail.
ReplyRecipients still drops the user's addresses before that. `NewDraft`
does it for a reply it starts and records the address it added
(`drafts.group_cc`); `SetDraftFrom` (and `SetDraftAccount`) on a reply
takes out only that recorded address, unless the new identity is the same
mailbox, and puts the new one's in. A Cc the user typed stays. The compose window shows the new Cc
(`webui.FromChange.Cc`), and `create_draft` over MCP, which calls both,
gets it as well; a `cc` it gives replaces it, as before.

## Considered Options

- **A folder per identity**, filled at sync: the server has no such
  folder, so moves and flags would need a mapping, and Gmail would show the
  mail twice.
- **A saved view** (ADR 0031) per identity: views have no account scope in
  the sidebar and cannot take mail out of an inbox.
- **Match the group by `Delivered-To` or `X-Original-To`**: not stored
  (ADR 0048), and Google Groups sets neither to the group's address
  reliably; To, Cc and List-ID cover the mail the user showed.
- **Hide `only` mail from the unified inbox too**: it would vanish from
  the one list that shows everything new, unlike an attached account's.

## Consequences

- Schema (fork step `linked-mailboxes`): `identities.mailbox TEXT NOT NULL
  DEFAULT 'off'` and `drafts.group_cc TEXT NOT NULL DEFAULT ''`. No
  backfill: nothing is derived from them.
- Queries: an identity view first selects its conversations from the
  account's inbox locations (`message_locations_list`), once per query,
  testing each inbox message with `instr` on To and Cc (then List-ID), and
  lists only those; a folder view pays one lookup of the
  folder's role and, only for an inbox with an `only` identity or for
  Sent, one more condition on its own candidates. The counts
  (`MailboxUnread`, `ListFolders`) read an account's unread inbox mail
  (`messages_unseen` on the perf branch), then the inbox mail of those
  conversations once, and match addresses in Go: their cost follows
  unread mail, not the account's history, and only accounts with a
  mailbox (an `only` one, for `ListFolders`) pay it. Sent's count reads
  the account's unread mail in Sent and an inbox, only for an account with
  identities.
- An identity view and an `only` inbox read the account's inbox once per
  query, so their cost follows the inbox's size, not the account's
  history: on a real 63,000-message database, an identity with no mail in
  an account of 51,000 messages (6,000 in its inbox) lists its first page
  in 0.04 s warm and 3.6 s from a cold cache (bodies still inline), down
  from 27 s when it walked every conversation of the account. An indexed key per recipient, written at sync, would bound it
  further; it is left for when a real mailbox needs it.
- Matching To and Cc reads the JSON lists as text: an address is matched
  as a whole element (`"a@b"`) or as its closing angle-bracketed address,
  as encoding/json escapes it, so `contact+managers@` is not `contact@`.
  SQLite's `lower` folds ASCII only, so a non-ASCII address differing in
  case does not match.
- Contacts still gather received mail by From: a group's rewritten mail
  adds no contact for its Reply-To sender (it is not counted as the user's
  mail either). `firstTime` (MCP send confirmation) still treats mail From
  an identity address as the user's.
