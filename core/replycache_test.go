package core

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// replyCacheSteps changes a replyMailbox as Godwit's writes do, each step
// announcing what it changed as its production write would, and checks after
// each one that the cached 回复状态, a conversation's own, and the views
// equal a full recompute from the mail.
type replyCacheSteps struct {
	t   *testing.T
	mb  *replyMailbox
	r   *rand.Rand
	seq int
}

func (st *replyCacheSteps) q(sql string, args ...any) int64 {
	st.t.Helper()
	res, err := st.mb.s.db.Execute(bg, sql, args...)
	require.NoError(st.t, err, sql)
	return res.LastInsertID
}

func (st *replyCacheSteps) rows(sql string, args ...any) [][]any {
	st.t.Helper()
	res, err := st.mb.s.db.Query(bg, sql, args...)
	require.NoError(st.t, err, sql)
	return res.Values
}

// one is a random row of sql, nil when it has none.
func (st *replyCacheSteps) one(sql string, args ...any) []any {
	st.t.Helper()
	rows := st.rows(sql, args...)
	if len(rows) == 0 {
		return nil
	}
	return rows[st.r.IntN(len(rows))]
}

func (st *replyCacheSteps) publish(typ string, threads ...int64) {
	st.mb.s.bus.Publish(events.Event{Type: typ, ThreadIDs: slices.Compact(slices.Sorted(slices.Values(threads)))})
}

// touch sets a conversation's last_date as mailsync keeps it: its newest mail.
func (st *replyCacheSteps) touch(tid int64) {
	st.q("UPDATE threads SET last_date = COALESCE((SELECT max(date) FROM messages WHERE thread_id = ?), 0) WHERE id = ?", tid, tid)
}

var cacheSenders = []string{"Bob <bob@a.example>", "carol@b.example", "news@news.example", "noreply@shop.example", "info@corp.example",
	"zed@new.example", "me@one.example", "alias@one.example", "me.three@gmail.com"}

