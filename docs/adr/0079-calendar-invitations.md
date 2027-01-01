---
status: accepted (fork)
---

# Calendar invitations: read from the mail, answered by mail

An invitation showed only as an `.ics` file. The user gets them from Google Calendar, Exchange and Microsoft 365 (through
DavMail), Apple, Cal.com and airlines, and answers on his Mac or his phone. Mail already stored has to work as well.

## Decision

- **The calendar part is read when the mail is opened.** `GetInvitation` downloads the one part it needs, at most 1 MB,
  into the attachment cache. Nothing is read ahead and no mail is fetched again, so old mail works the same. Lists mark a
  mail that has a calendar part by the type or the name of its attachment, which the sync already stores.
- **The reader of iCalendar is ours, small and strict** (`core/mail/ical.go`, `invite.go`). Every size and number has a
  limit, a broken file is no invitation, and a fuzz test holds it. Nothing in a file is fetched. Its text is shown as text.
- **The answer is a mail**: an iTIP `REPLY` (RFC 5546, RFC 6047) to the organizer and to nobody else, from the address
  that was invited. It leaves through the outbox with its undo window.
- **Only the user's tap answers.** The three calls are in `uiOnly`. Wit, plugins, `godwit mcp` and programs of the full
  role have no way to answer, and get no new tool. Each answer writes its audit row in the transaction that queues it.
- **The `.ics` stays in the attachments.**

## Who is "me"

The attendee that is an address of an account, of an identity (a shared mailbox and a group are identities, ADR 0052),
a SimpleLogin alias that is on, or the Apple relay address the mail came through. A tag after a plus and Gmail's dots are
the same box. When several are invited, the one of the account that got the mail comes first. All the guests are
looked at, also those past the 300 a card shows. Someone who invites himself at another of his addresses answers from that one. The answer gives the
address as the organizer wrote it, or his calendar would not find it.

An answer from a masked address goes the way a reply does (ADR 0053, 0058). The name in it is the one the invitation gives
the user, never the account's: the organizer learns nothing he did not write himself.

## When one tap is not enough

Anyone can write any organizer in a file. An answer then tells a stranger that the address is read, or sends mail to
somebody who never asked. So the engine compares the organizer with the sender:

| Warning | When | What the card does |
|---|---|---|
| `junk` | The mail is in junk | No answer |
| `auth` | The sender check calls the mail a fraud (DMARC fails, a posed name) | It warns, and asks before it sends |
| `organizer` | The organizer is not the sender | The same |

The organizer matches when it is the sender's box, or has the sender's own domain (an assistant writes for a boss), but
never a free mail provider's domain. Two services write for others, and count only with their own valid signature: Google's
calendar robot and shared calendars, and iCloud's `imip.me.com`. Cal.com is not on that list: its mail warns. After a warning
the caller must give back the address it showed to the user. So an approval always covers the address the answer goes to.

## One answer, and the last one

- The same answer twice is one mail. Another one replaces what has not left yet, in one transaction.
- An answer that was being sent when the user gave another, and that the server put off, is dropped and not sent later.
- Each answer has a later `DTSTAMP` than the one before, as calendars keep the latest.
- `CancelOutbox` takes an answer back. It has no draft, so the card asks again.
- An answer is remembered by the event's `UID`, its date in a series, the organizer and the address. It shows on every mail
  of that event. A higher `SEQUENCE`, or another time in a later mail, asks again.
- **Another Godwit sees it too.** The answer replies to the invitation, so its copy in Sent is in the same conversation.
  The engine reads the calendar parts of a conversation the first time one of them is opened. Only a copy in Sent counts:
  a mail in the inbox that says "you accepted" is a stranger's word.
- The same reading tells an older mail that a later one replaced or cancelled it, if that one comes from the organizer.

## The file for a calendar app

`InvitationFile` gives the sender's calendar with the user's answer in it, and without `VALARM` and `ATTACH`. It keeps the
method, the organizer and the attendees. Without them, a calendar that has the event already would take the file for a
change, and some servers tell the organizer that the user left. On the phone, iOS's own event editor opens with the event
filled in. It runs outside the app, so Godwit asks for no access to the calendar. A rule that EventKit cannot hold is left
out, and the app says so.

## Time zones

A zone is looked up by its IANA name, also behind a program's prefix, then by its Windows name (CLDR's table, as Go's
source has it). Else the file's own `VTIMEZONE` is computed. Else the time is read as the user's, and the card says that
it may be wrong. The answer repeats the times as the invitation wrote them, with their `VTIMEZONE`: Exchange finds the
date of a series by its local day.

## Exchange, Microsoft 365 and DavMail

Exchange puts an invitation in the user's calendar by itself, as tentative, when the mail arrives. Outlook answers through
the calendar, which updates that entry and mails the organizer. Godwit only mails the organizer. So:

- The organizer's calendar gets the answer.
- **The user's own Exchange calendar may keep the event as tentative.** Exchange reads answers that come in, not those that
  go out. The same holds for an account read over EWS or Graph. Both have a call that answers in the calendar. It was not
  added, because the user's Exchange accounts go through DavMail's IMAP and SMTP, which have no such call.
- « Ajouter au calendrier » is rarely needed there, because the event is already in the calendar.

Google changes the user's own entry when the organizer's calendar takes the answer, if both are on Google.

## Not verified

No live server was used. These rest on the RFCs and on hand-written samples:

- that Google, Exchange and iCloud accept the answer. Its form is the usual one: `multipart/alternative` with
  `text/calendar; method=REPLY`, in base64.
- that DavMail passes this part to Exchange unchanged, and what an Exchange calendar shows afterwards.
- the exact sender of iCloud's invitations. When it is another than expected, the card warns and the answer takes one more tap.
- what Calendar.app does with the file of an event it already has.

## Consequences

- A plugin's `message.beforeSend` can block an answer. Its warnings are dropped, as there is no draft to go back to.
- An answer is neither signed nor encrypted with OpenPGP: a calendar would not find the part.
- The tables `invitation_mail` and `invitation_answers` are in `store.ForkMigrations`.
