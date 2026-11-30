//go:build linux

package main

import (
	"context"
	"crypto/sha3"
	"encoding/binary"
	"fmt"
	"hash"
	"log"
	"math"
	"path/filepath"
	"syscall"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/store"
)

// The fork rewrites (FORK.md, "Fork rewrites"; ADR 0053) move data in
// the background after the build's first open of a database: on a copy
// of a stock database, the mail bodies to message_bodies. A copy is
// measured once they are done (premove), so no part measures the move by
// accident; the migrate part measures the interface during the move, and
// the killmove part kills the backend in the middle of it.

// rewriteWatch samples a copy while its rewrites run: their state, the
// WAL's size, the main file's size. Its connection runs one short
// statement at a time, so it holds no snapshot that would stop a
// checkpoint. It notes when each phase (rewritePhase) is first seen, the
// WAL's peak in each, and the pages at the start of each.
type rewriteWatch struct {
	db      *sqlite.DB
	path    string
	walPeak int64
	phase   string
	at      map[string]time.Time
	walBy   map[string]int64
	pagesAt map[string][2]int64 // page_count and freelist_count, bytes
}

func watchRewrites(ctx context.Context, path string) (*rewriteWatch, error) {
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		return nil, err
	}
	return &rewriteWatch{db: db, path: path, at: map[string]time.Time{}, walBy: map[string]int64{}, pagesAt: map[string][2]int64{}}, nil
}

// The phases of the fork rewrites, in order: the body move (fork.bodies),
// the compression of the HTML bodies, the reclaim of the pages it freed
// (both fork.bodies_zstd), then done.
const (
	phaseMove     = "move"
	phaseCompress = "compress"
	phaseReclaim  = "reclaim"
	phaseDone     = "done"
)

var phases = []string{phaseMove, phaseCompress, phaseReclaim, phaseDone}

// rewritePhase is the copy's phase, read from meta.
func rewritePhase(ctx context.Context, db *sqlite.DB) (string, error) {
	r, err := db.Query(ctx, `SELECT
		(SELECT value FROM meta WHERE key = 'fork.bodies'),
		(SELECT value FROM meta WHERE key = 'fork.bodies_zstd'),
		(SELECT value FROM meta WHERE key = 'fork.bodies_zstd.reclaim')`)
	if err != nil {
		return "", err
	}
	v := r.Values[0]
	for _, rw := range store.ForkRewrites {
		if rw.Name != "bodies" && rw.Name != "bodies_zstd" {
			return "", fmt.Errorf("perfbench does not know the phases of fork rewrite %s", rw.Name)
		}
	}
	switch {
	case store.Str(v[0]) != store.RewriteDone:
		return phaseMove, nil
	case len(store.ForkRewrites) < 2 || store.Str(v[1]) == store.RewriteDone:
		return phaseDone, nil
	case store.Str(v[2]) == "1": // zstdFed; "2" is a later pass that only compresses
		return phaseReclaim, nil
	}
	return phaseCompress, nil
}

// poll samples the WAL and says whether every rewrite is done.
func (w *rewriteWatch) poll(ctx context.Context) (bool, error) {
	wal := fileSize(w.path + "-wal")
	w.walPeak = max(w.walPeak, wal)
	ph, err := rewritePhase(ctx, w.db)
	if err != nil {
		return false, err
	}
	if _, seen := w.at[ph]; !seen {
		w.at[ph] = time.Now()
		if r, err := w.db.Query(ctx, "SELECT (SELECT page_count FROM pragma_page_count) * (SELECT page_size FROM pragma_page_size), (SELECT freelist_count FROM pragma_freelist_count) * (SELECT page_size FROM pragma_page_size)"); err == nil {
			w.pagesAt[ph] = [2]int64{store.Int(r.Values[0][0]), store.Int(r.Values[0][1])}
		}
	}
	w.phase = ph
	w.walBy[ph] = max(w.walBy[ph], wal)
	return ph == phaseDone, nil
}

func (w *rewriteWatch) close() { w.db.Close() }

// waitRewrites polls until every rewrite is done, the backend exits or
// limit passes.
func waitRewrites(ctx context.Context, b *backend, w *rewriteWatch, limit time.Duration, between func() error) error {
	end := time.Now().Add(limit)
	for {
		done, err := w.poll(ctx)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		select {
		case err := <-b.exited:
			b.exited <- err
			return fmt.Errorf("backend exited during the move (%v); log:\n%s", err, redact(tail(b.logPath, 20)))
		default:
		}
		if time.Now().After(end) {
			return fmt.Errorf("the rewrites were not done after %s", limit)
		}
		if between != nil {
			if err := between(); err != nil {
				return err
			}
		} else {
			time.Sleep(250 * time.Millisecond)
		}
	}
}

