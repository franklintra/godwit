package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/internal/i18n"
)

// Snooze (ADR 0076): mail that leaves the inbox until a time the user picks,
// on every device. The mail waits in a folder of its account that every device
// knows (mail.SnoozeFolder), and a state message next to it says when it comes
// back; the devices share nothing else. This file is what the user does and
// what the lists show; snooze_sync.go keeps the server's side.

// SnoozedView is the View of the mail put away, the next to return first.
// ListThreads gives it whole, in one page.
var SnoozedView = View{Unified: mailsync.RoleSnoozed}

// SnoozeReturned is the Kind of a snoozed.changed event whose messages this
// device just brought back, their time come: an interface notifies of them.
const SnoozeReturned = "returned"

// SnoozeMoved is the Kind of a snoozed.changed event with an Error: the user put
// mail away here, or did something with mail that waited, which another device
// had moved elsewhere before. It stays there.
const SnoozeMoved = mailsync.SnoozeMoved

// SnoozedThread is a conversation that waits.
type SnoozedThread struct {
	Thread ThreadSummary
	Until  time.Time
}

// SnoozeUndo is what UndoSnooze needs.
type SnoozeUndo struct {
	MessageIDs []int64
	// Retimed is the mail that waited already, and until when.
	Retimed []SnoozeRetimed `json:",omitempty"`
}

// SnoozeRetimed is a message that a Snooze gave another time, and the time it had.
type SnoozeRetimed struct {
	MessageID int64
	Until     time.Time
}

// UnsnoozeUndo is what UndoUnsnooze needs: each message an Unsnooze brought
// back, as it waited.
type UnsnoozeUndo struct {
	Messages []UnsnoozedMail `json:",omitempty"`
}

// UnsnoozedMail is a message that an Unsnooze brought back: when it was to
// return, and whether it was read, since it comes back unread.
type UnsnoozedMail struct {
	MessageID int64
	Until     time.Time
	Read      bool
}

var (
	// ErrSnoozePast is a Snooze until a time that is not ahead.
	ErrSnoozePast = errors.New("the time to bring the mail back has passed")
	// ErrSnoozeNothing is a Snooze of conversations with no mail in an inbox.
	ErrSnoozeNothing = errors.New("no mail in the inbox to put away")
	// ErrSnoozeUnsupported is an account whose server cannot keep mail put
	// away: a local archive, a protocol other than IMAP, or an IMAP server
	// that cannot move a message safely.
	ErrSnoozeUnsupported = errors.New("the account cannot put mail away")
	// ErrSnoozeRefused is the server refusing the folder or the state message.
	// The mail did not move.
	ErrSnoozeRefused = errors.New("the server refused to put the mail away")
	// ErrSnoozeOffline is the first Snooze of an account without a connection:
	// what its server allows is only known by asking it.
	ErrSnoozeOffline = errors.New("the first mail put away needs a connection")
	// ErrSnoozeNoID is a mail without a Message-ID: no other device could
	// tell which one it is.
	ErrSnoozeNoID = errors.New("the mail has no Message-ID")
)

// snoozeProven is the meta key that says the account's server took a state
// message once: from then on a Snooze does not wait for it.
func snoozeProven(accountID int64) string {
	return "snooze_proven:" + strconv.FormatInt(accountID, 10)
}

// snoozeKey is a message as a state names it.
type snoozeKey struct {
	account int64
	mid     string
}

// snoozeRow is a snoozes row that counts.
type snoozeRow struct {
	id, account         int64
	token, status       string
	seq, until, created int64
	noticed, checked    int64 // this device's clock
	mids                []string
}

// newer orders rows naming the same message, the one that counts last.
func (r *snoozeRow) newer(o *snoozeRow) int {
	return cmp.Or(cmp.Compare(r.seq, o.seq), cmp.Compare(r.created, o.created), cmp.Compare(r.token, o.token))
}

// snoozeCounts is the condition on snoozes alias s that its state counts: this
// device's on its way to the server, one that is in a snooze folder there, or one
// that another device took away before this one moved the mail (pushSnoozes).
const snoozeCounts = `s.kind = '` + mail.SnoozeWait + `' AND s.status != 'dropped' AND (s.status != '' OR EXISTS (SELECT 1 FROM snooze_locations l
	JOIN folders f ON f.id = l.folder_id WHERE l.snooze_id = s.id AND l.deleted = 0 AND f.role = '` + mailsync.RoleSnoozed + `')
	OR EXISTS (SELECT 1 FROM ops o WHERE o.account_id = s.account_id AND o.state = 'pending' AND ` + mailsync.StateOf + ` = s.token))`

