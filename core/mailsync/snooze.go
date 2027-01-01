package mailsync

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// Mail put away until a time (ADR 0076), as a sync sees it: the state
// messages of a snooze folder go to the snoozes tables and never to messages,
// so no list, count, search, rule or notification can meet one.

// RoleSnoozed is the role of the folder where mail put away waits.
const RoleSnoozed = "snoozed"

// isSnoozeFolder reports whether f is that folder, by its last name segment.
func isSnoozeFolder(f backend.Folder) bool {
	name := f.Name
	if f.Delim != "" {
		name = name[strings.LastIndex(name, f.Delim)+len(f.Delim):]
	}
	return f.Role == "" && name == mail.SnoozeFolder
}

// AddSnoozeFolder stores the snooze folder f another part created on the
// server, as a sync would, and returns its row.
func AddSnoozeFolder(ctx context.Context, db *store.DB, accountID int64, f backend.Folder) (int64, error) {
	if _, err := db.Execute(ctx, `INSERT INTO folders(account_id, server_ref, name, role, delim, role_since) VALUES (?, ?, ?, ?, ?, unixepoch())
		ON CONFLICT(account_id, server_ref) DO UPDATE SET role = excluded.role`, accountID, string(f.Ref), f.Name, RoleSnoozed, f.Delim); err != nil {
		return 0, err
	}
	rows, err := db.Query(ctx, "SELECT id FROM folders WHERE account_id = ? AND server_ref = ?", accountID, string(f.Ref))
	if err != nil || len(rows.Values) == 0 {
		return 0, err
	}
	return store.Int(rows.Values[0][0]), nil
}

// snoozeState is the state p carries (mail.ParseSnooze: Godwit's own only). One
// in an inbox is an ordinary message: the user moved it there, and what is in
// the inbox shows.
func snoozeState(f *folder, p *mail.Parsed) (mail.SnoozeState, bool) {
	if f.role == "inbox" {
		return mail.SnoozeState{}, false
	}
	return mail.ParseSnooze(p)
}

