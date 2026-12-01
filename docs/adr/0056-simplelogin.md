---
status: proposed
---

# SimpleLogin aliases: forwarded mail, replies and new mail from an alias

[SimpleLogin](https://simplelogin.io) (also self-hosted) gives a user many
aliases. Mail to an alias is forwarded to one or more of the user's real
addresses, its **mailboxes**, with its From replaced by a **reverse alias**:
an address of SimpleLogin's own (`do-not-reply_at_northdata_de_qmxtlojb@simplelogin.co`)
that stands for the sender of that alias. Mail a mailbox sends to a reverse
alias is relayed to the real correspondent with the alias as its From.
Users with many aliases want to see which alias a mail came through and who
really sent it, to answer from the alias, and to write new mail from one.

A mailbox is usually a Godwit account's own address, so this is not a new
kind of account, nor a 发件身份 (ADR 0048): an identity only changes the
From of mail that goes straight to its recipients, while mail from an alias
must reach SimpleLogin addressed to reverse aliases. We add an optional
**SimpleLogin integration** and treat an alias as a way to send through an
account.

## Decision

**The integration is off until the user gives an API key.** Its settings
(on or off, the instance's base URL: `https://app.simplelogin.io` or a
self-hosted one) are a settings row of their own (`settings` key
`simplelogin`); the key is in the keychain like every other credential
(`<install>/simplelogin`), never returned, and redacted from logs and
errors. Turning it on reads the mailboxes and aliases with the key first: a
key SimpleLogin refuses saves nothing.

**Egress: only the base URL's host, only while on.** Requests go through the
user's proxy (`proxyClient`), carry the key in the `Authentication` header,
and never follow a redirect (Go would carry that header to any host). While
on, Godwit refreshes its cache of mailboxes and aliases by itself two
minutes after start and then hourly; off, nothing is asked of anyone and the
cache is forgotten. What leaves: the key (every request); alias prefixes,
names, notes, mailboxes and an optional website hostname (creating one);
a correspondent's name and address (making a reverse alias, which happens
when the user sends a new mail from an alias, or through `ReverseAliasFor`).
SimpleLogin learns those correspondents anyway: the mail goes through it.
Every Local API call that reaches SimpleLogin writes its audit row with the
host before the request (ADR 0003); one that cannot be written stops the
call. The integration's switch is its own network-privacy control (ADR 0046):
it is a connection the user asked for by giving a key, not one Godwit makes
on its own.