// recordMove adds a move's numbers under prefix: its time, the WAL's peak,
// and the main file's growth from before to after (the backend stopped,
// its WAL folded in); then the time, the WAL's peak and the pages at the
// start of each phase the watcher saw (move, compress, reclaim).
func recordMove(rep *report, prefix string, start, stop time.Time, w *rewriteWatch, before, after int64) {
	took := stop.Sub(start)
	rep.add(prefix+".time_to_done_s", "s", "lower", "backend start to every fork rewrite done (the body move, the compression, the reclaim), the interface idle", took.Seconds())
	rep.add(prefix+".wal_peak_mb", "MB", "lower", "largest WAL seen during the rewrites (sampled every 250 ms)", float64(w.walPeak)/1e6)
	rep.add(prefix+".file_growth_mb", "MB", "lower", "main file after the rewrites minus the copy before its first open", float64(after-before)/1e6)
	rep.add(prefix+".file_after_mb", "MB", "lower", "main file after the rewrites (the backend stopped)", float64(after)/1e6)
	if before > 0 {
		rep.add(prefix+".file_growth_pct", "%", "lower", "the same, in % of the copy", 100*float64(after-before)/float64(before))
	}
	for i, ph := range phases[:len(phases)-1] {
		at, seen := w.at[ph]
		if !seen {
			continue
		}
		if i == 0 {
			at = start
		}
		end := stop
		for _, next := range phases[i+1:] {
			if t, ok := w.at[next]; ok {
				end = t
				break
			}
		}
		rep.add(prefix+"."+ph+"_s", "s", "lower", "time in the "+ph+" phase (first seen to the next phase's first sight, sampled every 250 ms)", end.Sub(at).Seconds())
		rep.add(prefix+"."+ph+"_wal_peak_mb", "MB", "lower", "largest WAL seen in the "+ph+" phase", float64(w.walBy[ph])/1e6)
	}
	for _, ph := range []string{phaseReclaim, phaseDone} {
		if p, ok := w.pagesAt[ph]; ok {
			rep.add(prefix+".pages_at_"+ph+"_mb", "MB", "lower", "page_count x page_size when the "+ph+" phase was first seen (the compression's result before the reclaim, then after it)", float64(p[0])/1e6)
			rep.add(prefix+".free_at_"+ph+"_mb", "MB", "lower", "freelist pages x page_size when the "+ph+" phase was first seen", float64(p[1])/1e6)
		}
	}
	log.Printf("%s: done in %s, WAL peak %.0f MB, file %.0f -> %.0f MB", prefix, took.Round(time.Second), float64(w.walPeak)/1e6, float64(before)/1e6, float64(after)/1e6)
}

// premove runs the build on the copy without the interface until every
// fork rewrite is done, and records the move under prefix.
func premove(ctx context.Context, o *opener, before int64, rep *report, prefix string) error {
	path := filepath.Join(o.data, "godwit.db")
	b, err := startBackend(o.bin, o.data, o.env, o.group, false)
	if err != nil {
		return err
	}
	defer b.cleanup()
	w, err := watchRewrites(ctx, path)
	if err != nil {
		b.stop()
		return err
	}
	err = waitRewrites(ctx, b, w, 60*time.Minute, nil)
	end := time.Now()
	w.close()
	b.stop()
	if err != nil {
		return fmt.Errorf("%s: %w", prefix, err)
	}
	recordMove(rep, prefix, b.start, end, w, before, fileSize(path))
	return nil
}