// step makes one random change and returns its name.
func (st *replyCacheSteps) step() string {
	r, now := st.r, st.mb.s.clk().Now().Unix()
	st.seq++
	switch k := r.IntN(15); k {
	case 0, 1: // receive into an existing or a new conversation
		tid := st.mb.threads[r.IntN(len(st.mb.threads))]
		if r.IntN(4) == 0 {
			acc := 1 + r.IntN(3)
			tid = st.q("INSERT INTO threads(account_id, subject, last_date) VALUES (?, 'new', 0)", acc)
			st.mb.threads = append(st.mb.threads, tid)
		}
		acc := store.Int(st.rows("SELECT account_id FROM threads WHERE id = ?", tid)[0][0])
		from := cacheSenders[r.IntN(len(cacheSenders))]
		to := []string{`["me@one.example"]`, `["me@two.example"]`, `["methree@gmail.com"]`, `["zed@new.example"]`, `[]`}[r.IntN(5)]
		body := []string{"hello", "click to unsubscribe", ""}[r.IntN(3)]
		date := now - r.Int64N(35*86400)
		id := st.q(`INSERT INTO messages(account_id, thread_id, message_id, from_addr, to_addrs, cc_addrs, reply_to, subject, date, flags, snippet, body_text,
			list_id) VALUES (?, ?, ?, ?, ?, '[]', '', 'subject', ?, ?, 'snippet', ?, ?)`, acc, tid, fmt.Sprintf("<step-%d@x>", st.seq), from, to, date,
			[]string{"", `\Seen`, `\Answered`}[r.IntN(3)], body, []string{"", "", "<l.example>"}[r.IntN(3)])
		if f := st.one("SELECT id FROM folders WHERE account_id = ?", acc); f != nil {
			st.q("INSERT INTO message_locations(message_id, folder_id, shown, entered_at, date) VALUES (?, ?, 1, 0, ?)", id, f[0], date)
		}
		st.mb.msgs[tid] = append(st.mb.msgs[tid], id)
		st.touch(tid)
		st.publish(events.MessageReceived, tid)
		return "receive"
	case 2: // flag
		m := st.one("SELECT id, thread_id FROM messages")
		st.q("UPDATE messages SET flags = ? WHERE id = ?", []string{"", `\Seen`, `\Answered \Seen`, `\Flagged`}[r.IntN(4)], m[0])
		st.publish(events.MessagesChanged, store.Int(m[1]))
		return "flag"
	case 3: // move a copy to another folder of its account: archive, trash, junk, inbox, sent
		l := st.one(`SELECT l.message_id, l.folder_id, m.thread_id, m.account_id FROM message_locations l JOIN messages m ON m.id = l.message_id`)
		f := st.one("SELECT id FROM folders WHERE account_id = ? AND id != ?", l[3], l[1])
		if f == nil {
			return "move (none)"
		}
		st.q("DELETE FROM message_locations WHERE message_id = ? AND folder_id = ?", l[0], l[1])
		st.q("INSERT OR IGNORE INTO message_locations(message_id, folder_id, shown, entered_at, date) VALUES (?, ?, 1, 0, 0)", l[0], f[0])
		st.publish(events.MessagesChanged, store.Int(l[2]))
		return "move"
	case 4: // archive: the mark, and the copy leaves the inbox
		tid := st.mb.threads[r.IntN(len(st.mb.threads))]
		newest := st.rows("SELECT COALESCE(message_id, ''), COALESCE(date, 0) FROM messages WHERE thread_id = ? ORDER BY date DESC, id DESC LIMIT 1", tid)
		if len(newest) == 0 {
			return "archive (empty)"
		}
		st.q(`INSERT INTO archive_marks(thread_id, message_id_hdr, date, archived_at, archived_version) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT(thread_id) DO UPDATE SET message_id_hdr = excluded.message_id_hdr, date = excluded.date`, tid, newest[0][0], newest[0][1], now)
		st.publish(events.MessagesChanged, tid)
		return "archive"
	case 5: // delete a message
		m := st.one("SELECT id, thread_id FROM messages")
		st.q("DELETE FROM message_locations WHERE message_id = ?", m[0])
		st.q("DELETE FROM messages WHERE id = ?", m[0])
		st.touch(store.Int(m[1]))
		st.publish(events.MessagesChanged, store.Int(m[1]))
		return "delete"
	case 6: // purge waits, or its undo
		m := st.one("SELECT id, thread_id, account_id FROM messages")
		if len(st.rows("SELECT 1 FROM ops WHERE message_id = ? AND kind = 'purge'", m[0])) > 0 {
			st.q("DELETE FROM ops WHERE message_id = ? AND kind = 'purge'", m[0])
		} else {
			st.q("INSERT INTO ops(account_id, message_id, kind, state, created_at) VALUES (?, ?, 'purge', 'pending', 0)", m[2], m[0])
		}
		st.publish(events.MessagesChanged, store.Int(m[1]))
		return "purge"
	case 7: // a reply queued, sent or failed: read on each call, no mail event
		tid := st.mb.threads[r.IntN(len(st.mb.threads))]
		ob := st.q("INSERT INTO outbox(account_id, state, created_at) VALUES (1, ?, 0)", []string{"queued", "sent", "failed"}[r.IntN(3)])
		st.q("INSERT INTO reply_records(thread_id, outbox_id, at) VALUES (?, ?, ?)", tid, ob, now-r.Int64N(3*86400))
		st.mb.s.bus.Publish(events.Event{Type: events.OutboxChanged})
		return "reply"
	case 8: // a queued reply fails
		if o := st.one("SELECT id FROM outbox WHERE state != 'failed'"); o != nil {
			st.q("UPDATE outbox SET state = 'failed' WHERE id = ?", o[0])
			st.mb.s.bus.Publish(events.Event{Type: events.OutboxChanged})
		}
		return "reply failed"
	case 9: // thread merge as mailsync does it: a's mail and state move into b, a is deleted
		a := st.one("SELECT id, account_id FROM threads")
		b := st.one("SELECT id FROM threads WHERE account_id = ? AND id != ?", a[1], a[0])
		if b == nil {
			return "merge (none)"
		}
		ta, tb := store.Int(a[0]), store.Int(b[0])
		st.q("UPDATE messages SET thread_id = ? WHERE thread_id = ?", tb, ta)
		st.q("UPDATE thread_refs SET thread_id = ? WHERE thread_id = ?", tb, ta)
		st.q("UPDATE reply_records SET thread_id = ? WHERE thread_id = ?", tb, ta)
		// The mark on the newest mail stays (mergeViewState).
		st.q(`DELETE FROM archive_marks WHERE thread_id IN (?, ?) AND thread_id != (SELECT thread_id FROM archive_marks
			WHERE thread_id IN (?, ?) ORDER BY date DESC, thread_id LIMIT 1)`, ta, tb, ta, tb)
		st.q("UPDATE archive_marks SET thread_id = ? WHERE thread_id = ?", tb, ta)
		st.q("DELETE FROM threads WHERE id = ?", ta)
		st.touch(tb)
		st.mb.threads = slices.DeleteFunc(st.mb.threads, func(t int64) bool { return t == ta })
		st.mb.msgs[tb] = append(st.mb.msgs[tb], st.mb.msgs[ta]...)
		delete(st.mb.msgs, ta)
		// mailsync's event names only the conversation it keeps.
		st.publish(events.MessagesChanged, tb)
		return "merge"
	case 10: // a folder role changes
		f := st.one("SELECT id, account_id FROM folders")
		st.q("UPDATE folders SET role_override = ? WHERE id = ?", []string{"", "archive", "inbox", "sent", "trash"}[r.IntN(5)], f[0])
		st.mb.s.bus.Publish(events.Event{Type: events.FoldersChanged, AccountID: store.Int(f[1]), FolderID: store.Int(f[0])})
		return "role"
	case 11: // the user's own address changes
		st.q("UPDATE accounts SET email = ? WHERE id = 1", []string{"zed@new.example", "carol@b.example", "info@corp.example"}[r.IntN(3)])
		st.mb.s.bus.Publish(events.Event{Type: events.AccountsChanged, AccountID: 1})
		return "address"
	case 12: // time passes: hours, a day edge, or the 30-day edge
		st.mb.clock.Advance([]time.Duration{3 * time.Hour, 24 * time.Hour, 6 * 24 * time.Hour}[r.IntN(3)])
		return "time"
	case 13: // a mail change that names no conversation
		m := st.one("SELECT id FROM messages")
		st.q("UPDATE messages SET flags = ? WHERE id = ?", `\Answered`, m[0])
		st.mb.s.bus.Publish(events.Event{Type: events.MessagesChanged})
		return "unnamed"
	default: // label events and a sync round: nothing 回复状态 reads
		st.mb.s.bus.Publish(events.Event{Type: events.LabelsChanged})
		st.mb.s.bus.Publish(events.Event{Type: events.SyncFinished, AccountID: 1})
		return "labels"
	}
}

