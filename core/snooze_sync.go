package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// The server's side of mail put away (ADR 0076). A sync round with something
// to tell the server first reads what the other devices said (learnSnoozes),
// then brings back what is due (returnSnoozes), stores this device's states
// before any mail they name moves (pushSnoozes), and after the fetch removes
// the states that are of no more use (keepSnoozes). Every step can be cut off
// and done again, by this device or another.

const (
	// snoozeStray is how long mail in a snooze folder that no state names
	// stays there: the state may be on its way to this device.
	snoozeStray = 10 * time.Minute
	// snoozeLost is how old a state is before one that waits for no mail in
	// the folder is removed: its device may still be moving the mail.
	snoozeLost = time.Hour
	// snoozeKept is how long a state stays after its mail came back, which
	// tells a device that was off when and why the mail is on top. One whose
	// mail left the inbox goes after a day.
	snoozeKept = 60 * 24 * time.Hour
	// snoozeTick is how often the time is read while mail waits: a timer set
	// for hours stops while the computer sleeps.
	snoozeTick = time.Minute
)

// snoozeFindWaits are the waits between looks for a state message the server
// took without saying where. Tests lower them.
var snoozeFindWaits = []time.Duration{0, time.Second, 2 * time.Second}

// armSnoozes notes when mail put away next comes back, and starts reading the
// clock for it.
func (s *Service) armSnoozes(ctx context.Context) {
	if !s.opts.AutoSync {
		return
	}
	next, err := s.nextSnooze(context.WithoutCancel(ctx)) // a caller gone meanwhile leaves the mail waiting all the same
	if err != nil {
		slog.Warn("mail put away: no next time", "err", err)
		return
	}
	s.snoozeTimerMu.Lock()
	defer s.snoozeTimerMu.Unlock()
	s.snoozeNext = next
	s.tickSnoozes()
}

// tickSnoozes sets the next look at the clock, none when nothing waits. Under
// snoozeTimerMu.
func (s *Service) tickSnoozes() {
	if s.snoozeStop != nil {
		s.snoozeStop()
		s.snoozeStop = nil
	}
	if s.snoozeNext.IsZero() {
		return
	}
	c := s.clk()
	s.snoozeStop = c.AfterFunc(min(max(s.snoozeNext.Sub(c.Now().Round(0)), 0), snoozeTick), func() {
		ctx, end, err := s.begin(context.Background(), 0)
		if err != nil {
			return // the Service closed
		}
		defer end()
		s.snoozeTimerMu.Lock()
		due := !s.snoozeNext.IsZero() && !s.snoozeNext.After(s.clk().Now().Round(0))
		if !due {
			s.tickSnoozes()
		}
		s.snoozeTimerMu.Unlock()
		if !due {
			return
		}
		if err := s.returnSnoozes(ctx, 0); err != nil && ctx.Err() == nil {
			slog.Warn("mail put away was not brought back", "err", err)
			s.snoozeTimerMu.Lock()
			s.snoozeNext = s.clk().Now().Round(0).Add(snoozeTick)
			s.tickSnoozes()
			s.snoozeTimerMu.Unlock()
			return
		}
		s.armSnoozes(ctx)
		s.snoozeTimerMu.Lock()
		defer s.snoozeTimerMu.Unlock()
		if now := s.clk().Now().Round(0); !s.snoozeNext.IsZero() && !s.snoozeNext.After(now) { // one it could not take now
			s.snoozeNext = now.Add(snoozeTick)
			s.tickSnoozes()
		}
	})
}

// nextSnooze is when the next mail put away comes back, zero for none.
func (s *Service) nextSnooze(ctx context.Context) (time.Time, error) {
	ms, err := s.snoozeMails(ctx, awayRoles, "NOT "+mailsync.BackFailed)
	if err != nil || len(ms) == 0 {
		return time.Time{}, err
	}
	_, holds, err := s.snoozeRows(ctx, 0)
	if err != nil {
		return time.Time{}, err
	}
	strays, err := s.snoozeStrays(ctx)
	if err != nil {
		return time.Time{}, err
	}
	var next int64
	for _, m := range ms {
		var t int64
		if h := holds[m.key()]; h != nil {
			t = h.until
		} else if since, ok := strays[m.id]; ok {
			t = since + int64(snoozeStray/time.Second)
		} else {
			continue // the next sync notes it
		}
		if next == 0 || t < next {
			next = t
		}
	}
	if next == 0 {
		return time.Time{}, nil
	}
	return time.Unix(next, 0), nil
}

// snoozeStrays is since when each message in a snooze folder is known to be
// named by no state.
func (s *Service) snoozeStrays(ctx context.Context) (map[int64]int64, error) {
	rows, err := s.db.Query(ctx, "SELECT message_id, since FROM snooze_strays")
	if err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, r := range rows.Values {
		out[store.Int(r[0])] = store.Int(r[1])
	}
	return out, nil
}

