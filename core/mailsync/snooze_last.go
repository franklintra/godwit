package mailsync

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
)

// What the user does to a mail on a device with an old list (ADR 0076). Another
// device has put the mail away since, or brought it back, so it is in the other
// of the two folders. What he did last holds: his change follows the mail there,
// or gives way when he did something later on the other device, which the states
// tell. A mail that left both folders stays where it is, and he is told.

// sameMail is the condition on messages aliases w and m that they are one mail,
// whichever copy of it.
const sameMail = `(w.account_id = m.account_id AND w.message_id = m.message_id AND w.size = m.size AND w.date = m.date AND w.sent_at = m.sent_at
	AND w.from_addr = m.from_addr AND w.subject = m.subject)`

// opAsked is when the user asked for the move (movePayload.Asked), 0 for none,
// and opAfter its After.
const (
	opAsked = "(CASE WHEN kind = 'move' AND json_valid(payload) THEN IFNULL(json_extract(payload, '$.asked'), 0) ELSE 0 END)"
	opAfter = "(CASE WHEN kind = 'move' AND json_valid(payload) THEN json_extract(payload, '$.after') END)"
)

// MovesUnsent reports whether changes of mail in the account's inbox or snooze
// folder wait to be sent, on an account that has one: another device may have
// moved that mail, so what it said is read first.
func MovesUnsent(ctx context.Context, db *store.DB, accountID int64) (bool, error) {
	rows, err := db.Query(ctx, `SELECT EXISTS (SELECT 1 FROM folders WHERE account_id = ?1 AND role = '`+RoleSnoozed+`' AND server_ref IS NOT NULL) AND (
		EXISTS (SELECT 1 FROM ops o JOIN folders f ON f.id = o.src_folder_id WHERE o.account_id = ?1 AND o.state = 'pending' AND o.kind = 'move' AND f.role IN ('inbox', '`+RoleSnoozed+`'))
		OR EXISTS (SELECT 1 FROM ops o JOIN message_locations l ON l.message_id = o.message_id JOIN folders f ON f.id = l.folder_id
			WHERE o.account_id = ?1 AND o.state = 'pending' AND o.kind = 'flags' AND f.role = '`+RoleSnoozed+`'))`, accountID)
	return err == nil && len(rows.Values) > 0 && store.Int(rows.Values[0][0]) != 0, err
}

// QueueStay queues that message msg, which waits in the snooze folder already,
// waits for the state token from now on, whose Seq is seq. While the server has
// it there, this move from the folder to itself does nothing. Once another
// device has brought it back, it puts the message away again (follow).
func QueueStay(accountID, msg, folder int64, token string, seq int64) []sqlite.Statement {
	p, args := asking(movePayload{DueAt: heldAt, Snooze: token, Asked: seq}, msg, time.Time{})
	return []sqlite.Statement{CancelStay(msg, folder), {SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, depends_on, created_at)
		VALUES (?, ?, 'move', ?, ?, ` + p + `, ` + latestOp + `, unixepoch())`,
		Args: slices.Concat([]any{accountID, msg, folder, folder}, args, []any{msg})}}
}

// CancelStay takes back what QueueStay or queueHome queued: the message is to
// leave the folder, or waits for another state.
func CancelStay(msg, folder int64) sqlite.Statement {
	return opsTo(opCancelled, fromPending, "", "message_id = ? AND kind = 'move' AND src_folder_id = ? AND dst_folder_id = ? AND attempts = 0", msg, folder, folder)
}

// queueHome is the statement, after op cancel was cancelled, a move out of inbox
// that puts message msg away, that it is in the inbox now. A move from the folder
// to itself, like QueueStay's: held until the inbox was fetched (ReleaseHome), it
// does nothing when the message is there. When the user had moved the mail on
// another device before he put it away here, it follows or is told (rejoin).
// asked is when he wanted it back, 0 when its time has come. Then the state is
// still to be told, so that the others know that he did this last.
func queueHome(msg, inbox, cancel, asked int64) sqlite.Statement {
	return sqlite.Statement{SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, depends_on, created_at)
		SELECT account_id, message_id, 'move', ?1, ?1, json_set(json_remove(payload, '$.snooze', '$.before'), '$.due_at', ?4, '$.asked', max(` + opAsked + `, ?5),
			'$.state', CASE WHEN ?5 = 0 THEN json_extract(payload, '$.snooze') END), (SELECT max(id) FROM ops WHERE message_id = ?2 AND state IN ` + unfinished + `), unixepoch()
		FROM ops WHERE id = ?3 AND state = 'cancelled'`, Args: []any{inbox, msg, cancel, heldAt, asked}}
}

