// Package store is Godwit's SQLite storage layer.
package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/internal/perftrace"
)

// ErrNewerDatabase is returned when the database was written by a newer Godwit.
var ErrNewerDatabase = errors.New("store: database schema is newer than this version")

// DB is Godwit's database: a writer connection (the embedded mygo
// sqlite.DB) and, once Open has migrated, read-only connections beside it
// that Query sends plain SELECTs to by the caller's lane (lanes.go,
// ADR 0054).
type DB struct {
	*sqlite.DB
	lanes   *lanes
	syncMu  sync.Mutex
	syncing int
	closed  sync.Once
	errC    error
}

var isTest = testing.Testing

// Open opens (creating if needed) the database at path and applies pending migrations.
func Open(ctx context.Context, path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// No busy wait in SQLite: retryBusy waits in Go, cancelable and counted.
	raw, err := sqlite.Open(ctx, path, sqlite.OpenOptions{BusyTimeout: -1})
	perftrace.Mark("store.sqlite_open")
	if err != nil {
		return nil, err
	}
	db := &DB{DB: raw, lanes: newLanes(path, raw)}
	if err := db.init(ctx, path); err != nil {
		raw.Close()
		return nil, err
	}
	// After init: the schema no longer changes and the WAL exists, which
	// a read-only connection needs to open.
	if err := db.afterInit(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	return db, nil
}

// afterInit sets the writer's WAL size limit, turns the readers on and
// starts the checkpoint coordinator, for a database in WAL mode.
//
// Two settings stay off on purpose (the fork's perf work, 3C), each measured
// on a copy of the 20% sample of a real database:
//   - No PRAGMA optimize, at open or at close. With the statistics it
//     writes, 43 of the 291 statements of a sync window change plan, and
//     several get worse: about 35 scan server_drafts once per message
//     instead of searching it (cheap while the table is empty, not once
//     server drafts are on, and the statistics would not follow), and
//     the label counts walk every message instead of the labels. The
//     tests pin the plans without statistics (TestHotPlans in core,
//     TestOpenAddsNoPlannerStats).
//   - The readers keep mmap_size = 0 (lanes.go). With 64 MB the RSS
//     after the views grew by 30 MB (file pages 35 to 63 MB) and the
//     window's p95s got no better: a 64 MB map covers the first 64 MB of
//     a multi-gigabyte file, and the readers' caches are dropped at
//     every commit anyway.
func (db *DB) afterInit(ctx context.Context) error {
	rows, err := db.Query(ctx, "PRAGMA journal_mode")
	if err != nil {
		return err
	}
	if len(rows.Values) != 1 || !strings.EqualFold(Str(rows.Values[0][0]), "wal") {
		return nil
	}
	if _, err := db.Query(ctx, fmt.Sprintf("PRAGMA journal_size_limit = %d", walSizeLimit)); err != nil {
		return err
	}
	rows, err = db.Query(ctx, "PRAGMA page_size")
	if err != nil {
		return err
	}
	db.lanes.ready.Store(true)
	db.lanes.startCheckpointer(Int(rows.Values[0][0]))
	return nil
}

// Close stops the checkpoint coordinator, closes the readers, empties the
// WAL with a TRUNCATE checkpoint on the writer, and closes the writer.
// Repeated calls return the first one's error.
func (db *DB) Close() error {
	db.closed.Do(func() {
		l := db.lanes
		l.stopCheckpointer()
		err := l.closeReaders()
		if l.ready.Load() {
			// Best effort: a closing app must not fail on a busy WAL.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if w, aerr := l.wq.acquire(ctx, laneHold, anyConn); aerr == nil {
				l.checkpoint(ctx, "TRUNCATE", true)
				l.wq.release(w)
			}
			cancel()
		}
		db.errC = errors.Join(err, db.DB.Close())
	})
	return db.errC
}

// Query runs one statement and copies its rows. A plain SELECT (no PRAGMA,
// WITH or RETURNING, no last_insert_rowid(), changes() or total_changes())
// runs on a reader of ctx's lane (WithLane): Interactive on I0, I1 or an
// idle U or B, UIBackground on U or an idle B, Background on B. Anything
// else runs on the writer.
//
// With perftrace's SQL trace on, the call is timed, its lane's wait included.
func (db *DB) Query(ctx context.Context, sql string, args ...any) (sqlite.Rows, error) {
	if perftrace.SQLOn() {
		defer perftrace.SQL(ctx, "q", sql, time.Now())
	}
	l := db.lanes
	ro := readOnlySQL(sql)
	if ro {
		lane, method := LaneOf(ctx)
		if rows, err, ok := l.read(ctx, lane, method, sql, args); ok {
			return rows, err
		}
	} else if l.ready.Load() && setsJournalMode(sql) {
		if err := l.closeReaders(); err != nil {
			slog.Default().Warn("could not close the read-only database connections", "err", err)
		}
	}
	var rows sqlite.Rows
	err := l.onW(ctx, sql, !ro, func() error {
		var e error
		rows, e = db.DB.Query(ctx, sql, args...)
		return e
	})
	return rows, err
}