// dueSnoozes is the mail put away of accountID (0: every account) whose time
// has come, and what no state has named for snoozeStray: when in doubt, the
// mail is in the inbox.
func (s *Service) dueSnoozes(ctx context.Context, accountID int64) ([]snoozeMail, error) {
	ms, err := s.snoozeMails(ctx, awayRoles, "(?1 = 0 OR m.account_id = ?1) AND NOT "+mailsync.BackFailed, accountID)
	if err != nil || len(ms) == 0 {
		return nil, err
	}
	_, holds, err := s.snoozeRows(ctx, accountID)
	if err != nil {
		return nil, err
	}
	strays, err := s.snoozeStrays(ctx)
	if err != nil {
		return nil, err
	}
	now := s.clk().Now().Unix()
	var due []snoozeMail
	for _, m := range ms {
		if h := holds[m.key()]; h != nil {
			if h.until <= now {
				due = append(due, m)
			}
		} else if since, ok := strays[m.id]; ok && since+int64(snoozeStray/time.Second) <= now {
			due = append(due, m)
		}
	}
	return due, nil
}

// returnSnoozes brings dueSnoozes back: here at once, so an interface shows
// it on time offline too, and on the server by moves that wait until this
// device has read what the others said there (sendSnoozes). One that slept may
// not know that the user chose another time meanwhile.
func (s *Service) returnSnoozes(ctx context.Context, accountID int64) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	due, err := s.dueSnoozes(ctx, accountID)
	if err != nil || len(due) == 0 {
		return err
	}
	c := s.newSnoozeChange()
	c.kind = SnoozeReturned
	if err := c.bring(ctx, due, true, mailsync.BackDue); err != nil {
		return err
	}
	return c.commit(ctx)
}

