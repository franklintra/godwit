---
status: accepted (fork)
---

# The user's mail archive: searched on their server, only when they ask

The phone keeps 6 months of mail and the computer keeps what each account's range says. The user also has all his mail
since 2012 in msgvault, on his own server. The agent mail tools read it over ssh (ADR 0063), which a phone cannot do,
and they serve agents, not a person who looks for an old quote. `godwit-archive` is a small read-only door to msgvault
for Godwit; its contract is in docs/ios.md.

## Decision

- **The archive is a second search, never a part of the first.** A row « Chercher dans l'archive » under the results of
  ⌘K, and of the search on the phone, asks it. Its hits come as a group of their own. They replace nothing, and they leave
  out what the list already shows.
- **Nothing leaves without that click.** In ⌘K, Return counts as one only when the arrow keys put the selection on the
  row. Being the first row, or coming under a pointer that rests, is no choice. No sync, prefetch, rule, Wit tool or program calls it. The calls of
  `core/archivesearch.go` and their settings stay with the `ui` role (`uiOnly`, pinned in `ui_methods.txt`).
- **Nothing of an archived mail is stored**, except the attachments that the user opens and the draft of an answer.
- **A hit that the device holds opens as the mail it is** (`Local`). The match needs the Message-ID and the sender: a
  sender chooses the Message-ID, so another person's mail can carry the same one.

## The server's address and key

- The address is in the settings row `archive_server` and the key in the keychain, as the push relay's (ADR 0074).
  `GetArchiveServer` never returns the key, and `Redact` hides it.
- https only. Plain http is accepted for a loopback host, for the tests and the simulator's demo.
- `SetArchiveServer` asks `/v1/health` with the key and saves nothing when the answer is wrong. An empty key keeps the
  saved one, but only for the saved address: a key never goes to another host.
- No redirect is followed.
- The archive goes along in a device transfer, under the push relay's rules: the preview shows its host and the one it
  replaces, and nothing changes before the user accepts. An archive on loopback stays behind. The phone does not check
  the archive then, because it may be out of reach at that moment.

## The proxy

The server is on the user's Tailscale network, and his own proxy cannot reach that network. The archive's client goes
direct when the archive's host is a `ts.net` name or a Tailscale address. The rule is in that client and not in
`Service.Proxy`: the client only ever asks the archive's own host, so no other name under `ts.net` (which can be public)
escapes the proxy. The accounts' servers keep their own list (`loadTailnetHosts`).

## Answers are untrusted

- Limits: 2 MiB for a page of hits and 100 hits of it, 32 MiB for a mail, 35 s for an answer. A body is cut at
  `mail.MaxBodyBytes`, as a sync cuts it (`Truncated`).
- Names, subjects and snippets lose their control characters. A page whose `next` does not go forward is the last.
- The HTML goes through `mail.Sanitize`, as a synced mail's: no script, links as `data-href`, trackers dropped. No remote
  image loads, whatever the settings say: the archive is for reading an old mail, not for telling its sender. The body
  host refuses it too (`imagesAllowed`, for a negative id).
- An image inside the mail (`cid:`) is taken out of the HTML, because the archive gives it only as an attachment.
- An attachment streams into `cache/archive`, stops at `MaxDownloadBytes` whatever size was announced, and ends after 30
  seconds without a byte. Its name is cleaned as any attachment's. These files count in the attachment cache's budget and
  are the first to go, except those of a forward that is being made; a start, another archive or no archive removes them
  all.
- An error never holds the address asked, because the address holds what the user searches. Each call writes an audit row
  with the archive's host, and nothing of the search. If the row cannot be written, nothing leaves.

## Time

The server answers within 25 s and the client waits 35 s, so the server's own word ("by words alone", "unavailable")
arrives before the client gives up. A search by meaning can take msgvault 30 s. The server stops waiting for it after
12 s and searches by words. Not connected after 10 s is `ErrArchiveUnreachable`, which speaks of Tailscale. Connected
and then too slow is `ErrArchiveTimeout`, which only says to try again. A client that leaves closes its connection, and
the server stops the search at once: it runs two at a time.

## An answer

`AnswerArchived` makes the same draft as `NewDraft`: both go through `newDraft`, which takes the mail from `messages` or
from the archive. The account is the one that `archiveReply` would choose for an agent (`agentmail.PlanReply`), else the
default account. When the device holds the mail, the answer is to that copy.

The original is not in `messages`, so the draft has no source message. The table `archived_drafts`
(`store.ForkMigrations`) keeps the original's Message-ID and References, and the sent mail gets In-Reply-To and
References from it. A draft that another computer takes over from the server does not have that row, and its mail
starts a new thread there.

The archive gives `replyTo` (addresses) and `references` (Message-IDs) when it has the original of the mail. Without
`replyTo`, the answer goes to From, also for a mailing list.

## On the computer

The archived mail has a page of its own (`app/archived.go`), with the reader's body page. That page takes a core.Message,
so it gets one with the negative of the archive's id, where no stored message is. Escape goes back to the search as it
was left. The reader itself was not reused: labels, flags, moves, summaries and threads all need a stored message.

## Considered

- **Importing the hits as messages.** They would sync, count as unread, match rules and need a folder.
- **Searching the archive with every search.** Each word typed would go to the server, and a slow network would make a
  local search look slow.
- **Opening the hit in a browser.** msgvault's own pages have no answer button and need another sign-in.
