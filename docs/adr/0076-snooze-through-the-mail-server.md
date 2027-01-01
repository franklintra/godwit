---
status: accepted (fork)
---

# Snooze: mail put away travels through the mail server

The user puts a mail away until a time. It must leave the inbox and come back on time on his Mac and his iPhone, which
share no server but the ones that hold his mail. ADR 0039's sync between devices is not built.

## Decision

- **The mail waits in one folder of its own account**, `Godwit En attente`, created at the first use. The name is the
  same on every device and in every language. The folder gets the role `snoozed` here: interfaces show the list
  « En attente » and no row for the folder.
- **A state message in the same folder says when.** One message for each conversation, appended already read. The
  header `X-Godwit-Snooze` holds base64 JSON: a version, a token, the Message-IDs, the time, a sequence number. The body
  repeats it for a server that drops the header, after two sentences for the user who meets it in another app.
- **The state goes first, the mail after.** The moves are queued at once but held until the server has the state. So
  no mail is ever put away without something that brings it back.
- **A state is true at any time, and nobody edits it.** Before its time the mail waits; from its time on the mail is in
  the inbox, on top of the list, with that time. A new time is a new state with a higher sequence number. The old one is
  removed later. Of two states that name a mail, the higher `(seq, created, token)` counts on every device.
- **Any device brings the mail back**, unread, with an ordinary queued move. It first does so in its own database, so
  the list is right on time without a connection.
- **When in doubt, the mail is in the inbox.** Mail in the folder that no state names goes back after 10 minutes.
- Only inbox mail is put away, so a state names no folder to go back to.

## What was changed from the first design

The first design removed the state as the mail came back. Then a device that was off at that moment finds an old mail
in the inbox, far down the list, with nothing that says why. That is the usual case for a phone. So **the state stays
after the return**, and the devices end the same. Any device removes it once the mail has left the inbox (checked once
a day), or after 60 days.

## State messages are never mail here

The sync puts them in the tables `snoozes`, `snooze_mail` and `snooze_locations` (`store.ForkMigrations`) and never in
`messages`. Lists, counts, search, contacts, rules, views, notifications and exports cannot meet one, and a new query
needs no condition for it. The sync still tells the backend that it holds them, or each round would fetch them again.

A state is read in every folder but an inbox, so that Gmail's All Mail and Trash hide it too. It counts only in the
snooze folder. A stranger can send a mail with this header. It arrives in the inbox and is an ordinary mail there.

The snooze folder is synced whole, whatever the account's range is, and before the inbox. A phone that keeps 6 months
of mail still knows an older mail that waits, and a mail that comes back is not taken for a new one: no rule runs on
it. A round of the inbox alone takes the folder with it.

## The servers

| | What the code relies on |
|---|---|
| Every IMAP server | `CREATE` at the top, else under `INBOX`. A move needs MOVE or UIDPLUS. With neither, snooze is refused. |
| Gmail, Workspace | The folder is a label. A move takes `INBOX` off and puts the label on. An expunge in a label only takes the label off, so a state is removed through the Trash. |
| Proton Mail Bridge | It takes a new folder only under `Folders/`. The code sees `Folders` and `Labels`, which hold no mail themselves, and goes there. |
| Without APPENDUID or COPYUID | The message is looked for by Message-ID, as elsewhere in Godwit. |
| Without UIDPLUS, with MOVE | A state cannot be expunged alone. It is flagged `\Deleted`, which every device takes for removed. |
| Without MOVE | See "Two devices at once". |

**The first snooze of an account asks its server**, before anything moves: the folder is created, the state is stored,
read back and compared. A server that refuses the folder or the message, or that loses what the state says (Exchange
writes messages anew), makes the call fail with a clear error. So the first one needs a connection. Later ones do not.
When a later one is refused (a full mailbox), the mail never left the inbox on the server, it shows there again, and
`snoozed.changed` carries the error.

Only IMAP accounts can snooze. JMAP, Exchange, Graph, the Gmail API and POP3 are refused with a clear error, because no
account of the user's needs them. They need `backend.FolderCreator` and `SyncRequest.Whole`.

## Two devices at once

Both devices act in the same second, because both wait for the same minute.

- With MOVE, the server does one of the two moves. The other device finds the message gone, waits for it in the inbox
  as after any move, and says nothing to the user.
- Without MOVE, a move is a COPY and an EXPUNGE, and two devices could leave two copies. There a device first claims
  the message (`backend.Claimer`): it appends a claim to the folder, then reads the claims. The server gives UIDs in
  order, so the lowest one wins, and no clock of a device counts. The others wait. A claim holds for 15 minutes by the
  server's dates. The winner copies only when the inbox has no message with that Message-ID and size. Else it only
  removes the one that waits: a device stopped between the two steps.

## What can go wrong

| Case | End |
|---|---|
| Stopped after the APPEND | The next round finds the state by its Message-ID. It stores no second one. |
| Stopped between the state and the mail | The mail stays in the inbox until the device runs again. After an hour another device removes the state as lost, and the first one stores it again before it moves the mail. |
| Another app deletes the state | The mail is back in the inbox after 10 minutes. |
| Another app moves or deletes the mail | It stays where it was put. The state is removed after the server was asked. |
| Another app puts a mail in the folder | It is back in the inbox after 10 minutes. |
| Another app renames the folder | It is an ordinary folder with the mail in it. Nothing comes back by itself. |
| Another app deletes the folder | Its mail goes with it, as the user asked there. On Gmail the mail stays in All Mail. |
| A clock is ahead | The mail comes back early by that much. The others leave it in the inbox. |
| Two copies of one mail wait, on a server without MOVE | One copy comes back. They are the same message. |

**When no device runs, nothing comes back.** No mail server knows about the time. The mail returns as soon as one Godwit
starts, with the time that was asked for. The Mac's background process brings mail back while the Mac is awake, also
with the window closed. It reads the clock every minute, because a timer set for hours stops during sleep. An iPhone
does not run the engine in the background, so with the Mac asleep, the mail returns when the app is opened.

## In the lists

`ThreadSummary.Returned` says that a conversation came back and when, and its `LastDate` is then that time, unless newer
mail came. So every list sorts and dates it without knowing more, and pages stay in order: the few conversations that
came back are read apart and merged. `SnoozedUntil` says when what is still away returns. A conversation that waits is
in no view and has no reply status until it is back. Its unread mail is in no count.

`SnoozeTimes` gives the times to offer, so the Mac and the iPhone agree. The user's day ends at 4 in the morning: at
1:30, "tomorrow morning" is the same morning. The hours are the clock's, whatever a change to summer time does.

A return on time notifies as new mail does (`snoozed.changed` with the kind `returned`), because the user asked for a
reminder.

## Considered

- **One folder for each time**, with the time in its name. The move would be the only step, and no state message
  would exist. But folders must be deleted, and a server deletes a folder with the mail that another device moved into
  it a second before. That loses mail.
- **The time in an IMAP keyword on the mail.** Gmail and Exchange do not keep keywords.
- **A server of the user's own.** It works while both devices are off. But it needs his credentials or a second door to
  his mail, and snooze would stop with it. The folder leaves that possible: a server that reads the states can move mail
  too.
- **State messages in `messages`, hidden by a condition**, as the server copies of drafts are. Each query that forgets
  the condition shows them.
