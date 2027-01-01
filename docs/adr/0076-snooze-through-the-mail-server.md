---
status: accepted (fork)
---

# Snooze: mail put away travels through the mail server

The user puts a mail away until a time. It must leave the inbox and come back on time on his Mac and his iPhone, which
share no server but the ones that hold his mail. ADR 0039's sync between devices is not built.

Two rules stand above the rest. No mail is ever removed from a folder because of what a message says, or because a copy of
it exists somewhere. When in doubt, the mail is in the inbox.

## Decision

- **The mail waits in one folder of its own account**, `Godwit En attente`, created at the first use. The name is the
  same on every device and in every language. The folder gets the role `snoozed` here: interfaces show the list
  « En attente » and no row for the folder.
- **A state message in the same folder says when.** One message for each conversation, appended already read. Its body
  holds base64 JSON after two sentences for the user who meets it in another app: a version, a token, the Message-IDs,
  the time, a sequence number. The header `X-Godwit-Snooze` repeats it, and a server may drop that.
- **The state goes first, the mail after.** The moves are queued at once but held until the server has the state. So
  no mail is ever put away without something that brings it back.
- **A state is true at any time, and nobody edits it.** Before its time the mail waits; from its time on the mail is in
  the inbox, on top of the list, with that time. A new time is a new state with a higher sequence number. The old one is
  removed later. Of two states that name a mail, the higher `(seq, created, token)` counts on every device. The sequence
  number is one more than that of the states it replaces, and no less than the time of the change. So of two devices that
  did not know of each other, the one the user touched last counts.
- **Any device brings the mail back**, unread, with a queued move. It first does so in its own database, so the list is
  right on time without a connection.
- **A device learns first and acts after** (see below).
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
snooze folder.

The snooze folder is synced whole, whatever the account's range is, and before the inbox. A phone that keeps 6 months
of mail still knows an older mail that waits, and a mail that comes back is not taken for a new one: no rule runs on
it. A round of the inbox alone takes the folder with it.

## What is a state message, and what may be removed

A stranger can write a mail that looks like a state, and the user can put that very mail away. So the folder proves
nothing, and neither do the Message-ID, the sender or the text: a sender writes all of them. `mail.ParseSnooze` is the one
test, on every device and in every folder. A message is Godwit's own when both hold:

- **It was never delivered.** A mail server adds `Received` and `Return-Path` to what it delivers (RFC 5321 requires
  both), and a sender cannot prevent it. A message that an app stores itself has neither. `Delivered-To`,
  `Authentication-Results` and `DKIM-Signature` count as well.
- **It says nothing else.** The subject and the whole text are the ones Godwit writes, there is no HTML and no file, the
  Message-ID holds the token, and no number is absurd. The wording is part of the format.

Any other message in the folder is a mail: it shows, it waits if a state names it, and it comes back.

Snooze removes messages in three places, and no other:

| What | Only if |
|---|---|
| A state of no more use | The server's copy, read again right before, passes the test and has the token of that state. In Gmail it is tested again in the Trash. |
| A claim (see "Two devices at once") | The whole message passes the test. |
| The one that waits, without MOVE, when its return was cut off | The inbox has the copy that this very return made. The random mark that the move put on both proves it, and the two are the same byte for byte. The copy is not flagged as deleted, and was there for two minutes at least. |

So even a message that fooled the first half of the test would lose the user nothing: it holds no word of anybody. The
account's first state message is an exception to the test, when the server changed it so that it fails. It is removed if it
still holds its token, which is random and was made a second before.

A mail that reaches the inbox with the Message-ID of a mail that was put away is new, with rules and a notification, if it
arrived more than 10 minutes after the user last put that one away. Its sender may have used the Message-ID again.

## A device that slept

A phone wakes up at 9:00 and knows that a mail was to return at 8:00. Since then the user may have chosen 18:00 on his Mac.
Or the Mac brought the mail back, and the user read and archived it.

- The phone shows the mail in the inbox at once. The move is queued, and held.
- Before it changes anything on the server, a round with such work fetches the snooze folder. That costs one SELECT, and a
  round with nothing to tell does not do it.
- A later time found there cancels the return here, unless the user did something with the mail since. Only a return that
  the clock asked for gives way to it. One that the user asked for himself, with a tap or an undo, gives way only to what he
  did after it on another device: the state may speak of another mail with the same Message-ID.