// keepAway takes back the returns shown here whose mail still waits: another
// device gave it a later time, which this one has just read. One that the user
// asked for here gives way only to a time that he chose after that: the state
// may speak of another mail with the same Message-ID, or be the one that an
// UndoSnooze put back. Mail the user did something with since stays in the
// inbox. A move that may have reached a server on which it is several steps
// (atomic is false) goes on, or it could leave two copies.
func (s *Service) keepAway(ctx context.Context, accountID int64, atomic bool) error {
	backs, err := mailsync.Backs(ctx, s.db, accountID)
	if err != nil || len(backs) == 0 {
		return err
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	if backs, err = mailsync.Backs(ctx, s.db, accountID); err != nil { // as it is now
		return err
	}
	byID := map[int64]mailsync.Back{}
	var ids []int64
	for _, b := range backs {
		if atomic || !b.Sent {
			byID[b.Message], ids = b, append(ids, b.Message)
		}
	}
	ms, err := s.snoozeMails(ctx, "'inbox'", inMessages, intList(ids))
	if err != nil {
		return err
	}
	_, holds, err := s.snoozeRows(ctx, accountID)
	if err != nil {
		return err
	}
	now := s.clk().Now().Unix()
	c := s.newSnoozeChange()
	for _, m := range ms {
		h := holds[m.key()]
		b := byID[m.id]
		if h == nil || h.until <= now || b.Asked != 0 && h.seq <= b.Asked {
			continue
		}
		c.stmts = append(append(c.stmts, mailsync.ShowIn(m.id, b.From, []int64{m.folder})...), mailsync.CancelBack(b)...)
		if b.Unread {
			c.stmts = append(c.stmts, localFlags(m.id, append(strings.Fields(m.flags), `\Seen`)))
		}
		c.touch(m)
	}
	return c.commit(ctx)
}

// giveWay takes back what the user did here to mail of the inbox or of the
// snooze folder, when he put that mail away or brought it back on another device
// after it: what he did last holds. The server does not know yet of what is
// taken back.
func (s *Service) giveWay(ctx context.Context, accountID int64, atomic bool) error {
	asks, err := mailsync.Asks(ctx, s.db, accountID, atomic)
	if err != nil || len(asks) == 0 {
		return err
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	if asks, err = mailsync.Asks(ctx, s.db, accountID, atomic); err != nil { // as it is now
		return err
	}
	byID := map[int64]mailsync.Ask{}
	for _, a := range asks {
		byID[a.Message] = a
	}
	rows, err := s.db.Query(ctx, "SELECT m.id, m.thread_id, m.message_id FROM messages m WHERE m.message_id != '' AND "+inMessages, intList(slices.Collect(maps.Keys(byID))))
	if err != nil {
		return err
	}
	_, holds, err := s.snoozeRows(ctx, accountID)
	if err != nil {
		return err
	}
	c := s.newSnoozeChange()
	for _, r := range rows.Values {
		m := snoozeMail{id: store.Int(r[0]), account: accountID, thread: store.Int(r[1]), mid: store.Str(r[2])}
		if h := holds[m.key()]; h != nil && h.seq > byID[m.id].Asked {
			c.stmts = append(c.stmts, mailsync.TakeBack(byID[m.id])...)
			c.touch(m)
		}
	}
	return c.commit(ctx)
}

// learnSnoozes reads what the other devices said since this one last looked:
// the account's snooze folder, and when the server refuses that, whether it is
// gone. known is false when that could not be told. The caller holds the
// account's lock.
func (s *Service) learnSnoozes(ctx context.Context, recv backend.Receiver, accountID int64) (known bool, err error) {
	ctx = mailsync.WithChanged(ctx, nil) // what changed meanwhile is for the round itself
	for range 2 {                        // once more for a folder that another device created anew
		_, folder, err := s.snoozeFolder(ctx, accountID)
		if err != nil || folder == "" {
			return err == nil, err
		}
		for more := true; more; {
			if more, err = mailsync.Fetch(ctx, s.db, recv, accountID, s.bus, []backend.FolderRef{folder}, originals{s, accountID}); err != nil {
				break
			}
		}
		if !refusedFolder(err) {
			return err == nil, err
		}
		// Of no folder at all: the list of them.
		if _, err := mailsync.Fetch(ctx, s.db, recv, accountID, s.bus, []backend.FolderRef{}, originals{s, accountID}); err != nil {
			return false, err
		}
		if _, now, err := s.snoozeFolder(ctx, accountID); err != nil || now == folder {
			return false, err
		}
	}
	return false, nil
}

func refusedFolder(err error) bool {
	var refused *backend.FolderError
	return errors.As(err, &refused)
}

// sendSnoozes tells the account's server of the mail put away and brought back
// here, as far as states and released moves go; the push that follows sends the
// moves. learned: this round has read the snooze folder already. Without
// anything to tell, nor a change of mail that another device may have put away
// or brought back, it asks nothing. A server's refusal is no error: it must
// not keep the account's other mail from syncing, and the next round tries
// again. The caller holds the account's lock.
func (s *Service) sendSnoozes(ctx context.Context, recv backend.Receiver, accountID int64, learned bool) error {
	unsent, err := mailsync.SnoozesUnsent(ctx, s.db, accountID)
	if err != nil {
		return err
	}
	if !unsent {
		if unsent, err = mailsync.MovesUnsent(ctx, s.db, accountID); err != nil {
			return err
		}
	}
	if !unsent {
		if due, err := s.dueSnoozes(ctx, accountID); err != nil || len(due) == 0 {
			return err
		}
	}
	if !learned {
		hold := mailsync.HoldBacks(accountID) // what an earlier round released and did not send
		if _, err := s.db.Execute(ctx, hold.SQL, hold.Args...); err != nil {
			return err
		}
		known, err := s.learnSnoozes(ctx, recv, accountID)
		if err != nil || !known {
			return err
		}
	}
	atomic := true
	if cl, ok := recv.(backend.Claimer); ok {
		if atomic, err = cl.AtomicMove(ctx); err != nil {
			return err
		}
	}
	if _, folder, err := s.snoozeFolder(ctx, accountID); err != nil {
		return err
	} else if folder == "" {
		acc, err := s.account(ctx, accountID)
		if err != nil {
			return err
		}
		if err := mailsync.FolderLost(ctx, s.db, accountID, allMail(backend.Description{Features: acc.Features})); err != nil {
			return err
		}
	}
	if err := s.keepAway(ctx, accountID, atomic); err != nil {
		return err
	}
	if err := s.giveWay(ctx, accountID, atomic); err != nil {
		return err
	}
	if err := s.returnSnoozes(ctx, accountID); err != nil {
		return err
	}
	if err := s.pushSnoozes(ctx, recv, accountID); err != nil && !errors.Is(err, ErrSnoozeRefused) {
		if refusedFolder(err) {
			slog.Warn("the server refused the folder of mail put away", "account", accountID, "err", err)
			return nil
		}
		return err
	}
	if err := mailsync.CancelStateless(ctx, s.db, accountID); err != nil {
		return err
	}
	release := []sqlite.Statement{mailsync.ReleaseBacks(accountID)}
	if learned { // the whole account, not only the snooze folder
		release = append(release, mailsync.ReleaseHome(accountID))
	}
	_, err = s.db.Transaction(ctx, release)
	return err
}

// SyncSnoozed has the mail servers take what was put away, brought back or
// undone here, and returns once they have. An interface calls it after Snooze,
// UndoSnooze, Unsnooze and UndoUnsnooze, and on a snoozed.changed of the kind
// returned, when iOS may suspend the app seconds later. It is much less than a
// sync: of each account concerned it reads the snooze folder and pushes the
// waiting changes, and of the others nothing, without a connection. A sync that
// runs already may do it in its place.
func (s *Service) SyncSnoozed(ctx context.Context) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	rows, err := s.db.Query(ctx, "SELECT DISTINCT account_id FROM snoozes UNION SELECT DISTINCT account_id FROM folders WHERE role = ?", mailsync.RoleSnoozed)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(rows.Values))
	for i, r := range rows.Values {
		wg.Go(func() { errs[i] = s.syncSnoozed(ctx, store.Int(r[0])) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// syncSnoozed is SyncSnoozed for one account.
func (s *Service) syncSnoozed(ctx context.Context, accountID int64) error {
	for {
		if unsent, err := mailsync.SnoozesUnsent(ctx, s.db, accountID); err != nil || !unsent {
			return err // nothing, or the sync that had the account did it
		}
		if unlock, ok := s.tryLockAccount(accountID); ok {
			defer unlock()
			break
		}
		if !waitOrWake(ctx, 50*time.Millisecond, nil) {
			return ctx.Err()
		}
	}
	if k := s.takeKept(accountID, nil); k != nil { // as lockAccount
		k.release()
	}
	recv, release, err := s.dialAccount(ctx, accountID)
	if err != nil {
		return err
	}
	defer release()
	if err := s.sendSnoozes(ctx, recv, accountID, false); err != nil {
		return err
	}
	if err := s.pushOps(ctx, recv, accountID, mailsync.PushOps); err != nil {
		return err
	}
	// Mail that another device brought back, and that the user put away here: the
	// inbox tells where it is.
	if followed, err := mailsync.Followed(ctx, s.db, accountID); err != nil {
		return err
	} else if followed {
		rows, err := s.db.Query(ctx, "SELECT server_ref FROM folders WHERE account_id = ? AND role = 'inbox' AND server_ref IS NOT NULL", accountID)
		if err != nil {
			return err
		}
		inbox := make([]backend.FolderRef, len(rows.Values))
		for i, r := range rows.Values {
			inbox[i] = backend.FolderRef(store.Str(r[0]))
		}
		if _, err := mailsync.Fetch(ctx, s.db, recv, accountID, s.bus, inbox, originals{s, accountID}); err != nil {
			return err
		}
		if err := s.sendSnoozes(ctx, recv, accountID, false); err != nil {
			return err
		}
		if err := s.pushOps(ctx, recv, accountID, mailsync.PushNewOps); err != nil {
			return err
		}
	}
	s.snoozeMu.Lock()
	defer s.snoozeMu.Unlock()
	folderID, folder, err := s.snoozeFolder(ctx, accountID)
	if err != nil {
		return err
	}
	return s.removeDropped(ctx, recv, accountID, folderID, folder)
}

// ownSnooze is a state of this device's that the server may not have yet.
type ownSnooze struct {
	id                 int64
	token, status      string
	seq, until, create int64
	mids               []string
}

func (s *Service) ownSnoozes(ctx context.Context, accountID int64, cond string) ([]ownSnooze, error) {
	rows, err := s.db.Query(ctx, `SELECT s.id, s.token, s.status, s.seq, s.until, s.created_at, k.message_id_hdr FROM snoozes s JOIN snooze_mail k ON k.snooze_id = s.id
		WHERE s.account_id = ? AND s.kind = '`+mail.SnoozeWait+`' AND `+cond+` ORDER BY s.id, k.message_id_hdr`, accountID)
	if err != nil {
		return nil, err
	}
	var out []ownSnooze
	for _, r := range rows.Values {
		if id := store.Int(r[0]); len(out) == 0 || out[len(out)-1].id != id {
			out = append(out, ownSnooze{id: id, token: store.Str(r[1]), status: store.Str(r[2]), seq: store.Int(r[3]), until: store.Int(r[4]), create: store.Int(r[5])})
		}
		o := &out[len(out)-1]
		o.mids = append(o.mids, store.Str(r[6]))
	}
	return out, nil
}

// pushSnoozes stores this device's new states in the account's snooze folder,
// then lets the mail they name move there. A state cut off in its APPEND is
// looked for first, and one that another device removed while its mail had yet
// to move is stored again, under a new token. A refusal undoes that one, whose
// mail has not moved on the server, and is returned as ErrSnoozeRefused once the
// others went.
func (s *Service) pushSnoozes(ctx context.Context, recv backend.Receiver, accountID int64) error {
	s.snoozeMu.Lock()
	defer s.snoozeMu.Unlock()
	unsent, err := mailsync.UnsentSnoozes(ctx, s.db, accountID)
	if err != nil {
		return err
	}
	own, err := s.ownSnoozes(ctx, accountID, "s.status IN ('', 'queued', 'appending')")
	if err != nil {
		return err
	}
	own = slices.DeleteFunc(own, func(o ownSnooze) bool { return o.status == "" && !unsent[o.token] })
	if len(own) == 0 {
		return nil
	}
	folderID, folder, err := s.snoozeFolder(ctx, accountID)
	if err != nil {
		return err
	}
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return err
	}
	if folder == "" { // deleted in another app: its mail is in the inbox or gone with it
		for _, o := range own {
			if err := s.giveBack(ctx, accountID, o, ""); err != nil {
				return err
			}
		}
		return nil
	}
	_, holds, err := s.snoozeRows(ctx, accountID)
	if err != nil {
		return err
	}
	var refused error
	for _, o := range own {
		mid := mail.SnoozeMessageID(acc.Email, o.token)
		if o.status == "queued" && !unsent[o.token] && !slices.ContainsFunc(o.mids, func(mid string) bool {
			h := holds[snoozeKey{accountID, mid}]
			return h != nil && h.id == o.id
		}) { // a newer one says it all: this one was undone before the server knew
			if _, err := s.db.Execute(ctx, "DELETE FROM snoozes WHERE id = ? AND status = 'queued'", o.id); err != nil {
				return err
			}
			continue
		}
		if o.status != "queued" {
			refs, err := recv.Find(ctx, folder, mid, 0)
			if err != nil {
				return err
			}
			if refs, err = s.standing(ctx, folderID, refs); err != nil {
				return err
			}
			if len(refs) > 0 {
				if err := s.snoozeStored(ctx, accountID, folderID, o, refs[0]); err != nil {
					return err
				}
				continue
			}
			var renewed bool
			if o, renewed, err = s.renewSnooze(ctx, accountID, o); err != nil {
				return err
			}
			if !renewed { // undone meanwhile
				continue
			}
		}
		err := s.storeSnooze(ctx, recv, acc, folderID, folder, o)
		if errors.Is(err, ErrSnoozeRefused) {
			slog.Warn("the server refused to put mail away", "account", accountID, "err", err)
			refused = errors.Join(refused, err)
			problem := err.Error()
			if o.until <= s.clk().Now().Unix() { // it only told the other devices when the mail came back
				problem = ""
			}
			if err := s.giveBack(ctx, accountID, o, problem); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
	}
	return refused
}

// standing are those of refs, state messages that the server found in the snooze
// folder, which this device has read there and which are not flagged \Deleted:
// that one is removed, on a server that cannot expunge one alone. No fetch
// reports one that was flagged before this device saw it.
func (s *Service) standing(ctx context.Context, folderID int64, refs []backend.MessageRef) ([]backend.MessageRef, error) {
	rows, err := s.db.Query(ctx, "SELECT server_ref FROM snooze_locations WHERE folder_id = ? AND deleted = 0", folderID)
	if err != nil {
		return nil, err
	}
	known := map[backend.MessageRef]bool{}
	for _, r := range rows.Values {
		known[backend.MessageRef(store.Str(r[0]))] = true
	}
	return slices.DeleteFunc(refs, func(ref backend.MessageRef) bool { return !known[ref] }), nil
}

// renewSnooze readies o, which the server does not have or no longer, to be
// stored again: under a new token, which the mail it has yet to move waits for.
// The device that removed it may remember the old one as removed, and would
// remove that again. ok is false when the user took o back.
func (s *Service) renewSnooze(ctx context.Context, accountID int64, o ownSnooze) (_ ownSnooze, ok bool, err error) {
	token := mail.SnoozeToken()
	res, err := s.db.Transaction(ctx, append([]sqlite.Statement{
		{SQL: `INSERT INTO snoozes(account_id, token, kind, seq, until, created_at, status, noticed_at)
			SELECT account_id, ?, kind, seq, until, created_at, 'queued', noticed_at FROM snoozes WHERE id = ? AND status != 'dropped'`, Args: []any{token, o.id}},
		{SQL: `INSERT INTO snooze_mail(snooze_id, message_id_hdr) SELECT n.id, k.message_id_hdr FROM snoozes n JOIN snooze_mail k ON k.snooze_id = ?
			WHERE n.account_id = ? AND n.token = ?`, Args: []any{o.id, accountID, token}},
		mailsync.HoldSnooze(o.token),
		mailsync.RenameSnooze(o.token, token),
	}, dropSnooze(o.id)...))
	if err != nil || res[0].Changes == 0 {
		return o, false, err
	}
	o.id, o.token, o.status = res[0].LastInsertID, token, "queued"
	return o, true, nil
}

// storeSnooze APPENDs o. The row says so first, so that after a crash the next
// round looks for the message instead of storing a second one.
func (s *Service) storeSnooze(ctx context.Context, recv backend.Receiver, acc Account, folderID int64, folder backend.FolderRef, o ownSnooze) error {
	st := mail.SnoozeState{Version: 1, Kind: mail.SnoozeWait, Token: o.token, Seq: o.seq, Until: o.until, Created: o.create, IDs: o.mids}
	raw, mid, err := mail.BuildSnooze(acc.Email, st, nil, s.clk().Now())
	if err != nil {
		return err
	}
	r, err := s.db.DurableExecute(ctx, "UPDATE snoozes SET status = 'appending' WHERE id = ? AND status = 'queued'", o.id)
	if err != nil || r.Changes == 0 { // undone meanwhile
		return err
	}
	res, err := recv.Apply(ctx, backend.Append{To: folder, Raw: raw, Flags: backend.Flags{Seen: true}, MessageID: mid})
	if err != nil {
		return err // maybe stored: the next round looks
	}
	ref := res.Ref
	switch res.Outcome {
	case backend.Failed, backend.Unsupported:
		return fmt.Errorf("%w: %s", ErrSnoozeRefused, res.Reason)
	case backend.Unlocated:
		for _, wait := range snoozeFindWaits {
			if wait > 0 && !waitOrWake(ctx, wait, nil) {
				return ctx.Err()
			}
			refs, err := recv.Find(ctx, folder, mid, 0)
			if err != nil {
				return err
			}
			if len(refs) > 0 {
				ref = refs[0]
				break
			}
		}
		if ref == "" {
			return fmt.Errorf("%w: it took the message and does not have it", ErrSnoozeRefused)
		}
	}
	if err := s.proveSnooze(ctx, recv, acc, folder, ref, mid, st); err != nil {
		return err
	}
	return s.snoozeStored(ctx, acc.ID, folderID, o, ref)
}

// proveSnooze reads the account's first state message back. A server may
// change what it is given (Exchange writes a message anew): one that loses
// what the state says, its Message-ID, or what tells it from a stranger's mail
// (mail.ParseSnooze), could not bring mail back, so it is refused, and the
// message removed.
func (s *Service) proveSnooze(ctx context.Context, recv backend.Receiver, acc Account, folder backend.FolderRef, ref backend.MessageRef, mid string, want mail.SnoozeState) error {
	proven, err := s.db.Query(ctx, "SELECT 1 FROM meta WHERE key = ?", snoozeProven(acc.ID))
	if err != nil || len(proven.Values) > 0 {
		return err
	}
	at := backend.Location{Folder: folder, Ref: ref}
	raw, err := fetchAll(ctx, recv, at)
	if err != nil {
		return err
	}
	if p, err := mail.Parse(raw); err == nil {
		got, ok := mail.ParseSnooze(p)
		refs, err := recv.Find(ctx, folder, mid, 0)
		if err != nil {
			return err
		}
		if ok && got.Token == want.Token && got.Until == want.Until && slices.Equal(got.IDs, want.IDs) && slices.Contains(refs, ref) {
			return nil
		}
	}
	// No state by what it says now, but this device's all the same: it holds the
	// random token that was made for it a moment ago and sent nowhere else.
	ours := func(raw []byte) bool { return bytes.Contains(raw, []byte(want.Token)) }
	if _, err := s.removeSnooze(ctx, recv, acc, at, ours); err != nil {
		return err
	}
	return fmt.Errorf("%w: it changes the message that says when", ErrSnoozeRefused)
}

// snoozeStored notes that the server has o at ref, and lets its mail move.
func (s *Service) snoozeStored(ctx context.Context, accountID, folderID int64, o ownSnooze, ref backend.MessageRef) error {
	_, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "INSERT INTO snooze_locations(folder_id, server_ref, snooze_id) VALUES (?, ?, ?) ON CONFLICT(folder_id, server_ref) DO NOTHING", Args: []any{folderID, string(ref), o.id}},
		{SQL: "UPDATE snoozes SET status = '' WHERE id = ? AND status IN ('queued', 'appending')", Args: []any{o.id}},
		mailsync.ReleaseSnooze(o.token),
		{SQL: "INSERT OR IGNORE INTO meta(key, value) VALUES (?, '1')", Args: []any{snoozeProven(accountID)}},
	})
	return err
}

// giveBack undoes o, which the server does not have: the mail it was to put
// away is in the inbox, where the server has it all along, and mail that
// waited already keeps its time. problem goes with the event.
func (s *Service) giveBack(ctx context.Context, accountID int64, o ownSnooze, problem string) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	names := make([]any, 0, len(o.mids)+2)
	names = append(names, accountID)
	for _, m := range o.mids {
		names = append(names, m)
	}
	ms, err := s.snoozeMails(ctx, awayRoles, "m.account_id = ? AND m.message_id IN ("+placeholders(len(o.mids))+`)
		AND EXISTS (SELECT 1 FROM ops o WHERE o.message_id = m.id AND o.kind = 'move' AND o.state = 'pending' AND o.src_folder_id != o.dst_folder_id
			AND json_extract(o.payload, '$.snooze') = ?)`, append(names, o.token)...)
	if err != nil {
		return err
	}
	c := s.newSnoozeChange()
	if err := c.bring(ctx, ms, false, mailsync.BackRefused); err != nil {
		return err
	}
	// Also the moves of mail that shows elsewhere by now.
	cancel, err := mailsync.CancelSnooze(ctx, s.db, o.token)
	if err != nil {
		return err
	}
	if _, err := s.db.Transaction(ctx, append(append(c.stmts, cancel...), sqlite.Statement{SQL: "DELETE FROM snoozes WHERE id = ?", Args: []any{o.id}})); err != nil {
		return err
	}
	s.announceSnoozed(accountID, ms, "", problem)
	s.armSnoozes(ctx)
	return nil
}

