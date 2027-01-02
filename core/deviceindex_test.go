package core

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/stretchr/testify/require"
)

// index runs the steps to the end as an interface does, and returns the
// subjects added and the messages removed. given is the device's index.
func (e *syncEnv) index(t *testing.T, given map[int64]string, threads ...int64) (added []string, removed []int64) {
	t.Helper()
	var before int64
	for range 100 {
		step, err := e.s.NextDeviceIndex(bg, threads, before, 2)
		require.NoError(t, err)
		var refs []IndexedRef
		for _, m := range step.Add {
			given[m.ID] = m.Subject
			added = append(added, m.Subject)
			refs = append(refs, IndexedRef{m.ID, m.ThreadID, m.Stamp})
		}
		for _, id := range step.Remove {
			require.Contains(t, given, id, "removed what the device's search does not have")
			delete(given, id)
			removed = append(removed, id)
		}
		require.NoError(t, e.s.DeviceIndexed(bg, refs, step.Remove))
		if before = step.Next; before == 0 && !step.More {
			return added, removed
		}
	}
	t.Fatal("the steps never end")
	return nil, nil
}

func TestDeviceIndex(t *testing.T) {
	e := newSyncEnv(t)
	now := time.Now().Truncate(time.Second)
	put := func(folder, id, subject, body string) {
		e.put(t, folder, eml(id, "Bob <bob@example.com>", e.acc.Email, subject, now.Format(time.RFC1123Z), body))
	}
	require.NoError(t, e.im.User.Create("Junk", &imap.CreateOptions{SpecialUse: []imap.MailboxAttr{imap.MailboxAttrJunk}}))
	for i := range 5 {
		put("INBOX", fmt.Sprintf("m%d@x", i), fmt.Sprintf("Mail %d", i), "Hello there")
	}
	put("Archive", "old@x", "Archived", "Kept")
	put("INBOX", "code@x", "Verification code: 482913", "Do not share this code.")
	put("INBOX", "deep@x", "Your sign-in code", "Hello Alice,\n"+strings.Repeat("Somebody asked to sign in. ", 20)+"\nYour verification code is: 733201")
	put("Trash", "trash@x", "Thrown away", "x")
	put("Junk", "junk@x", "You won", "x")
	e.sync(t)

	given := map[int64]string{}
	added, removed := e.index(t, given)
	slices.Sort(added)
	require.Equal(t, []string{"Archived", "Mail 0", "Mail 1", "Mail 2", "Mail 3", "Mail 4"}, added)
	require.Empty(t, removed)
	added, removed = e.index(t, given)
	require.Empty(t, added, "what was given is not given twice")
	require.Empty(t, removed)

	// What a step returned and nobody confirmed comes again.
	put("INBOX", "new@x", "Newer", "Hi")
	e.sync(t)
	for range 2 {
		step, err := e.s.NextDeviceIndex(bg, nil, 0, 50)
		require.NoError(t, err)
		require.Len(t, step.Add, 1)
		require.Equal(t, "Newer", step.Add[0].Subject)
		require.Equal(t, "Bob", step.Add[0].FromName)
		require.Equal(t, e.acc.ID, step.Add[0].AccountID)
	}
	e.index(t, given)

	// A delete goes at once, with its conversation alone.
	gone, other := e.idOf(t, "m1@x"), e.idOf(t, "m2@x")
	require.NoError(t, e.s.Delete(bg, []int64{gone, other}))
	_, removed = e.index(t, given, e.rows(t, "SELECT thread_id FROM messages WHERE id = ?", gone)[0][0].(int64))
	require.Equal(t, []int64{gone}, removed)
	_, removed = e.index(t, given)
	require.Equal(t, []int64{other}, removed)

	// Junk too, and back.
	m3 := e.idOf(t, "m3@x")
	require.NoError(t, e.s.MoveToRole(bg, []int64{m3}, "junk"))
	_, removed = e.index(t, given)
	require.Equal(t, []int64{m3}, removed)
	require.NoError(t, e.s.MoveToRole(bg, []int64{m3}, "inbox"))
	added, _ = e.index(t, given)
	require.Equal(t, []string{"Mail 3"}, added)

	// A mail found to be a code since leaves, and stays out.
	m4 := e.idOf(t, "m4@x")
	_, err := e.s.db.Execute(bg, "INSERT INTO labels(slug, name, description, color, icon, builtin, position) VALUES ('otp', 'Codes', '', 'red', 'key', 1, 0)")
	require.NoError(t, err)
	_, err = e.s.db.Execute(bg, "INSERT INTO message_labels(message_id, label_id, source, active) SELECT ?, id, 'auto', 1 FROM labels WHERE slug = 'otp'", m4)
	require.NoError(t, err)
	_, removed = e.index(t, given)
	require.Equal(t, []int64{m4}, removed)
	added, removed = e.index(t, given)
	require.Empty(t, added)
	require.Empty(t, removed)

	// One deleted between the step and its confirmation is found again.
	put("INBOX", "race@x", "Race", "Hi")
	e.sync(t)
	step, err := e.s.NextDeviceIndex(bg, nil, 0, 50)
	require.NoError(t, err)
	require.Len(t, step.Add, 1)
	race := step.Add[0]
	given[race.ID] = race.Subject
	require.NoError(t, e.s.Delete(bg, []int64{race.ID}))
	require.NoError(t, e.s.DeviceIndexed(bg, []IndexedRef{{race.ID, race.ThreadID, race.Stamp}}, nil))
	_, removed = e.index(t, given, race.ThreadID)
	require.Equal(t, []int64{race.ID}, removed)

	require.NoError(t, e.s.RemoveAccount(bg, e.acc.ID))
	_, removed = e.index(t, given)
	require.NotEmpty(t, removed)
	require.Empty(t, given, "nothing of a removed account stays")
	require.Empty(t, e.rows(t, "SELECT 1 FROM device_index"))

	require.NoError(t, e.s.ResetDeviceIndex(bg))
}