// snoozeRows reads the states that count, of accountID (0: every account), and
// for each message they name the one that holds.
func (s *Service) snoozeRows(ctx context.Context, accountID int64) ([]*snoozeRow, map[snoozeKey]*snoozeRow, error) {
	rows, err := s.db.Query(ctx, `SELECT s.id, s.account_id, s.token, s.status, s.seq, s.until, s.created_at, s.noticed_at, s.checked_at, k.message_id_hdr
		FROM snoozes s JOIN snooze_mail k ON k.snooze_id = s.id WHERE (?1 = 0 OR s.account_id = ?1) AND `+snoozeCounts+` ORDER BY s.id`, accountID)
	if err != nil {
		return nil, nil, err
	}
	var all []*snoozeRow
	holds := map[snoozeKey]*snoozeRow{}
	for _, r := range rows.Values {
		id := store.Int(r[0])
		if len(all) == 0 || all[len(all)-1].id != id {
			all = append(all, &snoozeRow{id: id, account: store.Int(r[1]), token: store.Str(r[2]), status: store.Str(r[3]), seq: store.Int(r[4]),
				until: store.Int(r[5]), created: store.Int(r[6]), noticed: store.Int(r[7]), checked: store.Int(r[8])})
		}
		row := all[len(all)-1]
		mid := store.Str(r[9])
		row.mids = append(row.mids, mid)
		if h := holds[snoozeKey{row.account, mid}]; h == nil || row.newer(h) > 0 {
			holds[snoozeKey{row.account, mid}] = row
		}
	}
	return all, holds, nil
}

// snoozeMail is a message in an inbox or a snooze folder.
type snoozeMail struct {
	id, account, thread, folder int64 // folder: where it shows, of the two
	mid, flags                  string
	away                        bool // folder is a snooze folder
	since                       int64
}

func (m snoozeMail) key() snoozeKey { return snoozeKey{m.account, m.mid} }

func (m snoozeMail) seen() bool { return slices.ContainsFunc(strings.Fields(m.flags), isSeen) }

func isSeen(flag string) bool { return strings.EqualFold(flag, `\Seen`) }

// snoozeMails reads the messages (alias m) that meet cond and show in a folder
// of one of roles.
func (s *Service) snoozeMails(ctx context.Context, roles, cond string, args ...any) ([]snoozeMail, error) {
	rows, err := s.db.Query(ctx, `SELECT m.id, m.account_id, m.thread_id, l.folder_id, COALESCE(m.message_id, ''), m.flags, f.role, l.entered_at
		FROM folders f JOIN message_locations l ON l.folder_id = f.id AND l.shown = 1 JOIN messages m ON m.id = l.message_id
		WHERE f.role IN (`+roles+`) AND `+notPurgedCond+` AND `+cond+` ORDER BY m.id, f.role`, args...)
	if err != nil {
		return nil, err
	}
	out := make([]snoozeMail, len(rows.Values))
	for i, r := range rows.Values {
		out[i] = snoozeMail{id: store.Int(r[0]), account: store.Int(r[1]), thread: store.Int(r[2]), folder: store.Int(r[3]), mid: store.Str(r[4]),
			flags: store.Str(r[5]), away: store.Str(r[6]) == mailsync.RoleSnoozed, since: store.Int(r[7])}
	}
	return out, nil
}

const (
	awayRoles     = "'" + mailsync.RoleSnoozed + "'"
	awayOrInRoles = "'inbox', " + awayRoles
	inThreads     = "m.thread_id IN (SELECT value FROM json_each(?))"
	inMessages    = "m.id IN (SELECT value FROM json_each(?))"
)

// target is m as the local writes take it.
func (m snoozeMail) target() target { return target{id: m.id, thread: m.thread, flags: m.flags} }

// Snooze puts the inbox mail of the conversations away until a time. A
// conversation that waits already gets the new time. New mail in one arrives
// in the inbox as usual. An account's first time asks its server, and fails
// before anything moves when that cannot do it; later ones need no
// connection, and a refusal then comes as a SnoozedChanged with Error, the
// mail back in the inbox it never left on the server. An app that may be
// suspended soon calls SyncSnoozed next.
func (s *Service) Snooze(ctx context.Context, threadIDs []int64, until time.Time) (SnoozeUndo, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SnoozeUndo{}, err
	}
	defer end()
	if !until.After(s.clk().Now()) {
		return SnoozeUndo{}, ErrSnoozePast
	}
	ms, err := s.snoozeMails(ctx, awayOrInRoles, inThreads, intList(threadIDs))
	if err != nil {
		return SnoozeUndo{}, err
	}
	if len(ms) == 0 {
		return SnoozeUndo{}, ErrSnoozeNothing
	}
	// Every account can before any mail of one moves.
	var accounts []int64
	for _, m := range ms {
		if m.mid == "" {
			return SnoozeUndo{}, ErrSnoozeNoID
		}
		if !slices.Contains(accounts, m.account) {
			accounts = append(accounts, m.account)
		}
	}
	places := map[int64]snoozePlace{}
	defer func() {
		for _, p := range places {
			if p.release != nil {
				p.release()
			}
		}
	}()
	for _, id := range accounts {
		if places[id], err = s.prepareSnooze(ctx, id); err != nil {
			return SnoozeUndo{}, err
		}
	}
	undo, err := s.snoozeLocally(ctx, threadIDs, places, until)
	if err != nil {
		return SnoozeUndo{}, err
	}
	for id, p := range places {
		if p.recv == nil {
			continue
		}
		if err := s.pushSnoozes(ctx, p.recv, id); err != nil { // refused: this account's mail is back already
			if len(places) > 1 {
				err = errors.Join(err, s.UndoSnooze(ctx, undo))
			}
			if !errors.Is(err, ErrSnoozeRefused) {
				err = errors.Join(ErrSnoozeOffline, err, s.UndoSnooze(ctx, undo))
			}
			return SnoozeUndo{}, err
		}
		s.wakeWorker(id)
	}
	return undo, nil
}