- A mail that is gone from the folder was brought back by another device. The move then waits for it in the inbox, as a move
  without COPYUID does, so the message keeps its row here.
- The mail is marked unread in the snooze folder only, before the move. When it has left the folder, its flags are the
  server's. When it never left the inbox there, because its time came before the phone had a connection, its read mark is
  the server's too: it is unread on the phone alone, until the next sync. A move out that was tried and cut off before it
  did anything is not sent again either.

**A failure here stops no sync.** It is logged, the other mail syncs, and the step runs once more after the fetch. When the
server refuses the folder, the list of folders tells whether it is gone. Then the mail that had yet to move is given back.

`SyncSnoozed` does these steps and the push for the accounts that have something to tell, and nothing else. An app that iOS
may suspend calls it after each change.

## An old list

The user takes his phone, whose list is from this morning. Since then he brought a mail back on his Mac, or put it away
there. On the phone he gives it another time, archives it or deletes it. **What he did last holds**, on whichever device,
and whichever the server hears first.

- Each such move carries the time at which the user asked for it. That compares with the sequence number of a state. So a
  device that syncs late sees whether he did something after it elsewhere, and then drops its own change.
- Otherwise the change follows the mail. Before a device moves mail out of the inbox or the snooze folder, it reads that
  folder. When the mail has changed folders, it is taken from where it is now. It may be in the same folder under another
  number, because it went and came back.
- A new time for a mail that waits queues a move from the folder to itself. It does nothing while the mail is there. When
  another device has brought the mail back, it puts it away again.
- The same mail in the other folder is the one that was moved only if this device stored it after the user asked. An older
  one is a copy that he did not mean. In Gmail the identity of the message tells.
- **A mail that has left both folders stays where it is, and the user is told** (`snoozed.changed` with the kind `moved` and
  an error). No server says when a mail was archived, so the device that comes late cannot know which came last. The same
  holds when the time of a mail came on a phone without a connection, and he had archived it elsewhere before.
- An undo before any server knew says nothing at all: the state of before holds, and so does what he did elsewhere.
- A time that comes before any server knew of it is told all the same. It was the last thing he did, and a device with an
  older wish gives way to it.

Two limits remain. States name a Message-ID, not a copy: when he archives one of two mails with the same Message-ID on one
device, and brings the other back on another after that, the first may stay in the inbox. And a device that has never seen
the snooze folder of an account sends its own changes first, because it does not know that mail can be put away.

## The servers

| | What the code relies on |
|---|---|
| Every IMAP server | `CREATE` at the top, else under `INBOX`. A move needs MOVE or UIDPLUS. With neither, snooze is refused. |
| Gmail, Workspace | The folder is a label. A move takes `INBOX` off and puts the label on. An expunge in a label only takes the label off, so a state is removed through the Trash. |
| Proton Mail Bridge | It takes a new folder only under `Folders/`. The code sees `Folders` and `Labels`, which hold no mail themselves, and goes there. |
| Without APPENDUID or COPYUID | The message is looked for by Message-ID, as elsewhere in Godwit. |
| Without UIDPLUS, with MOVE | A state cannot be expunged alone. It is flagged `\Deleted`, which every device takes for removed. A fetch does not report one that was flagged before. So a state found by its Message-ID counts as stored only if this device has read it. |
| Gmail, a label put on again | The message has another UID there. The next fetch tells, and the move is done from there. |
| Without MOVE | See "Two devices at once". |

**The first snooze of an account asks its server**, before anything moves: the folder is created, the state is stored,
read back, tested and compared. A server that refuses the folder or the message, or that loses what the state says
(Exchange writes messages anew), makes the call fail with a clear error. So the first one needs a connection. Later ones do not.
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
  server's dates, and one a day old is removed. Then the winner copies the mail. A move marks a message with a random
  keyword before it copies it, so the copy has the mark too, and no sender can set one. When a return was cut off, the next
  device finds that mark on the one that waits, and looks for it in the inbox. If the copy is there, it removes only the one
  that waits. The device that stopped may still delete the copy, as soon as it goes on. It does so only if it finds its mark
  on the one that waits. So the other takes that mark off first, and waits two minutes.

