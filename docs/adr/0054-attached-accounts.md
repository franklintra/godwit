# An account can be attached to another, one level deep

People reach some mailboxes through another one: a Microsoft 365 shared
mailbox opened with the user's own sign-in (`me@company\shared@company`
through DavMail), a team address the user reads besides their own. Godwit
adds each as an account of its own, so the sidebar lists them as unrelated
peers of the account they belong to, in the accounts' order. The user wants
them where they think of them: under that account.

**An attached account is still an account.** `accounts.parent_id` (NULL: a
top-level account) records the account it is shown under. Nothing else
changes: it keeps its own servers, sign-in, sync, inbox, folders, unread
counts, identities, signature and sending, and the unified inbox includes
its inbox as before. The parent's inbox does not merge its mail. Only the
sidebar reads `ParentID`: under 全部收件箱, an attached account's inbox row
follows its parent's, one step further in; under 其他文件夹, its foldable
row and folder tree follow the parent's folders, one step further in, and
the parent's row, folded, counts their unread. Children keep the accounts'
order (`Account.Position`).

**One level, checked when it is set.** `UpdateAccount` takes
`AccountPatch.ParentID` (0 detaches) and refuses, with `ErrAccountParent`
(wire code `account_parent`), an account attached to itself, to an account
that is attached to another, to a local archive, a local archive attached
to anything, and an account that others are attached to. A service lock
holds the check and the write together, so two attachments cannot make a
chain. Removing the parent makes its children top-level (`ON DELETE SET
NULL`). Should a database still hold a deeper chain (written by hand), the
sidebar shows any account whose parent is missing or attached itself at
the top, so every account shows exactly once.

**Local API.** `UpdateAccount(id, {"ParentID": n})` sets it, `ListAccounts`
returns `ParentID`; Settings › account has an 附属于 select listing the
accounts it may be attached to. Setting it causes no egress: it only moves
a sidebar row.

## Considered Options

- **Merge the shared mailbox into the parent's inbox**: one list, but the
  user loses which mailbox a message came to, archive and delete would have
  to pick a server, and the shared mailbox's own unread count is gone.
- **One account with several stores** (the parent owning the shared
  mailbox's servers): truer to Exchange, but every account path (sync,
  outbox, credentials, removal) would have to handle a second store; the
  user's problem is only where the rows show.
- **Any depth**: nothing asks for it, and a tree of accounts needs cycle
  checks and a deeper sidebar that a 260-point column cannot hold.

## Consequences

- Schema (fork step `linked-mailboxes`): `accounts.parent_id INTEGER
  REFERENCES accounts(id) ON DELETE SET NULL`.
- The account export and import (`ExportAccounts`) do not carry it: an
  import adds accounts as top-level ones.
