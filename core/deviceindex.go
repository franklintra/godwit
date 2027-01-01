package core

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// The mail that the device's own search shows: Spotlight on an iPhone or an
// iPad (fork only, docs/ios.md). The system keeps a copy of what it is given,
// so the engine writes down what that is (the table device_index) and compares
// it with the mail it holds. What a crash, a missed event or a removed account
// left behind is found by the next comparison, and a pass that was cut short
// goes on where it was.

// IndexedMail is a mail as the device's search shows it. Stamp says which
// version of it this is, for DeviceIndexed.
type IndexedMail struct {
	ID, ThreadID, AccountID          int64
	Subject, From, FromName, Snippet string
	Date                             time.Time
	Stamp                            int64
}

// DeviceIndexStep is the next of what the device's search must change.
type DeviceIndexStep struct {
	Add []IndexedMail
	// Remove are messages that were given and must go: deleted, in the trash or
	// the junk, or found to be a sign-in code since.
	Remove []int64
	// Next is where the following step starts, 0 at the end.
	Next int64
	// More: the same step has more to remove. Ask again from the same place.
	More bool
}

// IndexedRef names a version of a mail that the device's search now has: the
// IndexedMail's own fields, as the mail can be gone by then.
type IndexedRef struct{ ID, ThreadID, Stamp int64 }

// indexRemovals is the most a step removes.
const indexRemovals = 1000

// indexBodies is how many bodies a step holds at once, to look for a code.
const indexBodies = 20

// indexStamp changes with what an IndexedMail shows of message m, and with the
// Codes label. A subject edited to another of the same length is not worth
// reading every text for.
const indexStamp = `(COALESCE(m.date, 0) * 65536 + (COALESCE(octet_length(m.subject), 0) * 31 + COALESCE(octet_length(m.from_addr), 0) * 7 +
	COALESCE(octet_length(m.snippet), 0) + iif(` + codeMailCond + `, 32768, 0)) % 65536)`

// indexable: message m may show in the device's search. Never what is in the
// trash or the junk, in any of its folders, nor a draft.
var indexable = notPurgedCond + " AND " + notBinnedCond + " AND NOT " + msgInJunk + ` AND EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id
	WHERE l.message_id = m.id AND l.shown AND f.role NOT IN ('trash', 'junk', 'drafts'))`

// NextDeviceIndex compares the mail held here with what the device's search was
// given, and returns the next step of the difference, the newest mail first.
// threadIDs limits it to these conversations (Delta.Threads), empty for all
// mail; before is 0, then the last step's Next. The caller changes the system's
// index, then says so with DeviceIndexed: a step that it did not say comes again.
//
// Mail that holds a sign-in code is never in a step's Add.
func (s *Service) NextDeviceIndex(ctx context.Context, threadIDs []int64, before int64, limit int) (DeviceIndexStep, error) {
	ctx = store.WithLane(ctx, store.Background, "NextDeviceIndex") // nobody waits for it
	limit = clampLimit(limit)
	var step DeviceIndexStep
	inThreads, threads := func(string) string { return "1" }, []any(nil)
	if len(threadIDs) > 0 {
		inThreads = func(col string) string { return col + " IN (SELECT value FROM json_each(?))" }
		threads = []any{intList(threadIDs)}
	}
	if before == 0 {
		gone := inThreads("d.thread_id") + " AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = d.message_id AND " + indexable + ")"
		// What was only kept out of the index leaves no trace there.
		if _, err := s.db.Execute(ctx, "DELETE FROM device_index AS d WHERE d.given = 0 AND "+gone, threads...); err != nil {
			return step, err
		}
		rows, err := s.db.Query(ctx, "SELECT d.message_id FROM device_index d WHERE "+gone+" ORDER BY d.message_id LIMIT ?", append(threads, indexRemovals)...)
		if err != nil {
			return step, err
		}
		for _, r := range rows.Values {
			step.Remove = append(step.Remove, store.Int(r[0]))
		}
		if len(step.Remove) == indexRemovals {
			step.More = true
			return step, nil
		}
	}
	cond, args := "", []any(nil)
	if before != 0 {
		cond, args = "m.id < ? AND ", []any{before}
	}
	rows, err := s.db.Query(ctx, "SELECT "+msgCols+", m.account_id, "+indexStamp+", COALESCE(d.given, 0), "+codeMailCond+
		" FROM messages m LEFT JOIN device_index d ON d.message_id = m.id WHERE "+cond+inThreads("m.thread_id")+
		" AND (d.stamp IS NOT "+indexStamp+" OR d.thread_id IS NOT m.thread_id) AND "+indexable+" ORDER BY m.id DESC LIMIT ?", append(append(args, threads...), limit)...)
	if err != nil {
		return step, err
	}
	if len(rows.Values) == limit {
		step.Next = store.Int(rows.Values[limit-1][0])
	}
	codes, err := s.codeMail(ctx, rows.Values)
	if err != nil {
		return step, err
	}
	var items []MessageSummary
	var found []IndexedMail
	var kept []IndexedRef
	for _, r := range rows.Values {
		m, stamp, given := scanSummary(r), store.Int(r[msgColCount+1]), store.Int(r[msgColCount+2]) != 0
		if codes[m.ID] || store.Int(r[msgColCount+3]) != 0 {
			if given { // it goes first; the next pass then writes down why
				step.Remove = append(step.Remove, m.ID)
			} else {
				kept = append(kept, IndexedRef{m.ID, m.ThreadID, stamp})
			}
			continue
		}
		items = append(items, m)
		found = append(found, IndexedMail{ID: m.ID, ThreadID: m.ThreadID, AccountID: store.Int(r[msgColCount]), Subject: m.Subject,
			From: m.From, Snippet: m.Snippet, Date: m.Date, Stamp: stamp})
	}
	if err := s.fillFromNames(ctx, items); err != nil {
		return step, err
	}
	for i := range found {
		found[i].From, found[i].FromName = items[i].From, items[i].FromName
	}
	step.Add = found
	return step, s.noteIndexed(ctx, kept, false)
}