// snoozePlace is where an account's mail waits. recv is a session on its
// server, nil once the server is known to take it.
type snoozePlace struct {
	folder  int64
	recv    backend.Receiver
	release func()
}

// snoozeFolder is the account's snooze folder, 0 for none yet.
func (s *Service) snoozeFolder(ctx context.Context, accountID int64) (int64, backend.FolderRef, error) {
	rows, err := s.db.Query(ctx, "SELECT id, server_ref FROM folders WHERE account_id = ? AND role = ? AND server_ref IS NOT NULL ORDER BY id LIMIT 1", accountID, mailsync.RoleSnoozed)
	if err != nil || len(rows.Values) == 0 {
		return 0, "", err
	}
	return store.Int(rows.Values[0][0]), backend.FolderRef(store.Str(rows.Values[0][1])), nil
}

// prepareSnooze finds the account's snooze folder, and the first time creates
// it on the server.
func (s *Service) prepareSnooze(ctx context.Context, accountID int64) (snoozePlace, error) {
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return snoozePlace{}, err
	}
	if acc.Kind == KindLocalArchive || acc.Receiving.Protocol != auth.IMAP || acc.Unsupported(backend.FeatureMove) != "" {
		return snoozePlace{}, ErrSnoozeUnsupported
	}
	folder, _, err := s.snoozeFolder(ctx, accountID)
	if err != nil {
		return snoozePlace{}, err
	}
	proven, err := s.db.Query(ctx, "SELECT 1 FROM meta WHERE key = ?", snoozeProven(accountID))
	if err != nil {
		return snoozePlace{}, err
	}
	if folder != 0 && len(proven.Values) > 0 {
		return snoozePlace{folder: folder}, nil
	}
	recv, release, err := s.dialAccount(ctx, accountID)
	if err != nil {
		return snoozePlace{}, errors.Join(ErrSnoozeOffline, err)
	}
	p := snoozePlace{folder: folder, recv: recv, release: release}
	fail := func(err error) (snoozePlace, error) {
		release()
		return snoozePlace{}, err
	}
	d, err := recv.Describe(ctx)
	if err != nil {
		return fail(errors.Join(ErrSnoozeOffline, err))
	}
	fc, ok := recv.(backend.FolderCreator)
	if !ok || d.Features[backend.FeatureMove].Level == backend.LevelUnsupported {
		return fail(ErrSnoozeUnsupported)
	}
	if p.folder == 0 {
		f, err := fc.CreateFolder(ctx, mail.SnoozeFolder)
		var refused *backend.FolderError
		if errors.As(err, &refused) {
			return fail(fmt.Errorf("%w: %w", ErrSnoozeRefused, err))
		}
		if err != nil {
			return fail(errors.Join(ErrSnoozeOffline, err))
		}
		if p.folder, err = mailsync.AddSnoozeFolder(ctx, s.db, accountID, f); err != nil {
			return fail(err)
		}
		s.bus.Publish(events.Event{Type: events.FoldersChanged, AccountID: accountID, FolderID: p.folder})
	}
	// What another device put away there, which this Snooze may change. A sync
	// that has the account reads it itself.
	if unlock, ok := s.tryLockAccount(accountID); ok {
		_, err := s.learnSnoozes(ctx, recv, accountID)
		unlock()
		if err != nil {
			return fail(errors.Join(ErrSnoozeOffline, err))
		}
		if p.folder, _, err = s.snoozeFolder(ctx, accountID); err != nil || p.folder == 0 {
			return fail(errors.Join(ErrSnoozeRefused, err))
		}
	}
	return p, nil
}

// snoozeLocally is Snooze here: the mail leaves the inbox at once, its moves
// held until the server has the state (mailsync.QueueSnooze).
func (s *Service) snoozeLocally(ctx context.Context, threadIDs []int64, places map[int64]snoozePlace, until time.Time) (SnoozeUndo, error) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	ms, err := s.snoozeMails(ctx, awayOrInRoles, inThreads, intList(threadIDs)) // as it is now
	if err != nil {
		return SnoozeUndo{}, err
	}
	_, holds, err := s.snoozeRows(ctx, 0)
	if err != nil {
		return SnoozeUndo{}, err
	}
	var undo SnoozeUndo
	c := s.newSnoozeChange()
	groups := map[int64][]snoozeMail{} // by conversation, which is of one account
	var order []int64
	for _, m := range ms {
		if places[m.account].folder == 0 || m.mid == "" {
			continue // of an account that came in meanwhile
		}
		if groups[m.thread] == nil {
			order = append(order, m.thread)
		}
		groups[m.thread] = append(groups[m.thread], m)
	}
	for _, t := range order {
		g := groups[t]
		tokens, err := c.wait(ctx, g[0].account, mids(g), until.Unix())
		if err != nil {
			return SnoozeUndo{}, err
		}
		for _, m := range g {
			if m.away {
				was := SnoozeRetimed{MessageID: m.id, Until: time.Unix(0, 0)} // no state named it: undone, it goes back
				if h := holds[m.key()]; h != nil {
					was.Until = time.Unix(h.until, 0)
				}
				undo.Retimed = append(undo.Retimed, was)
				c.stay(m, tokens[m.mid])
				continue
			}
			c.away(m, places[m.account].folder, tokens[m.mid], c.seq, mailsync.Back{})
			if !slices.Contains(undo.MessageIDs, m.id) {
				undo.MessageIDs = append(undo.MessageIDs, m.id)
			}
		}
	}
	return undo, c.commit(ctx)
}