// check compares the cached reads with a full recompute.
func (st *replyCacheSteps) check(what string, views []int64) {
	t, s := st.t, st.mb.s
	t.Helper()
	now := s.userNow(bg).Unix()
	want, err := refReplyStatuses(bg, s, now)
	require.NoError(t, err)
	got, err := s.replyStatuses(bg, now)
	require.NoError(t, err)
	require.Equal(t, want, got, "after %s (step %d)", what, st.seq)
	for range 3 {
		tid := st.mb.threads[st.r.IntN(len(st.mb.threads))]
		one, err := s.threadReplyStatuses(bg, now, tid)
		require.NoError(t, err)
		w := map[int64]replyStatus{}
		if v, ok := want[tid]; ok {
			w[tid] = v
		}
		require.Equal(t, w, one, "thread %d after %s (step %d)", tid, what, st.seq)
	}
	if len(views) == 0 {
		return
	}
	cached, err := s.SavedViews(bg)
	require.NoError(t, err)
	var cachedContents []ViewContents
	for _, id := range views {
		c, err := s.ViewContents(bg, id, 500)
		require.NoError(t, err)
		cachedContents = append(cachedContents, c)
	}
	t.Setenv("GODWIT_REPLY_CACHE", "off")
	direct, err := s.SavedViews(bg)
	require.NoError(t, err)
	require.Equal(t, direct, cached, "SavedViews after %s (step %d)", what, st.seq)
	for i, id := range views {
		c, err := s.ViewContents(bg, id, 500)
		require.NoError(t, err)
		require.Equal(t, c, cachedContents[i], "ViewContents %d after %s (step %d)", id, what, st.seq)
	}
	t.Setenv("GODWIT_REPLY_CACHE", "")
}