// opHome is the condition on ops that queueHome queued it.
const opHome = "(kind = 'move' AND src_folder_id = dst_folder_id AND " + PutsAway + " IS NULL)"

// ReleaseHome lets the account's go.
func ReleaseHome(accountID int64) sqlite.Statement {
	return sqlite.Statement{SQL: "UPDATE ops SET payload = json_remove(payload, '$.due_at') WHERE account_id = ? AND state = 'pending' AND " + opHome, Args: []any{accountID}}
}

// follow are the statements for message msg, which the server has no longer in
// the snooze folder f, when changes of it wait here that were never sent: another
// device has brought it back. They wait for it to be found in the inbox, like
// those queued after a move of this device's that the server did without saying
// where, and take it from there. A change of flags alone needs no such care with
// a stable identity.
func follow(msg, f int64, stable bool) []sqlite.Statement {
	const back = "(SELECT max(id) FROM ops WHERE message_id = ? AND state = 'awaiting_claim' AND src_folder_id = ? AND " + opBack + ")"
	return []sqlite.Statement{
		// One that may have been sent waits for the mail where it was to go.
		opsTo(opAwaiting, fromPending, "", "attempts > 0 AND src_folder_id = ? AND dst_folder_id != ? AND "+opAsked+" != 0 AND id = (SELECT min(id) FROM ops WHERE message_id = ? AND state = 'pending')", f, f, msg),
		{SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, state, created_at)
			SELECT m.account_id, m.id, 'move', ?1, i.id, ?3, 'awaiting_claim', unixepoch()
			FROM messages m JOIN folders i ON i.account_id = m.account_id AND i.role = 'inbox' AND i.server_ref IS NOT NULL
			WHERE m.id = ?2 AND NOT EXISTS (SELECT 1 FROM ops WHERE message_id = m.id AND (state = 'awaiting_claim' OR state = 'pending' AND attempts > 0))
				AND EXISTS (SELECT 1 FROM ops WHERE message_id = m.id AND state = 'pending' AND (kind = 'move' AND src_folder_id = ?1 OR kind = 'flags' AND NOT ?4))
			ORDER BY i.id LIMIT 1`, Args: []any{f, msg, payload(movePayload{Back: true}), stable}},
		{SQL: `UPDATE ops SET src_folder_id = (SELECT dst_folder_id FROM ops WHERE id = ` + back + `) WHERE src_folder_id = ?
			AND id = (SELECT min(id) FROM ops WHERE message_id = ? AND kind = 'move' AND state = 'pending') AND ` + back + " IS NOT NULL",
			Args: []any{msg, f, f, msg, msg, f}},
		{SQL: "UPDATE ops SET depends_on = " + back + " WHERE id = (SELECT min(id) FROM ops WHERE message_id = ? AND state = 'pending') AND " + back + " IS NOT NULL",
			Args: []any{msg, f, msg, msg, f}},
		{SQL: `INSERT INTO message_locations(message_id, folder_id, shown, entered_at, date)
			SELECT m.id, o.dst_folder_id, 1, unixepoch(), m.date FROM messages m JOIN ops o ON o.id = ` + back + ` WHERE m.id = ?
				AND NOT EXISTS (SELECT 1 FROM message_locations WHERE message_id = m.id AND shown)
			ON CONFLICT(message_id, folder_id) DO UPDATE SET shown = 1`, Args: []any{msg, f, msg}},
	}
}

// leftInbox is the statement for message msg, which the server has no longer in
// inbox f while a move of the user's from there waits: the mail is looked for
// where that was to take it, as after a move that the server did without saying
// where, and then where another device may have put it (rejoin).
func leftInbox(msg, f int64) sqlite.Statement {
	return opsTo(opAwaiting, fromPending, "", "src_folder_id = ? AND "+opAsked+" != 0 AND id = (SELECT min(id) FROM ops WHERE message_id = ? AND kind = 'move' AND state = 'pending')"+
		" AND EXISTS (SELECT 1 FROM folders s WHERE s.account_id = ops.account_id AND s.role = '"+RoleSnoozed+"')", f, msg)
}

// Followed reports whether changes wait for the account's mail to be found in
// the inbox (follow).
func Followed(ctx context.Context, db *store.DB, accountID int64) (bool, error) {
	rows, err := db.Query(ctx, `SELECT 1 FROM ops WHERE account_id = ? AND state = 'awaiting_claim' AND `+opBack+`
		AND EXISTS (SELECT 1 FROM ops o WHERE o.message_id = ops.message_id AND o.state = 'pending') LIMIT 1`, accountID)
	return err == nil && len(rows.Values) > 0, err
}

// Ask is what the user last did here to a message of the inbox or the snooze
// folder, a move that the server does not know of yet.
type Ask struct {
	Message int64
	Asked   int64 // movePayload.Asked
	back    int64 // the folder where it is looked for (awaiting_claim), 0 for none
}

// Asks lists the account's that can be taken back. Without atomic, one of which
// an attempt may have reached the server goes on, or it could leave two copies.
// A return is not one: CancelBack.
func Asks(ctx context.Context, db *store.DB, accountID int64, atomic bool) ([]Ask, error) {
	rows, err := db.Query(ctx, `SELECT message_id, `+opAsked+`, (SELECT max(dst_folder_id) FROM ops o WHERE o.message_id = ops.message_id AND o.state = 'awaiting_claim')
		FROM ops WHERE account_id = ?1 AND message_id IS NOT NULL AND state = 'pending' AND `+opAsked+` != 0 AND NOT `+opBack+`
			AND NOT EXISTS (SELECT 1 FROM ops o WHERE o.message_id = ops.message_id AND o.id > ops.id AND o.kind = 'move' AND o.state = 'pending')
			AND NOT EXISTS (SELECT 1 FROM (SELECT *, `+opAsked+` = 0 AND NOT `+opBack+` AS other FROM ops) o WHERE o.message_id = ops.message_id AND o.kind = 'move' AND o.state = 'pending' AND (o.other
				OR o.attempts > 0 AND NOT (?2 AND EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id
					WHERE l.message_id = o.message_id AND l.folder_id = o.src_folder_id AND l.server_ref IS NOT NULL AND f.role = '`+RoleSnoozed+`'))))`, accountID, atomic)
	if err != nil {
		return nil, err
	}
	out := make([]Ask, len(rows.Values))
	for i, v := range rows.Values {
		out[i] = Ask{Message: store.Int(v[0]), Asked: store.Int(v[1]), back: store.Int(v[2])}
	}
	return out, nil
}

// TakeBack drops the moves of a's message that wait, which shows where the
// server has it again. Only for the goroutine that pushes the account's ops.
func TakeBack(a Ask) []sqlite.Statement {
	out := []sqlite.Statement{
		opsTo(opCancelled, fromPending, "", "message_id = ? AND (kind = 'move' OR "+opReturn+")", a.Message),
		markSnapshotNeeded(a.Message),
	}
	if a.back != 0 {
		return append(out, ShowIn(a.Message, a.back, nil)...)
	}
	return append(out, settle(a.Message)...)
}

// putAway has o, a move of the user's out of the inbox that was never sent, take
// its message from the snooze folder when the mail is there now and no longer in
// the inbox: another device put it away after the list that the user saw. That
// device's mail is a message of its own here until now, and becomes o's.
func (p *pusher) putAway(ctx context.Context, o *op) error {
	if o.kind != "move" || o.back || o.attempts > 0 || o.src == 0 || o.src == o.dst {
		return nil
	}
	r, err := p.db.Query(ctx, `SELECT w.id, a.folder_id, m.message_id, fi.server_ref, i.server_ref FROM messages m
		JOIN folders fi ON fi.id = ? AND fi.role = 'inbox' AND fi.server_ref IS NOT NULL
		JOIN message_locations i ON i.message_id = m.id AND i.folder_id = fi.id AND i.server_ref IS NOT NULL
		JOIN folders fs ON fs.account_id = m.account_id AND fs.role = '`+RoleSnoozed+`'
		JOIN messages w ON w.id = m.id OR `+sameMail+`
		JOIN message_locations a ON a.message_id = w.id AND a.folder_id = fs.id AND a.server_ref IS NOT NULL
		WHERE m.id = ? AND m.message_id != ''
			AND (w.id = m.id OR w.id > (SELECT `+opAfter+` FROM ops WHERE id = ?) AND NOT EXISTS (SELECT 1 FROM ops WHERE message_id = w.id AND state IN `+unfinished+`))
		ORDER BY w.id = m.id DESC, w.id DESC LIMIT 1`, o.src, o.msg, o.id)
	if err != nil || len(r.Values) == 0 {
		return err
	}
	v := r.Values[0]
	twin, away := store.Int(v[0]), store.Int(v[1])
	here, err := p.recv.Find(ctx, backend.FolderRef(store.Str(v[3])), store.Str(v[2]), 0)
	if err != nil || slices.Contains(here, backend.MessageRef(store.Str(v[4]))) {
		return refusedLook(*o, err)
	}
	var stmts []sqlite.Statement
	if twin != o.msg {
		m, tids, err := merge(ctx, p.db, o.msg, []int64{twin})
		if err != nil {
			return err
		}
		stmts = append(m, tidyThreads(o.accountID, tids)...)
	}
	if o.dst != away {
		stmts = append(stmts, sqlite.Statement{SQL: "UPDATE message_locations SET shown = 0 WHERE message_id = ? AND folder_id = ?", Args: []any{o.msg, away}})
	}
	stmts = append(append(stmts, unlocate(o.msg, o.src)...), sqlite.Statement{SQL: "UPDATE ops SET src_folder_id = ? WHERE id = ?", Args: []any{away, o.id}})
	if _, err := p.db.Transaction(ctx, stmts); err != nil {
		return err
	}
	o.src = away
	return nil
}

// there reports whether the folder that o moves its message to has it, or the
// same mail since o was queued: then another device did the same. A copy that was
// there before says nothing.
func there(ctx context.Context, db *store.DB, o op) (bool, error) {
	r, err := db.Query(ctx, `SELECT 1 FROM messages m JOIN messages w ON w.id = m.id OR `+sameMail+`
		JOIN message_locations l ON l.message_id = w.id AND l.folder_id = ? AND l.server_ref IS NOT NULL
		WHERE m.id = ? AND (w.id = m.id OR w.id > (SELECT `+opAfter+` FROM ops WHERE id = ?)) LIMIT 1`, o.dst, o.msg, o.id)
	return err == nil && len(r.Values) > 0, err
}

// rejoin is for the moves of mail of the inbox or the snooze folder that the
// server did not do, as a complete fetch has shown: another device had moved the
// mail before. When the fetch stored the same mail after the user asked, that is
// where it went; on Gmail the message itself tells. It becomes the message it
// was here, and either is where it was to go or takes its changes from there,
// once. An older copy is a mail that he did not mean.
func rejoin(ctx context.Context, db *store.DB, accountID int64, r *result) error {
	rows, err := db.Query(ctx, `SELECT o.id, m.id, w.id, f.id, f.id = o.dst_folder_id, o.again,
			(SELECT id FROM ops WHERE message_id = m.id AND kind = 'move' AND state = 'pending' ORDER BY id DESC LIMIT 1)
		FROM (SELECT *, `+opAsked+` AS asked, `+opSnoozed+` AS snoozed, (CASE WHEN json_valid(payload) THEN json_extract(payload, '$.again') END) IS NOT NULL AS again FROM ops) o
		CROSS JOIN messages m ON m.id = o.message_id CROSS JOIN messages w ON w.id = m.id OR `+sameMail+`
		JOIN message_locations l ON l.message_id = w.id AND l.server_ref IS NOT NULL JOIN folders f ON f.id = l.folder_id
		WHERE o.account_id = ?1 AND o.state = 'awaiting_claim' AND (o.snoozed OR o.asked != 0) AND m.message_id != ''
			AND (f.id = o.dst_folder_id OR f.role IN ('inbox', '`+RoleSnoozed+`')) AND (w.id = m.id OR EXISTS (SELECT 1 FROM folders WHERE account_id = ?1 AND role = '`+RoleSnoozed+`'))
			AND EXISTS (SELECT 1 FROM ops WHERE message_id = m.id AND state IN `+unfinished+` AND `+opAsked+` != 0)
			AND (w.id = m.id OR `+strings.ReplaceAll(unlocated, "messages.id", "m.id")+`
				AND w.id > (SELECT min(`+opAfter+`) FROM ops WHERE message_id = m.id AND state IN `+unfinished+` AND `+opAsked+` != 0)
				AND NOT EXISTS (SELECT 1 FROM ops WHERE message_id = w.id AND state IN `+unfinished+`))
		ORDER BY o.id, f.id = o.dst_folder_id AND f.role != 'all' DESC, f.role = 'all', w.id = m.id DESC, w.id DESC`, accountID)
	if err != nil {
		return err
	}
	done := map[int64]bool{}
	for _, v := range rows.Values {
		op, keep, drop, at, last := store.Int(v[0]), store.Int(v[1]), store.Int(v[2]), store.Int(v[3]), store.Int(v[6])
		arrived, again := store.Int(v[4]) != 0, store.Int(v[5]) != 0
		if done[keep] || done[drop] || again && !arrived {
			continue
		}
		done[keep], done[drop] = true, true
		var stmts []sqlite.Statement
		var tids []int64
		if drop != keep {
			if stmts, tids, err = merge(ctx, db, keep, []int64{drop}); err != nil {
				return err
			}
		}
		if arrived {
			stmts = append(stmts, opsTo(opDone, fromAwaiting, "", "id = ?", op))
		} else {
			// One move from where it is to where the last of them was to take it.
			if last == 0 {
				last = op
			}
			stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, payload, created_at)
				SELECT account_id, message_id, 'move', ?, dst_folder_id, json_set(CASE WHEN ` + PutsAway + ` IS NULL THEN json_remove(payload, '$.before', '$.mark', '$.marked_at', '$.due_at')
					ELSE json_remove(payload, '$.before') END, '$.again', 1), created_at FROM ops WHERE id = ?`, Args: []any{at, last}},
				opsTo(opConflict, fromAwaiting, "last_error = 'another device had moved the message'", "id = ?", op),
				opsTo(opCancelled, fromPending, "", "message_id = ? AND kind = 'move' AND id != (SELECT max(id) FROM ops WHERE message_id = ?)", keep, keep))
		}
		// It shows where its changes take it.
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE message_locations SET shown = 0 WHERE message_id = ? AND server_ref IS NOT NULL
			AND EXISTS (SELECT 1 FROM message_locations o WHERE o.message_id = message_locations.message_id AND o.folder_id != message_locations.folder_id AND o.shown)
			AND EXISTS (SELECT 1 FROM ops WHERE message_id = message_locations.message_id AND kind = 'move' AND state = 'pending')`, Args: []any{keep}})
		if _, err := db.Transaction(ctx, append(stmts, tidyThreads(accountID, tids)...)); err != nil {
			return err
		}
		r.gone([]int64{drop, keep}, tids)
	}
	return nil
}

// SnoozeMoved is the Kind of the snoozed.changed event that SnoozesStrayed is.
const SnoozeMoved = "moved"

// SnoozesStrayed is the event that tells the user that n mails were elsewhere on
// the server when he put them away here, or did something with them while they
// waited: nothing was done to them.
func SnoozesStrayed(accountID int64, n int) events.Event {
	return events.Event{Type: events.SnoozedChanged, AccountID: accountID, Kind: SnoozeMoved,
		Error: fmt.Sprintf("%d message(s) put away had been moved on another device, so what was done to them here was not applied", n)}
}

// strayed is the condition on ops alias o, of message alias m, which waits to be
// put away or brought back and was not found there, that the user must be told:
// he asked for it, or for a change after it, and the folder where the mail was
// to end does not have it.
const strayed = `((SELECT max(asked) FROM (SELECT message_id, state, ` + opAsked + ` OR kind = 'flags' AND NOT ` + opReturn + ` AS asked FROM ops) a
		WHERE a.message_id = o.message_id AND a.state IN ` + unfinished + `)
	AND NOT EXISTS (SELECT 1 FROM ops e LEFT JOIN messages w ON w.id = m.id OR ` + sameMail + `
		LEFT JOIN message_locations l ON l.message_id = w.id AND l.folder_id = e.dst_folder_id AND l.server_ref IS NOT NULL
		WHERE e.id = (SELECT id FROM ops WHERE message_id = o.message_id AND kind = 'move' AND state IN ` + unfinished + ` ORDER BY state = 'pending' DESC, id DESC LIMIT 1)
			AND (e.dst_folder_id IS NULL OR l.folder_id IS NOT NULL AND (w.id = m.id OR w.id > ` + opAfter + `))))`