// runMigrate opens mail, as the reader does, while the move runs on a
// copy the build has opened once, then as many times after it is done.
func runMigrate(ctx context.Context, o *opener, before int64, rep *report) error {
	path := filepath.Join(o.data, "godwit.db")
	b, err := startBackend(o.bin, o.data, o.env, o.group, false)
	if err != nil {
		return err
	}
	defer func() { b.stop(); b.cleanup() }()
	c, _, err := b.dialUI(ctx, 10*time.Minute, nil, "perfbench-migrate")
	if err != nil {
		return err
	}
	defer c.Close()
	w, err := watchRewrites(ctx, path)
	if err != nil {
		return err
	}
	tids, err := listThreadIDs(ctx, c, 60)
	if err != nil {
		w.close()
		return err
	}
	pf := newPrefetcher(c) // no rows near: each open reads its thread (OpenThread)
	defer pf.stop()
	n := 0
	open := func(prefix string) error {
		tid := tids[n%len(tids)]
		n++
		t0 := time.Now()
		done := make(chan struct{})
		_, shown, err := openMail(ctx, c, pf, tid, nil, func(mailOpen) { close(done) })
		if err != nil {
			return fmt.Errorf("open thread %d: %w", tid, err)
		}
		<-done
		rep.add(prefix+".message_open_ms", "ms", "lower", "selection to the routed message's body read (OpenThread), as the window part", ms(shown))
		rep.add(prefix+".open_all_ms", "ms", "lower", "selection to the last of the mail's calls answered", ms(time.Since(t0)))
		l0 := time.Now()
		if _, err := c.ListThreads(ctx, core.View{Unified: "inbox"}, "", pageSize); err != nil {
			return err
		}
		rep.add(prefix+".list_ms", "ms", "lower", "ListThreads, unified inbox, first page", ms(time.Since(l0)))
		time.Sleep(200 * time.Millisecond)
		return nil
	}
	// The move's probes keep their name (migrate.during); the compression's
	// and the reclaim's are migrate.compress and migrate.reclaim.
	opens := map[string]int{}
	err = waitRewrites(ctx, b, w, 60*time.Minute, func() error {
		name := "migrate.during"
		if w.phase == phaseCompress || w.phase == phaseReclaim {
			name = "migrate." + w.phase
		}
		opens[name]++
		return open(name)
	})
	end := time.Now()
	opened := n
	w.close()
	if err != nil {
		return err
	}
	rep.add("migrate.during.opens", "count", "higher", "mails opened during the rewrites", float64(opened))
	for name, k := range opens {
		rep.add(name+".count", "count", "higher", "mails opened in this phase", float64(k))
	}
	for range max(opened, 20) {
		if err := open("migrate.after"); err != nil {
			return err
		}
	}
	b.stop()
	recordMove(rep, "migrate", b.start, end, w, before, fileSize(path))
	return nil
}

// bodyHashes are SHA3-256 sums of every message's bodies (id and both
// columns, wherever stored) and of the full-text index's shadow tables,
// read in pages so no table is held in memory.
type bodyHashes struct {
	Bodies, FTS string
	WithBody    int64 // messages with a body, inline or moved
}

func hashBodies(ctx context.Context, db *sqlite.DB) (bodyHashes, error) {
	var out bodyHashes
	hasTable := func(name string) bool {
		r, err := db.Query(ctx, "SELECT 1 FROM sqlite_master WHERE name = ?", name)
		return err == nil && len(r.Values) > 0
	}
	q := "SELECT id, body_text, body_html FROM messages WHERE id > ? ORDER BY id LIMIT 200"
	if hasTable("message_bodies") {
		q = "SELECT m.id, " + store.BodyTextSQL("m") + ", " + store.BodyHTMLSQL("m") + " FROM messages m WHERE m.id > ? ORDER BY m.id LIMIT 200"
	}
	h := sha3.New256()
	if err := hashPages(ctx, db, q, h, func(r []any) {
		if r[1] != nil || r[2] != nil {
			out.WithBody++
		}
		// the bodies as the readers see them: a compressed HTML body
		// (fork.bodies_zstd) hashes as its plain text
		for i := 1; i <= 2; i++ {
			if r[i] != nil {
				r[i] = store.BodyString(r[i])
			}
		}
	}); err != nil {
		return out, err
	}
	out.Bodies = fmt.Sprintf("%x", h.Sum(nil))
	h = sha3.New256()
	for _, t := range []string{"messages_fts_data", "messages_fts_content", "messages_fts_docsize"} {
		if err := hashPages(ctx, db, "SELECT * FROM "+t+" WHERE id > ? ORDER BY id LIMIT 500", h, nil); err != nil {
			return out, err
		}
	}
	for _, t := range []string{"messages_fts_idx", "messages_fts_config"} {
		r, err := db.Query(ctx, "SELECT * FROM "+t+" ORDER BY 1, 2")
		if err != nil {
			return out, err
		}
		for _, row := range r.Values {
			hashRow(h, row)
		}
	}
	out.FTS = fmt.Sprintf("%x", h.Sum(nil))
	return out, nil
}