func mids(ms []snoozeMail) []string {
	var out []string
	for _, m := range ms {
		if m.mid != "" && !slices.Contains(out, m.mid) {
			out = append(out, m.mid)
		}
	}
	return out
}

// UndoSnooze takes a Snooze back: the mail is where and as it was.
func (s *Service) UndoSnooze(ctx context.Context, u SnoozeUndo) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	s.editMu.Lock()
	defer s.editMu.Unlock()
	before := map[int64]int64{} // the message's time before the Snooze
	ids := slices.Clone(u.MessageIDs)
	for _, r := range u.Retimed {
		ids, before[r.MessageID] = append(ids, r.MessageID), r.Until.Unix()
	}
	if ids, err = s.resolve(ctx, ids); err != nil {
		return err
	}
	ms, err := s.snoozeMails(ctx, awayRoles, inMessages, intList(ids))
	if err != nil || len(ms) == 0 {
		return err
	}
	all, holds, err := s.snoozeRows(ctx, 0)
	if err != nil {
		return err
	}
	c := s.newSnoozeChange()
	var back, retimed []snoozeMail
	now := s.clk().Now().Unix()
	for _, m := range ms {
		if before[m.id] > now {
			retimed = append(retimed, m)
		} else {
			back = append(back, m)
		}
	}
	again := map[int64]map[int64][]snoozeMail{} // by account, then time
	for _, m := range retimed {
		t := before[m.id]
		if h := holds[m.key()]; h != nil {
			if p := untold(all, h, m.mid, t); p != nil && !slices.ContainsFunc(back, func(b snoozeMail) bool { return b.account == m.account && slices.Contains(p.mids, b.mid) }) {
				c.stmts = append(append(c.stmts, mailsync.CancelStay(m.id, m.folder)), dropSnooze(h.id)...)
				c.touch(m)
				continue
			}
		}
		if again[m.account] == nil {
			again[m.account] = map[int64][]snoozeMail{}
		}
		again[m.account][t] = append(again[m.account][t], m)
	}
	for acc, times := range again {
		for t, g := range times {
			tokens, err := c.wait(ctx, acc, mids(g), t)
			if err != nil {
				return err
			}
			for _, m := range g {
				c.stay(m, tokens[m.mid])
			}
		}
	}
	if err := c.forget(ctx, back, retimed); err != nil {
		return err
	}
	if err := c.bring(ctx, back, false, mailsync.BackUndone); err != nil {
		return err
	}
	return c.commit(ctx)
}

// untold is the state that holds again for the message mid, until until, once
// what h says is taken back before any server knew of it: then nothing is left
// to say, and what the user did on another device meanwhile counts. nil when
// that takes a state of its own.
func untold(all []*snoozeRow, h *snoozeRow, mid string, until int64) *snoozeRow {
	if h.status != "queued" {
		return nil
	}
	var p *snoozeRow
	for _, r := range all {
		if r != h && r.account == h.account && slices.Contains(r.mids, mid) && (p == nil || r.newer(p) > 0) {
			p = r
		}
	}
	if p == nil || p.status != "" || p.until != until {
		return nil
	}
	return p
}

// Unsnooze brings conversations back now, unread. What it returns is for
// UndoUnsnooze.
func (s *Service) Unsnooze(ctx context.Context, threadIDs []int64) (UnsnoozeUndo, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return UnsnoozeUndo{}, err
	}
	defer end()
	s.editMu.Lock()
	defer s.editMu.Unlock()
	ms, err := s.snoozeMails(ctx, awayRoles, inThreads, intList(threadIDs))
	if err != nil || len(ms) == 0 {
		return UnsnoozeUndo{}, err
	}
	_, holds, err := s.snoozeRows(ctx, 0)
	if err != nil {
		return UnsnoozeUndo{}, err
	}
	var undo UnsnoozeUndo
	c := s.newSnoozeChange()
	byThread := map[int64][]snoozeMail{}
	for _, m := range ms {
		byThread[m.thread] = append(byThread[m.thread], m)
		if h := holds[m.key()]; h != nil {
			undo.Messages = append(undo.Messages, UnsnoozedMail{MessageID: m.id, Until: time.Unix(h.until, 0), Read: m.seen()})
		}
	}
	now := s.clk().Now().Unix()
	for _, g := range byThread {
		if _, err := c.wait(ctx, g[0].account, mids(g), now); err != nil { // tells the other devices when it came back
			return UnsnoozeUndo{}, err
		}
	}
	if err := c.bring(ctx, ms, true, mailsync.BackAsked); err != nil {
		return UnsnoozeUndo{}, err
	}
	return undo, c.commit(ctx)
}

