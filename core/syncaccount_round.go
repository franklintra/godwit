package core

// One exchange with the Godwit account (ADR 0078). Each thing that travels has
// a row in sync_records. An exchange compares what this device has with what
// it had when it last agreed with the account (look), reads what changed there
// (pull), puts that in place or settles it with what changed here (apply), and
// writes what is left (push). A write holds only on the version it was made
// from, so a device that comes second is told, and settles.
//
// Nothing else in core has to say what it changed: whatever wrote it, however
// Godwit ended, the next look finds it.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
)

// syncEnvelope is what a record says, sealed.
type syncEnvelope struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	At   int64  `json:"at"` // when it changed, by the server's clock, in milliseconds
	By   string `json:"by"` // the device that wrote it
	// Seen counts, for each device, its writes that this one was made from.
	Seen map[string]int64 `json:"seen"`
	// Weak: a phone had it when it joined; nobody chose it.
	Weak bool            `json:"weak,omitempty"`
	Gone bool            `json:"gone,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// within reports whether o was made from all that e was made from.
func (e *syncEnvelope) within(o *syncEnvelope) bool {
	for d, n := range e.Seen {
		if o.Seen[d] < n {
			return false
		}
	}
	return true
}

// Hashes that stand for no content.
const (
	syncGone  = "-"  // deleted here
	syncSent  = "-s" // a draft that left from here
	syncOther = "~"  // not what this device has: there is something to tell
	syncClaim = "~c" // that this device sends the draft, and not yet what is in it (claimData)
)

// syncRow is a row of sync_records.
type syncRow struct {
	scope, id, kind, name string
	local, version, base  int64
	data                  string
	gone, applied         bool
	seen, changed         string
	changedAt, pushes     int64
	pushed                string
	text                  string
	outbox                int64
	nonce, leave, held    string

	env *syncEnvelope // data, nil for none
}

const syncCols = "scope, id, kind, name, local_id, version, base, data, gone, applied, seen, changed, changed_at, pushes, pushed, text, outbox_id, nonce, leave, held"

func (r *syncRow) args() []any {
	return []any{r.scope, r.id, r.kind, r.name, r.local, r.version, r.base, r.data, b2i(r.gone), b2i(r.applied), r.seen, r.changed, r.changedAt, r.pushes, r.pushed, r.text, r.outbox, r.nonce, r.leave, r.held}
}

// save writes r, but for leave: only setLeave does, which a mail about to go
// calls with no exchange in its way.
func (r *syncRow) save() sqlite.Statement {
	return sqlite.Statement{SQL: syncUpsert, Args: r.args()}
}

var syncUpsert = func() string {
	var set []string
	for _, c := range strings.Split(syncCols, ", ") {
		if c != "scope" && c != "id" && c != "leave" {
			set = append(set, c+" = excluded."+c)
		}
	}
	return "INSERT INTO sync_records(" + syncCols + ") VALUES (" + placeholders(20) + ") ON CONFLICT(scope, id) DO UPDATE SET " + strings.Join(set, ", ")
}()

// setLeave moves r.leave on, unless it changed meanwhile.
func (r *syncRow) setLeave(to string) sqlite.Statement {
	was := r.leave
	r.leave = to
	return sqlite.Statement{SQL: "UPDATE sync_records SET leave = ? WHERE scope = ? AND id = ? AND leave = ?", Args: []any{to, r.scope, r.id, was}}
}

// dirty: this device has something to tell about it.
func (r *syncRow) dirty() bool { return r.changed != "" && r.changed != r.seen }

// due: it has to be written, or written again because the server lost it.
func (r *syncRow) due() bool {
	return r.applied && r.leave != leaveFree && (r.dirty() || r.version > 0 && r.base != r.version)
}

// agree: what this device has is what data says.
func (r *syncRow) agree() { r.applied, r.seen = true, r.changed }

func (r *syncRow) setEnv(e *syncEnvelope) {
	b, _ := json.Marshal(e)
	r.data, r.env, r.gone = string(b), e, e.Gone
}

func (s *Service) syncRows(ctx context.Context, where string, args ...any) ([]*syncRow, error) {
	rows, err := s.db.Query(ctx, "SELECT "+syncCols+" FROM sync_records WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	out := make([]*syncRow, 0, len(rows.Values))
	for _, v := range rows.Values {
		r := &syncRow{scope: store.Str(v[0]), id: store.Str(v[1]), kind: store.Str(v[2]), name: store.Str(v[3]), local: store.Int(v[4]),
			version: store.Int(v[5]), base: store.Int(v[6]), data: store.Str(v[7]), gone: store.Int(v[8]) != 0, applied: store.Int(v[9]) != 0,
			seen: store.Str(v[10]), changed: store.Str(v[11]), changedAt: store.Int(v[12]), pushes: store.Int(v[13]), pushed: store.Str(v[14]),
			text: store.Str(v[15]), outbox: store.Int(v[16]), nonce: store.Str(v[17]), leave: store.Str(v[18]), held: store.Str(v[19])}
		if r.data != "" {
			r.env = new(syncEnvelope)
			if err := json.Unmarshal([]byte(r.data), r.env); err != nil {
				return nil, fmt.Errorf("a record of the account: %w", err)
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// syncItem is one thing this device has, as it travels.
type syncItem struct {
	local int64  // its row, 0 for a kind known by its key
	key   string // what it is known by, where its row's id means nothing
	data  json.RawMessage
	hash  string // of data
	// unsaid: it cannot be told now (a file half written, an account that is
	// not in the account). Nothing is concluded from it.
	unsaid bool
	seed   bool // Godwit made it, not the user
	draft  *draftItem
}

func syncHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:12]) }

// syncChange is a record to put in place here.
type syncChange struct {
	row  *syncRow
	item *syncItem // what this device has of it, nil for nothing
	done bool
	// aside: what was put in place is not all that row says (a label with
	// another name, an order with one more), and the others are to hear of it.
	aside bool
	// dropped: it is here already under another record, so this one goes.
	dropped bool
}

// syncKind is a kind of things that travel, in the order of syncKinds: what
// comes first may be named by what follows.
type syncKind struct {
	name, scope string
	on          []string // the events that may mean a change
	// list is what this device has.
	list func(context.Context, *syncRound) ([]*syncItem, error)
	// put makes this device have what the records say, and sets done. What it
	// leaves undone waits: it names something that is not here yet.
	put func(context.Context, *syncRound, []*syncChange) error
	// away: the thing is not here any more, and was not deleted.
	away func(*syncRound, *syncRow) bool
	// settle decides about a draft; nil: the newest wins.
	settle func(context.Context, *syncRound, *syncChange) (syncVerdict, error)
}

// syncVerdict is what becomes of a record that changed elsewhere.
type syncVerdict int

const (
	verdictPut   syncVerdict = iota // it is put in place here
	verdictKeep                     // what is here stays, and is written over it
	verdictAgree                    // both say the same
	verdictWait                     // not now
	verdictAgain                    // what is here changed: look again
	verdictMine                     // this device wrote it itself, and changed it since
)

// syncRound is an exchange under way.
type syncRound struct {
	s       *Service
	cfg     *syncConfig
	keys    map[string]*scopeKey
	srv     *syncServer
	kinds   []*syncKind // those to look at
	rows    map[string][]*syncRow
	items   map[string][]*syncItem
	emails  map[string]int64 // the mail accounts here, by emailKey
	started bool             // this device starts the account: nothing was there
	files   []syncFile       // to send or fetch before it can go on
	again   bool             // a draft changed while it was being put in place
	came    bool             // the account had something new
	moved   bool             // something was written or put in place
	claims  *syncRow         // a draft whose mail waits: that it leaves is told before its files are there
	claimed bool             // and the server took it
}

func (r *syncRound) me() string { return r.cfg.Device }

// serverNow is the server's clock, from this one's.
func (r *syncRound) serverTime(ms int64) int64 { return ms + r.cfg.Offset }

func (r *syncRound) now() int64 { return r.s.clk().Now().UnixMilli() }

// row is the row that id names, loaded or not.
func (r *syncRound) row(ctx context.Context, scope, id string) (*syncRow, error) {
	for _, l := range r.rows {
		for _, row := range l {
			if row.scope == scope && row.id == id {
				return row, nil
			}
		}
	}
	rows, err := r.s.syncRows(ctx, "scope = ? AND id = ?", scope, id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	r.rows[rows[0].kind] = append(r.rows[rows[0].kind], rows[0]) // one that was settled, and may not be any more
	return rows[0], nil
}

// ref is the record's name of row id of kind, "" for none.
func (r *syncRound) ref(ctx context.Context, kind string, id int64) (string, error) {
	if id == 0 {
		return "", nil
	}
	rows, err := r.s.db.Query(ctx, "SELECT id FROM sync_records WHERE kind = ? AND local_id = ?", kind, id)
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	return store.Str(rows.Values[0][0]), nil
}

// local is the row here of the record that ref names; ok false when it is not here.
func (r *syncRound) local(ctx context.Context, kind, ref string) (id int64, ok bool, err error) {
	if ref == "" {
		return 0, true, nil
	}
	rows, err := r.s.db.Query(ctx, "SELECT local_id FROM sync_records WHERE kind = ? AND id = ? AND local_id != 0", kind, ref)
	if err != nil || len(rows.Values) == 0 {
		return 0, false, err
	}
	return store.Int(rows.Values[0][0]), true, nil
}

// look finds what this device has of each kind, gives each thing its row, and
// notes what changed.
func (r *syncRound) look(ctx context.Context) error {
	if err := r.readEmails(ctx); err != nil {
		return err
	}
	for _, k := range r.kinds {
		if err := r.lookAt(ctx, k); err != nil {
			return fmt.Errorf("%s: %w", k.name, err)
		}
	}
	return nil
}

func (r *syncRound) readEmails(ctx context.Context) error {
	accs, err := r.s.ListAccounts(ctx)
	if err != nil {
		return err
	}
	r.emails = map[string]int64{}
	for _, a := range accs {
		if a.Kind != KindLocalArchive {
			r.emails[emailKey(a.Email)] = a.ID
		}
	}
	return nil
}

func (r *syncRound) lookAt(ctx context.Context, k *syncKind) error {
	items, err := k.list(ctx, r)
	if err != nil {
		return err
	}
	rows, err := r.s.syncRows(ctx, "scope = ? AND kind = ? AND NOT (gone = 1 AND applied = 1 AND base = version AND local_id = 0 AND changed IN (seen, '')) ORDER BY changed_at, id", k.scope, k.name)
	if err != nil {
		return err
	}
	byLocal, byName := map[int64]*syncRow{}, map[string]*syncRow{}
	for _, row := range rows {
		if row.local != 0 {
			byLocal[row.local] = row
		} else if name := row.name; byName[name] == nil {
			byName[name] = row
			if key := k.keyOf(row); key != "" && byName[key] == nil {
				byName[key] = row
			}
		}
	}
	here, was := map[*syncRow]bool{}, map[*syncRow]syncRow{}
	for _, row := range rows {
		was[row] = *row
	}
	var save []sqlite.Statement
	for _, it := range items {
		row := byLocal[it.local]
		if it.local == 0 || row == nil {
			if row = byName[it.key]; row != nil && here[row] {
				row = nil
			}
		}
		if row == nil {
			if it.unsaid {
				continue
			}
			if row, err = r.newRow(ctx, k, it, rows); err != nil {
				return err
			}
			rows = append(rows, row)
		}
		here[row] = true
		row.local = it.local
		if !it.unsaid && row.changed != it.hash {
			row.changed, row.changedAt = it.hash, r.now()
		}
		if it.draft != nil {
			if stmt := it.draft.note(row); stmt != nil {
				save = append(save, *stmt)
			}
		}
		if old, ok := was[row]; !ok || old != *row {
			save = append(save, row.save())
		}
	}
	again := k.away != nil // the mail accounts are read again, once
	for _, row := range rows {
		if here[row] || row.changed == "" || row.changed == syncGone || row.changed == syncSent {
			continue
		}
		if again { // its account may have been removed since this look began, and it with it
			if err := r.readEmails(ctx); err != nil {
				return err
			}
			again = false
		}
		row.local = 0
		switch {
		case row.version == 0 && row.pushes == 0:
			row.changed = ""
			save = append(save, sqlite.Statement{SQL: "DELETE FROM sync_records WHERE scope = ? AND id = ?", Args: []any{row.scope, row.id}})
			continue
		case k.away != nil && k.away(r, row): // it waits for its account to be here again
			row.changed, row.seen, row.applied = "", "", row.env == nil || row.gone
		default:
			row.changed, row.changedAt = syncGone, r.now()
			if k.name == kindDraft {
				if err := r.leftFrom(ctx, row); err != nil {
					return err
				}
			}
		}
		save = append(save, row.save())
	}
	rows = slices.DeleteFunc(rows, func(row *syncRow) bool { return row.version == 0 && row.changed == "" })
	r.rows[k.name], r.items[k.name] = rows, items
	return r.write(ctx, save)
}

// write runs stmts, which are many after a join.
func (r *syncRound) write(ctx context.Context, stmts []sqlite.Statement) error {
	for part := range slices.Chunk(stmts, 200) {
		if _, err := r.s.db.Transaction(ctx, part); err != nil {
			return err
		}
	}
	return nil
}

// keyOf is the key of what row says, as its item here would have it.
func (k *syncKind) keyOf(row *syncRow) string {
	if row.env == nil || row.gone {
		return ""
	}
	return syncKey(k.name, row.env.Data)
}

// newRow names a thing the account does not know from this device. The name
// follows from the key, so two devices that bring the same thing bring one
// record. A key that another thing had first gets a name of its own.
func (r *syncRound) newRow(ctx context.Context, k *syncKind, it *syncItem, rows []*syncRow) (*syncRow, error) {
	name := it.key
	for {
		id := r.keys[k.scope].id(k.name, name)
		old := rows[:0:0]
		for _, row := range rows {
			if row.scope == k.scope && row.id == id {
				old = append(old, row)
			}
		}
		if len(old) == 0 {
			var err error
			if old, err = r.s.syncRows(ctx, "scope = ? AND id = ?", k.scope, id); err != nil {
				return nil, err
			}
		}
		if len(old) == 0 {
			return &syncRow{scope: k.scope, id: id, kind: k.name, name: name, applied: true}, nil
		}
		if old[0].gone && old[0].local == 0 && k.name != kindDraft { // it is back
			return old[0], nil
		}
		name = it.key + "#" + strings.ToLower(randText())
		if k.name == kindDraft {
			name = strings.ToLower(randText())
			if err := r.s.exec(ctx, sqlite.Statement{SQL: "UPDATE drafts SET uid = ? WHERE id = ?", Args: []any{name, it.local}}); err != nil {
				return nil, err
			}
		}
	}
}

// pull reads what changed in the account since the last time.
func (r *syncRound) pull(ctx context.Context) error {
	for {
		c, err := r.srv.changes(ctx, r.cfg.Cursor)
		if err != nil {
			return err
		}
		if r.cfg.Epoch != c.Epoch || !c.More && c.Seq < max(r.cfg.Cursor, r.cfg.Head) {
			// Another database than last time, or none yet, or one behind what this
			// device read or wrote there: a copy put back. All that it knows is compared with it.
			if err := r.s.exec(ctx, sqlite.Statement{SQL: "UPDATE sync_records SET base = 0"}); err != nil {
				return err
			}
			r.started = r.cfg.Epoch == "" && c.Seq == 0
			for _, l := range r.rows {
				for _, row := range l {
					row.base = 0
				}
			}
			again := r.cfg.Cursor != 0
			r.cfg.Epoch, r.cfg.Cursor, r.cfg.Head = c.Epoch, 0, 0
			if again {
				continue
			}
		}
		var save []sqlite.Statement
		for _, rec := range c.Records {
			row, err := r.take(ctx, rec)
			if err != nil {
				return err
			}
			if row != nil {
				save, r.came = append(save, row.save()), true
			}
		}
		if err := r.write(ctx, save); err != nil {
			return err
		}
		r.cfg.Cursor, r.cfg.Offset = c.Seq, c.Now-r.now()
		if c.Devices != r.cfg.Devices {
			if err := r.s.readRoster(ctx, r.srv, r.keys, r.cfg); err != nil {
				return err
			}
			r.cfg.Devices = c.Devices
		}
		if err := r.s.saveSyncConfig(ctx, r.cfg); err != nil {
			return err
		}
		if !c.More {
			return nil
		}
	}
}

// inScope is whether scope is that of kind, or kind one that this build does
// not know. Whoever has the shared key alone, a program's Godwit, must not
// write what is for the user's own devices to say.
func inScope(kind, scope string) bool {
	i := slices.IndexFunc(syncKinds, func(k *syncKind) bool { return k.name == kind })
	return i < 0 || syncKinds[i].scope == scope
}

// take notes a record of the server's. One that this device's own is made
// from says nothing new: the server lost the later one, and gets it again.
func (r *syncRound) take(ctx context.Context, rec wireRecord) (*syncRow, error) {
	key := r.keys[rec.Scope]
	if key == nil {
		return nil, nil
	}
	row, err := r.row(ctx, rec.Scope, rec.ID)
	if err != nil {
		return nil, err
	}
	env := new(syncEnvelope)
	raw, err := key.open(rec.Data, recordPlace(rec.Scope, rec.ID, rec.Version)...)
	if err == nil {
		err = json.Unmarshal(raw, env)
	}
	if err == nil && (env.Gone != rec.Deleted || key.id(env.Kind, env.Name) != rec.ID || !inScope(env.Kind, rec.Scope)) {
		err = errSealed
	}
	if err != nil {
		slog.Warn("the Godwit account holds a record that none of its devices wrote", "err", err)
		r.s.setSyncProblem(SyncProblemDamaged)
		if row == nil || row.version == 0 {
			return nil, nil
		}
		row.base, row.version = rec.Version, max(row.version, rec.Version+1) // what this device knows goes over it
		return row, nil
	}
	if row == nil {
		row = &syncRow{scope: rec.Scope, id: rec.ID, kind: env.Kind, name: env.Name}
		if slices.ContainsFunc(syncKinds, func(k *syncKind) bool { return k.name == env.Kind }) {
			r.rows[env.Kind] = append(r.rows[env.Kind], row)
		}
	}
	row.base = rec.Version
	if row.env != nil && env.within(row.env) {
		if rec.Version < row.version && r.cfg.Epoch != "" {
			slog.Warn("the Godwit account's server went back to an older version", "kind", row.kind)
		}
		row.version = max(row.version, rec.Version)
		return row, nil
	}
	row.version = max(row.version, rec.Version)
	row.setEnv(env)
	row.applied = false
	if n := env.Seen[r.me()]; n > row.pushes {
		// This device wrote more than it knows of: it was put back from a copy
		// of itself. What it wrote then is another's to it now (decide).
		row.pushes, row.pushed = n, syncOther
	}
	return row, nil
}

// apply puts in place what waits, kind by kind. again: something here
// changed on the way, and has to be looked at first.
func (r *syncRound) apply(ctx context.Context) (again bool, err error) {
	for _, k := range r.kinds {
		more, err := r.applyKind(ctx, k)
		if err != nil {
			return false, fmt.Errorf("%s: %w", k.name, err)
		}
		again = again || more || r.again
	}
	return again, nil
}

func (r *syncRound) applyKind(ctx context.Context, k *syncKind) (again bool, err error) {
	byLocal, byKey := map[int64]*syncItem{}, map[string]*syncItem{}
	for _, it := range r.items[k.name] {
		if it.local != 0 {
			byLocal[it.local] = it
		}
		byKey[it.key] = it
	}
	var puts []*syncChange
	var save []sqlite.Statement
	var drop []*syncRow
	for _, row := range r.rows[k.name] {
		if row.applied || row.env == nil || row.scope != k.scope { // kept by a build that did not know the kind
			continue
		}
		ch := &syncChange{row: row}
		if row.local != 0 {
			ch.item = byLocal[row.local]
		} else if row.changed != syncGone && row.changed != syncSent {
			// What both have from before, under another name here.
			known := []*syncItem{byKey[row.name], byKey[k.keyOf(row)]}
			if k.name == kindDraft && r.cfg.Fresh {
				known = append(known, r.sameDrafts(ctx, row)...)
			}
			for _, it := range known {
				if it == nil || ch.item != nil {
					continue
				}
				if it.local == 0 {
					ch.item = it
				} else if k.name == kindView && it.unsaid && r.ownRow(k.name, it.local) == nil {
					row.local, ch.item = it.local, it
				} else if own := r.ownRow(k.name, it.local); own != nil && own != row && own.version == 0 && own.pushes == 0 && !slices.Contains(drop, own) {
					drop = append(drop, own)
					save = append(save, sqlite.Statement{SQL: "DELETE FROM sync_records WHERE scope = ? AND id = ?", Args: []any{own.scope, own.id}})
					row.local, row.changed, row.changedAt, ch.item = it.local, own.changed, own.changedAt, it
				}
			}
		}
		if ch.item != nil && ch.item.unsaid {
			if k.name == kindView { // it names a label or a folder that is gone here: the account's names what there is
				puts = append(puts, ch)
			}
			continue
		}
		v, err := r.decide(ctx, k, ch)
		if err != nil {
			return false, err
		}
		switch v {
		case verdictPut:
			puts = append(puts, ch)
			continue
		case verdictMine:
			row.applied = true
		case verdictKeep: // also should what is here go back to what it was before
			row.applied, row.seen = true, syncOther
		case verdictAgree:
			row.agree()
		case verdictAgain:
			again = true
			continue
		case verdictWait:
			continue
		}
		save = append(save, row.save())
	}
	r.rows[k.name] = slices.DeleteFunc(r.rows[k.name], func(row *syncRow) bool { return slices.Contains(drop, row) })
	if err := r.write(ctx, save); err != nil {
		return false, err
	}
	if len(puts) == 0 {
		return again, nil
	}
	if err := k.put(ctx, r, puts); err != nil {
		return false, err
	}
	if k.name == kindDraft { // each was settled with its own transaction
		return again, nil
	}
	items, err := k.list(ctx, r)
	if err != nil {
		return false, err
	}
	r.items[k.name], save = items, nil
	for _, ch := range puts {
		if !ch.done {
			continue
		}
		r.moved = true
		row := ch.row
		row.changed = ""
		if row.gone {
			row.local, row.changed = 0, syncGone
		}
		for _, it := range items {
			if it.local != 0 && it.local == row.local || it.local == 0 && row.local == 0 && it.key == row.name {
				row.changed = it.hash
			}
		}
		row.agree()
		if ch.dropped {
			row.local, row.changed = 0, syncGone
		}
		if ch.aside || ch.dropped {
			row.seen, row.changedAt = syncOther, r.now()
		}
		save = append(save, row.save())
	}
	return again, r.write(ctx, save)
}

func (r *syncRound) ownRow(kind string, local int64) *syncRow {
	for _, row := range r.rows[kind] {
		if row.local == local {
			return row
		}
	}
	return nil
}

// decide settles what a record says with what this device has.
func (r *syncRound) decide(ctx context.Context, k *syncKind, ch *syncChange) (syncVerdict, error) {
	row, env := ch.row, ch.row.env
	if env.By == r.me() && row.pushed != syncOther {
		// Its own write, whose answer was lost: what is here came after it.
		row.applied = true
		if row.seen = syncOther; env.Seen[r.me()] == row.pushes {
			row.seen = row.pushed
		}
		if !row.dirty() {
			return verdictAgree, nil
		}
		return verdictMine, nil
	}
	if !row.dirty() || row.pushes > 0 && env.Seen[r.me()] >= row.pushes && row.changed == row.pushed {
		if k.settle == nil || ch.item == nil || ch.item.draft == nil || row.outbox == 0 {
			return verdictPut, nil
		}
	}
	if k.settle != nil {
		return k.settle(ctx, r, ch)
	}
	deleted := ch.item == nil || row.changed == syncGone
	switch {
	case env.Gone && deleted, !env.Gone && !deleted && string(env.Data) == string(ch.item.data):
		return verdictAgree, nil
	case row.seen == "": // both had it before they met
		if env.Gone { // deleted elsewhere: a computer keeps what its user made
			if onPhone || ch.item.seed {
				return verdictPut, nil
			}
			return verdictKeep, nil
		}
		if env.Weak && !onPhone {
			return verdictKeep, nil
		}
		return verdictPut, nil
	}
	if at := r.serverTime(row.changedAt); at > env.At || at == env.At && r.me() > env.By {
		return verdictKeep, nil
	}
	return verdictPut, nil
}

// batch is how many records, and bytes of them, one call writes.
const (
	batchRecords = 100
	batchBytes   = 1 << 20
)

// maxSyncRecord is the most that one record says: the server takes 8 MB sealed.
var maxSyncRecord = 8<<20 - 1024

// maxSyncFiles is how many files a record may name at the server.
const maxSyncFiles = 200

// push writes what this device has to tell. again: some of it met another
// device's, which is to be settled first.
func (r *syncRound) push(ctx context.Context, timeout time.Duration, only func(*syncRow) bool) (again bool, err error) {
	var due []*syncRow
	for _, k := range r.kinds {
		for _, row := range r.rows[k.name] {
			if row.due() && (only == nil || only(row)) {
				due = append(due, row)
			}
		}
	}
	// What was deleted goes first, and apart: a server with no room takes that.
	gone := func(row *syncRow) bool { return row.changed == syncGone || row.changed == syncSent }
	slices.SortStableFunc(due, func(a, b *syncRow) int { return b2i(gone(b)) - b2i(gone(a)) })
	for len(due) > 0 {
		var ws []wireWrite
		var sent []*syncRow
		var envs []*syncEnvelope
		var told []bool // whether the row had news, or the server had lost it
		var mark []sqlite.Statement
		size := 0
		for len(due) > 0 && len(ws) < batchRecords && (size < batchBytes || len(ws) == 0) {
			row := due[0]
			if len(sent) > 0 && gone(sent[0]) != gone(row) {
				break
			}
			due = due[1:]
			news := row.dirty()
			env, blobs, ok := r.envelope(row)
			if !ok {
				continue
			}
			if len(blobs) > maxSyncFiles {
				slog.Warn("too many files for the Godwit account: it stays on this device", "kind", row.kind, "files", len(blobs))
				continue
			}
			if missing, err := r.unsent(ctx, row.scope, blobs); err != nil {
				return false, err
			} else if len(missing) > 0 {
				if row != r.claims || row.env == nil || row.gone {
					r.files = append(r.files, missing...)
					continue
				}
				env.Data, blobs, news = claimData(row.env.Data, env.Data), r.draftBlobs(row), false
				row.pushed = syncClaim
			}
			raw, err := json.Marshal(env)
			if err != nil {
				return false, err
			}
			if len(raw) > maxSyncRecord {
				slog.Warn("too large for the Godwit account: it stays on this device", "kind", row.kind, "bytes", len(raw))
				continue
			}
			w := wireWrite{wireRecord: wireRecord{Scope: row.scope, ID: row.id, Version: max(row.version, row.base) + 1, Deleted: env.Gone}, Base: row.base}
			w.Data = r.keys[row.scope].seal(raw, recordPlace(row.scope, row.id, w.Version)...)
			for _, b := range blobs {
				w.Blobs = append(w.Blobs, b.blob)
			}
			ws, sent, envs, told, size = append(ws, w), append(sent, row), append(envs, env), append(told, news), size+len(w.Data)
			// Before it leaves: should the answer get lost, this device knows
			// what it may have written. A draft that is leaving unasked stays here.
			mark = append(mark, sqlite.Statement{SQL: "UPDATE sync_records SET pushes = ?, pushed = ? WHERE scope = ? AND id = ? AND leave != 'free'",
				Args: []any{row.pushes, row.pushed, row.scope, row.id}})
		}
		if len(ws) == 0 {
			break
		}
		res, err := r.s.db.Transaction(ctx, mark)
		if err != nil {
			return false, err
		}
		for i := len(ws) - 1; i >= 0; i-- {
			if res[i].Changes == 0 {
				ws, sent, envs, told = slices.Delete(ws, i, i+1), slices.Delete(sent, i, i+1), slices.Delete(envs, i, i+1), slices.Delete(told, i, i+1)
			}
		}
		if len(ws) == 0 {
			continue
		}
		got, err := r.srv.write(ctx, timeout, ws)
		if err != nil {
			return false, err
		}
		r.cfg.Offset = got.Now - r.now()
		if got.Seq > r.cfg.Head {
			r.cfg.Head = got.Seq
			if err := r.s.saveSyncConfig(ctx, r.cfg); err != nil {
				return false, err
			}
		}
		var save []sqlite.Statement
		for i, a := range got.Results {
			row := sent[i]
			switch {
			case len(a.Missing) > 0: // swept there since this device sent them
				for _, b := range a.Missing {
					save = append(save, sqlite.Statement{SQL: "DELETE FROM sync_blobs WHERE blob = ?", Args: []any{b}})
				}
				// Unless another device alone can send them again.
				again = again || told[i] || slices.ContainsFunc(r.draftBlobs(row), func(f syncFile) bool {
					return slices.Contains(a.Missing, f.blob) && (f.path != "" || f.data != nil)
				})
			case a.Conflict && a.Current == nil:
				row.base, again = 0, true
			case a.Conflict:
				if _, err := r.take(ctx, *a.Current); err != nil {
					return false, err
				}
				again = true
			default:
				row.version, row.base = ws[i].Version, ws[i].Version
				row.setEnv(envs[i])
				if told[i] {
					row.seen = row.pushed
				}
				if row.gone {
					row.local = 0
				}
				r.claimed = r.claimed || row == r.claims
				if row.leave == leaveAsked {
					save = append(save, row.setLeave(leaveGranted))
				}
				r.moved = true
			}
			save = append(save, row.save())
		}
		if err := r.write(ctx, save); err != nil {
			return false, err
		}
	}
	return again, nil
}

// envelope is what row's next version says, and the files it names; ok false
// when there is nothing to say.
func (r *syncRound) envelope(row *syncRow) (env *syncEnvelope, blobs []syncFile, ok bool) {
	seen := map[string]int64{}
	if row.env != nil {
		maps.Copy(seen, row.env.Seen)
	}
	if !row.dirty() { // the server lost it: as it was
		if row.env == nil {
			return nil, nil, false
		}
		return row.env, r.draftBlobs(row), true
	}
	env = &syncEnvelope{Kind: row.kind, Name: row.name, At: r.serverTime(row.changedAt), By: r.me(), Seen: seen,
		Weak: onPhone && r.cfg.Fresh && row.seen == ""}
	switch row.changed {
	case syncGone:
		env.Gone = true
	case syncSent:
		env.Gone, env.Data = true, sentData(row.text)
	default:
		i := slices.IndexFunc(r.items[row.kind], func(it *syncItem) bool {
			return !it.unsaid && it.hash == row.changed && it.local == row.local && (it.local != 0 || it.key == row.name)
		})
		if i < 0 {
			return nil, nil, false
		}
		it := r.items[row.kind][i]
		env.Data = it.data
		if row.kind == kindAccount {
			env.Data = r.withParent(row, it.data)
		}
		if it.draft != nil {
			blobs = it.draft.files
		}
	}
	row.pushes++
	row.pushed = row.changed
	seen[r.me()] = row.pushes
	return env, blobs, true
}

// syncFile is a file to send, from where it is (path or data), or to fetch.
type syncFile struct {
	scope, blob string
	path        string
	data        []byte
	fetch       bool
}

// unsent are those of files that the server may not have.
func (r *syncRound) unsent(ctx context.Context, scope string, files []syncFile) (out []syncFile, err error) {
	for _, f := range files {
		rows, err := r.s.db.Query(ctx, "SELECT 1 FROM sync_blobs WHERE blob = ?", f.blob)
		if err != nil {
			return nil, err
		}
		if len(rows.Values) == 0 && (f.path != "" || f.data != nil) {
			f.scope = scope
			out = append(out, f)
		}
	}
	return out, nil
}

// syncFilesDir holds the files fetched for drafts that wait for the rest.
func (s *Service) syncFilesDir() string { return filepath.Join(s.dataDir, "cache", "account") }

// move sends or fetches f. It holds no lock: a mail may leave meanwhile.
func (s *Service) moveSyncFile(ctx context.Context, srv *syncServer, keys map[string]*scopeKey, f syncFile) error {
	key := keys[f.scope]
	path := "/v1/blobs/" + f.scope + "/" + f.blob
	if f.fetch {
		raw, err := srv.do(ctx, syncFileTimeout, http.MethodGet, path, nil, syncFileMax)
		if err != nil {
			return err
		}
		if raw, err = key.open(raw, "file", f.scope, f.blob); err != nil {
			return err
		}
		if err := store.WriteFileAtomic(filepath.Join(s.syncFilesDir(), f.blob), raw); err != nil {
			return err
		}
		return s.exec(ctx, sentBlob(f.blob)) // it is there
	}
	data := f.data
	if f.path != "" {
		var err error
		if data, err = os.ReadFile(f.path); err != nil {
			return nil // gone with its draft: the next look sees
		}
	}
	if _, err := srv.do(ctx, syncFileTimeout, http.MethodPut, path, key.seal(data, "file", f.scope, f.blob), syncAnswerMax); err != nil {
		return err
	}
	return s.exec(ctx, sentBlob(f.blob))
}

// sentBlob notes that the server has a file.
func sentBlob(blob string) sqlite.Statement {
	return sqlite.Statement{SQL: "INSERT OR IGNORE INTO sync_blobs(blob) VALUES (?)", Args: []any{blob}}
}

// exchange brings this device and the account together. kinds are what to
// look at here, nil for all; pull asks what changed there first.
func (s *Service) exchange(ctx context.Context, kinds []*syncKind, pull bool) error {
	cfg, _, _, err := s.syncIdentity()
	if err != nil {
		return err
	}
	for range 20 {
		files, again, err := s.exchangeOnce(ctx, kinds, pull)
		if err == nil {
			var srv *syncServer
			var keys map[string]*scopeKey
			if len(files) > 0 {
				if _, keys, srv, err = s.syncIdentity(); err != nil {
					return err
				}
			}
			for _, f := range files {
				if err = s.moveSyncFile(ctx, srv, keys, f); errors.Is(err, errSyncMissing) || errors.Is(err, errSealed) {
					slog.Warn("a draft's file is not on the account's server", "err", err)
					s.setSyncProblem(SyncProblemDamaged)
					files, err = nil, nil
				} else if err != nil {
					break
				}
			}
		}
		if err != nil {
			s.syncFailed(ctx, cfg.Device, err)
			return err
		}
		if !again && len(files) == 0 {
			return nil
		}
		kinds, pull = nil, false // what was settled may be of any kind
	}
	return errors.New("the Godwit account does not settle")
}

func (s *Service) exchangeOnce(ctx context.Context, kinds []*syncKind, pull bool) (files []syncFile, again bool, err error) {
	unlock, err := s.syncTurn(ctx)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	r, err := s.newSyncRound(kinds)
	if err != nil {
		return nil, false, err
	}
	if err := r.look(ctx); err != nil {
		return nil, false, err
	}
	if pull || r.cfg.Fresh {
		if err := r.pull(ctx); err != nil {
			return nil, false, err
		}
		s.heardFromAccount(ctx)
		if r.cfg.Epoch != "" && r.started {
			if err := r.seedGone(ctx); err != nil {
				return nil, false, err
			}
		}
		if r.came && len(r.kinds) < len(syncKinds) { // it may be of a kind not looked at yet
			return nil, true, nil
		}
	}
	if again, err = r.apply(ctx); err != nil || again {
		return r.files, again, err
	}
	if again, err = r.push(ctx, syncCallTimeout, nil); err != nil {
		return nil, false, err
	}
	if !again && len(r.files) == 0 && r.cfg.Fresh {
		r.cfg.Fresh = false
		if err := s.saveSyncConfig(ctx, r.cfg); err != nil {
			return nil, false, err
		}
	}
	if r.moved {
		s.heardFromAccount(ctx)
		s.bus.Publish(events.Event{Type: events.SyncAccountChanged})
	}
	return r.files, again, nil
}