// storeSnooze stores state st, whose message is at m. The claims on one mail
// share a row, whose until is when the server received the last of them.
func (s *syncRun) storeSnooze(ctx context.Context, f *folder, m backend.MessageAppeared, st mail.SnoozeState) error {
	if st.Kind == mail.SnoozeClaim {
		st.Until = m.Content.Date.Unix()
	}
	stmts := []sqlite.Statement{{SQL: `INSERT INTO snoozes(account_id, token, kind, seq, until, created_at, server_id, noticed_at) VALUES (?, ?, ?, ?, ?, ?, ?, unixepoch())
		ON CONFLICT(account_id, token) DO UPDATE SET server_id = coalesce(server_id, excluded.server_id), until = max(until, excluded.until),
			status = CASE WHEN status = 'appending' OR kind = '` + mail.SnoozeClaim + `' THEN '' ELSE status END`,
		Args: []any{s.a.id, st.Token, st.Kind, st.Seq, st.Until, st.Created, nullable(m.ServerID)}}}
	const row = "(SELECT id FROM snoozes WHERE account_id = ? AND token = ?)"
	for _, id := range st.IDs {
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT OR IGNORE INTO snooze_mail(snooze_id, message_id_hdr) VALUES (" + row + ", ?)", Args: []any{s.a.id, st.Token, id}})
	}
	stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO snooze_locations(folder_id, server_ref, snooze_id, deleted) VALUES (?, ?, ` + row + `, ?)
		ON CONFLICT(folder_id, server_ref) DO UPDATE SET snooze_id = excluded.snooze_id, deleted = excluded.deleted`,
		Args: []any{f.id, string(m.Ref), s.a.id, st.Token, deletedFlag(m.Flags)}})
	s.r.snoozed = s.r.snoozed || st.Kind != mail.SnoozeClaim
	_, err := s.db.Transaction(ctx, stmts)
	return err
}

func deletedFlag(fl backend.Flags) bool {
	return slices.ContainsFunc(fl.Keywords, func(k string) bool { return strings.EqualFold(k, `\Deleted`) })
}

// locateSnoozes is locate for the messages of ms that are state messages, in
// one more folder (Gmail) or given their ServerID; it returns the others.
func (s *syncRun) locateSnoozes(ctx context.Context, f *folder, ms []backend.MessageAppeared) ([]backend.MessageAppeared, error) {
	rest := make([]backend.MessageAppeared, 0, len(ms))
	var stmts []sqlite.Statement
	for page := range slices.Chunk(ms, 500) {
		var ids, refs []any
		for _, m := range page {
			ids, refs = append(ids, m.ServerID), append(refs, string(m.Ref))
		}
		rows, err := s.db.Query(ctx, "SELECT server_id, id FROM snoozes WHERE account_id = ? AND server_id IN ("+marks(len(ids))+")", append([]any{s.a.id}, ids...)...)
		if err != nil {
			return nil, err
		}
		byID := map[string]int64{}
		for _, v := range rows.Values {
			byID[store.Str(v[0])] = store.Int(v[1])
		}
		if rows, err = s.db.Query(ctx, "SELECT server_ref, snooze_id FROM snooze_locations WHERE folder_id = ? AND server_ref IN ("+marks(len(refs))+")", append([]any{f.id}, refs...)...); err != nil {
			return nil, err
		}
		held := map[string]int64{}
		for _, v := range rows.Values {
			held[store.Str(v[0])] = store.Int(v[1])
		}
		for _, m := range page {
			at, known := held[string(m.Ref)], byID[m.ServerID]
			switch {
			case at != 0: // stored by this device, which did not know its ServerID
				stmts = append(stmts, sqlite.Statement{SQL: "UPDATE snoozes SET server_id = ? WHERE id = ? AND server_id IS NULL", Args: []any{nullable(m.ServerID), at}})
			case m.ServerID == "" || known == 0:
				rest = append(rest, m)
			case f.role == "inbox": // an ordinary message there: the next round fetches it whole
				stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM snoozes WHERE id = ?", Args: []any{known}},
					sqlite.Statement{SQL: "UPDATE folders SET snapshot_needed = 1 WHERE id = ?", Args: []any{f.id}})
				f.snapshotNeeded = true
			default:
				stmts = append(stmts, sqlite.Statement{SQL: "INSERT OR IGNORE INTO snooze_locations(folder_id, server_ref, snooze_id) VALUES (?, ?, ?)", Args: []any{f.id, string(m.Ref), known}})
			}
		}
	}
	if len(stmts) == 0 {
		return rest, nil
	}
	_, err := s.db.Transaction(ctx, stmts)
	return rest, err
}

// applySnoozeFlags is applyFlags for f's state messages: one gone or flagged
// \Deleted no longer counts.
func applySnoozeFlags(ctx context.Context, db *store.DB, f *folder, snap map[backend.MessageRef]backend.Flags, refs []backend.MessageRef, r *result) error {
	rows, err := db.Query(ctx, `SELECT l.server_ref, l.deleted, s.kind FROM snooze_locations l JOIN snoozes s ON s.id = l.snooze_id WHERE l.folder_id = ?`, f.id)
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	var stmts []sqlite.Statement
	for _, v := range rows.Values {
		ref := backend.MessageRef(store.Str(v[0]))
		if refs != nil && !slices.Contains(refs, ref) {
			continue
		}
		fl, on := snap[ref]
		switch deleted := deletedFlag(fl); {
		case !on:
			stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM snooze_locations WHERE folder_id = ? AND server_ref = ?", Args: []any{f.id, string(ref)}})
		case deleted != (store.Int(v[1]) != 0):
			stmts = append(stmts, sqlite.Statement{SQL: "UPDATE snooze_locations SET deleted = ? WHERE folder_id = ? AND server_ref = ?", Args: []any{deleted, f.id, string(ref)}})
		default:
			continue
		}
		r.snoozed = r.snoozed || store.Str(v[2]) != mail.SnoozeClaim
	}
	if len(stmts) == 0 {
		return nil
	}
	_, err = db.Transaction(ctx, stmts)
	return err
}

// snoozeNews is how much later than the last time it was put away a mail may
// have arrived and still be the one that was: the clocks that tell the two
// times, the server's and a device's, differ.
const snoozeNews = 10 * time.Minute

// notSnoozed reports whether the arrival p in f is new mail: not mail that was
// put away, nor mail that comes back from there. A state names it by its
// Message-ID, which its sender may use again, so mail that reached the server
// after the user last put that one away is new.
func notSnoozed(ctx context.Context, db *store.DB, accountID int64, f *folder, p *mail.Parsed) (bool, error) {
	if f.role == RoleSnoozed {
		return false, nil
	}
	if f.role != "inbox" || p.MessageID == "" {
		return true, nil
	}
	rows, err := db.Query(ctx, "SELECT MAX(s.created_at) FROM snooze_mail k JOIN snoozes s ON s.id = k.snooze_id WHERE k.message_id_hdr = ? AND s.account_id = ?", p.MessageID, accountID)
	if err != nil || len(rows.Values) == 0 || rows.Values[0][0] == nil {
		return err == nil, err
	}
	return p.ArrivedAt().After(time.Unix(store.Int(rows.Values[0][0]), 0).Add(snoozeNews)), nil
}

// heldAt is the due time, in Unix milliseconds, of an op that waits for
// something else than a time: never.
const heldAt = int64(1) << 50

// opBack is the condition on ops (no alias, or none that hides kind and
// payload) that it is a move back from a snooze folder (movePayload.Back).
const opBack = "(kind = 'move' AND IFNULL(json_extract(payload, '$.back'), 0))"

// opReturn is opBack, or the change of flags that goes with such a move
// (flagsPayload.In).
const opReturn = "(CASE WHEN json_valid(payload) THEN kind = 'move' AND IFNULL(json_extract(payload, '$.back'), 0) OR kind = 'flags' AND IFNULL(json_extract(payload, '$.in'), 0) ELSE 0 END)"

// opSnoozed is opReturn, or a move into a snooze folder (movePayload.Snooze).
const opSnoozed = "(CASE WHEN json_valid(payload) THEN kind = 'move' AND (IFNULL(json_extract(payload, '$.back'), 0) OR json_extract(payload, '$.snooze') IS NOT NULL) OR kind = 'flags' AND IFNULL(json_extract(payload, '$.in'), 0) ELSE 0 END)"

// SnoozesUnsent reports whether the account's server has yet to be told of
// mail put away or brought back here: a move, its flags, or a state to store
// or to remove.
func SnoozesUnsent(ctx context.Context, db *store.DB, accountID int64) (bool, error) {
	rows, err := db.Query(ctx, `SELECT EXISTS (SELECT 1 FROM ops WHERE account_id = ?1 AND state = 'pending' AND `+opSnoozed+`)
		OR EXISTS (SELECT 1 FROM snoozes s WHERE s.account_id = ?1 AND (s.status IN ('queued', 'appending') OR s.status = 'dropped' AND (
			NOT EXISTS (SELECT 1 FROM snooze_locations l WHERE l.snooze_id = s.id)
			OR EXISTS (SELECT 1 FROM snooze_locations l JOIN folders f ON f.id = l.folder_id WHERE l.snooze_id = s.id AND l.deleted = 0 AND f.role = '`+RoleSnoozed+`'))))`, accountID)
	return err == nil && len(rows.Values) > 0 && store.Int(rows.Values[0][0]) != 0, err
}

// broughtBack are the statements for message msg, gone from snooze folder f on
// the server while this device was to bring it back: another did, so the move
// waits for the message in the inbox as one that was sent does, and its flags
// are the server's.
func broughtBack(msg, f int64) []sqlite.Statement {
	return []sqlite.Statement{
		opsTo(opCancelled, fromPending, "", "message_id = ? AND kind = 'flags' AND "+opReturn+" AND json_extract(payload, '$.in') = ?", msg, f),
		opsTo(opAwaiting, fromPending, "", "message_id = ? AND src_folder_id = ? AND "+opBack, msg, f),
	}
}

// HoldBacks holds the account's moves out of a snooze folder that were not
// sent, with their flags: what the other devices said has to be read first. It
// holds the moves into it too, also one that was tried, as long as their state
// holds: another device may have taken that away meanwhile (pushSnoozes).
func HoldBacks(accountID int64) sqlite.Statement {
	return sqlite.Statement{SQL: `UPDATE ops SET payload = json_set(payload, '$.due_at', ?1) WHERE account_id = ?2 AND state = 'pending' AND (attempts = 0 AND ` + opReturn + `
		OR ` + PutsAway + ` IN (SELECT token FROM snoozes WHERE account_id = ?2 AND status != 'dropped'))`, Args: []any{heldAt, accountID}}
}

// ReleaseBacks lets them go, and with them a move into the folder that was tried
// and whose state is no more: the server refused that, or the user took it back.
// The return that waits for the move sees to the mail (neverLeft). One whose
// state holds goes when that is on the server (ReleaseSnooze).
func ReleaseBacks(accountID int64) sqlite.Statement {
	return sqlite.Statement{SQL: `UPDATE ops SET payload = json_remove(payload, '$.due_at') WHERE account_id = ?1 AND state = 'pending' AND (` + opReturn + `
		OR attempts > 0 AND ` + PutsAway + ` IS NOT NULL AND ` + PutsAway + ` NOT IN (SELECT token FROM snoozes WHERE account_id = ?1 AND status != 'dropped'))`, Args: []any{accountID}}
}

// asking is the SQL expression, with its args, of the payload p of a move of
// message msg that the user asks for now. Its Asked compares with the Seq of
// the states that name the message: it is no less than that of any which this
// device knows, so a state with a higher one is what the user did later, on
// another device. A zero now is the clock asking, and p says it when it has an
// Asked already.
func asking(p movePayload, msg int64, now time.Time) (string, []any) {
	const after = "'$.after', (SELECT max(id) FROM messages)"
	switch {
	case p.Asked != 0:
		return "json_set(?, " + after + ")", []any{payload(p)}
	case now.IsZero():
		return "?", []any{payload(p)}
	}
	return `json_set(?, '$.asked', max(?, IFNULL((SELECT max(s.seq) FROM messages m JOIN snooze_mail k ON k.message_id_hdr = m.message_id
		JOIN snoozes s ON s.id = k.snooze_id AND s.account_id = m.account_id WHERE m.id = ? AND s.kind = '` + mail.SnoozeWait + `'), 0)), ` + after + `)`, []any{payload(p), now.Unix(), msg}
}

// Back is a queued move that brings a message back from the snooze folder
// From, where the server still has it, and that no later change of the message
// waits for.
type Back struct {
	op, Message, From int64
	// Sent: an attempt may have reached the server. Unread: the message is
	// marked unread with it, which the server does not know yet.
	Sent, Unread bool
	// Asked is movePayload.Asked: 0 when the clock brings it back.
	Asked int64
}

// Backs lists the account's.
func Backs(ctx context.Context, db *store.DB, accountID int64) ([]Back, error) {
	rows, err := db.Query(ctx, `SELECT id, message_id, src_folder_id, attempts > 0,
			EXISTS (SELECT 1 FROM ops o WHERE o.message_id = ops.message_id AND o.kind = 'flags' AND o.state = 'pending' AND json_valid(o.payload) AND json_extract(o.payload, '$.in') = ops.src_folder_id),
			IFNULL(json_extract(payload, '$.asked'), 0)
		FROM ops WHERE account_id = ? AND state = 'pending' AND `+opBack+`
			AND NOT EXISTS (SELECT 1 FROM ops o WHERE o.message_id = ops.message_id AND o.id > ops.id AND o.state IN `+unfinished+`)
			AND EXISTS (SELECT 1 FROM message_locations l WHERE l.message_id = ops.message_id AND l.folder_id = ops.src_folder_id AND l.server_ref IS NOT NULL)`, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]Back, len(rows.Values))
	for i, v := range rows.Values {
		out[i] = Back{op: store.Int(v[0]), Message: store.Int(v[1]), From: store.Int(v[2]), Sent: store.Int(v[3]) != 0, Unread: store.Int(v[4]) != 0, Asked: store.Int(v[5])}
	}
	return out, nil
}

// CancelBack takes b back, with its flags. Only for the goroutine that pushes
// the account's ops: any other may come too late, and uses QueueSnooze.
func CancelBack(b Back) []sqlite.Statement {
	return []sqlite.Statement{
		opsTo(opCancelled, fromPending, "", "id = ?", b.op),
		opsTo(opCancelled, fromPending, "", "message_id = ? AND kind = 'flags' AND "+opReturn, b.Message),
	}
}

// FolderLost settles the account's queued returns once its snooze folder is
// gone from the server. The mail went with the folder, but for Gmail's
// (stable), which is in All Mail then: it gets its inbox label all the same.
func FolderLost(ctx context.Context, db *store.DB, accountID int64, stable bool) error {
	const lost = "account_id = ? AND state = 'pending' AND " + opReturn + " AND NOT EXISTS (SELECT 1 FROM folders f WHERE f.id = IFNULL(json_extract(payload, '$.in'), src_folder_id))"
	stmts := []sqlite.Statement{opsTo(opCancelled, fromPending, "", lost+" AND kind = 'flags'", accountID)}
	if stable {
		stmts = append(stmts, sqlite.Statement{SQL: "UPDATE ops SET src_folder_id = NULL, payload = json_remove(payload, '$.due_at') WHERE " + lost + " AND src_folder_id IS NOT NULL", Args: []any{accountID}})
	} else {
		stmts = append(stmts, opsTo(opCancelled, fromPending, "", lost, accountID))
	}
	_, err := db.Transaction(ctx, stmts)
	return err
}

// QueueSnooze queues moving message msg out of src into the snooze folder
// dst, held until ReleaseSnooze says that the state token names, whose Seq is
// seq, is on the server: no mail is put away that nothing would bring back.
// instead is its return, if one is queued that nothing has sent yet: that is
// cancelled, and the message stays where it waits (QueueStay). A seq of 0 is a
// state of before that holds again, for which the user asks nothing.
func QueueSnooze(accountID, msg, src, dst int64, token string, seq int64, instead Back) []sqlite.Statement {
	const cancelled = "EXISTS (SELECT 1 FROM ops WHERE id = ? AND state = 'cancelled')"
	p, args := asking(movePayload{DueAt: heldAt, Snooze: token, Asked: seq}, msg, time.Time{})
	return []sqlite.Statement{
		CancelStay(msg, src),
		opsTo(opCancelled, fromPending, "", "id = ? AND attempts = 0", instead.op),
		opsTo(opCancelled, fromPending, "", "message_id = ? AND kind = 'flags' AND "+opReturn+" AND "+cancelled, msg, instead.op),
		{SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, depends_on, created_at)
			SELECT ?, ?, 'move', ?, ?, ` + p + `, ` + latestOp + `, unixepoch() WHERE NOT ` + cancelled,
			Args: slices.Concat([]any{accountID, msg, src, dst}, args, []any{msg, instead.op})},
		{SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, depends_on, created_at)
			SELECT ?, ?, 'move', ?, ?, ` + p + `, ` + latestOp + `, unixepoch() WHERE ? != 0 AND ` + cancelled,
			Args: slices.Concat([]any{accountID, msg, dst, dst}, args, []any{msg, seq, instead.op})},
	}
}

// CancelSnooze takes back the moves QueueSnooze held for the state that have
// not been sent: their messages are where they were, and what is queued after
// takes them from there.
func CancelSnooze(ctx context.Context, db *store.DB, token string) ([]sqlite.Statement, error) {
	rows, err := db.Query(ctx, "SELECT id, message_id, src_folder_id, dst_folder_id FROM ops WHERE attempts = 0 AND message_id IS NOT NULL AND "+snoozeOps, token)
	if err != nil {
		return nil, err
	}
	var out []sqlite.Statement
	for _, v := range rows.Values {
		id, msg := store.Int(v[0]), store.Int(v[1])
		out = append(append(out,
			opsTo(opCancelled, fromPending, "", "id = ? AND attempts = 0", id),
			sqlite.Statement{SQL: `UPDATE ops SET src_folder_id = ? WHERE message_id = ? AND kind IN ('move', 'purge') AND state = 'pending'
				AND src_folder_id = ? AND id > ? AND EXISTS (SELECT 1 FROM ops WHERE id = ? AND state = 'cancelled')`, Args: []any{v[2], msg, v[3], id, id}}),
			settle(msg)...)
	}
	return out, nil
}

const snoozeOps = "kind = 'move' AND state = 'pending' AND json_extract(payload, '$.snooze') = ?"

// ReleaseSnooze lets the moves QueueSnooze held for the state go.
func ReleaseSnooze(token string) sqlite.Statement {
	return sqlite.Statement{SQL: "UPDATE ops SET payload = json_remove(payload, '$.due_at') WHERE " + snoozeOps, Args: []any{token}}
}

// HoldSnooze holds the state's moves that the server has not done yet again.
func HoldSnooze(token string) sqlite.Statement {
	return sqlite.Statement{SQL: "UPDATE ops SET payload = json_set(payload, '$.due_at', ?) WHERE " + snoozeOps, Args: []any{heldAt, token}}
}

// RenameSnooze has the state's moves that have not been sent wait for the
// state to, which says the same in its place.
func RenameSnooze(token, to string) sqlite.Statement {
	return sqlite.Statement{SQL: "UPDATE ops SET payload = json_replace(payload, '$.snooze', ?, '$.state', ?) WHERE state = 'pending' AND " + StateOf + " = ?", Args: []any{to, to, token}}
}

// CancelStateless takes back the account's moves that put mail away for a state
// that is no more, and that were not sent: the user took the Snooze back just as
// the push tried the move, and the server did nothing.
func CancelStateless(ctx context.Context, db *store.DB, accountID int64) error {
	rows, err := db.Query(ctx, "SELECT DISTINCT "+PutsAway+" FROM ops WHERE account_id = ?1 AND state = 'pending' AND attempts = 0 AND "+PutsAway+" IS NOT NULL AND "+PutsAway+
		" NOT IN (SELECT token FROM snoozes WHERE account_id = ?1 AND status != 'dropped')", accountID)
	if err != nil {
		return err
	}
	for _, v := range rows.Values {
		cancel, err := CancelSnooze(ctx, db, store.Str(v[0]))
		if err != nil {
			return err
		}
		if _, err := db.Transaction(ctx, cancel); err != nil {
			return err
		}
	}
	return nil
}

// UnsentSnoozes are the tokens of the account's states whose moves wait to be
// pushed, or of which the time has come before they were.
func UnsentSnoozes(ctx context.Context, db *store.DB, accountID int64) (map[string]bool, error) {
	rows, err := db.Query(ctx, "SELECT DISTINCT "+StateOf+" FROM ops WHERE account_id = ? AND state = 'pending' AND "+StateOf+" IS NOT NULL", accountID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, v := range rows.Values {
		out[store.Str(v[0])] = true
	}
	return out, nil
}

// BackWhy is why a message comes back.
type BackWhy int

const (
	BackDue     BackWhy = iota // its time has come
	BackAsked                  // the user wants it now
	BackUndone                 // he took back what he did
	BackRefused                // the server did not take its state
)

// PutsAway is the SQL expression on ops of the token of the state that a move
// puts mail away for, NULL for none, and StateOf the same with a move that was
// to (movePayload.State).
const (
	PutsAway = "(CASE WHEN kind = 'move' AND json_valid(payload) THEN json_extract(payload, '$.snooze') END)"
	StateOf  = "(CASE WHEN kind = 'move' AND json_valid(payload) THEN coalesce(json_extract(payload, '$.snooze'), json_extract(payload, '$.state')) END)"
)

// QueueBack queues moving message msg back out of the snooze folder src into
// dst, for one transaction, and with unread marking it unread there first. Both
// are held until ReleaseBacks. A move into src that nothing has sent yet is
// cancelled instead: the message never left dst on the server, where the user
// may have read it since, so what the server says of its flags holds from the
// next sync on. But he may have moved it from there on another device, before he
// put it away here (queueHome).
func QueueBack(ctx context.Context, db *store.DB, accountID, msg, src, dst int64, unread bool, why BackWhy, now time.Time) ([]sqlite.Statement, error) {
	r, err := db.Query(ctx, `SELECT id FROM ops WHERE message_id = ? AND kind = 'move' AND dst_folder_id = ? AND src_folder_id = ?
		AND state = 'pending' AND attempts = 0 ORDER BY id DESC LIMIT 1`, msg, src, dst)
	if err != nil {
		return nil, err
	}
	var cancel int64
	if len(r.Values) > 0 {
		cancel = store.Int(r.Values[0][0])
	}
	const cancelled = "EXISTS (SELECT 1 FROM ops WHERE id = ? AND state = 'cancelled')"
	out := []sqlite.Statement{CancelStay(msg, src), opsTo(opCancelled, fromPending, "", "id = ? AND attempts = 0", cancel)}
	if unread {
		home := markSnapshotNeeded(msg)
		out = append(out, sqlite.Statement{SQL: home.SQL + " AND " + cancelled, Args: append(home.Args, cancel)},
			sqlite.Statement{SQL: `INSERT INTO ops(account_id, message_id, kind, payload, depends_on, created_at)
				SELECT ?, ?, 'flags', ?, ` + latestOp + `, unixepoch() WHERE NOT ` + cancelled,
				Args: []any{accountID, msg, payload(flagsPayload{Remove: []string{`\Seen`}, In: src, DueAt: heldAt}), msg, cancel}})
	}
	switch why {
	case BackDue:
		out = append(out, queueHome(msg, dst, cancel, 0))
	case BackAsked:
		out = append(out, queueHome(msg, dst, cancel, now.Unix()))
	}
	if why == BackDue || why == BackRefused {
		now = time.Time{} // it gives way to any later time
	}
	back := movePayload{Back: true, DueAt: heldAt}
	if why == BackDue { // of a time that no server knew: as if the user had asked for it then
		stay, err := db.Query(ctx, "SELECT "+opAsked+" FROM ops WHERE message_id = ? AND kind = 'move' AND src_folder_id = ? AND dst_folder_id = ? AND state = 'pending'", msg, src, src)
		if err != nil {
			return nil, err
		}
		if len(stay.Values) > 0 {
			back.Asked = store.Int(stay.Values[0][0])
		}
	}
	p, args := asking(back, msg, now)
	return append(out, sqlite.Statement{SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, depends_on, created_at)
		SELECT ?, ?, 'move', ?, ?, ` + p + `, ` + latestOp + `, unixepoch() WHERE NOT ` + cancelled,
		Args: append(append([]any{accountID, msg, src, dst}, args...), msg, cancel)}), nil
}

