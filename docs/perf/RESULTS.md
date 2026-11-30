# Performance results

Measured on the VPS with `scripts/perfbench/run.sh`. Result files are in
`/home/dev/godwit-bench/results/` on the VPS. The plan is in `docs/perf/PLAN.md`.

## Wave 1 merged (2026-11-30)

perf/arch after merging perf/store-lanes (1A), perf/bodies-table (1B) and perf/reader-open (1C), at
7bf4a4e. One real-DB run (`-db`, `-runs 3`), against the base perf/arch b0eb5b9.

- Base: `arch_base_realdb-20261129-161332.json`
- Merged: `w1_merged_realdb-20261130-105808.json`

Window during the 10k-message sync, ms p50/p95:

| metric | base | merged |
|---|---|---|
| message_open | 95/184 | 0/11 |
| view_switch | 257/13,610 | 103/14,163 |
| view.saved_reply | 494/1,626 | 185/499 |
| new_message | 103/351 | 39/82 |
| new_draft | 37/203 | 23/73 |
| thread_deadline | 37/117 | 24/46 |
| avatars | 255/499 | 57/71 |
| scroll | 3,922/5,545 | 3,024/3,045 |

Other metrics:

| metric | base | merged |
|---|---|---|
| sync during the window (msg/s) | 35.5 | 48.7 |
| sync in the contention part (msg/s) | 74.1 | 84.9 |
| RSS first_list / after_views / idle_end / peak (MB) | 67 / 92 / 105 / 117 | 65 / 95 / 121 / 126 |
| WAL max / end in the window (MB) | not measured | 87.9 / 33.6 |
| first open of the copy, to the first list (ms, median) | 9,192 | 7,952 |
| fork steps and rewrite Ensure on the first open (ms) | 1.4 | 15 |
| warm open, to the first list (ms) | 1,255 | 343 |

Body move (premove phase, 3 fresh copies, app idle): done in 4 min 52 s, 5 min 23 s and 5 min 32 s;
WAL peak 6 MB; file 3,973 MB to 4,091 MB (+3.0 %).

Notes:

- message_open is 0 ms at p50 because the prefetch has the next mail ready before the click.
- view_switch p95 comes from the starred view's first, cold switches (26.3 s and 22.8 s; base 26.8 s
  and 14.0 s). The other views are fast. Wave 2A (counts-indexes) fixes the starred list.
- RSS peak is 9 MB higher than the base (target in the plan: 122 MB). The reader connections of the
  lanes keep their own page caches.

## Wave 2 merged (2026-11-30)

perf/arch after merging perf/counts-indexes (2A, 754d534), perf/background-chunks (2B, 6827df9),
perf/bodies-zstd (2C, e81ca1b) and perf/change-journal (2D, ddd161f) on top of 9296703. No merge had a
conflict. Checks on the VPS: gofmt, `go tool mygo i18n check`, `go build ./...`, `go vet` (core,
rpcbind, mcpserver, webui, app, cmd, scripts/perfbench), the FORK.md test suites, `go test ./core/mailsync
./core/events ./scripts/perfbench`, the packages' focused and equivalence tests in `./core`, web
typecheck and vitest (compose, mcp): all pass.

One sample-DB run and one full real-DB run (`-db`, `-runs 3`), each against the wave 1 run on the same
database:

- Sample base: `w1_sample-20261130-162300.json`; merged: `arch_w2_sample-20261130-212055.json`
- Real base: `w1_merged_realdb-20261130-105808.json`; merged: `arch_w2_realdb-20261130-213440.json`

Real DB, window during the 10k-message sync, ms p50/p95:

| metric | wave 1 | wave 2 |
|---|---|---|
| message_open | 0/11 | 0/9 |
| view_switch | 103/14,163 | 74/179 |
| view.starred | 1,636/25,072 | 35/50 |
| view.saved_reply | 186/500 | 174/185 |
| new_message | 39/82 | 21/74 |
| new_draft | 23/73 | 8/64 |
| thread_deadline | 25/47 | 25/58 |
| avatars | 57/71 | 47/65 |
| scroll_work | 25/46 | 23/58 |
| palette_find (no text, one run) | 25,825 | 1,521 |

Real DB, other metrics (medians):

| metric | wave 1 | wave 2 |
|---|---|---|
| sync during the window (msg/s) | 48.7 | 85.1 |
| sync in the contention part (msg/s, one run) | 84.9 | 70.6 |
| interactive writes behind background in the window (count / ms) | 35 / 1,532 | 29 / 725 |
| WAL max / end in the window (MB) | 87.9 / 33.6 | 51.7 / 33.6 |
| hot starred list (ms) | 85 | 5 |
| cold open, to the first list (ms) | 7,212 | 1,538 |
| warm open, to the first list (ms) | 343 | 328 |
| first open of the copy, to the first list (ms) | 7,952 | 28,462 |
| fork steps on the first open (ms) | 15 | 27,108 |
| RSS first_list / after_views / idle_end / peak (MB) | 65 / 95 / 121 / 126 | 62 / 103 / 119 / 128 |
| premove: move / compress / total (s) | - / - / 323 | 282 / 244 / 526 |
| premove: WAL peak (MB) | 6.2 | 7.0 |
| free pages after compression, before Reclaim (MB) | - | 1,828 of 4,092 |

Sample DB, the same comparison (medians, ms unless noted): view.starred p95 3,483 to 38; hot starred
22 to 2; cold open to the first list 2,566 to 1,324; window sync 85.7 to 80.0 msg/s, contention-part
sync 89.3 to 99.0 msg/s; fork steps on the first open 14 to 6,847; RSS idle_end 102 to 114 MB, peak
110 to 121 MB; the other window probes inside noise.

Notes:

- The starred view, the starred count in the boot (cold open) and the palette were the large costs
  left after wave 1. 2A removes them on the real DB.
- First open after the upgrade: the 2A `starred-indexes` fork step builds its partial index
  synchronously, 27 s on the real DB (plan target: <= 10 s) and 7 s on the sample. It runs once per
  database, then every open is faster than before. All packages stay merged, but this step should
  move to a background rewrite (like the body move) before Ship.
- 2C compresses about 1.8 GB of pages free on the real copy; `Reclaim` gives them back later in
  paced passes, which premove does not wait for, so the file size after reclaim is not measured here.
- RSS: after_views is 8 MB higher on the real DB and the sample's idle_end is 12 MB higher (plan:
  +2 MB for 2C); the real DB's idle_end is 2 MB lower. The runs disagree, so it needs a fixture
  `mem` run (5 runs) to settle.
- The contention-part sync rate is one run per side and moved in opposite directions on the two
  databases (real 84.9 to 70.6, sample 89.3 to 99.0): noise until a repeat says otherwise.