// The cached 回复状态 equals a full recompute after each of random receives,
// flags, moves, archives, deletes, purges and their undo, replies queued,
// sent and failed, thread merges, role changes, aliases added, mail changes
// that name no conversation, and time across day and 30-day edges; so do the
// views that read it.
func TestReplyCacheMatchesFullRecompute(t *testing.T) {
	t.Setenv("GODWIT_REPLY_CACHE", "")
	for _, seed := range []uint64{1, 2, 3, 4} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			mb := newReplyMailbox(t, seed)
			s := mb.s
			var views []int64
			for _, d := range []SavedViewDoc{
				flatDoc(MatchAll, condUnreplied),
				{Match: MatchAny, Conditions: []RuleCondition{condUnreplied, cond(FieldReply, OpOlderThan, "3")},
					Groups: []ViewGroup{{ID: "w", Name: "waiting", Match: MatchAll, Conditions: []RuleCondition{cond(FieldReply, OpOlderThan, "3")}}}},
				flatDoc(MatchAll, cond(FieldRead, OpIs, ViewReadUnread)),
			} {
				id, err := s.SaveView(bg, SavedView{Name: "v", Icon: "inbox", Doc: d})
				require.NoError(t, err)
				views = append(views, id)
			}
			st := &replyCacheSteps{t: t, mb: mb, r: rand.New(rand.NewPCG(seed, 0xcace))}
			st.check("start", views)
			fulls := s.replies.fulls
			incremental := 0
			for i := range 120 {
				what := st.step()
				before := s.replies.fulls
				var vs []int64
				if i%10 == 0 {
					vs = views
				}
				st.check(what, vs)
				if what == "receive" || what == "flag" || what == "delete" || what == "merge" {
					if s.replies.fulls == before {
						incremental++
					}
				}
			}
			assert.Positive(t, incremental, "named changes are read incrementally")
			assert.Greater(t, s.replies.fulls, fulls, "unnamed changes and role changes read everything")
		})
	}
}

// A sync that merges two conversations deletes one, and names only the one
// it keeps: the cache drops the deleted one's status, so the summary does
// not count the merged conversation twice.
func TestReplyCacheSyncMergeDropsTheMergedAway(t *testing.T) {
	t.Setenv("GODWIT_REPLY_CACHE", "")
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("a@x", "bob@acme.example", "alice@example.com", "a", e.viewAt(5), "Can you check this?"))
	e.put(t, "INBOX", eml("b@x", "bob@acme.example", "alice@example.com", "b", e.viewAt(1), "And this one?"))
	e.sync(t)
	ta, tb := e.threadOf(t, "a@x"), e.threadOf(t, "b@x")
	require.NotEqual(t, ta, tb)
	now := e.s.userNow(bg).Unix()
	got, err := e.s.replyStatuses(bg, now)
	require.NoError(t, err)
	require.Contains(t, got, ta, "a is unreplied")
	require.Contains(t, got, tb, "b is unreplied")
	fulls := e.s.replies.fulls

	e.put(t, "INBOX", eml("m@x", "bob@acme.example", "alice@example.com", "bridge", e.viewAt(0.5), "And both?", "References: <a@x> <b@x>"))
	e.sync(t)
	kept := e.threadOf(t, "m@x")
	require.Equal(t, kept, e.threadOf(t, "a@x"))
	require.Equal(t, kept, e.threadOf(t, "b@x"))
	gone := ta
	if kept == ta {
		gone = tb
	}
	now = e.s.userNow(bg).Unix()
	want, err := refReplyStatuses(bg, e.s, now)
	require.NoError(t, err)
	got, err = e.s.replyStatuses(bg, now)
	require.NoError(t, err)
	require.Equal(t, fulls, e.s.replies.fulls, "the merge is read incrementally")
	assert.Equal(t, want, got)
	assert.NotContains(t, got, gone, "no status for the deleted conversation")
	n, err := e.s.CountUnrepliedToSummarize(bg)
	require.NoError(t, err)
	assert.LessOrEqual(t, n, 1, "the merged conversation counts once")
}

// The reader does not wait for a call that holds the cache: it computes its
// conversations from the mail.
func TestReplyCacheReaderSkipsABusyCache(t *testing.T) {
	t.Setenv("GODWIT_REPLY_CACHE", "")
	mb := newReplyMailbox(t, 6)
	s := mb.s
	now := s.userNow(bg).Unix()
	want, err := refReplyStatuses(bg, s, now)
	require.NoError(t, err)
	s.replies.mu.Lock()
	defer s.replies.mu.Unlock()
	for _, tid := range mb.threads[:10] {
		got, err := s.threadReplyStatuses(bg, now, tid)
		require.NoError(t, err)
		w := map[int64]replyStatus{}
		if v, ok := want[tid]; ok {
			w[tid] = v
		}
		require.Equal(t, w, got)
	}
	assert.Zero(t, s.replies.fulls)
}

