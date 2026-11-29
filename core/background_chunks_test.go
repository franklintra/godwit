package core

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A sync of a folder bigger than several listing chunks stores what the
// server has: its flags, its expunges (with their FTS rows), and one
// MessagesChanged with exactly the messages that changed.
func TestSyncChunkedSnapshotMatchesServer(t *testing.T) {
	e := newSyncEnv(t)
	const n = 600 // more than two of mailsync's 256-row listing chunks
	for i := 1; i <= n; i++ {
		e.put(t, "INBOX", eml(fmt.Sprintf("m%d@x", i), "bob@example.com", "alice@example.com", "s", "Mon, 05 Oct 2026 09:00:00 +0000", fmt.Sprintf("body word%06dx", i)))
	}
	e.sync(t)
	require.Equal(t, n, e.count(t, "SELECT count(*) FROM messages"))

	seen, flagged, gone := []imap.UID{}, []imap.UID{}, []imap.UID{}
	for u := imap.UID(1); u <= n; u++ {
		switch {
		case u%7 == 0:
			gone = append(gone, u)
		case u%3 == 0:
			seen = append(seen, u)
		case u%5 == 0:
			flagged = append(flagged, u)
		}
	}
	c := e.dial(t)
	_, err := c.Select("INBOX", nil).Wait()
	require.NoError(t, err)
	for _, s := range []struct {
		uids []imap.UID
		flag imap.Flag
	}{{seen, imap.FlagSeen}, {flagged, imap.FlagFlagged}, {gone, imap.FlagDeleted}} {
		require.NoError(t, c.Store(imap.UIDSetNum(s.uids...), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{s.flag}}, nil).Close())
	}
	require.NoError(t, c.Expunge().Close())
	wantChanged := map[int64]bool{}
	for _, u := range slices.Concat(seen, flagged, gone) {
		wantChanged[e.idOf(t, fmt.Sprintf("m%d@x", u))] = true
	}

	ch, unsub := e.s.Subscribe()
	defer unsub()
	e.sync(t)

	for _, v := range e.rows(t, "SELECT message_id, flags, "+uidCol+" FROM messages") {
		u := store.Int(v[2])
		want := ""
		switch {
		case u%7 == 0:
			t.Fatalf("%s was expunged", v[0])
		case u%3 == 0:
			want = `\Seen`
		case u%5 == 0:
			want = `\Flagged`
		}
		require.Equal(t, want, v[1], "flags of %s", v[0])
	}
	assert.Equal(t, n-len(gone), e.count(t, "SELECT count(*) FROM messages"))
	assert.Equal(t, n-len(gone), e.count(t, "SELECT count(*) FROM messages_fts"))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM messages_fts WHERE messages_fts MATCH 'word000007x'"))
	got := map[int64]bool{}
	for _, ev := range ofType(collect(ch), events.MessagesChanged) {
		for _, id := range ev.MessageIDs {
			got[id] = true
		}
	}
	assert.Equal(t, wantChanged, got)
}