// Execute runs one statement on the writer, after its admission (lanes.go),
// timed as Query is.
func (db *DB) Execute(ctx context.Context, sql string, args ...any) (sqlite.Result, error) {
	if perftrace.SQLOn() {
		defer perftrace.SQL(ctx, "x", sql, time.Now())
	}
	var r sqlite.Result
	err := db.lanes.onW(ctx, sql, true, func() error {
		var e error
		r, e = db.DB.Execute(ctx, sql, args...)
		return e
	})
	return r, err
}

// Transaction runs stmts under BEGIN IMMEDIATE on the writer, after its
// admission (lanes.go), timed as Query is (by its first statement).
func (db *DB) Transaction(ctx context.Context, stmts []sqlite.Statement) ([]sqlite.Result, error) {
	first := ""
	if len(stmts) > 0 {
		first = stmts[0].SQL
	}
	if perftrace.SQLOn() {
		defer perftrace.SQL(ctx, fmt.Sprintf("t%d", len(stmts)), first, time.Now())
	}
	var r []sqlite.Result
	err := db.lanes.onW(ctx, first, true, func() error {
		var e error
		r, e = db.DB.Transaction(ctx, stmts)
		return e
	})
	return r, err
}

// DurableTransaction runs stmts in a Transaction with synchronous = FULL
// (outside tests), syncing the WAL to disk on commit so an OS crash or power
// loss cannot roll back a committed claim before an external effect (ADR 0006,
// ADR 0004) or a row deletion before removing its files or keychain entries.
func (db *DB) DurableTransaction(ctx context.Context, stmts []sqlite.Statement) ([]sqlite.Result, error) {
	done, err := db.fullSync(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return db.Transaction(ctx, stmts)
}

// DurableExecute is Execute with synchronous = FULL (outside tests), as
// DurableTransaction is for Transaction.
func (db *DB) DurableExecute(ctx context.Context, sql string, args ...any) (sqlite.Result, error) {
	done, err := db.fullSync(ctx)
	if err != nil {
		return sqlite.Result{}, err
	}
	defer done()
	return db.Execute(ctx, sql, args...)
}

func (db *DB) fullSync(ctx context.Context) (func(), error) {
	if isTest() {
		return func() {}, nil
	}
	db.syncMu.Lock()
	if db.syncing == 0 {
		if _, err := db.Query(ctx, "PRAGMA synchronous = FULL"); err != nil {
			db.syncMu.Unlock()
			return nil, err
		}
	}
	db.syncing++
	db.syncMu.Unlock()
	return func() {
		db.syncMu.Lock()
		defer db.syncMu.Unlock()
		if db.syncing == 1 {
			// The caller's lane: as Background, a click's durable write would yield to itself.
			if _, err := db.Query(context.WithoutCancel(ctx), "PRAGMA synchronous = NORMAL"); err != nil {
				return
			}
		}
		db.syncing--
	}, nil
}

func (db *DB) init(ctx context.Context, path string) error {
	rows, err := db.Query(ctx, "PRAGMA user_version")
	if err != nil {
		return err
	}
	cur := int(Int(rows.Values[0][0]))
	if cur > len(Migrations) {
		return fmt.Errorf("%w (have %d, know %d)", ErrNewerDatabase, cur, len(Migrations))
	}
	// Tests open a new database per case; OFF skips every fsync. Under WAL,
	// NORMAL is crash-safe and syncs at checkpoints instead of every commit.
	synchronous := "PRAGMA synchronous = NORMAL"
	if isTest() {
		synchronous = "PRAGMA synchronous = OFF"
	}
	// Only a new database takes auto_vacuum as set, and only before WAL
	// writes its header; an older one converts with VACUUM below.
	pragmas := []string{synchronous, "PRAGMA auto_vacuum = INCREMENTAL", "PRAGMA foreign_keys = ON", "PRAGMA journal_mode = WAL"}
	for _, p := range pragmas {
		if _, err := db.Query(ctx, p); err != nil {
			return err
		}
	}
	perftrace.Mark("store.pragmas")
	if cur > 0 && cur < PiMessagesVersion {
		backup(ctx, db, path, cur)
	}
	for v := cur + 1; v <= len(Migrations); v++ {
		todo, err := db.skipForkObjects(ctx, v, Migrations[v-1])
		if err != nil {
			return err
		}
		var stmts []sqlite.Statement
		for _, s := range todo {
			stmts = append(stmts, sqlite.Statement{SQL: s})
		}
		stmts = append(stmts, sqlite.Statement{SQL: fmt.Sprintf("PRAGMA user_version = %d", v)})
		if _, err := db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("store: migration %d: %w", v, err)
		}
	}
	perftrace.Mark("store.migrations")
	if err := db.applyFork(ctx); err != nil {
		return err
	}
	perftrace.Mark("store.fork")
	dropBackups(path, cur)
	err = db.convertAutoVacuum(ctx)
	perftrace.Mark("store.auto_vacuum")
	return err
}

