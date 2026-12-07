package core

import (
	"context"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/godwit-email/godwit/core/store"
)

// The backfills (store.Backfills; the body move of ADR 0055) run in the
// background after Open, one short transaction at a time, so a click
// waits for at most one batch. A batch aims at backfillBudget of work and
// carries at most backfillBytes of data; the row count adapts to the time
// the last batch took. The pause after a batch is at least as long as the
// batch, so a backfill never holds the database more than half the time.
const (
	backfillBudget  = 20 * time.Millisecond
	backfillBytes   = 2 << 20
	backfillMaxRows = 256
	backfillPause   = 30 * time.Millisecond // the least pause between two batches: other statements run
	backfillRetry   = time.Minute           // after an error, or while the disk is full
	backfillMinFree = 512 << 20             // a batch needs about its own size and the WAL: stop well before full
)

// startBackfills runs every pending backfill to its end, or until the
// service closes; the next start goes on from where it stopped.
func (s *Service) startBackfills() {
	ctx, end, err := s.begin(context.Background(), 0)
	if err != nil {
		return
	}
	go func() {
		defer end()
		for _, b := range append(store.Backfills[:len(store.Backfills):len(store.Backfills)], forkBackfills...) {
			s.runBackfill(ctx, b)
		}
	}()
}

func (s *Service) runBackfill(ctx context.Context, b store.Backfill) {
	log := slog.Default().With("backfill", b.Name)
	state, err := s.db.BackfillState(ctx, b.Name)
	if err != nil || state != store.BackfillPending {
		return
	}
	dir := ""
	if path, err := s.db.Path(ctx); err == nil && path != "" {
		dir = filepath.Dir(path)
	}
	log.Info("backfill: rewriting data in the background")
	var (
		start       = time.Now()
		rowsDone    int
		bytesDone   int64
		batches     int
		rows        = 32
		diskWarned  bool
		errorWarned bool
	)
	for {
		if dir != "" {
			if free, ok := freeBytes(dir); ok && free < backfillMinFree {
				if !diskWarned {
					log.Warn("backfill: paused, the disk is almost full", "free_mb", free>>20)
					diskWarned = true
				}
				if !sleepCtx(ctx, backfillRetry) {
					return
				}
				continue
			}
		}
		t := time.Now()
		res, err := b.Step(ctx, s.db, store.Batch{Rows: rows, Bytes: backfillBytes})
		took := time.Since(t)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !errorWarned {
				log.Warn("backfill: a batch failed; trying again later", "err", err)
				errorWarned = true
			}
			if !sleepCtx(ctx, backfillRetry) {
				return
			}
			continue
		}
		batches++
		rowsDone += res.Rows
		bytesDone += res.Bytes
		if !res.More {
			log.Info("backfill: done", "rows", rowsDone, "mb", bytesDone>>20, "batches", batches, "took", time.Since(start).Round(time.Millisecond))
			return
		}
		rows = nextBatchRows(rows, res, took)
		if !sleepCtx(ctx, max(backfillPause, took)) {
			return
		}
	}
}

// nextBatchRows is the row count of the next batch: scaled down to fit
// backfillBudget after a slow one, doubled after a quick one that the byte
// limit did not cut.
func nextBatchRows(rows int, res store.BatchResult, took time.Duration) int {
	switch {
	case took > backfillBudget:
		rows = max(1, int(int64(rows)*int64(backfillBudget)/int64(took)))
	case took < backfillBudget/2 && res.Rows >= rows && res.Bytes < backfillBytes/2:
		rows = min(backfillMaxRows, rows*2)
	}
	return rows
}

// sleepCtx waits d, false when ctx ends first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
