package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// The server's side of mail put away (ADR 0076). A sync round brings back
// what is due (returnSnoozes), then stores this device's states before any
// mail they name moves (pushSnoozes), and after the fetch removes the states
// that are of no more use (keepSnoozes). Every step can be cut off and done
// again, by this device or another.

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

// returnSnoozes brings back, here and by queued moves, the mail of accountID
// (0: every account) whose time has come, and what no state has named for
// snoozeStray: when in doubt, the mail is in the inbox. It needs no
// connection, so an interface shows it on time offline too.
func (s *Service) returnSnoozes(ctx context.Context, accountID int64) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	ms, err := s.snoozeMails(ctx, awayRoles, "(?1 = 0 OR m.account_id = ?1) AND NOT "+mailsync.BackFailed, accountID)
	if err != nil || len(ms) == 0 {
		return err
	}
	_, holds, err := s.snoozeRows(ctx, accountID)
	if err != nil {
		return err
	}
	strays, err := s.snoozeStrays(ctx)
	if err != nil {
		return err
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
	if len(due) == 0 {
		return nil
	}
	c := s.newSnoozeChange()
	c.kind = events.SnoozeReturned
	if err := c.bring(ctx, due, true); err != nil {
		return err
	}
	return c.commit(ctx)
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
// to move is stored again. A refusal undoes that one, whose mail has not moved
// on the server, and is returned as ErrSnoozeRefused once the others went.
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
	var refused error
	for _, o := range own {
		mid := mail.SnoozeMessageID(acc.Email, o.token)
		if o.status != "queued" {
			refs, err := recv.Find(ctx, folder, mid, 0)
			if err != nil {
				return err
			}
			if len(refs) > 0 {
				if err := s.snoozeStored(ctx, accountID, folderID, o, refs[0]); err != nil {
					return err
				}
				continue
			}
			if _, err := s.db.Transaction(ctx, []sqlite.Statement{mailsync.HoldSnooze(o.token),
				{SQL: "UPDATE snoozes SET status = 'queued' WHERE id = ? AND status != 'dropped'", Args: []any{o.id}}}); err != nil {
				return err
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
// what the state says, or its Message-ID, could not bring mail back, so it is
// refused, and the message removed.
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
	if err := s.removeSnooze(ctx, recv, acc, at); err != nil {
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
		AND EXISTS (SELECT 1 FROM ops o WHERE o.message_id = m.id AND o.kind = 'move' AND o.state = 'pending' AND json_extract(o.payload, '$.snooze') = ?)`, append(names, o.token)...)
	if err != nil {
		return err
	}
	c := s.newSnoozeChange()
	if err := c.bring(ctx, ms, false); err != nil {
		return err
	}
	if _, err := s.db.Transaction(ctx, append(c.stmts, sqlite.Statement{SQL: "DELETE FROM snoozes WHERE id = ?", Args: []any{o.id}})); err != nil {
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

// removeDropped removes the dropped states from the server, then here.
func (s *Service) removeDropped(ctx context.Context, recv backend.Receiver, accountID, folderID int64, folder backend.FolderRef) error {
	rows, err := s.db.Query(ctx, `SELECT s.id, s.token, (SELECT group_concat(l.server_ref, char(10)) FROM snooze_locations l WHERE l.snooze_id = s.id AND l.folder_id = ?)
		FROM snoozes s WHERE s.account_id = ? AND s.status = 'dropped' ORDER BY s.id`, folderID, accountID)
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return err
	}
	for _, r := range rows.Values {
		if folder != "" {
			// Looked for each time: an APPEND cut off left no location. One
			// known already removed by another device is no matter.
			refs, err := recv.Find(ctx, folder, mail.SnoozeMessageID(acc.Email, store.Str(r[1])), 0)
			if err != nil {
				return err
			}
			for known := range strings.SplitSeq(store.Str(r[2]), "\n") {
				if ref := backend.MessageRef(known); known != "" && !slices.Contains(refs, ref) {
					refs = append(refs, ref)
				}
			}
			for _, ref := range refs {
				if err := s.removeSnooze(ctx, recv, acc, backend.Location{Folder: folder, Ref: ref}); err != nil {
					return err
				}
			}
		}
		// The row stays while a folder shows the message (Gmail's All Mail, or
		// here flagged \Deleted for lack of UIDPLUS), or the next fetch would
		// take it for a state that counts.
		gone := sqlite.Statement{SQL: "DELETE FROM snooze_locations WHERE snooze_id = ? AND folder_id = ?", Args: []any{r[0], folderID}}
		if acc.Unsupported(backend.FeaturePurge) != "" {
			gone.SQL = "UPDATE snooze_locations SET deleted = 1 WHERE snooze_id = ? AND folder_id = ?"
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

// removeSnooze removes the state message at at for good. In a label Gmail's
// expunge only takes the label off, so there it goes through the Trash. A
// server without UIDPLUS gets it flagged \Deleted, which every device takes
// for removed: a plain EXPUNGE could remove other mail.
func (s *Service) removeSnooze(ctx context.Context, recv backend.Receiver, acc Account, at backend.Location) error {
	if allMail(backend.Description{Features: acc.Features}) {
		trash, _, err := mailsync.RoleFolder(ctx, s.db, acc.ID, "trash")
		if err != nil {
			return err
		}
		rows, err := s.db.Query(ctx, "SELECT server_ref FROM folders WHERE id = ? AND server_ref IS NOT NULL", trash)
		if err != nil {
			return err
		}
		if len(rows.Values) > 0 {
			to := backend.FolderRef(store.Str(rows.Values[0][0]))
			res, err := recv.Apply(ctx, backend.Move{At: at, To: to})
			switch {
			case errors.Is(err, backend.ErrNotFound) || err == nil && res.Outcome == backend.Unlocated:
				return nil // Gmail empties its Trash itself
			case err != nil:
				return err
			case res.Outcome == backend.Done && res.Ref != "":
				at = backend.Location{Folder: to, Ref: res.Ref}
			default:
				slog.Warn("a state of mail put away was not removed", "account", acc.ID, "reason", res.Reason)
				return nil
			}
		}
	}
	return s.removeCopy(ctx, recv, acc, at)
}