// UndoUnsnooze takes an Unsnooze back: its messages, and no other mail of
// their conversations, wait again until the time they had, read if they were.
// One whose time has come since stays in the inbox, and so does one that the
// user has moved.
func (s *Service) UndoUnsnooze(ctx context.Context, u UnsnoozeUndo) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	s.editMu.Lock()
	defer s.editMu.Unlock()
	ids := make([]int64, len(u.Messages))
	for i, m := range u.Messages {
		ids[i] = m.MessageID
	}
	if ids, err = s.resolve(ctx, ids); err != nil {
		return err
	}
	was := map[int64]UnsnoozedMail{}
	for i, id := range ids {
		was[id] = u.Messages[i]
	}
	ms, err := s.snoozeMails(ctx, "'inbox'", inMessages, intList(ids))
	if err != nil {
		return err
	}
	all, holds, err := s.snoozeRows(ctx, 0)
	if err != nil {
		return err
	}
	c := s.newSnoozeChange()
	type when struct{ account, until int64 }
	again := map[when][]snoozeMail{}
	folders := map[int64]int64{}
	backs := map[int64]mailsync.Back{} // what has yet to move on the server stays there
	now := s.clk().Now().Unix()
	putBack := func(m snoozeMail, token string, seq int64) error {
		b := backs[m.id]
		if b.Sent || b.From != folders[m.account] {
			b = mailsync.Back{}
		}
		if was[m.id].Read && !m.seen() {
			if b.Unread { // here only
				c.stmts = append(c.stmts, localFlags(m.id, append(strings.Fields(m.flags), `\Seen`)))
			} else {
				read, err := flagWrites(m.account, []target{m.target()}, []string{`\Seen`}, nil)
				if err != nil {
					return err
				}
				c.stmts = append(c.stmts, read...)
			}
		}
		c.away(m, folders[m.account], token, seq, b)
		return nil
	}
	for _, m := range ms {
		if _, ok := folders[m.account]; !ok {
			if folders[m.account], _, err = s.snoozeFolder(ctx, m.account); err != nil {
				return err
			}
			queued, err := mailsync.Backs(ctx, s.db, m.account)
			if err != nil {
				return err
			}
			for _, b := range queued {
				backs[b.Message] = b
			}
		}
		if t := was[m.id].Until.Unix(); t > now && folders[m.account] != 0 {
			if h, b := holds[m.key()], backs[m.id]; h != nil && !b.Sent && b.From == folders[m.account] {
				if p := untold(all, h, m.mid, t); p != nil {
					c.stmts = append(c.stmts, dropSnooze(h.id)...)
					if err := putBack(m, p.token, 0); err != nil {
						return err
					}
					continue
				}
			}
			again[when{m.account, t}] = append(again[when{m.account, t}], m)
		}
	}
	for w, g := range again {
		tokens, err := c.wait(ctx, w.account, mids(g), w.until)
		if err != nil {
			return err
		}
		for _, m := range g {
			if err := putBack(m, tokens[m.mid], c.seq); err != nil {
				return err
			}
		}
	}
	return c.commit(ctx)
}

// Snoozed are the conversations that wait, the next to return first.
func (s *Service) Snoozed(ctx context.Context) ([]SnoozedThread, error) {
	sc := s.accessScope(ctx)
	ms, err := s.snoozeMails(ctx, awayRoles, sc.messages("m"))
	if err != nil || len(ms) == 0 {
		return []SnoozedThread{}, err
	}
	until, err := s.waitingUntil(ctx, ms)
	if err != nil {
		return nil, err
	}
	items := make([]ThreadSummary, 0, len(until))
	for t := range until {
		items = append(items, ThreadSummary{ID: t})
	}
	subjects, err := s.threadSubjects(ctx, items)
	if err != nil {
		return nil, err
	}
	if err := s.fillThreads(ctx, items, sc.messages("m")); err != nil {
		return nil, err
	}
	dates, err := s.threadDates(ctx, items, sc.messages("m"))
	if err != nil {
		return nil, err
	}
	out := make([]SnoozedThread, len(items))
	for i, it := range items {
		it.Subject, it.LastDate = subjects[it.ID], dates[it.ID]
		out[i] = SnoozedThread{Thread: it, Until: time.Unix(until[it.ID], 0)}
	}
	slices.SortFunc(out, func(a, b SnoozedThread) int {
		return cmp.Or(a.Until.Compare(b.Until), cmp.Compare(a.Thread.ID, b.Thread.ID))
	})
	return out, nil
}

