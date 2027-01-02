---
status: accepted (fork)
---

# A Godwit account: the user's devices stay the same through his own server

A set-up code (ADR 0074) gives a new device what the first one has, once. After that, a label made on the phone is not on
the Mac, and a draft begun on one device cannot go on another. Agents have the same problem: a draft that Hermes
writes on the server reaches no device. The user wants one place, his own server, that reads nothing of it.

## Decision

- **`cmd/godwit-sync` keeps sealed records and compares versions.** It is one static Go binary over one SQLite file. It never
  has a key, and it cannot tell a draft from a label.
- **The engine on each device does the rest**: it seals, compares, merges and asks the user (`core/syncaccount*.go`).
- **Each device holds everything.** The server is a meeting point, not a backup. If it is lost, an empty one
  starts again from any device. If every device is lost, nothing that matters is: the mail is on the mail servers, and
  what was in the account (drafts, signatures, labels, settings) was on each device and in its own backup.
- **Passwords and tokens of mail accounts never go in**, in any scope, sealed or not. A mail account added on one device shows on
  the others as « À connecter ». A set-up code, which goes from device to device, is the way to give the password.
  `TestSyncAccountNoCredentials` opens every record and every file and looks for each credential it planted.

## Keys

- The user's devices share two 32-byte keys, one for each scope. HKDF-SHA256 makes three from each: one to seal, one to name
  records and one that marks the key for the server.

| Scope | Holds | Who has the key |
|---|---|---|
| `shared` | mail accounts (name, address, provider, default signature), identities, signatures, drafts and their files | the user's devices, a program's Godwit |
| `private` | labels, views, their order, the default account, settings, trusted and blocked senders, each account's AI profile, the addresses and keys of his own servers (push relay, archive) | the user's devices |

- **A key to join with** is `gs1.<code>[.<shared key>[.<private key>]]`. The code works once, for 15 minutes. `godwit-sync enrol` gives
  the code alone: the first device makes both keys. Every later key comes from a device that is in, since nobody
  else knows the keys. A program's key has the shared one only, and only a program's Godwit takes it.
- The set-up code of ADR 0074 carries such a key, so the iPhone joins by itself.
- The device makes its own token. The server keeps its SHA-256, and a join whose answer was lost works again with the same
  key from the same device.
- The keys and the token are in the keychain, and `Redact` hides them.

## The seal

Each record is AES-256-GCM with a random nonce, bound to its scope, its id and its version. So the server cannot:

- **read**: ids are an HMAC of what they name, and device names are sealed. It sees sizes, times, which device wrote, and how
  many records there are.
- **swap** two records, or give one under another version: it does not open.
- **go back** to an older version: each device remembers the version it had, puts its own back, and says so
  (`Problem` "damaged").

A device takes a record only in the scope that its kind belongs to. So a program's Godwit, which has the shared key, cannot write
a setting or the address of a server, and a device never puts one where a program reads it.

It can refuse, or keep silent about what is new. Nothing in a design with a server prevents that, and the page shows
when it last answered.

## An exchange

Every thing that travels has a row in `sync_records`. An exchange looks at what changed here since the last one, reads what
changed there, settles the two, and writes the rest. **Nobody else in core says what it changed**: the look compares
hashes, so a change made by any code, before any crash, is found. Events only make it look sooner.

- A write holds only on the version it was made from (compare and swap). The second of two devices is told, and settles.
- Each record counts, for each device, the writes it was made from. So a device knows its own write whose answer was
  lost, and an edit from a copy that already had the other's text is no conflict.
- A change leaves 1.5 s after the last one, and 4 s after the first at most. It reaches the others through a request that waits at
  the server (50 s). With nothing new, a background round is one small request.
- Offline, all that changes waits. `Pending` says how much.
- A restored server has another epoch, or is behind what a device wrote there: the devices compare everything again and put back what is newer.
- A device that was put back from its own backup finds more writes of its own than it knows of, and takes them as another's.
- Deleted records stay as tombstones, without their text. Files that no record names go after a day.

## Two devices changed the same thing

- **Anything but a draft**: the last one wins, for each label, view, signature, identity and setting on its own. The time is the server's
  clock, which each device compares its own with, so a phone that is an hour late loses nothing by it.
- **A draft becomes two drafts**, on every device. The user is told and throws one away. This is the rule of
  ADR 0050 for another mail app. Text is never merged: two halves of two sentences are worse than two drafts.
- **Two things that got one name.** Of two labels, one gets a number after its name, the same one on every device. Of two identities
  with the same name and address, one goes and the other keeps its drafts.
- **A deletion travels, but not over a change.** A draft that was deleted on one device and edited on another comes back.

## Who sends

A mail that leaves twice cannot be taken back, so this rule comes first: **a draft is sent by one device.**

1. While a draft waits in a device's outbox, its record says so. It is read-only on the others (`SendingFrom`,
   `ErrDraftElsewhere`).
2. Before the mail leaves, its device asks the account for it: a write on the version it knows. The server gives
   it to one device. The other one stops, and its item leaves the outbox.
3. No answer: the mail waits 30 s, then it fails as `unconfirmed`, and the user says whether to send it all the same.
   Nothing leaves before he does.
   A large file that is not on the server yet holds up nothing: the record first says who sends, and the file follows if the mail does not leave.