// hashPages hashes q's rows page by page; q takes the last first column.
// each, when not nil, sees (and may change) a row before it is hashed.
func hashPages(ctx context.Context, db *sqlite.DB, q string, h hash.Hash, each func([]any)) error {
	last := int64(math.MinInt64)
	for {
		r, err := db.Query(ctx, q, last)
		if err != nil {
			return err
		}
		for _, row := range r.Values {
			if each != nil {
				each(row)
			}
			hashRow(h, row)
		}
		if len(r.Values) == 0 {
			return nil
		}
		last = store.Int(r.Values[len(r.Values)-1][0])
	}
}

func hashRow(h hash.Hash, row []any) {
	var n [8]byte
	for _, v := range row {
		switch x := v.(type) {
		case nil:
			h.Write([]byte{0})
		case int64:
			binary.BigEndian.PutUint64(n[:], uint64(x))
			h.Write([]byte{1})
			h.Write(n[:])
		case float64:
			binary.BigEndian.PutUint64(n[:], math.Float64bits(x))
			h.Write([]byte{2})
			h.Write(n[:])
		case string:
			binary.BigEndian.PutUint64(n[:], uint64(len(x)))
			h.Write([]byte{3})
			h.Write(n[:])
			h.Write([]byte(x))
		case []byte:
			binary.BigEndian.PutUint64(n[:], uint64(len(x)))
			h.Write([]byte{4})
			h.Write(n[:])
			h.Write(x)
		}
	}
}

// killInPhase starts the backend, waits until the copy is in phase ph,
// then after, and kills it (SIGKILL). reached is false when the phase was
// over before the backend reached it or before the kill.
func killInPhase(ctx context.Context, o *opener, path, ph string, after time.Duration) (reached bool, err error) {
	b, err := startBackend(o.bin, o.data, o.env, o.group, false)
	if err != nil {
		return false, err
	}
	defer b.cleanup()
	kill := func() {
		syscall.Kill(-b.pid, syscall.SIGKILL)
		<-b.exited
	}
	w, err := watchRewrites(ctx, path)
	if err != nil {
		kill()
		return false, err
	}
	defer w.close()
	order := map[string]int{}
	for i, p := range phases {
		order[p] = i
	}
	end := time.Now().Add(60 * time.Minute)
	for {
		if _, err := w.poll(ctx); err != nil {
			kill()
			return false, err
		}
		if order[w.phase] >= order[ph] {
			break
		}
		select {
		case err := <-b.exited:
			return false, fmt.Errorf("backend exited (%v); log:\n%s", err, redact(tail(b.logPath, 20)))
		case <-time.After(250 * time.Millisecond):
		}
		if time.Now().After(end) {
			kill()
			return false, fmt.Errorf("phase %s not reached after an hour", ph)
		}
	}
	reached = w.phase == ph
	time.Sleep(after)
	if _, err := w.poll(ctx); err == nil && w.phase != ph {
		reached = false
	}
	kill()
	return reached, nil
}

// movePlaces checks the copy after a kill: rows with a body in both
// places, the bodies counted in either place, quick_check and (when fts)
// the full-text index's integrity-check.
func movePlaces(ctx context.Context, path string, fts bool) (both, placed int64, err error) {
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		return 0, 0, err
	}
	defer db.Close()
	r, err := db.Query(ctx, `SELECT
		(SELECT count(*) FROM messages m JOIN message_bodies b ON b.message_id = m.id WHERE m.body_text IS NOT NULL OR m.body_html IS NOT NULL),
		(SELECT count(*) FROM messages WHERE body_text IS NOT NULL OR body_html IS NOT NULL) + (SELECT count(*) FROM message_bodies)`)
	if err != nil {
		return 0, 0, err
	}
	both, placed = store.Int(r.Values[0][0]), store.Int(r.Values[0][1])
	qc, err := db.Query(ctx, "PRAGMA quick_check")
	if err != nil {
		return both, placed, err
	}
	if len(qc.Values) != 1 || store.Str(qc.Values[0][0]) != "ok" {
		return both, placed, fmt.Errorf("quick_check: %d problems", len(qc.Values))
	}
	if fts {
		if _, err := db.Execute(ctx, "INSERT INTO messages_fts(messages_fts) VALUES ('integrity-check')"); err != nil {
			return both, placed, fmt.Errorf("FTS integrity-check: %w", err)
		}
	}
	return both, placed, nil
}