// keepSnoozes is a sync round's last step for mail put away, after a fetch
// that covered the snooze folder: it notes the mail no state names, and
// removes the states of no more use, here and on the server.
func (s *Service) keepSnoozes(ctx context.Context, recv backend.Receiver, accountID int64) error {
	s.snoozeMu.Lock()
	defer s.snoozeMu.Unlock()
	folderID, folder, err := s.snoozeFolder(ctx, accountID)
	if err != nil {
		return err
	}
	any, err := s.db.Query(ctx, "SELECT 1 FROM snoozes WHERE account_id = ? LIMIT 1", accountID)
	if err != nil || folder == "" && len(any.Values) == 0 {
		return err
	}
	if err := s.noteStrays(ctx, accountID); err != nil {
		return err
	}
	if folder != "" {
		if err := s.dropUseless(ctx, recv, accountID, folder); err != nil {
			return err
		}
	}
	if err := s.removeDropped(ctx, recv, accountID, folderID, folder); err != nil {
		return err
	}
	// States the server no longer has, of this device or another; one whose
	// mail this device has yet to move is stored again (pushSnoozes).
	unsent, err := mailsync.UnsentSnoozes(ctx, s.db, accountID)
	if err != nil {
		return err
	}
	keep, err := json.Marshal(slices.Collect(maps.Keys(unsent)))
	if err != nil {
		return err
	}
	_, err = s.db.Execute(ctx, `DELETE FROM snoozes WHERE account_id = ? AND status = '' AND NOT EXISTS (SELECT 1 FROM snooze_locations l WHERE l.snooze_id = snoozes.id)
		AND token NOT IN (SELECT value FROM json_each(?))`, accountID, string(keep))
	s.armSnoozes(ctx)
	return err
}