// backup copies the database at path, at schema version cur, to
// path.bak-v<cur> before a migration older versions cannot open; it is
// best effort (no room: no backup) and dropped a version later (dropBackups).
func backup(ctx context.Context, db *DB, path string, cur int) {
	// The copy is the main file alone: the WAL is folded in and emptied first.
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		slog.Default().Warn("could not back the database up", "err", err)
		return
	}
	dst := fmt.Sprintf("%s.bak-v%d", path, cur)
	if _, err := os.Stat(dst); err == nil {
		return // an earlier attempt's: kept as it is
	}
	if err := copyFile(path, dst); err != nil {
		os.Remove(dst) // what this attempt wrote of it
		slog.Default().Warn("could not back the database up", "err", err)
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// dropBackups removes path.bak-v<n> backups once a start begins past n+1
// (cur, the version before migrating): a version later than the migration
// they were taken for has run. Not by the version just migrated to: one
// start that migrates past n+1 would drop the backup it just took.
func dropBackups(path string, cur int) {
	olds, _ := filepath.Glob(path + ".bak-v*")
	for _, f := range olds {
		var n int
		if _, err := fmt.Sscanf(strings.TrimPrefix(f, path+".bak-v"), "%d", &n); err == nil && cur > n+1 {
			os.Remove(f)
		}
	}
}

// convertAutoVacuum turns incremental auto_vacuum on for a database made
// before it was set: a VACUUM, which needs up to twice the file's size free;
// one that fails (no room, say) leaves the database as it was until the
// next open tries again.
func (db *DB) convertAutoVacuum(ctx context.Context) error {
	rows, err := db.Query(ctx, "PRAGMA auto_vacuum")
	if err != nil {
		return err
	}
	if Int(rows.Values[0][0]) == autoVacuumIncremental {
		return nil
	}
	if _, err := db.Query(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
		return err
	}
	if _, err := db.Execute(ctx, "VACUUM"); err != nil {
		slog.Default().Warn("could not convert the database to incremental vacuum", "err", err)
	}
	return nil
}

const autoVacuumIncremental = 2

// Reclaim thresholds, as Codex's: free pages are given back once they are at
// least reclaimMin and reclaimShare of the file, down to what keeps
// reclaimKeep (or reclaimKeepShare) free for reuse.
//
// Reclaim is paced (ADR 0056): after the bodies are compressed, a large
// mailbox has gigabytes to give back, and incremental_vacuum moves one
// page at a time (a few hundred microseconds to milliseconds each on a
// slow disk). A step aims at reclaimBudget and is sized by the last one
// (reclaimBatch to start with, at most reclaimMaxBatch); after each step
// the writer is free at least as long, and at least reclaimPause.
const (
	reclaimMin       = 64 << 20
	reclaimShare     = 0.25
	reclaimKeep      = 16 << 20
	reclaimKeepShare = 0.10
	reclaimBatch     = 64
	reclaimMaxBatch  = 4096
	reclaimBudget    = 20 * time.Millisecond
	reclaimPause     = 30 * time.Millisecond
)

// Reclaim gives free pages back to the file system, in paced steps, when
// enough of the file is free; it stops at ctx's end. It first compresses
// the mail bodies queued since the last pass (bodies_zstd.go), once the
// bodies_zstd backfill is done; while it runs, the backfill compresses.
// It gives pages back either way: a backfill paused on a nearly full disk
// must not keep the file's free pages from the file system.
func (db *DB) Reclaim(ctx context.Context) error {
	if err := db.compressNew(ctx); err != nil {
		return err
	}
	rows, err := db.Query(ctx, "SELECT (SELECT page_size FROM pragma_page_size), (SELECT freelist_count FROM pragma_freelist_count), (SELECT page_count FROM pragma_page_count)")
	if err != nil {
		return err
	}
	size, free, total := Int(rows.Values[0][0]), Int(rows.Values[0][1]), Int(rows.Values[0][2])
	if size == 0 || total == 0 || free*size < reclaimMin || float64(free)/float64(total) < reclaimShare {
		return nil
	}
	keep := max(reclaimKeep/size, int64(float64(total)*reclaimKeepShare))
	step := int64(reclaimBatch)
	for n := free - keep; n > 0 && ctx.Err() == nil; {
		k := min(n, step)
		t := time.Now()
		if _, err := db.Query(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", k)); err != nil {
			return err
		}
		took := time.Since(t)
		n -= k
		step = nextReclaimStep(step, k, took)
		if n > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(max(reclaimPause, took)):
			}
		}
	}
	_, err = db.Query(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
	return err
}

// nextReclaimStep sizes Reclaim's next step from the last one (k pages in
// took): scaled down to fit reclaimBudget after a slow one, doubled after
// a quick full one.
func nextReclaimStep(step, k int64, took time.Duration) int64 {
	switch {
	case took > reclaimBudget:
		return max(1, int64(float64(k)*float64(reclaimBudget)/float64(took)))
	case took < reclaimBudget/2 && k == step:
		return min(reclaimMaxBatch, step*2)
	}
	return step
}