// moveSplit counts the messages whose body has moved and those whose body
// is still inline.
func moveSplit(ctx context.Context, path string) (moved, inline int64, err error) {
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		return 0, 0, err
	}
	defer db.Close()
	r, err := db.Query(ctx, `SELECT (SELECT count(*) FROM message_bodies),
		(SELECT count(*) FROM messages WHERE body_text IS NOT NULL OR body_html IS NOT NULL)`)
	if err != nil {
		return 0, 0, err
	}
	return store.Int(r.Values[0][0]), store.Int(r.Values[0][1]), nil
}

// waitMoveStart waits until the move of this start has moved a batch: the
// largest id in message_bodies changes (no sync runs, so only the move
// adds rows). It fails when the backend exits, the move is done first, or
// limit passes.
func waitMoveStart(ctx context.Context, b *backend, path string, limit time.Duration) (time.Time, error) {
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		return time.Time{}, err
	}
	defer db.Close()
	top := func() (int64, string) {
		r, err := db.Query(ctx, "SELECT (SELECT max(message_id) FROM message_bodies), (SELECT value FROM meta WHERE key = 'fork.bodies')")
		if err != nil || len(r.Values) == 0 {
			return -1, "" // the table is not there yet
		}
		return store.Int(r.Values[0][0]), store.Str(r.Values[0][1])
	}
	first, _ := top()
	end := time.Now().Add(limit)
	for {
		select {
		case err := <-b.exited:
			b.exited <- err
			return time.Time{}, fmt.Errorf("backend exited before the move started (%v)", err)
		case <-time.After(100 * time.Millisecond):
		}
		now, state := top()
		if state == store.RewriteDone {
			return time.Time{}, fmt.Errorf("the move was done before the kill")
		}
		if now != first && now > 0 {
			return time.Now(), nil
		}
		if time.Now().After(end) {
			return time.Time{}, fmt.Errorf("the move did not start within %s", limit)
		}
	}
}

