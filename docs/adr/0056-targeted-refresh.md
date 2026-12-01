---
status: proposed
---

# Targeted refresh

Before this change, every refresh of the interface re-read everything after an event: the accounts, the settings,
the labels, the signatures, the identities, the address books, the sender lists, the task models, the folder counts
of every account, the whole range of the list that was loaded, and the open thread. A click on a mail also re-read
the list, because a route change re-reads the view. During a sync, these reads ran every second and queued in front
of the user's clicks (`docs/perf/PLAN.md`, item P2 of `app-events.md`). The change journal (ADR 0054) now tells what
changed since a generation.

## Decision

- **Each reader of the interface's state keeps its own generation**: the load (`App.loadSince`), the mail list
  (`mailPage.listSince`) and the reader (`mailPage.readerSince`). At the start of its read, off the UI thread, it asks
  `Changes(since)`, reads only what the answer names, and keeps the answer's generation when the read succeeds. A
  failed or dropped read keeps the old generation, so the next answer is a superset.
- **The events the interface takes are read as the journal reads them** (`changes.addEvent`) and added to what each
  reader asks. In production this adds nothing. It keeps an event that names no thread a full re-read, also when no
  journal answers (an older backend returns an error, and the interface then reads everything as before).
- **The load reads** the accounts and settings always (they are cheap), the folders of the accounts whose mail or
  row changed, the labels after a mail or label change, and the signatures, identities, address books, sender lists
  and task models only after a change of their kind. What it does not read stays as the last load read it.
- **The list re-reads only the rows of the changed threads** with the new `ThreadRows(view, ids)` (`core/threadrows.go`):
  ListThreads's own query with `t.id IN (…)`, so membership and order follow the same SQL. The interface merges the
  rows into the range it has loaded (`mergeRows`): a changed thread leaves, and its new row goes in at its place. When
  a cursor is left, a row that now sorts after the last loaded row is left for the next page. New mail needs no extra
  check for a newer first row: its thread is in the change. When nothing a row shows changed, the list reads nothing,
  so a click on a mail no longer re-reads the list.
- **A thread merge names the deleted threads too.** When new mail joins threads, mailsync merges them into the
  smallest id and deletes the others. `MessagesChanged` then names the deleted ids as well as the kept one, so
  `ThreadRows` (which leaves out missing ids) drops their rows, and an open deleted thread is read again.
  `MessageReceived` still names only the kept thread.
- **The open thread is read again only when the change names it**, or when something every thread shows changed
  (settings, identities, address books, an unnamed set of threads).
- **Everything is read again** after a Reset, a new view, an explicit reload (a user action), a refresh while another
  page showed, a change of the accounts' addresses, a change of settings, identities or address books, a change that
  names no threads, more than 2,000 changed threads, and in the flat message list or a saved view (they keep their
  own rules).
- **A refresh's reads send the lane hint `ui-background`** (ADR 0052), so they yield to the user's clicks. A view
  switch and an explicit reload stay interactive.
- **A mark read made here patches the counts at once** (`patchRead`): the folders', accounts', inboxes' and starred
  unread counts and the list row. The refresh after the write reads the real values. A failed write reads everything
  again.

## Considered options

- **Re-read the range with a cheaper query.** It still reads every loaded row and its labels after each event.
- **Patch rows from the event's ids without reading.** Events do not carry the row's content, and the order and the
  membership depend on SQL that the interface would have to copy.

## Consequences

- The counts' timing does not change (`countsEvery`, `writeCountsEvery`); each count read reads less.
- `ThreadRows` is a new `core.Service` method of the `ui` role only.
- The saved views' rows and badges still follow their own rules (`viewUnchanged`, `rowsDue`); a reply-status cache can
  make them targeted later.
