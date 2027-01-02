// Package syncserver is the server of the Godwit account (ADR 0078): records
// and files that the user's devices sealed before they left, each with a
// version, a feed of what changed, and the devices that may ask. It never has
// a key: it compares versions and hands out bytes.
package syncserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Scopes are what a device may be let into: shared is what a program's Godwit
// gets too, private the user's own devices alone.
var Scopes = []string{"shared", "private"}

// EnrolTTL is how long a key to join with can be used.
const EnrolTTL = 15 * time.Minute

// blobGrace is how long a file waits for the record that names it.
const blobGrace = 24 * time.Hour

var (
	errCode    = errors.New("bad_code")
	errKeys    = errors.New("needs_keys")
	errFull    = errors.New("full")
	errUnknown = errors.New("unauthorized")
	errNobody  = errors.New("no device ever joined here")
	errMissing = errors.New("not_found")
)

var schema = []string{
	`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	// A device's name is sealed like a record, so nothing here says whose it is.
	// token is the SHA-256 of its bearer token.
	`CREATE TABLE IF NOT EXISTS devices (
		id TEXT PRIMARY KEY, token TEXT NOT NULL UNIQUE, scopes TEXT NOT NULL, name TEXT NOT NULL,
		kind TEXT NOT NULL, program INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, seen_at INTEGER NOT NULL)`,
	// A key to join with, by its SHA-256. device is who used it: the same one
	// asking again, its answer lost, is let in once more.
	`CREATE TABLE IF NOT EXISTS enrolments (
		code TEXT PRIMARY KEY, scopes TEXT NOT NULL, program INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL, device TEXT NOT NULL DEFAULT '')`,
	// What tells a scope's key from another, without being of use to find it.
	`CREATE TABLE IF NOT EXISTS keys (scope TEXT PRIMARY KEY, mark TEXT NOT NULL)`,
	// seq orders the changes of every scope: a record has the one of its last.
	// A deleted record stays, so a device that was away learns of it.
	`CREATE TABLE IF NOT EXISTS records (
		scope TEXT NOT NULL, id TEXT NOT NULL, version INTEGER NOT NULL, deleted INTEGER NOT NULL DEFAULT 0,
		data BLOB NOT NULL, seq INTEGER NOT NULL UNIQUE, device TEXT NOT NULL, PRIMARY KEY(scope, id)) WITHOUT ROWID`,
	`CREATE TABLE IF NOT EXISTS blobs (
		scope TEXT NOT NULL, id TEXT NOT NULL, data BLOB NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(scope, id))`,
	`CREATE TABLE IF NOT EXISTS record_blobs (
		scope TEXT NOT NULL, record TEXT NOT NULL, blob TEXT NOT NULL, PRIMARY KEY(scope, record, blob)) WITHOUT ROWID`,
	`CREATE INDEX IF NOT EXISTS record_blobs_blob ON record_blobs(scope, blob)`,
}

// Store is the server's database.
type Store struct {
	db  *database
	max int64            // bytes it may take
	now func() time.Time // tests replace it
}

// Open opens the database in dir, making it if there is none. maxBytes is how
// large it may grow.
func Open(ctx context.Context, dir string, maxBytes int64) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "sync.db")
	f, err := os.OpenFile(path, os.O_CREATE, 0o600) // SQLite would make it readable by others
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := openDatabase(path)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, max: maxBytes, now: time.Now}
	// FULL: a version that was granted is never taken back by a power cut, or
	// two devices could both be told that they may send a draft.
	for _, q := range []string{"PRAGMA auto_vacuum = INCREMENTAL", "PRAGMA journal_mode = WAL", "PRAGMA synchronous = FULL", "PRAGMA journal_size_limit = 16777216"} {
		if _, err := db.Query(ctx, q); err != nil {
			db.Close()
			return nil, err
		}
	}
	var stmts []statement
	for _, q := range schema {
		stmts = append(stmts, statement{SQL: q})
	}
	// A copy made by Backup has no epoch: restored, it gets a new one, and the
	// devices compare all they have with it.
	stmts = append(stmts, statement{SQL: "INSERT OR IGNORE INTO meta(key, value) VALUES ('epoch', ?), ('devices', '1')", Args: []any{token()}})
	if _, err := db.Transaction(ctx, stmts); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func token() string { return strings.ToLower(rand.Text()) }

func hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func str(v any) string { s, _ := v.(string); return s }
func num(v any) int64  { n, _ := v.(int64); return n }

// Device is who asks.
type Device struct {
	ID      string
	Scopes  []string
	Program bool
}

func (d Device) may(scope string) bool { return slices.Contains(d.Scopes, scope) }

func (d Device) scopeList() string { b, _ := json.Marshal(d.Scopes); return string(b) }

// device is the device whose token it is, errUnknown for none.
func (s *Store) device(ctx context.Context, bearer string) (Device, error) {
	rows, err := s.db.Query(ctx, "SELECT id, scopes, program, seen_at FROM devices WHERE token = ?", hash(bearer))
	if err != nil {
		return Device{}, err
	}
	if len(rows.Values) == 0 {
		// A device that reads "unauthorized" forgets its keys. A server that never
		// had one is the wrong one: started on an empty folder, its disk missing.
		any, err := s.db.Query(ctx, "SELECT 1 FROM devices UNION ALL SELECT 1 FROM meta WHERE key = 'reset' LIMIT 1")
		if err != nil {
			return Device{}, err
		}
		if len(any.Values) == 0 {
			return Device{}, errNobody
		}
		return Device{}, errUnknown
	}
	r, now := rows.Values[0], s.now().Unix()
	d := Device{ID: str(r[0]), Program: num(r[2]) != 0}
	if err := json.Unmarshal([]byte(str(r[1])), &d.Scopes); err != nil {
		return Device{}, err
	}
	if now-num(r[3]) >= 60 || now < num(r[3]) {
		// A full disk takes no note of it, and still gives what it has.
		if _, err := s.db.Execute(ctx, "UPDATE devices SET seen_at = ? WHERE id = ?", now, d.ID); err != nil && ctx.Err() == nil {
			slog.Warn("when a device was seen", "err", err)
		}
	}
	return d, nil
}

// still is errUnknown for a device that was taken out since its request began.
func (d Device) still(tx *tx) error {
	rows, err := tx.Query("SELECT 1 FROM devices WHERE id = ?", d.ID)
	if err == nil && len(rows.Values) == 0 {
		err = errUnknown
	}
	return err
}

// Enrol makes a key to join with, once, within EnrolTTL.
func (s *Store) Enrol(ctx context.Context, scopes []string, program bool) (code string, expires time.Time, err error) {
	code, expires = token(), s.now().Add(EnrolTTL)
	list, _ := json.Marshal(scopes)
	_, err = s.db.Transaction(ctx, []statement{
		{SQL: "DELETE FROM enrolments WHERE expires_at < ?", Args: []any{s.now().Add(-EnrolTTL).Unix()}},
		{SQL: "INSERT INTO enrolments(code, scopes, program, expires_at) VALUES (?, ?, ?, ?)", Args: []any{hash(code), string(list), program, expires.Unix()}}})
	return code, expires, err
}

// Keyed is whether the account has its keys: a new device then needs them, and
// only a device that is in can pass them on.
func (s *Store) Keyed(ctx context.Context) (bool, error) {
	rows, err := s.db.Query(ctx, "SELECT 1 FROM keys LIMIT 1")
	return err == nil && len(rows.Values) > 0, err
}

// joinRequest is what a new device says of itself. Keys marks the key that it
// has, or made, for each scope.
type joinRequest struct {
	Code string            `json:"code"`
	Name string            `json:"name"`
	Kind string            `json:"kind"`
	Keys map[string]string `json:"keys"`
}

// join lets the device with the token bearer in. The first one decides which
// key each scope has; any other must have the same.
func (s *Store) join(ctx context.Context, bearer string, in joinRequest) (Device, error) {
	var d Device
	err := s.db.TransactionFunc(ctx, func(tx *tx) error {
		rows, err := tx.Query("SELECT scopes, program, expires_at, device FROM enrolments WHERE code = ?", hash(in.Code))
		if err != nil {
			return err
		}
		if len(rows.Values) == 0 {
			return errCode
		}
		r := rows.Values[0]
		if err := json.Unmarshal([]byte(str(r[0])), &d.Scopes); err != nil {
			return err
		}
		d.Program = num(r[1]) != 0
		if used := str(r[3]); used != "" {
			rows, err := tx.Query("SELECT 1 FROM devices WHERE id = ? AND token = ?", used, hash(bearer))
			if err != nil {
				return err
			}
			if len(rows.Values) == 0 {
				return errCode
			}
			d.ID = used
			return nil
		}
		if num(r[2]) < s.now().Unix() {
			return errCode
		}
		if len(in.Keys) != len(d.Scopes) {
			return errKeys
		}
		for _, scope := range d.Scopes {
			mark := in.Keys[scope]
			if mark == "" {
				return errKeys
			}
			if _, err := tx.Execute("INSERT OR IGNORE INTO keys(scope, mark) VALUES (?, ?)", scope, mark); err != nil {
				return err
			}
			rows, err := tx.Query("SELECT 1 FROM keys WHERE scope = ? AND mark = ?", scope, mark)
			if err != nil {
				return err
			}
			if len(rows.Values) == 0 {
				return errKeys
			}
		}
		d.ID = token()
		now := s.now().Unix()
		if _, err := tx.Execute("INSERT INTO devices(id, token, scopes, name, kind, program, created_at, seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			d.ID, hash(bearer), d.scopeList(), in.Name, in.Kind, d.Program, now, now); err != nil {
			return err
		}
		if _, err := tx.Execute("UPDATE enrolments SET device = ? WHERE code = ?", d.ID, hash(in.Code)); err != nil {
			return err
		}
		_, err = tx.Execute(devicesMoved)
		return err
	})
	return d, err
}

const devicesMoved = "UPDATE meta SET value = CAST(value AS INTEGER) + 1 WHERE key = 'devices'"

// DeviceInfo is a device as the others see it. Name is sealed.
type DeviceInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Program  bool   `json:"program"`
	LastSeen int64  `json:"last_seen"` // Unix seconds
	Joined   int64  `json:"-"`         // the same, for the command line
}

// Devices are all devices, in the order they joined.
func (s *Store) Devices(ctx context.Context) ([]DeviceInfo, error) {
	rows, err := s.db.Query(ctx, "SELECT id, name, kind, program, seen_at, created_at FROM devices ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	out := make([]DeviceInfo, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, DeviceInfo{ID: str(r[0]), Name: str(r[1]), Kind: str(r[2]), Program: num(r[3]) != 0, LastSeen: num(r[4]), Joined: num(r[5])})
	}
	return out, nil
}

// Remove takes a device out: its token is worth nothing from here, nor is a key
// to join with that nobody used yet, which it may have made to come back.
func (s *Store) Remove(ctx context.Context, id string) error {
	return s.leave(ctx, id, statement{SQL: "DELETE FROM enrolments WHERE device = ''"})
}

func (s *Store) leave(ctx context.Context, id string, also ...statement) error {
	rs, err := s.db.Transaction(ctx, append([]statement{{SQL: "DELETE FROM devices WHERE id = ?", Args: []any{id}}, {SQL: devicesMoved}}, also...))
	if err == nil && rs[0] == 0 {
		return errMissing
	}
	return err
}

// Reset forgets every record, file, device and key: the next device to join
// starts the account again with what it has.
func (s *Store) Reset(ctx context.Context) error {
	var stmts []statement
	for _, t := range []string{"records", "record_blobs", "blobs", "devices", "enrolments", "keys"} {
		stmts = append(stmts, statement{SQL: "DELETE FROM " + t})
	}
	_, err := s.db.Transaction(ctx, append(stmts, statement{SQL: "UPDATE meta SET value = ? WHERE key = 'epoch'", Args: []any{token()}},
		statement{SQL: "INSERT OR REPLACE INTO meta(key, value) VALUES ('reset', '1')"}))
	return err
}

// Backup writes a copy of the database to path, which must not exist, while
// the server runs.
func (s *Store) Backup(ctx context.Context, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL, 0o600) // SQLite would make it readable by others
	if err != nil {
		return err
	}
	f.Close()
	if _, err = s.db.Execute(ctx, "VACUUM INTO ?", path); err == nil {
		err = forgetEpoch(ctx, path)
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// forgetEpoch makes the copy at path another database to the devices once it
// is restored (Open).
func forgetEpoch(ctx context.Context, path string) error {
	db, err := openDatabase(path)
	if err != nil {
		return err
	}
	_, err = db.Execute(ctx, "DELETE FROM meta WHERE key = 'epoch'")
	return errors.Join(err, db.Close())
}

// Record is a record as it travels.
type Record struct {
	Scope   string `json:"scope"`
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Deleted bool   `json:"deleted,omitempty"`
	Data    []byte `json:"data"`
}

// Changes is a page of what changed after a seq. Epoch names the database:
// another one than before means that seq says nothing.
type Changes struct {
	Epoch   string   `json:"epoch"`
	Seq     int64    `json:"seq"`
	More    bool     `json:"more,omitempty"`
	Devices int64    `json:"devices"` // moves as devices come and go
	Now     int64    `json:"now"`     // Unix milliseconds
	Fresh   bool     `json:"fresh,omitempty"`
	Records []Record `json:"records"`
}

// pageBytes and pageRecords bound a page of Changes, which holds one at least.
const (
	pageBytes   = 1 << 20 // what a phone with a poor line gets in one go
	pageRecords = 500
)

// changes is what of d's scopes changed after since.
func (s *Store) changes(ctx context.Context, d Device, since int64) (Changes, error) {
	out := Changes{Records: []Record{}}
	err := s.db.TransactionFunc(ctx, func(tx *tx) error {
		meta, err := tx.Query("SELECT (SELECT value FROM meta WHERE key = 'epoch'), CAST((SELECT value FROM meta WHERE key = 'devices') AS INTEGER), (SELECT IFNULL(max(seq), 0) FROM records)")
		if err != nil {
			return err
		}
		m := meta.Values[0]
		out.Epoch, out.Devices, out.Now = str(m[0]), num(m[1]), s.now().UnixMilli()
		head := num(m[2])
		sizes, err := tx.Query("SELECT seq, length(data) FROM records WHERE seq > ? AND scope IN (SELECT value FROM json_each(?)) ORDER BY seq LIMIT ?", since, d.scopeList(), pageRecords+1)
		if err != nil {
			return err
		}
		out.Seq = head
		last, total := int64(0), int64(0)
		for i, r := range sizes.Values {
			if total += num(r[1]); i == pageRecords || i > 0 && total > pageBytes {
				out.More, out.Seq = true, last
				break
			}
			last = num(r[0])
		}
		if last == 0 {
			return nil
		}
		rows, err := tx.Query("SELECT scope, id, version, deleted, data FROM records WHERE seq > ? AND seq <= ? AND scope IN (SELECT value FROM json_each(?)) ORDER BY seq", since, last, d.scopeList())
		if err != nil {
			return err
		}
		for _, r := range rows.Values {
			data, _ := r[4].([]byte)
			out.Records = append(out.Records, Record{Scope: str(r[0]), ID: str(r[1]), Version: num(r[2]), Deleted: num(r[3]) != 0, Data: data})
		}
		return nil
	})
	return out, err
}

// peek is where the database stands, without a record.
func (s *Store) peek(ctx context.Context) (Changes, error) {
	rows, err := s.db.Query(ctx, "SELECT (SELECT value FROM meta WHERE key = 'epoch'), CAST((SELECT value FROM meta WHERE key = 'devices') AS INTEGER), (SELECT IFNULL(max(seq), 0) FROM records)")
	if err != nil {
		return Changes{}, err
	}
	m := rows.Values[0]
	return Changes{Epoch: str(m[0]), Devices: num(m[1]), Seq: num(m[2]), Now: s.now().UnixMilli(), Records: []Record{}}, nil
}

// fresh is whether something changed after since that d did not write itself,
// or its devices moved on from dev.
func (s *Store) fresh(ctx context.Context, d Device, since, dev int64) (bool, error) {
	rows, err := s.db.Query(ctx, `SELECT EXISTS (SELECT 1 FROM records WHERE seq > ? AND device != ? AND scope IN (SELECT value FROM json_each(?)))
		OR ? NOT IN (0, CAST((SELECT value FROM meta WHERE key = 'devices') AS INTEGER)) OR ? > (SELECT IFNULL(max(seq), 0) FROM records)`, since, d.ID, d.scopeList(), dev, since)
	return err == nil && num(rows.Values[0][0]) != 0, err
}

// Write is a change of one record: it holds only while the record is at Base
// (0: it does not exist). Blobs are the files it names.
type Write struct {
	Record
	Base  int64    `json:"base"`
	Blobs []string `json:"blobs,omitempty"`
}

// Result is what became of a Write: done, or the record as it is instead
// (Current nil with Conflict: there is none), or the files it names that are
// not here.
type Result struct {
	Conflict bool     `json:"conflict,omitempty"`
	Current  *Record  `json:"current,omitempty"`
	Missing  []string `json:"missing,omitempty"`
}

// write applies each of ws on its own, all in one transaction. seq is the last
// change there is then.
func (s *Store) write(ctx context.Context, d Device, ws []Write) (out []Result, seq int64, err error) {
	out = make([]Result, len(ws))
	err = s.db.TransactionFunc(ctx, func(tx *tx) error {
		if err := d.still(tx); err != nil {
			return err
		}
		if err := s.room(tx, ws); err != nil {
			return err
		}
		for i, w := range ws {
			rows, err := tx.Query("SELECT version, deleted, data FROM records WHERE scope = ? AND id = ?", w.Scope, w.ID)
			if err != nil {
				return err
			}
			at := int64(0)
			if len(rows.Values) > 0 {
				r := rows.Values[0]
				at = num(r[0])
				if at != w.Base {
					data, _ := r[2].([]byte)
					out[i] = Result{Conflict: true, Current: &Record{Scope: w.Scope, ID: w.ID, Version: at, Deleted: num(r[1]) != 0, Data: data}}
					continue
				}
			}
			if at != w.Base {
				out[i] = Result{Conflict: true}
				continue
			}
			for _, b := range w.Blobs {
				rows, err := tx.Query("SELECT 1 FROM blobs WHERE scope = ? AND id = ?", w.Scope, b)
				if err != nil {
					return err
				}
				if len(rows.Values) == 0 {
					out[i].Missing = append(out[i].Missing, b)
				}
			}
			if len(out[i].Missing) > 0 {
				continue
			}
			if _, err := tx.Execute(`INSERT OR REPLACE INTO records(scope, id, version, deleted, data, seq, device)
				VALUES (?, ?, ?, ?, ?, (SELECT IFNULL(max(seq), 0) + 1 FROM records), ?)`, w.Scope, w.ID, w.Version, w.Deleted, w.Data, d.ID); err != nil {
				return err
			}
			if _, err := tx.Execute("DELETE FROM record_blobs WHERE scope = ? AND record = ?", w.Scope, w.ID); err != nil {
				return err
			}
			for _, b := range w.Blobs {
				if _, err := tx.Execute("INSERT OR IGNORE INTO record_blobs(scope, record, blob) VALUES (?, ?, ?)", w.Scope, w.ID, b); err != nil {
					return err
				}
			}
		}
		head, err := tx.Query("SELECT IFNULL(max(seq), 0) FROM records")
		if err == nil {
			seq = num(head.Values[0][0])
		}
		return err
	})
	return out, seq, err
}

// smallGrowth is what a record may grow by when there is no room: enough to
// say that a device sends a draft.
const smallGrowth = 4 << 10

// room is errFull when what ws bring does not fit. What deletes a record, or
// hardly makes it larger, has an eighth more.
func (s *Store) room(tx *tx, ws []Write) error {
	var more, small int64
	for _, w := range ws {
		n := int64(len(w.Data))
		if w.Base > 0 {
			rows, err := tx.Query("SELECT length(data) FROM records WHERE scope = ? AND id = ?", w.Scope, w.ID)
			if err != nil {
				return err
			}
			if len(rows.Values) > 0 {
				n = max(0, n-num(rows.Values[0][0]))
			}
		}
		if w.Deleted || w.Base > 0 && n <= smallGrowth {
			small += n
		} else {
			more += n
		}
	}
	if err := s.fits(tx, more, s.max); err != nil {
		return err
	}
	return s.fits(tx, small, s.max+s.max/8)
}

// fits is errFull when more bytes would take the database over limit.
func (s *Store) fits(tx *tx, more, limit int64) error {
	if more == 0 {
		return nil
	}
	rows, err := tx.Query("SELECT (SELECT page_count FROM pragma_page_count) - (SELECT freelist_count FROM pragma_freelist_count), (SELECT page_size FROM pragma_page_size)")
	if err != nil {
		return err
	}
	if num(rows.Values[0][0])*num(rows.Values[0][1])+more > limit {
		return errFull
	}
	return nil
}

// putBlob keeps a file; one that is here already waits for its record anew.
func (s *Store) putBlob(ctx context.Context, d Device, scope, id string, data []byte) error {
	return s.db.TransactionFunc(ctx, func(tx *tx) error {
		if err := d.still(tx); err != nil {
			return err
		}
		n, err := tx.Execute("UPDATE blobs SET created_at = ? WHERE scope = ? AND id = ?", s.now().Unix(), scope, id)
		if err != nil || n > 0 {
			return err
		}
		if err := s.fits(tx, int64(len(data)), s.max); err != nil {
			return err
		}
		_, err = tx.Execute("INSERT INTO blobs(scope, id, data, created_at) VALUES (?, ?, ?, ?)", scope, id, data, s.now().Unix())
		return err
	})
}

func (s *Store) blob(ctx context.Context, scope, id string) ([]byte, error) {
	rows, err := s.db.Query(ctx, "SELECT data FROM blobs WHERE scope = ? AND id = ?", scope, id)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return nil, errMissing
	}
	data, _ := rows.Values[0][0].([]byte)
	return data, nil
}

// sweep drops the files that no record names any more, and gives their room
// back to the disk.
func (s *Store) sweep(ctx context.Context) error {
	n, err := s.db.Execute(ctx, `DELETE FROM blobs WHERE created_at < ? AND NOT EXISTS
		(SELECT 1 FROM record_blobs b WHERE b.scope = blobs.scope AND b.blob = blobs.id)`, s.now().Add(-blobGrace).Unix())
	if err != nil || n == 0 {
		return err
	}
	_, err = s.db.Query(ctx, "PRAGMA incremental_vacuum")
	return err
}

// KeyPrefix starts a key to join with, so that one typed in the wrong place is
// known for what it is.
const KeyPrefix = "gs1."