**Forwarded mail is told by its headers, believed by the cache.**
SimpleLogin marks what it forwards with `X-SimpleLogin-Type: Forward` and
`X-SimpleLogin-Envelope-To: <alias>` (and `X-SimpleLogin-Original-From`
when the user asked for it). Sync fetches these three fields with the
others and, for such mail only, writes a row of `simplelogin_mail`: the
alias, the sender SimpleLogin claims (from Original-From, else from the
reverse alias's display name in the user's sender format, `Name - local at
domain`, `Name - local(a)domain` and the others) and the reverse alias. It
costs one statement per forwarded mail and nothing per other mail, works
with the integration off, and adds nothing to any list query. Anyone can
write these headers, so a row is believed (`Trusted`) only when its alias
is one of the cached aliases and its reverse alias is at a domain the
user's SimpleLogin forwards from: the domains of the reverse aliases its
API named (aliases' latest activity, contacts Godwit made). Only believed
rows get the "via alias" treatment or count as known reverse aliases.
Mail synced before these headers were fetched is marked once the cache
knows the aliases and domains: mail found through the full-text index of
senders whose From is at such a domain and whose To or Cc is an alias. It
runs again only when the aliases or domains change.

**A draft from an alias shows the user's view; the outbox sends
SimpleLogin's.** `simplelogin_drafts` binds a draft to an alias
(`SetDraftSimpleLoginAlias`, or a reply, below); `Draft.SimpleLoginAlias`
names it and `Draft.From` shows the alias, so the compose window, the MCP
send confirmation and send checks all see From the alias, To the real
people. When the draft is queued:

1. Before the send takes its locks, every recipient with no known reverse
   alias gets one: SimpleLogin makes the contact (`POST
   /api/aliases/:id/contacts`) and Godwit caches it. A recipient it refuses
   (a plan limit, an invalid address) stops the send with
   `ErrSimpleLoginRecipient` and SimpleLogin's reason.
2. The message is built with From the account's own address, every To, Cc
   and Bcc replaced by its reverse alias, and the alias itself dropped (it
   is the user). The envelope sender is the account's address, as for all
   mail. A recipient without a reverse alias then is `ErrSimpleLoginRecipient`
   and nothing is queued: sent as it is, it would get the mail from the
   mailbox's real address. Reply-To and the read receipt are dropped, as
   SimpleLogin strips them from relayed mail anyway.
3. SimpleLogin replaces From with the alias and the reverse aliases in To
   and Cc with the real addresses.

Doing it at send time keeps the draft readable and lets the user change
recipients freely; the outbox item holds the converted message, so retries
and send-at-most-once (ADR 0006) are unchanged. Known reverse aliases are
the cached contacts and, for a believed forwarded mail, every address at its
reverse-alias domain in its From, Reply-To, To and Cc: SimpleLogin rewrites
all of those but the alias into reverse aliases of the alias, so a reply-all
needs no request at all.

**Refusals instead of leaks.** A draft from an alias is refused when the
integration is off (`ErrSimpleLoginOff`), when the alias is no longer
cached (`ErrSimpleLoginAliasNotFound`), when the account's address is not
one of the alias's mailboxes (`ErrSimpleLoginMailbox`: SimpleLogin would
drop the mail and only tell the user by mail), and when it is to be signed
or encrypted with OpenPGP (`ErrSimpleLoginOpenPGP`: the key names the
mailbox).

**Replies follow the alias by themselves.** A reply, reply-all or forward
of a believed forwarded mail is bound to its alias when it is created, and
the alias leaves its recipients; so is a reply whose recipients are reverse
aliases of exactly one alias (following up mail sent from it). The
recipient is already a reverse alias. Picking another From in the compose
window (`SetDraftFrom`, `SetDraftAccount`) unbinds it.

**Local API.** `full` gets `SimpleLogin`, `SetSimpleLogin`,
`RefreshSimpleLogin`, `ListSimpleLoginAliases`, `SimpleLoginAliasOptions`,
`CreateSimpleLoginAlias`, `ToggleSimpleLoginAlias`, `ReverseAliasFor`,
`GetSimpleLoginForward` and `SetDraftSimpleLoginAlias`. `mcp` gets
`ListSimpleLoginAliases` (the cache: no request) and
`SetDraftSimpleLoginAlias` (a draft write, audited like `SetDraftFrom`; the
send that follows stays under `RequestMCPSend` and the user's 通过 MCP 发送
setting). No `mcp` method reaches SimpleLogin. `events.SimpleLoginChanged`
tells the interface to reload.

