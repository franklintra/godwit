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

// snoozeState is the state p carries. One in an inbox is an ordinary message:
// only a mail that came from outside, or one the user moved, can be there.
func snoozeState(f *folder, p *mail.Parsed) (mail.SnoozeState, bool) {
	if f.role == "inbox" {
		return mail.SnoozeState{}, false
	}
	return mail.ParseSnooze(p)
}

// storeSnooze stores state st, whose message is at m.
func (s *syncRun) storeSnooze(ctx context.Context, f *folder, m backend.MessageAppeared, st mail.SnoozeState) error {
	stmts := []sqlite.Statement{{SQL: `INSERT INTO snoozes(account_id, token, kind, seq, until, created_at, server_id, noticed_at) VALUES (?, ?, ?, ?, ?, ?, ?, unixepoch())
		ON CONFLICT(account_id, token) DO UPDATE SET server_id = coalesce(server_id, excluded.server_id), status = CASE status WHEN 'appending' THEN '' ELSE status END`,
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

// notSnoozed reports whether an arrival in f with this Message-ID is new mail:
// not mail that was put away, nor mail that comes back from there.
func notSnoozed(ctx context.Context, db *store.DB, accountID int64, f *folder, messageID string) (bool, error) {
	if f.role == RoleSnoozed {
		return false, nil
	}
	if f.role != "inbox" || messageID == "" {
		return true, nil
	}
	rows, err := db.Query(ctx, "SELECT 1 FROM snooze_mail k JOIN snoozes s ON s.id = k.snooze_id WHERE k.message_id_hdr = ? AND s.account_id = ? LIMIT 1", messageID, accountID)
	return err == nil && len(rows.Values) == 0, err
}

// heldAt is the due time, in Unix milliseconds, of a move that waits for its
// state message to be on the server: never.
const heldAt = int64(1) << 50

// opBack is the condition on ops (no alias, or none that hides kind and
// payload) that it is a move back from a snooze folder (movePayload.Back).
const opBack = "(kind = 'move' AND IFNULL(json_extract(payload, '$.back'), 0))"

// QueueSnooze queues moving message msg out of src into the snooze folder
// dst, held until ReleaseSnooze says that the state token names is on the
// server: no mail is put away that nothing would bring back.
func QueueSnooze(accountID, msg, src, dst int64, token string) sqlite.Statement {
	return sqlite.Statement{SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, depends_on, created_at)
		VALUES (?, ?, 'move', ?, ?, ?, ` + latestOp + `, unixepoch())`,
		Args: []any{accountID, msg, src, dst, payload(movePayload{DueAt: heldAt, Snooze: token}), msg}}
}

const snoozeOps = "kind = 'move' AND state = 'pending' AND json_extract(payload, '$.snooze') = ?"

// ReleaseSnooze lets the moves QueueSnooze held for the state go.
func ReleaseSnooze(token string) sqlite.Statement {
	return sqlite.Statement{SQL: "UPDATE ops SET payload = json_remove(payload, '$.due_at') WHERE " + snoozeOps, Args: []any{token}}
}

// HoldSnooze holds the state's moves that have not been sent again.
func HoldSnooze(token string) sqlite.Statement {
	return sqlite.Statement{SQL: "UPDATE ops SET payload = json_set(payload, '$.due_at', ?) WHERE attempts = 0 AND " + snoozeOps, Args: []any{heldAt, token}}
}

// UnsentSnoozes are the tokens of the account's states whose moves wait to be
// pushed.
func UnsentSnoozes(ctx context.Context, db *store.DB, accountID int64) (map[string]bool, error) {
	rows, err := db.Query(ctx, `SELECT DISTINCT json_extract(payload, '$.snooze') FROM ops WHERE account_id = ? AND kind = 'move' AND state = 'pending'
		AND json_extract(payload, '$.snooze') IS NOT NULL`, accountID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, v := range rows.Values {
		out[store.Str(v[0])] = true
	}
	return out, nil
}

// QueueBack queues moving message msg back out of the snooze folder src into
// dst, for one transaction. A move into src that nothing has sent yet is
// cancelled instead.
func QueueBack(ctx context.Context, db *store.DB, accountID, msg, src, dst int64) ([]sqlite.Statement, error) {
	r, err := db.Query(ctx, `SELECT id FROM ops WHERE message_id = ? AND kind = 'move' AND dst_folder_id = ? AND src_folder_id = ?
		AND state = 'pending' AND attempts = 0 ORDER BY id DESC LIMIT 1`, msg, src, dst)
	if err != nil {
		return nil, err
	}
	var cancel int64
	if len(r.Values) > 0 {
		cancel = store.Int(r.Values[0][0])
	}
	return []sqlite.Statement{
		opsTo(opCancelled, fromPending, "", "id = ? AND attempts = 0", cancel),
		{SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, depends_on, created_at)
			SELECT ?, ?, 'move', ?, ?, ?, ` + latestOp + `, unixepoch() WHERE NOT EXISTS (SELECT 1 FROM ops WHERE id = ? AND state = 'cancelled')`,
			Args: []any{accountID, msg, src, dst, payload(movePayload{Back: true}), msg, cancel}},
	}, nil
}

// claimLease is how long a device that said it brings a mail back keeps the
// others from doing it: far longer than a COPY and an EXPUNGE take.
const claimLease = 15 * time.Minute

// claimBack makes sure that bringing o's message back from at leaves one copy
// of it. Several devices do it at the same minute, and a server without MOVE
// copies the message before it deletes it. There a device first claims the
// message, and then only copies it when the destination has none: another
// device that stopped halfway left its copy there. proceed is false when
// there is nothing left to move, or while another device does it. release
// gives the claim back once the move ended.
func (p *pusher) claimBack(ctx context.Context, o op, at backend.Location) (release func(), proceed bool, err error) {
	nothing := func() {}
	cl, ok := p.recv.(backend.Claimer)
	if !ok {
		return nothing, true, nil
	}
	if atomic, err := cl.AtomicMove(ctx); err != nil || atomic {
		return nothing, err == nil, err
	}
	r, err := p.db.Query(ctx, `SELECT m.message_id, m.size, a.email, (SELECT value FROM meta WHERE key = 'install_id') FROM messages m JOIN accounts a ON a.id = m.account_id WHERE m.id = ?`, o.msg)
	if err != nil || len(r.Values) == 0 || store.Str(r.Values[0][0]) == "" {
		return nothing, err == nil, err
	}
	mid, size, email, owner := store.Str(r.Values[0][0]), store.Int(r.Values[0][1]), store.Str(r.Values[0][2]), store.Str(r.Values[0][3])
	dst, err := p.destination(ctx, o.dst)
	if err != nil || dst.ref == "" {
		return nothing, err == nil, err // pushOp fails it
	}
	raw, id, err := mail.BuildSnoozeClaim(email, mid, map[string]string{backend.ClaimHeader: owner}, time.Now())
	if err != nil {
		return nothing, false, err
	}
	claim := backend.Claim{Folder: at.Folder, Raw: raw, MessageID: id, Owner: owner, Lease: claimLease}
	won, err := cl.Claim(ctx, claim)
	var refused *backend.FolderError
	if errors.As(err, &refused) { // it takes no message (a full mailbox): the mail comes back all the same
		won, err = true, nil
	}
	if err != nil || !won {
		return nothing, false, err
	}
	release = func() {
		if err := cl.Release(context.WithoutCancel(ctx), claim); err != nil {
			slog.Warn("a claim on mail put away was left on the server", "account", o.accountID, "err", err)
		}
	}
	var mp movePayload
	_ = json.Unmarshal([]byte(o.payload), &mp)
	if mp.Before != nil && mp.Before.Token != "" {
		return release, true, nil // this device's own copy: the backend tells it apart
	}
	there, err := p.recv.Find(ctx, dst.ref, mid, size)
	if err == nil && len(there) == 0 {
		return release, true, nil
	}
	defer release()
	if err != nil {
		return nothing, false, err
	}
	res, err := p.recv.Apply(ctx, backend.Purge{At: at})
	if err != nil {
		return nothing, false, err
	}
	if res.Outcome != backend.Done {
		slog.Warn("a mail that is back in the inbox was left in the snooze folder", "account", o.accountID, "reason", res.Reason)
		return nothing, false, nil
	}
	return nothing, false, moved(ctx, p.db, o, "")
}

// BackFailed is the condition on messages alias m that the server refused to
// bring it back within the hour: it is asked again later.
const BackFailed = `EXISTS (SELECT 1 FROM ops o WHERE o.message_id = m.id AND o.kind = 'move' AND o.state = 'failed'
	AND json_extract(o.payload, '$.back') AND o.created_at > unixepoch() - 3600)`