// neverLeft settles o, a move that puts a message away, when an attempt of it
// was cut off and its time has come since: if the message never left the inbox
// on the server, nothing is sent, neither the move nor its return. Else the
// message would go and come back for nothing, and be marked unread on the way.
// A message of which the snooze folder may have a copy, on a server without
// MOVE, takes that way.
func (p *pusher) neverLeft(ctx context.Context, o op) (bool, error) {
	r, err := p.db.Query(ctx, `SELECT m.message_id, f.server_ref, l.server_ref, d.server_ref FROM messages m
		JOIN message_locations l ON l.message_id = m.id AND l.folder_id = ? AND l.server_ref IS NOT NULL
		JOIN folders f ON f.id = l.folder_id JOIN folders d ON d.id = ? WHERE m.id = ? AND m.message_id != ''
			AND EXISTS (SELECT 1 FROM ops WHERE message_id = m.id AND id > ? AND state = 'pending' AND src_folder_id = d.id AND dst_folder_id = f.id AND `+opBack+`)`,
		o.src, o.dst, o.msg, o.id)
	if err != nil || len(r.Values) == 0 {
		return false, err
	}
	v := r.Values[0]
	here, err := p.recv.Find(ctx, backend.FolderRef(store.Str(v[1])), store.Str(v[0]), 0)
	if err != nil || !slices.Contains(here, backend.MessageRef(store.Str(v[2]))) {
		return false, refusedLook(o, err)
	}
	if cl, ok := p.recv.(backend.Claimer); ok {
		if atomic, err := cl.AtomicMove(ctx); err != nil {
			return false, err
		} else if !atomic {
			if away, err := p.recv.Find(ctx, backend.FolderRef(store.Str(v[3])), store.Str(v[0]), 0); err != nil || len(away) > 0 {
				return false, refusedLook(o, err)
			}
			// The attempt may have made a copy, flagged this one, and another
			// device taken the copy back to the inbox since.
			var mp movePayload
			_ = json.Unmarshal([]byte(o.payload), &mp)
			left := []string{`\Deleted`}
			if mp.Before != nil && mp.Before.Token != "" {
				left = append(left, mp.Before.Token)
			}
			at := backend.Location{Folder: backend.FolderRef(store.Str(v[1])), Ref: backend.MessageRef(store.Str(v[2]))}
			res, err := p.recv.Apply(ctx, backend.SetFlags{At: at, Remove: backend.Flags{Keywords: left}})
			if errors.Is(err, backend.ErrNotFound) {
				return false, nil
			}
			if err != nil || res.Outcome != backend.Done {
				return false, refusedLook(o, err)
			}
		}
	}
	_, err = p.db.Transaction(ctx, append([]sqlite.Statement{
		opsTo(opCancelled, fromPending, "", "id = ?", o.id),
		opsTo(opCancelled, fromPending, "", `message_id = ? AND id > ? AND (kind = 'move' AND src_folder_id = ? AND dst_folder_id = ? OR kind = 'flags' AND json_extract(payload, '$.in') = ?)
			AND `+opReturn, o.msg, o.id, o.dst, o.src, o.dst),
		markSnapshotNeeded(o.msg),
	}, settle(o.msg)...))
	return err == nil, err
}