// A local flag change that commits while the sync lists the folder in
// chunks wins over the server's flags, before and after the cursor, and
// the next sync pushes it.
func TestSyncChunkedSnapshotKeepsConcurrentLocalFlags(t *testing.T) {
	e := newSyncEnv(t)
	const n = 600
	for i := 1; i <= n; i++ {
		e.put(t, "INBOX", eml(fmt.Sprintf("m%d@x", i), "bob@example.com", "alice@example.com", "s", "Mon, 05 Oct 2026 09:00:00 +0000", "b"))
	}
	e.sync(t)
	c := e.dial(t)
	_, err := c.Select("INBOX", nil).Wait()
	require.NoError(t, err)
	all := make([]imap.UID, n)
	for i := range all {
		all[i] = imap.UID(i + 1)
	}
	require.NoError(t, c.Store(imap.UIDSetNum(all...), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagSeen}}, nil).Close())

	early, late := e.idOf(t, "m3@x"), e.idOf(t, "m590@x")
	calls := 0
	mailsync.BetweenChunks = func() {
		if calls++; calls == 1 {
			require.NoError(t, e.s.SetFlags(bg, []int64{early, late}, []string{`\Flagged`}, nil))
		}
	}
	t.Cleanup(func() { mailsync.BetweenChunks = nil })
	e.sync(t)
	require.GreaterOrEqual(t, calls, 2, "the folder was listed in chunks")
	mailsync.BetweenChunks = nil

	flagsOf := func(id int64) string { return store.Str(e.rows(t, "SELECT flags FROM messages WHERE id = ?", id)[0][0]) }
	assert.Equal(t, `\Flagged`, flagsOf(early), "the local change wins until it is pushed")
	assert.Equal(t, `\Flagged`, flagsOf(late))
	assert.Equal(t, n-2, e.count(t, `SELECT count(*) FROM messages WHERE flags = '\Seen'`))

	e.sync(t) // pushes the local change, then reads the server's merged flags
	assert.Equal(t, `\Flagged \Seen`, flagsOf(early))
	assert.Equal(t, `\Flagged \Seen`, flagsOf(late))
}

// securityExclusionSQL is the scanner's excluded-folder UPDATE before
// chunks, as a SELECT of the rows it changed.
const securityExclusionSQL = "SELECT id FROM messages WHERE security_scanned_at = 0 AND NOT " + securityEligible + " ORDER BY id"

