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
it is that person's, and Gmail's Sent label on it is ignored. Sent lists it
only when it is not also in the inbox, the security scanner looks at mail
in Sent that is in an inbox too, and a group whose List-ID is one of the
user's identity addresses (`contact.company` for `contact@company`) is not
"a list" to 回复状态, so its mail can wait for the user's answer.

**An identity can show as a mailbox.** `identities.mailbox` is `off` (the
default), `also` or `only`. When it is not off, the sidebar shows a row
under the account's inbox, named by the address's local part
(`contact@`), with its unread count (`MailboxUnread`). Its view,
`View{Unified: "identity:<id>"}` (`IdentityView`), is the account's
conversations with a message in the inbox that was sent to the identity's
address (To or Cc, the exact address) or came through its group (List-ID
equal to the address with `@` as `.`, as Google Groups names it), in the
inbox too. A conversation belongs to the mailbox as a whole: the answer the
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
does it for a reply it starts, and `SetDraftFrom` (and `SetDraftAccount`)
on a reply takes the previous identity's group address out of Cc and puts
the new one's in. The compose window shows the new Cc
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
  DEFAULT 'off'`. No backfill: nothing is derived from it.
- Queries: an identity view is scoped to its account's threads
  (`threads_account_date`) and tests each candidate message with `instr`
  on columns that come before the bodies; a folder view pays one lookup of
  the folder's role and, only for an inbox with an `only` identity or for
  Sent, one more condition on its own candidates. No list query scans
  messages it did not scan before; `ListFolders` runs one count per inbox
  only for accounts with an `only` identity.
- Matching To and Cc reads the JSON lists as text: an address is matched
  quoted (`"a@b"`) or in angle brackets, so `contact+managers@` is not
  `contact@`. SQLite's `lower` folds ASCII only, so a non-ASCII address
  differing in case does not match.
- Contacts still gather received mail by From: a group's rewritten mail
  adds no contact for its Reply-To sender (it is not counted as the user's
  mail either). `firstTime` (MCP send confirmation) still treats mail From
  an identity address as the user's.