// threadDates is the date of each conversation's newest message that only
// allows.
func (s *Service) threadDates(ctx context.Context, items []ThreadSummary, only string) (map[int64]time.Time, error) {
	ids := make([]any, len(items))
	for i, t := range items {
		ids[i] = t.ID
	}
	rows, err := s.db.Query(ctx, "SELECT m.thread_id, MAX(m.date) FROM messages m WHERE m.thread_id IN ("+placeholders(len(ids))+") AND "+notPurgedCond+" AND "+only+" GROUP BY m.thread_id", ids...)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]time.Time, len(rows.Values))
	for _, r := range rows.Values {
		out[store.Int(r[0])] = time.Unix(store.Int(r[1]), 0)
	}
	return out, nil
}

// waitingUntil is when each conversation of ms, mail in a snooze folder, comes
// back: with its first message that does. One that no state names is about to.
func (s *Service) waitingUntil(ctx context.Context, ms []snoozeMail) (map[int64]int64, error) {
	_, holds, err := s.snoozeRows(ctx, 0)
	if err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, m := range ms {
		t := s.clk().Now().Unix()
		if h := holds[m.key()]; h != nil {
			t = h.until
		}
		if have, ok := out[m.thread]; !ok || t < have {
			out[m.thread] = t
		}
	}
	return out, nil
}

// returnedMail is a message in the inbox that was put away, and when it came
// back (Unix seconds).
type returnedMail struct{ id, thread, at int64 }

// returned are the messages in the inbox that were put away. It holds as long
// as the state does on the server (snoozeKept).
func (s *Service) returned(ctx context.Context) ([]returnedMail, error) {
	rows, err := s.db.Query(ctx, "SELECT 1 FROM snoozes LIMIT 1")
	if err != nil || len(rows.Values) == 0 {
		return nil, err
	}
	_, holds, err := s.snoozeRows(ctx, 0)
	if err != nil {
		return nil, err
	}
	now := s.clk().Now().Unix()
	names := map[string]bool{}
	for k, h := range holds {
		if h.until <= now {
			names[k.mid] = true
		}
	}
	var out []returnedMail
	for c := range slices.Chunk(slices.Sorted(maps.Keys(names)), 200) {
		args := make([]any, len(c))
		for i, n := range c {
			args[i] = n
		}
		// The accounts' ids let the query use messages_account_mid.
		rows, err := s.db.Query(ctx, `SELECT m.id, m.thread_id, m.account_id, m.message_id FROM accounts a CROSS JOIN messages m ON m.account_id = a.id
			WHERE m.message_id IN (`+placeholders(len(c))+`) AND `+shownIn("(SELECT id FROM folders WHERE role = 'inbox')")+` AND `+notPurgedCond, args...)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Values {
			if h := holds[snoozeKey{store.Int(r[2]), store.Str(r[3])}]; h != nil && h.until <= now {
				out = append(out, returnedMail{id: store.Int(r[0]), thread: store.Int(r[1]), at: h.until})
			}
		}
	}
	return out, nil
}

// returnedThreads is when each conversation of returned last came back.
func (s *Service) returnedThreads(ctx context.Context) (map[int64]int64, error) {
	ms, err := s.returned(ctx)
	if err != nil || len(ms) == 0 {
		return nil, err
	}
	out := map[int64]int64{}
	for _, m := range ms {
		out[m.thread] = max(out[m.thread], m.at)
	}
	return out, nil
}

// markSnoozed sets Returned, with LastDate, and SnoozedUntil on the summaries.
func (s *Service) markSnoozed(ctx context.Context, items []ThreadSummary) error {
	back, err := s.returnedThreads(ctx)
	if err != nil {
		return err
	}
	ids := make([]int64, len(items))
	for i := range items {
		ids[i] = items[i].ID
		if at, ok := back[items[i].ID]; ok {
			items[i].Returned = time.Unix(at, 0)
			if items[i].Returned.After(items[i].LastDate) {
				items[i].LastDate = items[i].Returned
			}
		}
	}
	ms, err := s.snoozeMails(ctx, awayRoles, inThreads, intList(ids))
	if err != nil || len(ms) == 0 {
		return err
	}
	until, err := s.waitingUntil(ctx, ms)
	if err != nil {
		return err
	}
	for i := range items {
		if t, ok := until[items[i].ID]; ok {
			items[i].SnoozedUntil = time.Unix(t, 0)
		}
	}
	return nil
}

// snoozeChange collects one local change of mail put away: its writes, and
// what its events name. Under editMu.
type snoozeChange struct {
	s     *Service
	stmts []sqlite.Statement
	mail  map[int64][]snoozeMail // by account
	seq   int64                  // the last state's
	named map[string]int64       // the seq of the last state here that names a message, by account and Message-ID
	kind  string                 // the event's Kind
}

func (s *Service) newSnoozeChange() *snoozeChange {
	return &snoozeChange{s: s, mail: map[int64][]snoozeMail{}, named: map[string]int64{}}
}

func (c *snoozeChange) touch(ms ...snoozeMail) {
	for _, m := range ms {
		c.mail[m.account] = append(c.mail[m.account], m)
	}
}