**The forwarded mail is a mailbox of its account (ADR 0055's mechanism).**
`SimpleLoginView(account, alias)` (`View{Unified: "simplelogin:<account>[:<alias>]"}`)
lists the account's inbox conversations that a believed forward in the
inbox belongs to, of one alias or all. Its mode is one setting for the
integration (`SetSimpleLoginMailbox`: `also`, the default; `only`; `off`),
with ADR 0055's meaning: `only` takes those conversations out of the
account's inbox view and its `Unread` into `Folder.MailboxUnread`, so the
unified inbox and its count keep them; an `only` identity and the
SimpleLogin mailbox share one condition there (`inboxHidden`), so no mail
is counted twice. `SimpleLoginMailboxes` gives the sidebar a row per
account that has such mail and one per alias with mail, each with the
unread of its conversations, from ADR 0055's one pass over the account's
unread inbox mail (`mailboxCounts`, which reads each message's believed
alias with it). As for an identity's mailbox, the view lists its
conversations from a set read once (`slThreads`, driven by
`simplelogin_mail`, which holds forwards only), and the inbox's `only`
exclusion tests each candidate's own conversation (`slThreadOf`). The sidebar
shows the whole row under the account's inbox, beside identity mailboxes,
and the alias rows while it or one of them is open; its menu sets the mode.

**Reverse aliases show as the people.** Lists, conversations and messages
(`fillFromNames`, so every `MessageSummary` reader) get `Via` (alias, real
sender) on a believed forward, whose `FromName` becomes the real sender's
name; `From` stays the reverse alias, so replies, blocks, avatars and every
"is it the user's own" test still see the reverse alias, and a forward is
never the user's mail, even when the real sender is the user's own address.
The reverse aliases in `To` and `Cc` (mail sent from an alias, in Sent and
in conversations) become `Name <address>` of the person, from the cached
contacts and the believed forwards; a conversation's participants and a
saved view's "who it went to" too. Nothing changes while the integration is
off.

**The interface.** Settings › Privacy › SimpleLogin holds the key, the
instance, the switch, the mailbox mode, the mailboxes with their accounts
and the aliases with their on/off switches. The reader marks a forward
"via <alias>" and shows the real sender's address. The compose window's
From menu keeps SimpleLogin short and last: the accounts and identities
come first, then, under a "SimpleLogin" heading, the draft's alias, the
four aliases used last, "Other alias…" (a dialog that filters every alias
by address, name and note as one types) and "New SimpleLogin alias…"
(random, or a prefix and one of SimpleLogin's suffixes, forwarding to the
account). An alias was used when Godwit queued mail from it
(`simplelogin_sent`, kept across refreshes) or when SimpleLogin's latest
activity for it is a reply (`simplelogin_aliases.last_reply_at`): users
with dozens of aliases see the few they write from, and a user who never
did sees only the last two entries. MCP's `list_accounts` lists the
aliases each account can send from, used last first, and
`create_draft`'s `from` takes one.

## Considered Options

- **Aliases as identities** (ADR 0048): an identity's From would be the
  alias, and SimpleLogin would receive nothing: the mail goes straight to
  the recipient, from a server that may not send as the alias's domain, and
  replies to it never pass SimpleLogin again.
- **Reverse aliases written into the draft** (the recipient field shows
  `bob_at_example_org_x@simplelogin.co`): honest about what is sent, but
  the user reads and edits a list of opaque addresses, the contact must be
  made as each address is typed (a request per keystroke pause), and a
  pasted real address would go out as it is unless converted again at send
  time anyway.
- **Trusting the headers alone**: any sender can write
  `X-SimpleLogin-Original-From: PayPal <service@paypal.com>`; a reader that
  showed it as the sender would help phishing, and a forged "reverse
  alias" taken as known would send mail from an alias straight to the
  forger, from the mailbox's address.
- **Looking reverse aliases up in SimpleLogin's contact list at send
  time**: the list is paged (20 per page) and has no lookup by address, so
  an alias with many correspondents would cost many requests per send. The
  mail itself names the reverse aliases of the people in it.
- **A column on `messages`**: the hot insert path and its column list
  (shared with other work) would change for every message, for a mark only
  forwarded mail needs. A table keyed by message id costs nothing for other
  mail and goes with the message (`ON DELETE CASCADE`).

## Consequences

- Schema (fork step `simplelogin`): `simplelogin_mailboxes`,
  `simplelogin_aliases` (cache, SimpleLogin's ids), `simplelogin_contacts`
  (reverse aliases Godwit made or looked up), `simplelogin_mail` (forwarded
  mail by message id, indexes on alias and reverse alias), `simplelogin_drafts`
  (draft → alias); the mailbox mode is in the integration's settings row.
- Sync fetches three more header fields per message; parsing them is a
  header lookup.
- Mail sent from an alias is stored in Sent as it left: From the account,
  To the reverse aliases; it is shown with the people (above).
- The quoted text of a reply carries the reverse alias's display name, which
  is what SimpleLogin wrote; a signature with the account's address in it
  still shows that address (SimpleLogin replaces the mailbox address in the
  body only when the user turned "replace reverse alias" on).
- A self-hosted instance over plain http is allowed only on this computer
  (loopback), as a test setup.