**No other copy is ever proof.** The user may have a mail twice, and the other one may be in the Trash, in the junk or in an
archive. An earlier version took any of them for a move that was cut off, and removed the one that waited. What follows:

- Without the mark, the mail is copied to the inbox. It may be there twice. It is never missing.
- A server that keeps no keywords gives no proof. A return cut off after its copy leaves two in the inbox.
- A device that was cut off as it put a mail away, and goes on after another has brought it back, may leave two as well.
  The one that it left flagged as deleted loses that flag when another device moves it: a copy must not carry it.
- When the user moves a waiting mail elsewhere and that move is cut off after its copy, the mail is there and, at its time,
  in the inbox.

## What can go wrong

| Case | End |
|---|---|
| Stopped after the APPEND | The next round finds the state by its Message-ID. It stores no second one. |
| Stopped between the state and the mail | The mail stays in the inbox until the device runs again. After an hour another device removes the state as lost, and the first one stores it again before it moves the mail. It does so under a new token: the others remember the old one as removed. |
| The server does not open the folder for a moment | No mail is put away until it does: the state may be gone. |
| Another app deletes the state | The mail is back in the inbox after 10 minutes. |
| Another app moves or deletes the mail | It stays where it was put. The state is removed after the server was asked. |
| Another app puts a mail in the folder | It is back in the inbox after 10 minutes. |
| Another app renames the folder | It is an ordinary folder with the mail in it. Nothing comes back by itself. |
| Another app deletes the folder | Its mail goes with it, as the user asked there. On Gmail the mail stays in All Mail. Mail that had yet to move is in the inbox. |
| A mail is put away without a connection on two devices | It waits until the time chosen last. |
| A server adds `Received` to what an app stores, or changes the text | The first snooze fails with a clear error. |
| A server hides `Received` and `Return-Path` of delivered mail | A stranger's mail can set a wrong time, once the user puts that mail away. It can delete no mail. |
| A clock is ahead | The mail comes back early by that much. The others leave it in the inbox. |
| Two copies of one mail wait | Both come back. |
| A full mailbox on a server without MOVE, two devices in the same second | The server takes no claim. The mail comes back, perhaps twice. |
| A device is cut off between the two steps on a server without MOVE, and the user moves the one in the inbox on another | The mail is there twice, and one copy comes back. |
| The user does something on a device with an old list, and the mail is neither in the inbox nor in the snooze folder by then | The mail stays there, and that device says so. |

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
reminder. On a device that slept, a second `snoozed.changed` may take it back.

`Unsnooze` returns each message with its time and whether it was read. `UndoUnsnooze` puts those back and no other mail of
the conversation.

## How it is tested

`core/snooze_storm_test.go` has two or three devices act in random orders, on five kinds of servers, with connections cut at
each step, restarts, and mail that looks like Godwit's own. Mails come twice, to the inbox, the archive or the Trash.

- `TestSnoozeStorm`: everything at once. In the end each mail is on the server as often as it came (without MOVE at least as
  often), and in the inbox unless someone moved it. None waits for ever, every device shows what the server has, and no state
  is left.
- `TestSnoozeStormInOrder`: the user knows what he does. After each step the server and every device show exactly what he
  did last, with the read marks. In `apart`, he does things on devices that do not hear of each other for up to a day. In
  `doubled`, one of two copies waits.

`GODWIT_SNOOZE_STORM=500` runs 500 seeds for each server, and `7-7` the seed 7. `core/snooze_last_test.go` holds each pair of
things that he can do on two devices, in both orders.

## Considered

- **A signature with a key of the user's.** The devices share no secret: an account can be set up by hand on each of them.
  A key kept in the mailbox would need the same proof as a state.
- **One folder for each time**, with the time in its name. The move would be the only step, and no state message
  would exist. But folders must be deleted, and a server deletes a folder with the mail that another device moved into
  it a second before. That loses mail.
- **The time in an IMAP keyword on the mail.** Gmail and Exchange do not keep keywords.
- **A server of the user's own.** It works while both devices are off. But it needs his credentials or a second door to
  his mail, and snooze would stop with it. The folder leaves that possible: a server that reads the states can move mail
  too.
- **State messages in `messages`, hidden by a condition**, as the server copies of drafts are. Each query that forgets
  the condition shows them.
