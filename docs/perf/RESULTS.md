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