// noteStrays keeps snooze_strays: the mail in a snooze folder that no state names.
func (s *Service) noteStrays(ctx context.Context, accountID int64) error {
	ms, err := s.snoozeMails(ctx, awayRoles, "m.account_id = ?", accountID)
	if err != nil {
		return err
	}
	_, holds, err := s.snoozeRows(ctx, accountID)
	if err != nil {
		return err
	}
	var stray []int64
	for _, m := range ms {
		if holds[m.key()] == nil {
			stray = append(stray, m.id)
		}
	}
	list := intList(stray)
	_, err = s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: `DELETE FROM snooze_strays WHERE message_id IN (SELECT id FROM messages WHERE account_id = ?) AND message_id NOT IN (SELECT value FROM json_each(?))`, Args: []any{accountID, list}},
		{SQL: "INSERT OR IGNORE INTO snooze_strays(message_id, since) SELECT value, ? FROM json_each(?)", Args: []any{s.clk().Now().Unix(), list}},
	})
	return err
}

// dropUseless marks the states of no more use as dropped: every message they
// name has a newer one on the server; or they wait for mail that is no longer
// in the folder, which another app moved or deleted; or their mail came back
// and has left the inbox since, or a long time ago. The server is asked before
// the last two, since a device may hold only part of the mail.
func (s *Service) dropUseless(ctx context.Context, recv backend.Receiver, accountID int64, folder backend.FolderRef) error {
	all, holds, err := s.snoozeRows(ctx, accountID)
	if err != nil {
		return err
	}
	unsent, err := mailsync.UnsentSnoozes(ctx, s.db, accountID)
	if err != nil {
		return err
	}
	away, err := s.snoozeMails(ctx, awayOrInRoles, "m.account_id = ? AND m.message_id IN (SELECT k.message_id_hdr FROM snooze_mail k)", accountID)
	if err != nil {
		return err
	}
	in := map[string]bool{} // the names of mail in the snooze folder or the inbox
	waiting := map[string]bool{}
	for _, m := range away {
		in[m.mid] = true
		waiting[m.mid] = waiting[m.mid] || m.away
	}
	var inbox backend.FolderRef
	rows, err := s.db.Query(ctx, "SELECT server_ref FROM folders WHERE account_id = ? AND role = 'inbox' AND server_ref IS NOT NULL ORDER BY id LIMIT 1", accountID)
	if err != nil {
		return err
	}
	if len(rows.Values) > 0 {
		inbox = backend.FolderRef(store.Str(rows.Values[0][0]))
	}
	// onServer reports whether one of the messages r still speaks for is in a folder.
	onServer := func(r *snoozeRow, folders ...backend.FolderRef) (bool, error) {
		for _, mid := range r.mids {
			if holds[snoozeKey{accountID, mid}] != r {
				continue
			}
			for _, f := range folders {
				if f == "" {
					continue
				}
				refs, err := recv.Find(ctx, f, mid, 0)
				if err != nil || len(refs) > 0 {
					return len(refs) > 0, err
				}
			}
		}
		return false, nil
	}
	now := s.clk().Now().Unix()
	secs := func(d time.Duration) int64 { return int64(d / time.Second) }
	// A claim holds for minutes: one a day old was left by a device that stopped.
	if _, err := s.db.Execute(ctx, "UPDATE snoozes SET status = 'dropped' WHERE account_id = ? AND kind = ? AND status = '' AND until < ?",
		accountID, mail.SnoozeClaim, now-secs(24*time.Hour)); err != nil {
		return err
	}
	for _, r := range all {
		if r.status != "" || unsent[r.token] {
			continue
		}
		var here, away, current bool
		for _, mid := range r.mids {
			switch h := holds[snoozeKey{accountID, mid}]; {
			case h == r:
				current = true
				here, away = here || in[mid], away || waiting[mid]
			case h.status != "":
				current = true // the newer one is not on the server yet
				here, away = true, true
			}
		}
		useless := !current
		switch {
		case useless, away:
		case r.until > now:
			// Not within the hour before: a device whose clock is ahead may
			// have brought the mail back already.
			if now-r.noticed >= secs(snoozeLost) && r.until-now >= secs(snoozeLost) {
				there, err := onServer(r, folder)
				if err != nil {
					return err
				}
				useless = !there
			}
		case now-r.until >= secs(snoozeKept):
			useless = true
		case !here && now-max(r.until, r.checked) >= secs(24*time.Hour):
			there, err := onServer(r, inbox, folder)
			if err != nil {
				return err
			}
			useless = !there
			if _, err := s.db.Execute(ctx, "UPDATE snoozes SET checked_at = ? WHERE id = ?", now, r.id); err != nil {
				return err
			}
		}
		if useless {
			if _, err := s.db.Transaction(ctx, dropSnooze(r.id)); err != nil {
				return err
			}
		}
	}
	return nil
}

