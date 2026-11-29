---
status: proposed
---

# Compressed HTML bodies

After ADR 0053 the mail bodies live in `message_bodies`. On a real mailbox (63,320 messages) they are 2.4 GB, and the HTML bodies are most of it: about 35 KB a mail against 4 KB of text. The file stays near 4 GB, and the OS page cache holds less of it.

## Decision

- **The fork stores `message_bodies.body_html` as a zstd frame**: klauspost's `zstd` at level 3 (`SpeedDefault`), a 1 MB window, a checksum. The value's type is its format: TEXT is plain HTML, a BLOB that starts with the zstd magic number (`28 B5 2F FD`) is a frame. No flag column. A body is compressed only from 128 bytes and only when the frame saves at least an eighth.
- **`body_text` stays TEXT.** SQL reads it: the full-text triggers, rule previews (`LIKE`, `instr`), the mass-mail check. It is about a tenth of the bodies.
- **Go reads every body with `store.BodyString`**, which decompresses a frame (one shared decoder). No reader changes. SQL may only return `body_html`: `TestBodiesNoSQLOnHTML` fails on a statement that compares, searches or measures it, and on `bodyHTML` used other than alone in a select list.
- **Writers do not change.** The sync, the local import and the safety triggers store plain HTML. A later pass compresses it: at the next start (`Ensure` sees plain rows past the cursor and starts the rewrite again), or in `Reclaim` (every 10 minutes).
- **A fork rewrite, `fork.bodies_zstd`**, after `fork.bodies`. A batch reads plain rows past its cursor, compresses them in Go outside the transaction, then writes them in one short transaction, each row only if it still holds the value the batch read: a body that changed meanwhile is kept. When no plain row is left, the same rewrite gives the freed pages back in `incremental_vacuum` steps sized to the batch budget, down to what `Reclaim` keeps for reuse. `Reclaim` keeps at most 64 MB free now (it kept 10 % of the file, 400 MB here). `Reclaim` does nothing while the rewrite runs.
- **`godwit fork-undo bodies_zstd`** writes every frame back as plain TEXT, byte for byte. `fork-undo bodies` runs it first.

## Considered options

- **Compress `body_text` too.** About 200 MB more, but SQL could no longer read it.
- **A trained dictionary.** About 12 % smaller again, but a stored artifact with versions to keep.
- **Compress in the writers.** It changes the sync's hot path and the safety triggers, and new mail is read soon after it comes in.
- **A full `VACUUM` to give the space back.** It writes the whole file through the WAL, needs twice its size free and holds the writer for minutes.

## Consequences

- The file of the real mailbox shrinks from about 4 GB to about 2.2 GB after the rewrite (measured: storage study; see PR notes for the app's run).
- A body read decompresses: about 0.1-0.3 ms for a mail, a few ms for the largest.
- New mail stays plain for up to 10 minutes (or until the next start).
- Stock Godwit, or a fork build without this rewrite, shows a frame's bytes as the HTML: run `godwit fork-undo bodies` (or `bodies_zstd`) first.
- No egress, no new `core.Service` method, no Local API or MCP change.