// The chunked excluded-folder pass changes exactly the rows the single
// UPDATE changed, with the same values, leaves the others alone, and
// reports them in MessagesChanged with their thread ids.
func TestSettleExcludedSecurityEqualsOneUpdate(t *testing.T) {
	ctx := t.Context()
	s := newLabelService(t, "", "de")
	stmts := []sqlite.Statement{
		{SQL: "INSERT INTO accounts(id, email) VALUES (2, 'other@x')"},
		{SQL: `INSERT INTO folders(id, account_id, name, role) VALUES (2, 1, 'Sent', 'sent'), (3, 1, 'Trash', 'trash'),
			(4, 1, 'Drafts', 'drafts'), (5, 1, 'Archive', ''), (6, 2, 'INBOX', 'inbox'), (7, 2, 'Trash', 'trash')`},
	}
	const n = 900
	queued := []any{0, 0, 0, nil, int64(123)}
	for id := 1; id <= n; id++ {
		acc := int64(1 + id%2)
		home := []int64{1, 2, 3, 4, 5}[id%5]
		if acc == 2 {
			home = []int64{6, 7}[id%3%2]
		}
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT INTO threads(id, account_id, last_date) VALUES (?, ?, 0)`, Args: []any{id, acc}},
			sqlite.Statement{SQL: `INSERT INTO messages(id, account_id, thread_id, subject, from_addr, date, security_scanned_at, security_status, security_reason)
				VALUES (?, ?, ?, 's', 'a@x', ?, ?, 'neutral', 'pending')`, Args: []any{id, acc, id, 1000 + id, queued[id%7%5]}},
			sqlite.Statement{SQL: "INSERT INTO message_locations(message_id, folder_id, shown, entered_at) VALUES (?, ?, 1, 0)", Args: []any{id, home}})
		if id%11 == 0 { // also shown in the inbox: eligible
			stmts = append(stmts, sqlite.Statement{SQL: "INSERT OR IGNORE INTO message_locations(message_id, folder_id, shown, entered_at) VALUES (?, 1, 1, 0)", Args: []any{id}})
		}
		if id%13 == 0 { // hidden in the trash: still eligible
			stmts = append(stmts, sqlite.Statement{SQL: "INSERT OR IGNORE INTO message_locations(message_id, folder_id, shown, entered_at) VALUES (?, 3, 0, 0)", Args: []any{id}})
		}
	}
	_, err := s.db.Transaction(ctx, stmts)
	require.NoError(t, err)

	want, err := s.db.Query(ctx, securityExclusionSQL)
	require.NoError(t, err)
	require.Greater(t, len(want.Values), 100, "several write batches")
	before, err := s.db.Query(ctx, "SELECT id, security_scanned_at, security_status, security_reason FROM messages ORDER BY id")
	require.NoError(t, err)

	ch, unsub := s.Subscribe()
	defer unsub()
	now := time.Now().Unix()
	require.NoError(t, s.settleExcludedSecurity(ctx, now))

	changed := map[int64]bool{}
	for _, v := range want.Values {
		changed[store.Int(v[0])] = true
	}
	after, err := s.db.Query(ctx, "SELECT id, security_scanned_at, security_status, security_reason FROM messages ORDER BY id")
	require.NoError(t, err)
	for i, v := range after.Values {
		if changed[store.Int(v[0])] {
			assert.Equal(t, []any{v[0], now, "neutral", "unverified"}, v)
		} else {
			assert.Equal(t, before.Values[i], v)
		}
	}
	gotIDs, gotThreads := map[int64]bool{}, map[int64]bool{}
	for _, ev := range ofType(collect(ch), events.MessagesChanged) {
		require.NotZero(t, ev.AccountID)
		for _, id := range ev.MessageIDs {
			gotIDs[id] = true
			assert.Equal(t, int64(1+id%2), ev.AccountID, "message %d", id)
		}
		for _, tid := range ev.ThreadIDs {
			gotThreads[tid] = true
		}
	}
	assert.Equal(t, changed, gotIDs)
	assert.Equal(t, changed, gotThreads, "each test message has its own thread, of the same id")

	again, err := s.db.Query(ctx, securityExclusionSQL)
	require.NoError(t, err)
	assert.Empty(t, again.Values)
	require.NoError(t, s.settleExcludedSecurity(ctx, now+1))
	assert.Empty(t, ofType(collect(ch), events.MessagesChanged), "nothing left to settle: no event")
}

// The queue chunks read the security index from their cursor: no scan of
// the whole table when the queue is short or empty.
func TestSettleExcludedSecurityPlan(t *testing.T) {
	ctx := t.Context()
	s := newLabelService(t, "", "de")
	rows, err := s.db.Query(ctx, "EXPLAIN QUERY PLAN SELECT id, account_id, thread_id, NOT "+securityEligible+` FROM messages
		WHERE id IN (SELECT q.id FROM messages q WHERE q.security_scanned_at = 0 AND q.id > ? ORDER BY q.id LIMIT ?) ORDER BY id`, 0, 256)
	require.NoError(t, err)
	var plan []string
	for _, v := range rows.Values {
		plan = append(plan, store.Str(v[3]))
	}
	joined := strings.Join(plan, "\n")
	assert.Contains(t, joined, "SEARCH q USING COVERING INDEX idx_messages_security (security_scanned_at=?)", joined)
	assert.NotRegexp(t, `SCAN (q|messages)\b`, joined)
}

// The scanner's MessagesChanged names the scanned message, its thread and
// its account.
func TestSecurityScannerEventCarriesThread(t *testing.T) {
	ctx := t.Context()
	s := newLabelService(t, "", "de")
	id := addMessage(t, s, "Rechnung", "Shop <billing@shop.example>", "Ihre Rechnung", "", time.Now().Unix())
	_, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "INSERT INTO threads(id, account_id, last_date) VALUES (77, 1, 0)"},
		{SQL: "UPDATE messages SET thread_id = 77, security_scanned_at = 0, auth_results = 'mx.example.com; dmarc=pass header.from=shop.example' WHERE id = ?", Args: []any{id}},
	})
	require.NoError(t, err)
	ch, unsub := s.Subscribe()
	defer unsub()
	n, err := s.scanSecurityBatch(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	evs := ofType(collect(ch), events.MessagesChanged)
	require.Len(t, evs, 1)
	assert.Equal(t, int64(1), evs[0].AccountID)
	assert.Equal(t, []int64{id}, evs[0].MessageIDs)
	assert.Equal(t, []int64{77}, evs[0].ThreadIDs)
}