// A conversation's status asked alone does not read the whole mailbox when
// the cache would need it: the reader stays cheap.
func TestReplyCacheThreadAloneNeverRebuilds(t *testing.T) {
	t.Setenv("GODWIT_REPLY_CACHE", "")
	mb := newReplyMailbox(t, 5)
	s := mb.s
	now := s.userNow(bg).Unix()
	want, err := refReplyStatuses(bg, s, now)
	require.NoError(t, err)
	for _, tid := range mb.threads[:20] {
		got, err := s.threadReplyStatuses(bg, now, tid)
		require.NoError(t, err)
		w := map[int64]replyStatus{}
		if v, ok := want[tid]; ok {
			w[tid] = v
		}
		require.Equal(t, w, got)
	}
	assert.Zero(t, s.replies.fulls, "no full read for the reader")
	_, err = s.replyStatuses(bg, now)
	require.NoError(t, err)
	assert.Equal(t, 1, s.replies.fulls)
}

// An inbox-only account's sent copy, kept in its local Sent folder, reaches a
// built cache: the new conversation is waiting at once, not after a rebuild.
func TestReplyCacheSeesKeptSentCopy(t *testing.T) {
	t.Setenv("GODWIT_REPLY_CACHE", "")
	mb := newReplyMailbox(t, 7)
	s := mb.s
	now := s.userNow(bg).Unix()
	_, err := s.db.Execute(bg, "UPDATE accounts SET features = json_object('Identity', ?) WHERE id = 1", string(backend.IdentityInboxOnly))
	require.NoError(t, err)
	_, err = s.replyStatuses(bg, now)
	require.NoError(t, err)
	keep, err := s.localSent(bg, 1)
	require.NoError(t, err)
	require.NotNil(t, keep)
	require.NoError(t, keep(bg, []byte(eml("kept@x", "me@one.example", "bob@else.example", "new", time.Unix(now-3600, 0).Format(time.RFC1123Z), "hi"))))
	got, err := s.replyStatuses(bg, now)
	require.NoError(t, err)
	want, err := refReplyStatuses(bg, s, now)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, 1, s.replies.fulls, "no rebuild needed")
}

// The cache reads bodies where ADR 0055 and 0056 keep them: moved out of
// messages, the HTML compressed. Its mass-mail check reads the text body,
// and answers the same once the HTML is compressed.
func TestReplyCacheReadsMovedCompressedBodies(t *testing.T) {
	t.Setenv("GODWIT_REPLY_CACHE", "")
	mb := newReplyMailbox(t, 8)
	s := mb.s
	waitBodiesMoved(t, s)
	inline, err := s.db.Query(bg, "SELECT count(*) FROM messages WHERE body_text IS NOT NULL")
	require.NoError(t, err)
	require.Zero(t, store.Int(inline.Values[0][0]), "every body moved")
	now := s.userNow(bg).Unix()
	_, err = s.replyStatuses(bg, now)
	require.NoError(t, err)
	// mass is readMassMail's answer for every conversation, as if each were a stranger's.
	mass := func() map[int64]uint8 {
		strangers := map[int64]*replyFact{}
		for tid, f := range s.replies.facts {
			c := *f
			c.mass = memoUnread
			strangers[tid] = &c
		}
		require.NoError(t, s.readMassMail(bg, strangers))
		out := map[int64]uint8{}
		for tid, f := range strangers {
			out[tid] = f.mass
		}
		return out
	}
	before := mass()
	require.Contains(t, slices.Collect(maps.Values(before)), memoYes, "the mailbox has mass mail")

	_, err = s.db.Execute(bg, "UPDATE message_bodies SET body_html = '<p>' || body_text || '</p>' || printf('%.*c', 4000, 'x')")
	require.NoError(t, err)
	require.NoError(t, s.db.Reclaim(bg))
	require.Positive(t, compressedBodies(t, s))
	assert.Equal(t, before, mass(), "compressed HTML changes no mass-mail answer")
	want, err := refReplyStatuses(bg, s, now)
	require.NoError(t, err)
	got, err := s.replyStatuses(bg, now)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}
