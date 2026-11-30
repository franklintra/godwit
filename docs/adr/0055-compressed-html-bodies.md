---
status: proposed
---

# Compressed HTML bodies

After ADR 0053 the mail bodies live in `message_bodies`. On a real mailbox (63,320 messages) they are 2.4 GB, and the HTML bodies are most of it: about 35 KB a mail against 4 KB of text. The file stays near 4 GB, and the OS page cache holds less of it.

## Decision

- **The fork stores `message_bodies.body_html` as a zstd frame**: klauspost's `zstd` at level 3 (`SpeedDefault`), a 1 MB window, a checksum. The value's type is its format: TEXT is plain HTML, a BLOB that starts with the zstd magic number (`28 B5 2F FD`) is a frame. No flag column. A body is compressed only from 128 bytes and only when the frame saves at least an eighth.
- **`body_text` stays TEXT.** SQL reads it: the full-text triggers, rule previews (`LIKE`, `instr`), the mass-mail check. It is about a tenth of the bodies.
- **Go reads every body with `store.BodyString`**, which decompresses a frame (one shared decoder). No reader changes. SQL may only return `body_html`: `TestBodiesNoSQLOnHTML` fails on a statement that compares, searches or measures it, and on `bodyHTML` used other than alone in a select list.
- **Writers do not change.** The sync, the local import and the safety triggers store plain HTML. Two triggers on `message_bodies` (`message_bodies_zstd_ai`, `message_bodies_zstd_au`) put the id of each plain HTML body of 128 bytes or more in a queue table, `message_bodies_plain(message_id, seq)`, and count the writes in `seq`. Any writer and any id: a body fetched later for an old message is queued too. `Reclaim` (every 10 minutes) compresses the queue; at the next start, `Ensure` sees a queue that is not empty and starts a pass that only compresses it.
- **A fork rewrite, `fork.bodies_zstd`**, after `fork.bodies`. `Ensure` creates the queue and its triggers, and records the last `message_id` at that time. The feed puts the plain rows up to that id in the queue, a fixed count of row headers a batch (on a stock database `message_bodies` is new, so the feed has nothing to do: the body move fills the queue through the triggers). A batch takes queued ids, compresses their HTML in Go outside the transaction, then writes in one short transaction each frame only if the row still holds the value the batch read, and takes each id off the queue only if its `seq` did not change. A body written meanwhile is kept and stays queued. When the feed is done and the queue empty, the same rewrite gives the freed pages back in `incremental_vacuum` steps (8 pages a row of the batch budget), down to `Reclaim`'s rule, at most 64 MB. `Reclaim` keeps its own rule (10 % of the file) and does nothing while the rewrite runs. A missing trigger (put back by `Ensure`) starts the feed again. A new database (no mail yet) has nothing to compress or give back: its rewrite is done at the first `Open`, and its mail goes through the queue.
- **`godwit fork-undo bodies_zstd`** writes every frame back as plain TEXT, byte for byte. `fork-undo bodies` runs it first.

## Considered options

- **Compress `body_text` too.** About 200 MB more, but SQL could no longer read it.
- **A trained dictionary.** About 12 % smaller again, but a stored artifact with versions to keep.
- **Compress in the writers.** It changes the sync's hot path and the safety triggers, and new mail is read soon after it comes in.
- **A full `VACUUM` to give the space back.** It writes the whole file through the WAL, needs twice its size free and holds the writer for minutes.

## Consequences

- The file of the real mailbox shrinks from about 4 GB to about 2.2 GB after the rewrite (measured: storage study; see PR notes for the app's run).
- A body read decompresses: about 0.1-0.3 ms for a mail, a few ms for the largest.
- New mail stays plain for up to 10 minutes (or until the next start). Each body write also writes one small queue row.
- Stock Godwit, or a fork build without this rewrite, shows a frame's bytes as the HTML: run `godwit fork-undo bodies` (or `bodies_zstd`) first.
- One fork table and two fork triggers more. `fork-undo bodies_zstd` drops them.
- No egress, no new `core.Service` method, no Local API or MCP change.