// removeDropped removes the dropped states from the server, then here: from the
// snooze folder, and from Gmail's Trash where a removal was cut off.
func (s *Service) removeDropped(ctx context.Context, recv backend.Receiver, accountID, folderID int64, folder backend.FolderRef) error {
	rows, err := s.db.Query(ctx, "SELECT id, token, kind FROM snoozes WHERE account_id = ? AND status = 'dropped' ORDER BY id", accountID)
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return err
	}
	var trash int64
	if allMail(backend.Description{Features: acc.Features}) {
		if trash, _, err = mailsync.RoleFolder(ctx, s.db, accountID, "trash"); err != nil {
			return err
		}
	}
	for _, r := range rows.Values {
		token := store.Str(r[1])
		known, err := s.db.Query(ctx, `SELECT f.server_ref, l.server_ref FROM snooze_locations l JOIN folders f ON f.id = l.folder_id
			WHERE l.snooze_id = ? AND l.folder_id IN (?, ?) AND l.deleted = 0 AND f.server_ref IS NOT NULL`, r[0], folderID, trash)
		if err != nil {
			return err
		}
		var at []backend.Location
		for _, v := range known.Values {
			at = append(at, backend.Location{Folder: backend.FolderRef(store.Str(v[0])), Ref: backend.MessageRef(store.Str(v[1]))})
		}
		// Looked for each time: an APPEND cut off left no location. One known
		// already removed by another device is no matter. A claim is not
		// looked for: a device's new one has the same Message-ID.
		if folder != "" && store.Str(r[2]) == mail.SnoozeWait {
			refs, err := recv.Find(ctx, folder, mail.SnoozeMessageID(acc.Email, token), 0)
			if err != nil {
				return err
			}
			for _, ref := range refs {
				if l := (backend.Location{Folder: folder, Ref: ref}); !slices.Contains(at, l) {
					at = append(at, l)
				}
			}
		}
		for _, l := range at {
			state, err := s.removeSnooze(ctx, recv, acc, l, isSnooze(token))
			if err != nil {
				return err
			}
			if !state { // a mail, whatever this device took it for: it shows from the next sync on
				const in = "(SELECT id FROM folders WHERE account_id = ? AND server_ref = ?)"
				if _, err := s.db.Transaction(ctx, []sqlite.Statement{
					{SQL: "DELETE FROM snooze_locations WHERE folder_id = " + in + " AND server_ref = ?", Args: []any{accountID, string(l.Folder), string(l.Ref)}},
					{SQL: "UPDATE folders SET snapshot_needed = 1 WHERE id = " + in, Args: []any{accountID, string(l.Folder)}},
				}); err != nil {
					return err
				}
			}
		}
		// The row stays while a folder shows the message (Gmail's All Mail, or
		// here flagged \Deleted for lack of UIDPLUS), or the next fetch would
		// take it for a state that counts.
		gone := sqlite.Statement{SQL: "DELETE FROM snooze_locations WHERE snooze_id = ? AND folder_id IN (?, ?)", Args: []any{r[0], folderID, trash}}
		if acc.Unsupported(backend.FeaturePurge) != "" {
			gone.SQL = "UPDATE snooze_locations SET deleted = 1 WHERE snooze_id = ? AND folder_id IN (?, ?)"
		}
		if _, err := s.db.Transaction(ctx, []sqlite.Statement{
			gone,
			{SQL: "DELETE FROM snoozes WHERE id = ? AND NOT EXISTS (SELECT 1 FROM snooze_locations l WHERE l.snooze_id = snoozes.id)", Args: []any{r[0]}},
		}); err != nil {
			return err
		}
	}
	return nil
}