// More to remove than a step takes: nothing is added before it is all gone.
func TestDeviceIndexRemovesInSteps(t *testing.T) {
	e := newSyncEnv(t)
	_, err := e.s.db.Execute(bg, "WITH RECURSIVE n(i) AS (SELECT 100000 UNION ALL SELECT i + 1 FROM n WHERE i < 102499) INSERT INTO device_index SELECT i, 1, 1, 1 FROM n")
	require.NoError(t, err)
	given := map[int64]string{}
	for i := range int64(2500) {
		given[100000+i] = "gone"
	}
	_, removed := e.index(t, given)
	require.Len(t, removed, 2500)
	require.Empty(t, given)
}

// BenchmarkDeviceIndex is the first pass over 50,000 mails, then the
// comparison that a start of the app makes.
func BenchmarkDeviceIndex(b *testing.B) {
	mails := 50_000
	if testing.Short() {
		mails = 5_000
	}
	s, err := New(bg, Options{DataDir: b.TempDir()})
	require.NoError(b, err)
	b.Cleanup(func() { s.Close() })
	_, err = s.db.Execute(bg, `INSERT INTO accounts(id, email, kind) VALUES (900, 'bench@example.com', 'imap')`)
	require.NoError(b, err)
	_, err = s.db.Execute(bg, `INSERT INTO folders(id, account_id, name, role) VALUES (900, 900, 'INBOX', 'inbox')`)
	require.NoError(b, err)
	body := strings.Repeat("Bonjour, voici le compte rendu de la réunion du 12 mars. Le budget est de 4 200 euros. ", 30)
	for _, sql := range []string{
		`INSERT INTO threads(id, account_id, subject, last_date) SELECT 1000000 + i, 900, 'Compte rendu ' || i, 1700000000 + i FROM n`,
		`INSERT INTO messages(id, account_id, thread_id, message_id, subject, from_addr, to_addrs, cc_addrs, date, snippet, has_attachments)
			SELECT 1000000 + i, 900, 1000000 + i, i || '@bench', 'Compte rendu ' || i, 'Hugo <hugo@example.com>', '[]', '[]', 1700000000 + i, 'Bonjour à tous, voici les décisions de la réunion', 0 FROM n`,
		`INSERT INTO message_locations(message_id, folder_id, shown, entered_at, date) SELECT 1000000 + i, 900, 1, 0, 1700000000 + i FROM n`,
	} {
		_, err := s.db.Execute(bg, "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?) "+sql, mails)
		require.NoError(b, err)
	}
	_, err = s.db.Execute(bg, `INSERT INTO message_bodies(message_id, body_text, body_html) SELECT id, ?, '<p>' || ? || '</p>' FROM messages WHERE account_id = 900`, body, body)
	require.NoError(b, err)
	pass := func(b *testing.B) (steps, n int, slowest time.Duration) {
		for before := int64(0); ; steps++ {
			start := time.Now()
			step, err := s.NextDeviceIndex(bg, nil, before, 200)
			require.NoError(b, err)
			refs := make([]IndexedRef, len(step.Add))
			for i, m := range step.Add {
				refs[i] = IndexedRef{m.ID, m.ThreadID, m.Stamp}
			}
			require.NoError(b, s.DeviceIndexed(bg, refs, step.Remove))
			slowest = max(slowest, time.Since(start))
			n += len(step.Add)
			if before = step.Next; before == 0 {
				return steps + 1, n, slowest
			}
		}
	}
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		require.NoError(b, s.ResetDeviceIndex(bg))
		b.StartTimer()
		start := time.Now()
		steps, n, slowest := pass(b)
		first := time.Since(start)
		start = time.Now()
		_, again, _ := pass(b)
		require.Zero(b, again)
		b.ReportMetric(float64(n), "mails")
		b.ReportMetric(float64(steps), "steps")
		b.ReportMetric(float64(first.Milliseconds()), "first-ms")
		b.ReportMetric(float64(slowest.Milliseconds()), "slowest-step-ms")
		b.ReportMetric(float64(time.Since(start).Milliseconds()), "compare-ms")
	}
}