// away puts m, which shows in an inbox, away into the snooze folder place, for
// the state token, whose Seq is seq. instead is m's return, when the server has
// yet to do it.
func (c *snoozeChange) away(m snoozeMail, place int64, token string, seq int64, instead mailsync.Back) {
	c.stmts = append(append(append(c.stmts, mailsync.ShowIn(m.id, place, []int64{m.folder})...), mailsync.CancelPurges(m.id)),
		mailsync.QueueSnooze(m.account, m.id, m.folder, place, token, seq, instead)...)
	c.touch(m)
}

// stay has m, which waits already, wait for the state token.
func (c *snoozeChange) stay(m snoozeMail, token string) {
	c.stmts = append(c.stmts, mailsync.QueueStay(m.account, m.id, m.folder, token, c.seq)...)
	c.touch(m)
}

// localFlags sets message id's flags here, and nowhere else.
func localFlags(id int64, flags []string) sqlite.Statement {
	flags = flagSet(flags)
	slices.Sort(flags)
	return sqlite.Statement{SQL: "UPDATE messages SET flags = ? WHERE id = ?", Args: []any{strings.Join(flags, " "), id}}
}

// wait adds states that bring the messages names of the account back at until,
// above every state that names one, and returns each message's. Seq is a time
// too, this device's: of two devices that did not know of each other, the
// one the user touched last has the higher.
func (c *snoozeChange) wait(ctx context.Context, accountID int64, names []string, until int64) (map[string]string, error) {
	out := map[string]string{}
	if len(names) == 0 {
		return out, nil
	}
	args := []any{accountID}
	for _, n := range names {
		args = append(args, n)
	}
	rows, err := c.s.db.Query(ctx, `SELECT COALESCE(MAX(s.seq), 0) FROM snoozes s JOIN snooze_mail k ON k.snooze_id = s.id
		WHERE s.account_id = ? AND k.message_id_hdr IN (`+placeholders(len(names))+`)`, args...)
	if err != nil {
		return nil, err
	}
	now := c.s.clk().Now().Unix()
	// States of other messages made by this call share their number: one higher
	// each would date the last of a hundred conversations minutes from now, and
	// beat what the user does meanwhile on another device.
	c.seq = max(store.Int(rows.Values[0][0])+1, now)
	key := func(name string) string { return strconv.FormatInt(accountID, 10) + " " + name }
	for _, n := range names {
		c.seq = max(c.seq, c.named[key(n)]+1)
	}
	for _, n := range names {
		c.named[key(n)] = c.seq
	}
	for part := range slices.Chunk(names, mail.MaxSnoozeIDs) {
		token := mail.SnoozeToken()
		c.stmts = append(c.stmts, sqlite.Statement{SQL: `INSERT INTO snoozes(account_id, token, kind, seq, until, created_at, status, noticed_at) VALUES (?, ?, ?, ?, ?, ?, 'queued', ?)`,
			Args: []any{accountID, token, mail.SnoozeWait, c.seq, until, now, now}})
		for _, n := range part {
			out[n] = token
			c.stmts = append(c.stmts, sqlite.Statement{SQL: "INSERT INTO snooze_mail(snooze_id, message_id_hdr) SELECT id, ? FROM snoozes WHERE account_id = ? AND token = ?",
				Args: []any{n, accountID, token}})
		}
	}
	return out, nil
}

// forget drops every state that names one of ms, so that nothing says any more
// that it was put away. Other mail such a state names gets one of its own,
// but for that of done, which has one already (wait).
func (c *snoozeChange) forget(ctx context.Context, ms, done []snoozeMail) error {
	if len(ms) == 0 {
		return nil
	}
	all, holds, err := c.s.snoozeRows(ctx, 0)
	if err != nil {
		return err
	}
	gone, settled := map[snoozeKey]bool{}, map[snoozeKey]bool{}
	for _, m := range ms {
		gone[m.key()], settled[m.key()] = true, true
	}
	for _, m := range done {
		settled[m.key()] = true
	}
	type when struct{ account, until int64 }
	keep := map[when][]string{}
	for _, r := range all {
		if !slices.ContainsFunc(r.mids, func(mid string) bool { return gone[snoozeKey{r.account, mid}] }) {
			continue
		}
		c.stmts = append(c.stmts, dropSnooze(r.id)...)
		for _, mid := range r.mids {
			if k := (snoozeKey{r.account, mid}); !settled[k] && holds[k] == r {
				w := when{r.account, r.until}
				keep[w] = append(keep[w], mid)
			}
		}
	}
	for w, names := range keep {
		if _, err := c.wait(ctx, w.account, names, w.until); err != nil {
			return err
		}
	}
	return nil
}

// dropSnooze makes a state count no more: one the server never got goes at
// once, another once a sync has removed it there.
func dropSnooze(id int64) []sqlite.Statement {
	return []sqlite.Statement{
		{SQL: "DELETE FROM snoozes WHERE id = ? AND status = 'queued'", Args: []any{id}},
		{SQL: "UPDATE snoozes SET status = 'dropped' WHERE id = ?", Args: []any{id}},
	}
}