// codeMail are the messages of rows (msgCols) that hold a sign-in code. Only the
// mail whose subject or snippet speaks of one has its whole text read, as the
// codes menu reads it (RecentSignInCodes): reading that of every mail would keep
// a phone busy for many minutes, and the rest shows no code.
func (s *Service) codeMail(ctx context.Context, rows [][]any) (map[int64]bool, error) {
	out := map[int64]bool{}
	var ids []int64
	for _, r := range rows {
		id, subject, snippet := store.Int(r[0]), store.Str(r[3]), mail.Snippet(store.Str(r[5]))
		if !mail.MaySpeakOfCode(subject, snippet) {
			continue
		}
		if code := mail.SignInCode(subject, snippet, ""); code != "" && !mail.MeetingPasscode(snippet, "", code) {
			out[id] = true // also where its body is not here yet
		} else {
			ids = append(ids, id)
		}
	}
	for ids := range slices.Chunk(ids, indexBodies) {
		bodies, err := s.db.Query(ctx, "SELECT m.id, m.subject, "+bodyText("m")+", "+bodyHTML("m")+" FROM messages m WHERE m.id IN (SELECT value FROM json_each(?))", intList(ids))
		if err != nil {
			return nil, err
		}
		for _, r := range bodies.Values {
			text, html := store.BodyString(r[2]), store.BodyString(r[3])
			if code := mail.SignInCode(store.Str(r[1]), text, html); code != "" && !mail.MeetingPasscode(text, html, code) {
				out[store.Int(r[0])] = true
			}
		}
	}
	return out, nil
}

// DeviceIndexed writes down that the device's search has the mail of added, in
// those versions, and no longer has removed.
func (s *Service) DeviceIndexed(ctx context.Context, added []IndexedRef, removed []int64) error {
	ctx = store.WithLane(ctx, store.Background, "DeviceIndexed")
	if len(removed) > 0 {
		if _, err := s.db.Execute(ctx, "DELETE FROM device_index WHERE message_id IN (SELECT value FROM json_each(?))", intList(removed)); err != nil {
			return err
		}
	}
	return s.noteIndexed(ctx, added, true)
}

// noteIndexed writes down these versions: given to the device's search, or
// kept out of it.
func (s *Service) noteIndexed(ctx context.Context, refs []IndexedRef, given bool) error {
	if len(refs) == 0 {
		return nil
	}
	b, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	// Also of a mail deleted since: the step after that change then finds it to remove.
	_, err = s.db.Execute(ctx, `INSERT INTO device_index(message_id, thread_id, stamp, given)
		SELECT r.value ->> 'ID', r.value ->> 'ThreadID', r.value ->> 'Stamp', ? FROM json_each(?) r WHERE true
		ON CONFLICT(message_id) DO UPDATE SET thread_id = excluded.thread_id, stamp = excluded.stamp, given = excluded.given`, given, string(b))
	return err
}

// ResetDeviceIndex forgets what the device's search has: the user turned it
// off, or the system lost or emptied its index.
func (s *Service) ResetDeviceIndex(ctx context.Context) error {
	_, err := s.db.Execute(ctx, "DELETE FROM device_index")
	return err
}