// runKillMove kills the backend (SIGKILL) at each of kills, a time into
// the move (summed over the starts: 30 s and 60 s kill 30 s into the
// first start's move and 30 s into the second's), on a fresh copy. After
// each kill it checks the copy and that the kill landed mid-move (bodies
// moved and bodies still inline), then lets the move finish and compares
// the bodies and the full-text index with the copy's before its first
// open. Every check is a metric: 1 is a pass.
func runKillMove(ctx context.Context, o *opener, kills []time.Duration, rep *report) error {
	path := filepath.Join(o.data, "godwit.db")
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		return err
	}
	t0 := time.Now()
	pre, err := hashBodies(ctx, db)
	db.Close()
	if err != nil {
		return fmt.Errorf("hash before: %w", err)
	}
	log.Printf("killmove: %d messages with a body hashed in %s", pre.WithBody, time.Since(t0).Round(time.Second))
	pass := func(name, desc string, ok bool) {
		v := 0.0
		if ok {
			v = 1
		}
		rep.add("killmove."+name, "pass", "higher", desc, v)
		log.Printf("killmove: %s: %v", name, ok)
	}
	start := time.Now()
	var into time.Duration // move time before this start
	lastMoved := int64(0)
	for i, at := range kills {
		b, err := startBackend(o.bin, o.data, o.env, o.group, false)
		if err != nil {
			return err
		}
		began, err := waitMoveStart(ctx, b, path, 15*time.Minute)
		if err != nil {
			syscall.Kill(-b.pid, syscall.SIGKILL)
			<-b.exited
			b.cleanup()
			return fmt.Errorf("kill %d: %w", i+1, err)
		}
		wait := max(at-into, time.Second)
		select {
		case err := <-b.exited:
			b.cleanup()
			return fmt.Errorf("backend exited before the kill (%v)", err)
		case <-time.After(time.Until(began.Add(wait))):
		}
		syscall.Kill(-b.pid, syscall.SIGKILL)
		<-b.exited
		b.cleanup()
		into += wait
		n := i + 1
		both, placed, err := movePlaces(ctx, path, false)
		pass(fmt.Sprintf("kill%d.integrity", n), fmt.Sprintf("after SIGKILL %s into the move: quick_check ok", into), err == nil)
		if err != nil && both == 0 && placed == 0 {
			return err
		}
		pass(fmt.Sprintf("kill%d.one_place", n), "after the kill: no body in both places, none in neither", both == 0 && placed == pre.WithBody)
		rep.add(fmt.Sprintf("killmove.kill%d.both", n), "rows", "lower", "messages with a body in both places after the kill", float64(both))
		rep.add(fmt.Sprintf("killmove.kill%d.lost", n), "rows", "lower", "messages whose body is in neither place after the kill", float64(pre.WithBody-placed))
		moved, inline, err := moveSplit(ctx, path)
		if err != nil {
			return fmt.Errorf("kill %d: count: %w", n, err)
		}
		rep.add(fmt.Sprintf("killmove.kill%d.moved", n), "rows", "higher", "messages whose body had moved at the kill", float64(moved))
		rep.add(fmt.Sprintf("killmove.kill%d.inline", n), "rows", "lower", "messages whose body was still inline at the kill", float64(inline))
		rep.add(fmt.Sprintf("killmove.kill%d.into_s", n), "s", "lower", "move time (summed over the starts) at the kill", into.Seconds())
		log.Printf("killmove: kill %d at %s into the move: %d moved, %d inline", n, into, moved, inline)
		pass(fmt.Sprintf("kill%d.mid_move", n), "the kill landed mid-move: bodies moved, bodies still inline, more moved than at the last kill", moved > 0 && inline > 0 && moved > lastMoved)
		lastMoved = moved
	}
	// Then one kill a few seconds into the compression and one into the
	// reclaim (fork.bodies_zstd): every body still reads as before.
	for i, ph := range []string{phaseCompress, phaseReclaim} {
		k := len(kills) + i + 1
		reached, err := killInPhase(ctx, o, path, ph, 5*time.Second)
		if err != nil {
			return fmt.Errorf("kill in the %s phase: %w", ph, err)
		}
		pass(fmt.Sprintf("kill%d.in_%s", k, ph), "the kill came during the "+ph+" phase (0: the phase was over before it)", reached)
		both, placed, err := movePlaces(ctx, path, false)
		pass(fmt.Sprintf("kill%d.integrity", k), "after SIGKILL 5 s into the "+ph+" phase: quick_check ok", err == nil)
		if err != nil && both == 0 && placed == 0 {
			return err
		}
		pass(fmt.Sprintf("kill%d.one_place", k), "after the kill: no body in both places, none in neither", both == 0 && placed == pre.WithBody)
		if ph == phaseCompress {
			db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
			if err != nil {
				return err
			}
			mid, err := hashBodies(ctx, db)
			db.Close()
			if err != nil {
				return fmt.Errorf("hash after the kill: %w", err)
			}
			pass(fmt.Sprintf("kill%d.bodies_sha3", k), "after the kill in the compression: SHA3 of every body as the readers see it (store.BodyString) equal to the one before", mid.Bodies == pre.Bodies)
		}
	}
	b, err := startBackend(o.bin, o.data, o.env, o.group, false)
	if err != nil {
		return err
	}
	w, err := watchRewrites(ctx, path)
	if err != nil {
		b.stop()
		b.cleanup()
		return err
	}
	err = waitRewrites(ctx, b, w, 60*time.Minute, nil)
	w.close()
	b.stop()
	b.cleanup()
	pass("completes", "the move finishes after the kills", err == nil)
	if err != nil {
		return err
	}
	rep.add("killmove.time_to_done_s", "s", "lower", "first start to done, kills and restarts included", time.Since(start).Seconds())
	_, _, ferr := movePlaces(ctx, path, true)
	pass("final_integrity", "after the move: quick_check and the FTS integrity-check ok", ferr == nil)
	db, err = sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		return err
	}
	post, err := hashBodies(ctx, db)
	inline := int64(-1)
	if r, qerr := db.Query(ctx, "SELECT count(*) FROM messages WHERE body_text IS NOT NULL OR body_html IS NOT NULL"); qerr == nil {
		inline = store.Int(r.Values[0][0])
	}
	db.Close()
	if err != nil {
		return fmt.Errorf("hash after: %w", err)
	}
	pass("none_inline", "after the move: no body left inline", inline == 0)
	pass("bodies_sha3", "SHA3 of (id, body_text, body_html) equal before and after", pre.Bodies == post.Bodies)
	pass("fts_sha3", "SHA3 of the FTS shadow tables (data, idx, content, docsize, config) equal before and after", pre.FTS == post.FTS)
	if ferr != nil {
		return ferr
	}
	return nil
}