// bring moves ms from the snooze folder back to their account's inbox, unread
// when unread is set. The server is told once this device has read what the
// others said there (sendSnoozes).
func (c *snoozeChange) bring(ctx context.Context, ms []snoozeMail, unread bool, why mailsync.BackWhy) error {
	at := c.s.clk().Now()
	inbox := map[int64]int64{}
	for _, m := range ms {
		if _, ok := inbox[m.account]; !ok {
			in, err := c.s.inboxFolders(ctx, m.account)
			if err != nil {
				return err
			}
			if len(in) == 0 {
				return &ErrNoRoleFolder{Role: "inbox"}
			}
			inbox[m.account] = in[0]
		}
		unread := unread && m.seen()
		if unread {
			c.stmts = append(c.stmts, localFlags(m.id, slices.DeleteFunc(strings.Fields(m.flags), isSeen)))
		}
		move, err := mailsync.QueueBack(ctx, c.s.db, m.account, m.id, m.folder, inbox[m.account], unread, why, at)
		if err != nil {
			return err
		}
		c.stmts = append(append(append(c.stmts, mailsync.ShowIn(m.id, inbox[m.account], []int64{m.folder})...), mailsync.CancelPurges(m.id)), move...)
		c.touch(m)
	}
	return nil
}

// commit writes the change, announces it and has the workers push it.
func (c *snoozeChange) commit(ctx context.Context) error {
	if len(c.stmts) == 0 {
		return nil
	}
	if _, err := c.s.db.Transaction(ctx, c.stmts); err != nil {
		return err
	}
	for acc, ms := range c.mail {
		c.s.announceSnoozed(acc, ms, c.kind, "")
		c.s.wakeForOps(ctx, acc, c.s.clk().Now())
		c.s.wakeWorker(acc)
	}
	c.s.armSnoozes(ctx)
	return nil
}

// announceSnoozed publishes what a change did to ms: MessagesChanged, which
// every list follows, then SnoozedChanged.
func (s *Service) announceSnoozed(accountID int64, ms []snoozeMail, kind, problem string) {
	ev := events.Event{Type: events.MessagesChanged, AccountID: accountID}
	for _, m := range ms {
		ev.MessageIDs, ev.ThreadIDs = append(ev.MessageIDs, m.id), append(ev.ThreadIDs, m.thread)
	}
	ev.MessageIDs = slices.Compact(slices.Sorted(slices.Values(ev.MessageIDs)))
	ev.ThreadIDs = slices.Compact(slices.Sorted(slices.Values(ev.ThreadIDs)))
	if len(ms) > 0 {
		s.bus.Publish(ev)
	}
	ev.Type, ev.Kind, ev.Error = events.SnoozedChanged, kind, problem
	s.bus.Publish(ev)
}

// SnoozeTime is a time to offer: Kind is later, tomorrow, weekend, monday or
// next_monday.
type SnoozeTime struct {
	Kind, Label string
	At          time.Time
}

// SnoozeTimes are the times to offer now, soonest first, the same on every
// device: worded in lang and in the time zone zone (an IANA name, "" for this
// computer's).
func (s *Service) SnoozeTimes(ctx context.Context, zone, lang string) ([]SnoozeTime, error) {
	now := s.clk().Now()
	if zone != "" {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return nil, err
		}
		now = now.In(loc)
	}
	out := SnoozeTimesAt(now)
	for i := range out {
		out[i].Label = i18n.TIn(lang, "mail.snooze.time."+out[i].Kind)
	}
	return out, nil
}

// The hours of the day a proposal falls on.
const (
	snoozeMorning  = 8
	snoozeSaturday = 9
	snoozeLast     = 21 // later today is no later than this
	snoozeNight    = 4  // before it, the user's day is still the day before
)

// SnoozeTimesAt is SnoozeTimes at now, in now's time zone, without labels.
// The hours are the clock's: a change to or from summer time in between moves
// none. Late today there is no later, on the eve of a day that day is
// tomorrow only, and on Monday the next one is a week away.
func SnoozeTimesAt(now time.Time) []SnoozeTime {
	y, m, d := now.Date()
	night := now.Hour() < snoozeNight
	day := func(n, hour int) time.Time { return time.Date(y, m, d+n, hour, 0, 0, 0, now.Location()) }
	var out []SnoozeTime
	if !night {
		later := now.Hour() + 3
		if now.Minute() > 0 {
			later++
		}
		if later = max(later, snoozeMorning+1); later <= snoozeLast {
			out = append(out, SnoozeTime{Kind: "later", At: day(0, later)})
		}
	}
	tomorrow := 1
	if night {
		tomorrow = 0
	}
	out = append(out, SnoozeTime{Kind: "tomorrow", At: day(tomorrow, snoozeMorning)})
	first := day(tomorrow, snoozeMorning).Weekday()
	if n := int(time.Saturday - first); n > 0 && first > time.Monday { // not from the weekend itself
		out = append(out, SnoozeTime{Kind: "weekend", At: day(tomorrow+n, snoozeSaturday)})
	}
	if first != time.Monday {
		kind := "monday"
		if first == time.Tuesday { // it is Monday
			kind = "next_monday"
		}
		out = append(out, SnoozeTime{Kind: kind, At: day(tomorrow+(int(time.Monday-first)+7)%7, snoozeMorning)})
	}
	return out
}