// ClaimLease is how long a device that said it brings a mail back keeps the
// others from doing it: far longer than a COPY and an EXPUNGE take. Tests lower it.
var ClaimLease = 15 * time.Minute

// CopySettles is how long the copy that a cut off return left in the inbox has
// been seen there before the one that waits is removed: longer than a device
// that goes on after it stopped takes to delete the one it copied. Tests lower it.
var CopySettles = 2 * time.Minute

// claimBack makes sure that taking o's message out of the snooze folder, from
// at, leaves it somewhere, and once if it can. Several devices bring it back at
// the same minute, perhaps as the user moves it himself, and a server without
// MOVE copies a message before it deletes it. There a device first claims the
// message. Then it copies it, unless the inbox has the copy that a move of
// this very message left there when its device stopped halfway: then the one
// that waits is removed (backend.Claimer.Copied). Nothing else is proof, above
// all not the same mail in another folder: the mail would be gone from the
// inbox, where a second one does no harm. proceed is false while there is
// something to wait for. release gives the claim back once the move ended.
func (p *pusher) claimBack(ctx context.Context, o op, at backend.Location) (release func(), proceed bool, err error) {
	nothing := func() {}
	cl, ok := p.recv.(backend.Claimer)
	if !ok {
		return nothing, true, nil
	}
	if atomic, err := cl.AtomicMove(ctx); err != nil || atomic {
		return nothing, err == nil, err
	}
	r, err := p.db.Query(ctx, `SELECT m.message_id, a.email, (SELECT value FROM meta WHERE key = 'install_id') FROM messages m JOIN accounts a ON a.id = m.account_id WHERE m.id = ?`, o.msg)
	if err != nil || len(r.Values) == 0 || store.Str(r.Values[0][0]) == "" {
		return nothing, err == nil, err
	}
	mid, email, owner := store.Str(r.Values[0][0]), store.Str(r.Values[0][1]), store.Str(r.Values[0][2])
	dst, err := p.destination(ctx, o.dst)
	if err != nil || dst.ref == "" {
		return nothing, err == nil, err // pushOp fails it
	}
	raw, id, err := mail.BuildSnoozeClaim(email, mid, map[string]string{backend.ClaimHeader: owner}, time.Now())
	if err != nil {
		return nothing, false, err
	}
	claim := backend.Claim{Folder: at.Folder, Raw: raw, MessageID: id, Owner: owner, Lease: ClaimLease, Own: func(raw []byte) bool {
		p, err := mail.Parse(raw)
		if err != nil {
			return false
		}
		st, ok := mail.ParseSnooze(p)
		return ok && st.Kind == mail.SnoozeClaim
	}}
	won, err := cl.Claim(ctx, claim)
	if !won {
		return nothing, false, refusedLook(o, err)
	}
	claimed := err == nil // else the server takes no wish (a full mailbox), and the mail comes back all the same
	release = func() {
		if err := cl.Release(context.WithoutCancel(ctx), claim); err != nil {
			slog.Warn("a claim on mail put away was left on the server", "account", o.accountID, "err", err)
		}
	}
	if !o.back {
		return release, true, nil
	}
	var mp movePayload
	_ = json.Unmarshal([]byte(o.payload), &mp)
	mark, err := cl.Copied(ctx, at, dst.ref, mp.Mark)
	switch now := time.Now(); {
	case err != nil:
		err = refusedLook(o, err)
	case mark == "":
		if mp.Mark != "" { // that copy is gone: the next look starts anew
			if _, err := p.db.Execute(ctx, "UPDATE ops SET payload = json_remove(payload, '$.mark', '$.marked_at') WHERE id = ?", o.id); err != nil {
				release()
				return nothing, false, err
			}
		}
		return release, true, nil
	case mp.Mark != mark:
		// The one that waits goes, but not at once: the device that left the
		// other may be deleting it just now.
		_, err = p.db.Execute(ctx, "UPDATE ops SET payload = json_set(payload, '$.mark', ?, '$.marked_at', ?) WHERE id = ?", mark, now.UnixMilli(), o.id)
	case claimed && now.Sub(time.UnixMilli(mp.MarkedAt)) >= CopySettles:
		var res backend.Result
		if res, err = p.recv.Apply(ctx, backend.Purge{At: at}); err != nil {
			break
		}
		if res.Outcome == backend.Done {
			return release, true, nil // the move finds it gone, and ends
		}
		slog.Warn("a mail whose copy is in the inbox was left in the snooze folder", "account", o.accountID, "reason", res.Reason)
	}
	release()
	return nothing, false, err
}

// refusedLook is err of a look before bringing o's message back, nil when it
// is only the server's refusal: that leaves the mail where it waits until the
// next round, and the push goes on.
func refusedLook(o op, err error) error {
	var refused *backend.FolderError
	if errors.As(err, &refused) {
		slog.Warn("mail put away does not come back yet", "account", o.accountID, "err", err)
		return nil
	}
	return err
}

// BackFailed is the condition on messages alias m that the server refused to
// bring it back within the hour: it is asked again later.
const BackFailed = `EXISTS (SELECT 1 FROM ops o WHERE o.message_id = m.id AND o.kind = 'move' AND o.state = 'failed'
	AND json_extract(o.payload, '$.back') AND o.created_at > unixepoch() - 3600)`