// isSnooze is the test a message passes that may be removed: it is the state
// message of token, by mail.ParseSnooze. A mail that only looks like one
// fails it, and so does one that carries anything a person wrote.
func isSnooze(token string) func(raw []byte) bool {
	return func(raw []byte) bool {
		p, err := mail.Parse(raw)
		if err != nil {
			return false
		}
		st, ok := mail.ParseSnooze(p)
		return ok && st.Token == token
	}
}

// removeSnooze removes the message at at for good, if the server's copy of it,
// read again right before, passes test; removed is false when it does not,
// and nothing was done. This is the only way in which anything of snooze
// deletes a message. In a label Gmail's expunge only takes the label off, so
// there it goes through the Trash, where it is tested again. A server without
// UIDPLUS gets it flagged \Deleted, which every device takes for removed: a
// plain EXPUNGE could remove other mail.
func (s *Service) removeSnooze(ctx context.Context, recv backend.Receiver, acc Account, at backend.Location, test func(raw []byte) bool) (removed bool, err error) {
	passes := func(at backend.Location) (here, ok bool, err error) {
		raw, err := fetchAll(ctx, recv, at)
		switch {
		case errors.Is(err, backend.ErrNotFound):
			return false, false, nil
		case errors.Is(err, ErrTooLarge):
			return true, false, nil
		case err != nil:
			return false, false, err
		}
		if !test(raw) {
			slog.Warn("a message of the snooze folder is no state of ours, and stays", "account", acc.ID)
			return true, false, nil
		}
		return true, true, nil
	}
	if here, ok, err := passes(at); err != nil || !here || !ok {
		return !here, err
	}
	if allMail(backend.Description{Features: acc.Features}) {
		trash, _, err := mailsync.RoleFolder(ctx, s.db, acc.ID, "trash")
		if err != nil {
			return false, err
		}
		rows, err := s.db.Query(ctx, "SELECT server_ref FROM folders WHERE id = ? AND server_ref IS NOT NULL", trash)
		if err != nil {
			return false, err
		}
		if len(rows.Values) > 0 {
			to := backend.FolderRef(store.Str(rows.Values[0][0]))
			res, err := recv.Apply(ctx, backend.Move{At: at, To: to})
			switch {
			case errors.Is(err, backend.ErrNotFound) || err == nil && res.Outcome == backend.Unlocated:
				return true, nil // Gmail empties its Trash itself
			case err != nil:
				return false, err
			case res.Outcome == backend.Done && res.Ref != "":
				at = backend.Location{Folder: to, Ref: res.Ref}
			default:
				slog.Warn("a state of mail put away was not removed", "account", acc.ID, "reason", res.Reason)
				return true, nil
			}
			if _, ok, err := passes(at); err != nil || !ok {
				return true, err
			}
		}
	}
	return true, s.removeCopy(ctx, recv, acc, at)
}
