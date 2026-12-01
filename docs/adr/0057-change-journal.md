---
status: proposed
---

# Change journal

The event bus (`core/events`) is a lossy wake-up: a subscriber that falls 64 events behind loses the oldest, and it did not learn of the loss. Many events also say little about what changed. A label write carried no thread ids, the account status and features writes of a sign-in published nothing, and a few mail events name no account or thread. So the interface cannot trust events to know what to re-read. On each refresh it re-reads the accounts, settings, labels, signatures, address books, sender lists, every account's folder counts, the list and the open thread. On Franklin's real database that is most of the work that queues in front of a click (`docs/perf/PLAN.md`, item P2 of `app-events.md`).

## Decision

- **Core keeps an in-memory change journal** (`core/journal.go`). `events.Bus.Tap` feeds it synchronously, under the bus's lock, from every `Publish`. So it sees every event, in the order the bus took them, and never loses one. It holds ids and flags only. It never reads the database.
- **Each entry is one event's change set**, with a generation one above the last: the account whose row changed, the account whose mail changed, the folder, the thread ids and the message ids the event named, and flags (settings, sender lists, labels, views, signatures, address books, identities, outbox, drafts, models, skills, plugins, MCP, approvals, runs, MCP sends). `classify` maps each event type to its set. A set is never smaller than what changed: an event that names no account sets `AllAccounts` or `AllMail`, and a mail or label event that names no threads sets `AllThreads`. An event type `classify` does not know makes a `Reset`, and a test reads every type in `core/events/bus.go` so a new type gets a case. Notices and commands (sync started or failed, import progress, the tray's commands) change no stored state and add no entry.
- **`Changes(since)` returns the union of the entries after `since`** (`Delta`): sorted id lists, the flags, and the newest generation to ask from next time. It is a `ui`-only method (`rpcbind/bind.go`, `testdata/ui_methods.txt`).
- **`Reset` when the journal cannot answer exactly**: `since` is below the oldest entry the journal still holds, above its newest generation, or an entry after `since` is of an unknown type. Then the client re-reads everything, as every refresh does today. The journal's first generation is the backend's start time in nanoseconds, so `0` and every generation of an earlier backend give `Reset`.
- **Bounds**: at most 4,096 entries and 49,152 ids in all; the oldest entries go first. An event with more than 1,024 thread ids keeps none and sets `AllThreads` (a message list that long is dropped; messages are a hint, threads are the unit). The worst case is under 1 MiB.
- **Publish after commit.** Each write publishes after the commit it reports. Two writers can commit in one order and publish in the other; that is safe. A client that read generation `g` and then re-read the data has every commit up to `g`, and a commit published later gets a later generation, so the client sees it at its next call. Publishing before the commit would not be safe: the client could re-read the old data and never hear of the change again.
- **The bus marks a loss.** When a subscriber's queue drops an event, the first one dropped becomes an `events.Dropped` marker in its place. One marker stands for every loss before it. A subscriber that gets it pulls `Changes`, or re-reads everything.
- **The gaps are closed where they hid state.** The account status, features, `smtp_reauth`, `receive_only`, `send_protocol` and OAuth client writes publish `accounts.changed` with the account id when they change a row. Each such write that a worker repeats is guarded (`AND status IS NOT ?`), so a round that writes the same value publishes nothing. Adding, removing, reordering and editing accounts publish it too, and removing or moving an account to another server also publishes `messages.changed` for its mail. `SetLabel` names its threads and messages. The user's folder writes (local archive folders, folder roles) publish the new `folders.changed`. A sync round's end (`sync.finished`) counts as a change of the account's row and folders, because a round can add folders and no other event names them.

## Considered options

- **A journal in the database** (a table of changes with a rowid cursor, like the plugin hooks' cursor). It would survive a restart, but every write would add a row and a refresh would read it. In memory, a restart is one `Reset`, which costs what every refresh costs today.
- **A lossless bus.** Unbounded queues grow without limit behind a stalled client. A bounded queue must drop, so the client still needs a way to catch up.
- **Events carry all ids and the interface folds them itself.** The interface would still miss what a dropped event said. One union in core serves every client the same way.

## Consequences

- The interface does not use the journal yet (wave 3 of `docs/perf/PLAN.md`). New events reach it now: `accounts.changed` and `folders.changed` refresh it as any other non-mail event does, and `events.Dropped` refreshes it fully. They come only on a real change.
- Some publishers still name fewer ids than they change: `labeler.go`, `rules.go` and `keywordlabels.go` publish `labels.changed` without threads, the security scanner and some `messages.go` writes publish `messages.changed` without threads, and the view writes (`savedview.go`, `deadline.go`) name threads but no account. The journal records these as `AllThreads` or `AllMail`: correct, but the interface then re-reads more. Each one can be made exact later without a change to the journal.
- No schema change, no egress, no upstream schema conflict. `Changes` is a new `core.Service` method of the `ui` role only.