4. A draft that no other device ever had asks nobody. So a mail written offline and sent on a bad network goes as before.
5. The leave is for one minute. A device that slept or stopped asks again.

The user can take a draft back from a device that is lost or asleep (`TakeDraftBack`). If that one had begun to send, he is
told that the mail may have left, and decides.

| What goes wrong | What happens |
|---|---|
| Two devices send the same draft before they hear of each other | The first to ask sends. The other stops and says so; if it had more text, that stays as a draft |
| The answer to a leave is lost | It asks again and recognises its own write |
| The device stops after the leave, before the mail | It asks again. If the user took the draft back meanwhile, it stops |
| The device stops after the mail, before it said so | The item is `send_uncertain`, as without an account. The others show that it may have left |
| A device leaves the account with mail in its outbox | It tells the others that those drafts are its own, and sends them. If it cannot tell them, the user decides |
| A device is removed with mail in its outbox | Nothing leaves. The user decides, on that device |
| The keychain is locked | The mail waits with the account |

One case is left, and it cannot be excluded: a mail whose SMTP answer was lost may or may not have left, whatever the
account says. The user is asked, as he was before (`send_uncertain`).

## The first meeting

- What both have by the same name becomes one: the label "Clients", the address of an identity, a signature, a view, and a draft
  by its copy on the mail server.
- **A device that comes back** (it left, or was removed) brings what it had. Drafts that still say the same are one draft. One that
  changed meanwhile stays beside the other. One that was sent or deleted elsewhere meanwhile comes back with it, since nobody
  told that device.
- The account wins over a device that joins, except that **a phone's own values are marked as nobody's choice** (`Weak`), so a phone
  that joins first does not put its defaults on the Mac.
- A label that Godwit makes by itself, and that the user deleted on the first device, stays deleted on the next.

## The copies on the mail server

ADR 0050 keeps a copy of each draft in the account's Drafts folder. Two devices that each kept one would double every draft.
So **one device keeps them for each mail account** (record kind `copies`): the first to ask, a computer rather than a phone, and another one once
it left. The Message-ID of a copy starts with the draft's own name, so the other devices know it and do not show it
as a second draft. The owner removes what an earlier owner left.

## Removing a device

The server forgets its token and every key to join with that is not used yet, and its waiting request ends at once. It stops, forgets the keys and says so. It keeps what it has: nothing can be erased
from a phone that is in other hands, so the dialog says to change the mail passwords.

The keys do not change. So a removed device that also had a copy of the server's database could read what came after it left.
To change them: `godwit-sync reset --yes`, then join each device again.

A device whose keychain entry is gone (restored from a backup) cannot come back by itself. It says that it is no longer in
the account, and the user removes its old entry from the list.

## The Godwit of a program

`godwit --headless --peer` is the same engine for an agent on a server (`core.Options.Peer`).

- It has the shared scope: accounts as names, identities, signatures, drafts. No password, no mail, no fetch, no send (`ErrPeer`).
- Its MCP server has draft tools and nothing else (`mcpserver/peer.go`). No tool sends: the user does, from a device (ADR 0003, ADR 0043).
- It answers mail from the user's archive (`DraftArchivedAnswer`, ADR 0075), since it has none of its own. Only a peer may: on the
  user's devices, nothing asks the archive without his click.
- **Who wrote a draft** is `Draft.Program`, next to ADR 0043's mark: the name that the MCP client gives in `initialize`, cleaned and
  cut at 40 characters, or the one name of `--program`. It is a label for the user and proves nothing.
  Wit and plugins give none. The first program that writes in a draft names it.
- The Mac and the phone show these drafts as « Préparés par Hermes ».

It takes 60 MB of memory at rest, of which 19 MB are its own and the rest is the binary's. The server takes 13 MB.
How to install both: docs/godwit-account.md.

## Checked by a storm

`core/syncaccount_storm_test.go` has two or three engines on a real server do what users do, in a random order: write, delete and send the same drafts,
undo, take back, change settings, leave and come back, with wrong clocks, offline, with requests and answers that get
lost, and with devices that stop anywhere. In the end every device has the same. Each word that was written is in a draft, in a
mail that left, or was deleted by someone who saw it. No draft left twice, unless the user was told that it could.
Two smaller storms do the same with labels that want the same few names, and with signatures, identities and views. They end
with the same on every device and nothing that waits.

## Considered

- **iCloud (CloudKit).** No server to run, but no Linux, no Windows and no Hermes, and an entitlement that a fork's build does not have.
- **The mail server as the meeting point** (a folder of hidden mails, as ADR 0076 does for snooze). It is good for one fact about one
  mail. For settings and drafts it is slow, each provider has its own limits, and the accounts would have to choose one among
  them.
- **A CRDT for the text of a draft.** One person writes, on one device at a time. Two drafts side by side are rare and clear.
- **Syncing the SQLite file.** Rows name folders and messages by local ids, and the file holds the mail.
- **The server decides the merges.** It would have to read.
- **A lock on a draft while it is open.** A phone in a tunnel would keep the lock, or lose it without knowing.
- **New keys at each removal.** Every device would have to seal everything again, and the offline ones would be out.
