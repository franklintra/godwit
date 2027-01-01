package core

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/internal/testclock"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// snoozeDevice is one of the user's devices: a Service with a clock and a
// database of its own.
type snoozeDevice struct {
	*syncEnv
	clock *testclock.Clock
}

// newDevices are n devices with one account on the same server.
func newDevices(t *testing.T, n int, opts ...testmail.Option) (*testmail.IMAP, []*snoozeDevice) {
	t.Helper()
	keyring.MockInit()
	setFor(t, &snoozeFindWaits, []time.Duration{0})
	setFor(t, &mailsync.TwinSettles, 0)
	im := testmail.StartIMAP(t, opts...)
	smtpAddr, in := testmail.StartSMTP(t)
	var out []*snoozeDevice
	for range n {
		clock, dir := useTestClock(t), t.TempDir()
		s, err := New(bg, Options{DataDir: dir, ImageClient: loopbackImageClient()})
		require.NoError(t, err)
		t.Cleanup(func() { s.Close() })
		acc, err := s.AddAccount(bg, internalInput(t, im.Addr, smtpAddr, "alice@example.org", true))
		require.NoError(t, err)
		out = append(out, &snoozeDevice{&syncEnv{s: s, im: im, smtp: in, acc: acc, dir: dir}, clock})
	}
	return im, out
}

func (d *snoozeDevice) later(t *testing.T, by time.Duration) {
	t.Helper()
	d.clock.Advance(by)
	d.sync(t)
}

// inbox lists the unified inbox's subjects, in order.
func (d *snoozeDevice) inbox(t *testing.T) []string {
	t.Helper()
	out := []string{}
	cursor := ""
	for {
		p, err := d.s.ListThreads(bg, View{Unified: "inbox"}, cursor, 2)
		require.NoError(t, err)
		for _, it := range p.Items {
			out = append(out, it.Subject)
		}
		if cursor = p.NextCursor; cursor == "" {
			return out
		}
	}
}

func (d *snoozeDevice) waiting(t *testing.T) []string {
	t.Helper()
	ts, err := d.s.Snoozed(bg)
	require.NoError(t, err)
	out := []string{}
	for _, x := range ts {
		assert.Equal(t, x.Until.Unix(), x.Thread.SnoozedUntil.Unix())
		assert.Equal(t, store.Int(d.rows(t, "SELECT MAX(date) FROM messages WHERE thread_id = ?", x.Thread.ID)[0][0]), x.Thread.LastDate.Unix())
		out = append(out, x.Thread.Subject)
	}
	return out
}

func (d *snoozeDevice) snooze(t *testing.T, until time.Time, mids ...string) SnoozeUndo {
	t.Helper()
	var ids []int64
	for _, m := range mids {
		ids = append(ids, d.threadOf(t, m))
	}
	u, err := d.s.Snooze(bg, ids, until)
	require.NoError(t, err)
	return u
}

// served is a message as the server has it.
type served struct {
	subject, mid string
	flags        []imap.Flag
	delivered    bool // a mail server brought it (the test's, delivered)
}

func serverFolder(t *testing.T, d *snoozeDevice, folder string) []served {
	t.Helper()
	c := d.dial(t)
	sel, err := c.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
	require.NoError(t, err)
	if sel.NumMessages == 0 {
		return nil
	}
	var all imap.SeqSet
	all.AddRange(1, 0)
	var msgs []*imapclient.FetchMessageBuffer
	trace := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, HeaderFields: []string{"Return-Path"}, Peek: true}
	msgs, err = c.Fetch(all, &imap.FetchOptions{Flags: true, Envelope: true, BodySection: []*imap.FetchItemBodySection{trace}}).Collect()
	require.NoError(t, err)
	var out []served
	for _, m := range msgs {
		out = append(out, served{m.Envelope.Subject, m.Envelope.MessageID, m.Flags, bytes.Contains(m.FindBodySection(trace), []byte("eve@"))})
	}
	return out
}

// split tells the mail of a snooze folder from the states in it.
func split(ms []served) (mails []string, states int) {
	for _, m := range ms {
		if strings.HasPrefix(m.mid, "godwit-snooze.") {
			states++
		} else {
			mails = append(mails, m.subject)
		}
	}
	return mails, states
}

func titles(ms []served) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.subject)
	}
	return out
}

// clean checks that no device ever took a state message for mail.
func clean(t *testing.T, ds ...*snoozeDevice) {
	t.Helper()
	for _, d := range ds {
		assert.Zero(t, d.count(t, "SELECT count(*) FROM messages WHERE message_id LIKE 'godwit-snooze%' OR subject LIKE 'Godwit : %'"))
		assert.Zero(t, d.count(t, "SELECT count(*) FROM events_log WHERE subject LIKE 'Godwit : %'"))
		assert.Zero(t, d.count(t, "SELECT count(*) FROM ops WHERE state IN ('pending', 'awaiting_claim')"))
	}
}

func dayAt(n int) string { return fmt.Sprintf("Mon, %02d Oct 2026 09:00:00 +0000", n) }

func putThree(t *testing.T, d *snoozeDevice) {
	t.Helper()
	for i, s := range []string{"old", "mid", "new"} {
		d.put(t, "INBOX", eml(s+"@x", "Bob <bob@example.com>", "alice@example.org", s, dayAt(i+5), "body of "+s))
	}
}

// failures collects the problems a device tells the user about.
func failures(d *snoozeDevice) func() []string {
	ch, stop := d.s.Subscribe()
	return func() []string {
		stop()
		var out []string
		for e := range ch {
			if e.Type == events.SyncFailed || e.Type == events.SnoozedChanged && e.Error != "" {
				out = append(out, e.Error)
			}
		}
		return out
	}
}

func TestSnoozeOnTwoDevices(t *testing.T) {
	for name, opts := range map[string][]testmail.Option{
		"move":        nil,
		"no COPYUID":  {testmail.WithoutCOPYUID()},
		"no UIDPLUS":  {testmail.WithoutUIDPlus()},
		"copy delete": {testmail.WithoutMove()},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := newDevices(t, 2, opts...)
			a, b := ds[0], ds[1]
			putThree(t, a)
			a.sync(t)
			b.sync(t)
			require.Equal(t, []string{"new", "mid", "old"}, a.inbox(t))
			problemsA, problemsB := failures(a), failures(b)
			require.NoError(t, a.s.SetFlags(bg, []int64{a.idOf(t, "old@x")}, []string{`\Seen`}, nil))

			until := a.clock.Now().Add(10 * time.Hour).Truncate(time.Second)
			a.snooze(t, until, "old@x")
			assert.Equal(t, []string{"new", "mid"}, a.inbox(t), "at once")
			assert.Equal(t, []string{"old"}, a.waiting(t))
			a.sync(t)
			assert.Equal(t, []string{"new", "mid"}, a.inbox(t))
			mails, states := split(serverFolder(t, a, mail.SnoozeFolder))
			assert.Equal(t, []string{"old"}, mails)
			assert.Equal(t, 1, states)
			for _, m := range serverFolder(t, a, mail.SnoozeFolder) {
				assert.Contains(t, m.flags, imap.FlagSeen)
			}

			b.sync(t)
			assert.Equal(t, []string{"new", "mid"}, b.inbox(t))
			assert.Equal(t, []string{"old"}, b.waiting(t))
			ts, err := b.s.Snoozed(bg)
			require.NoError(t, err)
			assert.Equal(t, until.Unix(), ts[0].Until.Unix())
			fs, err := b.s.ListFolders(bg, b.acc.ID)
			require.NoError(t, err)
			for _, f := range fs {
				assert.Equal(t, f.Name == mail.SnoozeFolder, f.Role == "snoozed")
			}
			hits, err := b.s.Search(bg, 0, "Godwit", 10)
			require.NoError(t, err)
			assert.Empty(t, hits)
			received := "SELECT count(*) FROM events_log WHERE type = 'message.received'"
			before := b.count(t, received)

			// Both notice the time at once and talk to the server together.
			a.clock.Advance(10 * time.Hour)
			b.clock.Advance(10 * time.Hour)
			for range 3 {
				var wg sync.WaitGroup
				for _, d := range ds {
					wg.Go(func() { assert.NoError(t, d.s.SyncNow(bg, d.acc.ID)) })
				}
				wg.Wait()
			}
			in := serverFolder(t, a, "INBOX")
			assert.ElementsMatch(t, []string{"old", "mid", "new"}, titles(in))
			for _, m := range in {
				if m.subject == "old" {
					assert.NotContains(t, m.flags, imap.FlagSeen)
				}
			}
			mails, _ = split(serverFolder(t, a, mail.SnoozeFolder))
			assert.Empty(t, mails)
			for _, d := range ds {
				assert.Equal(t, []string{"old", "new", "mid"}, d.inbox(t))
				assert.Empty(t, d.waiting(t))
				p, err := d.s.ListThreads(bg, View{Unified: "inbox"}, "", 10)
				require.NoError(t, err)
				assert.Equal(t, until.Unix(), p.Items[0].Returned.Unix())
				assert.Equal(t, until.Unix(), p.Items[0].LastDate.Unix())
				assert.Equal(t, 1, p.Items[0].Unread)
				assert.True(t, p.Items[1].Returned.IsZero())
				rows, err := d.s.ThreadRows(bg, View{Unified: "inbox"}, []int64{p.Items[2].ID, p.Items[0].ID, p.Items[1].ID})
				require.NoError(t, err)
				assert.Equal(t, p.Items, rows)
				flat, err := d.s.ListMessages(bg, View{Unified: "inbox"}, "", 1)
				require.NoError(t, err)
				assert.Equal(t, "old", flat.Items[0].Subject)
				flat, err = d.s.ListMessages(bg, View{Unified: "inbox"}, flat.NextCursor, 5)
				require.NoError(t, err)
				require.Len(t, flat.Items, 2)
				assert.Equal(t, "new", flat.Items[0].Subject)
			}
			assert.Equal(t, before, b.count(t, received), "mail that comes back is not new")
			assert.Empty(t, problemsA())
			assert.Empty(t, problemsB())
			clean(t, ds...)
		})
	}
}

// Without MOVE, bringing mail back is a COPY and an EXPUNGE that two devices
// may interleave.
func TestSnoozeReturnRace(t *testing.T) {
	_, ds := newDevices(t, 3, testmail.WithoutMove())
	a := ds[0]
	for i := range 6 {
		a.put(t, "INBOX", eml(fmt.Sprintf("m%d@x", i), "bob@example.com", "alice@example.org", fmt.Sprintf("m%d", i), dayAt(i+1), "x"))
	}
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "m0@x", "m1@x", "m2@x", "m3@x", "m4@x", "m5@x")
	for _, d := range ds {
		d.sync(t)
	}
	for range 4 {
		var wg sync.WaitGroup
		for _, d := range ds {
			wg.Go(func() {
				d.clock.Advance(time.Hour)
				assert.NoError(t, d.s.SyncNow(bg, d.acc.ID))
			})
		}
		wg.Wait()
	}
	assert.ElementsMatch(t, []string{"m0", "m1", "m2", "m3", "m4", "m5"}, titles(serverFolder(t, a, "INBOX")))
	mails, states := split(serverFolder(t, a, mail.SnoozeFolder))
	assert.Empty(t, mails)
	assert.Equal(t, 6, states, "no claim is left")
	for _, d := range ds {
		assert.Len(t, d.inbox(t), 6)
	}
	clean(t, ds...)
}

// A device stops for good between the COPY and the EXPUNGE: another finds the
// mail in both folders and leaves one.
func TestSnoozeReturnCutOff(t *testing.T) {
	im, ds := newDevices(t, 2, testmail.WithoutMove())
	a, b := ds[0], ds[1]
	putThree(t, a)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	b.sync(t)

	im.DropAfterNextCopy()
	a.clock.Advance(time.Hour)
	require.Error(t, a.s.SyncNow(bg, a.acc.ID))
	assert.Len(t, serverFolder(t, b, "INBOX"), 3)
	mails, _ := split(serverFolder(t, b, mail.SnoozeFolder))
	assert.Len(t, mails, 1)

	claim(t, b, time.Now()) // a's, as if it could not take it back
	b.clock.Advance(time.Hour)
	b.sync(t)
	assert.Len(t, serverFolder(t, b, "INBOX"), 3)
	mails, _ = split(serverFolder(t, b, mail.SnoozeFolder))
	assert.Len(t, mails, 1, "the claim holds: b waits")
	assert.Contains(t, b.inbox(t), "old", "and shows it on time all the same")
	unclaim(t, b)
	claim(t, b, time.Now().Add(-time.Hour))
	b.sync(t)
	b.sync(t)
	assert.Len(t, serverFolder(t, b, "INBOX"), 3)
	mails, states := split(serverFolder(t, b, mail.SnoozeFolder))
	assert.Empty(t, mails)
	assert.Equal(t, 1, states, "the claims are gone")
	assert.Equal(t, []string{"old", "new", "mid"}, b.inbox(t))

	a.sync(t) // it wakes up after all
	a.sync(t)
	assert.Len(t, serverFolder(t, b, "INBOX"), 3)
	assert.Equal(t, []string{"old", "new", "mid"}, a.inbox(t))
	clean(t, a, b)
}

// claim stores another device's claim on old@x, made at at.
func claim(t *testing.T, d *snoozeDevice, at time.Time) {
	t.Helper()
	raw, _, err := mail.BuildSnoozeClaim("alice@example.org", "old@x", map[string]string{backend.ClaimHeader: "another"}, at)
	require.NoError(t, err)
	_, err = d.im.User.Append(mail.SnoozeFolder, bytes.NewReader(raw), &imap.AppendOptions{Time: at, Flags: []imap.Flag{imap.FlagSeen}})
	require.NoError(t, err)
}

func unclaim(t *testing.T, d *snoozeDevice) {
	t.Helper()
	c := d.dial(t)
	_, err := c.Select(mail.SnoozeFolder, nil).Wait()
	require.NoError(t, err)
	found, err := c.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: "godwit-snooze.claim."}}}, nil).Wait()
	require.NoError(t, err)
	require.NotEmpty(t, found.AllUIDs())
	require.NoError(t, c.Store(imap.UIDSetNum(found.AllUIDs()...), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close())
	require.NoError(t, c.UIDExpunge(imap.UIDSetNum(found.AllUIDs()...)).Close())
}

func TestSnoozeRefused(t *testing.T) {
	t.Run("the first time, before anything moves", func(t *testing.T) {
		im, ds := newDevices(t, 1)
		a := ds[0]
		putThree(t, a)
		a.sync(t)
		im.RefuseAppend(true)
		_, err := a.s.Snooze(bg, []int64{a.threadOf(t, "old@x")}, a.clock.Now().Add(time.Hour))
		require.ErrorIs(t, err, ErrSnoozeRefused)
		assert.Equal(t, []string{"new", "mid", "old"}, a.inbox(t))
		a.sync(t)
		assert.Len(t, serverFolder(t, a, "INBOX"), 3)
		assert.Empty(t, serverFolder(t, a, mail.SnoozeFolder))
		clean(t, a)
	})
	t.Run("later, back in the inbox with an event", func(t *testing.T) {
		im, ds := newDevices(t, 1)
		a := ds[0]
		putThree(t, a)
		a.sync(t)
		a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
		a.sync(t)
		problems := failures(a)
		im.RefuseAppend(true)
		a.snooze(t, a.clock.Now().Add(time.Hour), "mid@x")
		assert.Equal(t, []string{"new"}, a.inbox(t))
		a.sync(t)
		assert.Equal(t, []string{"new", "mid"}, a.inbox(t))
		assert.Len(t, serverFolder(t, a, "INBOX"), 2)
		got := problems()
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "refused")
		clean(t, a)
	})
	t.Run("a server that cannot move safely", func(t *testing.T) {
		_, ds := newDevices(t, 1, testmail.WithoutMove(), testmail.WithoutUIDPlus())
		a := ds[0]
		putThree(t, a)
		a.sync(t)
		_, err := a.s.Snooze(bg, []int64{a.threadOf(t, "old@x")}, a.clock.Now().Add(time.Hour))
		require.ErrorIs(t, err, ErrSnoozeUnsupported)
		assert.Len(t, a.inbox(t), 3)
	})
	t.Run("a server that writes the state anew", func(t *testing.T) {
		im, ds := newDevices(t, 1)
		a := ds[0]
		putThree(t, a)
		a.sync(t)
		noHeader := func(raw string) string { return strings.Replace(raw, mail.SnoozeHeader+": ", "X-Other: ", 1) }
		im.AlterAppend(func(raw string) string { return strings.Replace(noHeader(raw), "GODWIT", "", 2) })
		_, err := a.s.Snooze(bg, []int64{a.threadOf(t, "old@x")}, a.clock.Now().Add(time.Hour))
		require.ErrorIs(t, err, ErrSnoozeRefused)
		assert.Len(t, a.inbox(t), 3)
		assert.Empty(t, serverFolder(t, a, mail.SnoozeFolder))
		im.AlterAppend(func(raw string) string { return strings.Replace(raw, "Message-ID: <", "Message-ID: <new.", 1) })
		_, err = a.s.Snooze(bg, []int64{a.threadOf(t, "old@x")}, a.clock.Now().Add(time.Hour))
		require.ErrorIs(t, err, ErrSnoozeRefused)
		assert.Empty(t, serverFolder(t, a, mail.SnoozeFolder))
		im.AlterAppend(noHeader) // the body says the same
		a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
		a.sync(t)
		assert.Equal(t, []string{"old"}, a.waiting(t))
		clean(t, a)
	})
	t.Run("what cannot wait", func(t *testing.T) {
		_, ds := newDevices(t, 1)
		a := ds[0]
		putThree(t, a)
		a.put(t, "INBOX", "From: bob@example.com\r\nTo: alice@example.org\r\nSubject: anonymous\r\nDate: "+day+"\r\n\r\nx")
		a.sync(t)
		_, err := a.s.Snooze(bg, []int64{a.threadOf(t, "old@x")}, a.clock.Now())
		require.ErrorIs(t, err, ErrSnoozePast)
		none := store.Int(a.rows(t, "SELECT thread_id FROM messages WHERE subject = 'anonymous'")[0][0])
		_, err = a.s.Snooze(bg, []int64{none}, a.clock.Now().Add(time.Hour))
		require.ErrorIs(t, err, ErrSnoozeNoID)
		_, err = a.s.Snooze(bg, []int64{12345}, a.clock.Now().Add(time.Hour))
		require.ErrorIs(t, err, ErrSnoozeNothing)
	})
}

// The connection drops around the APPEND of the state, and around the move.
func TestSnoozeCutOff(t *testing.T) {
	for name, cut := range map[string]func(*testmail.IMAP){
		"before the append": func(im *testmail.IMAP) { im.DropBeforeAppend(true) },
		"after the append":  func(im *testmail.IMAP) { im.DropAfterNextAppend() },
		"before the copy":   func(im *testmail.IMAP) { im.DropBeforeNextCopy() },
		"after the copy":    func(im *testmail.IMAP) { im.DropAfterNextCopy() },
		"at the expunge":    func(im *testmail.IMAP) { im.DropOnNextUIDExpunge() },
	} {
		t.Run(name, func(t *testing.T) {
			im, ds := newDevices(t, 2, testmail.WithoutMove())
			a, b := ds[0], ds[1]
			putThree(t, a)
			a.sync(t)
			a.snooze(t, a.clock.Now().Add(20*time.Hour), "new@x") // the account is known to take states
			a.sync(t)

			cut(im)
			a.snooze(t, a.clock.Now().Add(10*time.Hour), "old@x")
			err := a.s.SyncNow(bg, a.acc.ID)
			if name == "after the append" { // tried again in the same round, once the other mail is here
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			im.DropBeforeAppend(false)
			// The device restarts and goes on.
			require.NoError(t, a.s.Close())
			setFor(t, &testClock, Clock(a.clock))
			s, err := New(bg, Options{DataDir: a.dir, ImageClient: loopbackImageClient()})
			require.NoError(t, err)
			t.Cleanup(func() { s.Close() })
			a.s = s
			assert.Equal(t, []string{"mid"}, a.inbox(t))
			a.sync(t)
			a.sync(t)
			assert.Equal(t, []string{"mid"}, titles(serverFolder(t, a, "INBOX")))
			mails, states := split(serverFolder(t, a, mail.SnoozeFolder))
			assert.ElementsMatch(t, []string{"old", "new"}, mails)
			assert.Equal(t, 2, states)
			b.sync(t)
			assert.Equal(t, []string{"old", "new"}, b.waiting(t))
			b.later(t, 10*time.Hour)
			b.sync(t)
			assert.ElementsMatch(t, []string{"mid", "old"}, titles(serverFolder(t, a, "INBOX")))
			assert.Equal(t, []string{"old", "mid"}, b.inbox(t))
			clean(t, a, b)
		})
	}
}

// A device that was off from before the snooze to after the return ends as
// the others: the state stays on the server to tell it.
func TestSnoozeDeviceOffForDays(t *testing.T) {
	_, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	putThree(t, a)
	a.sync(t)
	b.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	a.later(t, 72*time.Hour)
	b.clock.Advance(72 * time.Hour)
	before := b.count(t, "SELECT count(*) FROM events_log WHERE type = 'message.received'")
	b.sync(t)
	assert.Equal(t, a.inbox(t), b.inbox(t))
	assert.Equal(t, []string{"old", "new", "mid"}, b.inbox(t))
	assert.Equal(t, before, b.count(t, "SELECT count(*) FROM events_log WHERE type = 'message.received'"))

	// And one that slept over a wait it knew.
	a.snooze(t, a.clock.Now().Add(time.Hour), "mid@x")
	a.sync(t)
	b.sync(t)
	b.later(t, 100*time.Hour) // alone, days late
	b.sync(t)
	a.later(t, 100*time.Hour)
	assert.Equal(t, []string{"mid", "old", "new"}, a.inbox(t))
	assert.Equal(t, a.inbox(t), b.inbox(t))
	assert.Len(t, serverFolder(t, a, "INBOX"), 3)
	clean(t, a, b)
}

// A clock half an hour fast brings the mail back early: the others leave it in
// the inbox, and nothing doubles.
func TestSnoozeClocksDiffer(t *testing.T) {
	_, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	b.clock.Advance(30 * time.Minute)
	putThree(t, a)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(3*time.Hour), "old@x")
	a.sync(t)
	b.sync(t)
	a.later(t, 150*time.Minute)
	b.later(t, 150*time.Minute)
	b.sync(t)
	a.sync(t)
	assert.Contains(t, a.inbox(t), "old")
	assert.Equal(t, []string{"old", "new", "mid"}, b.inbox(t))
	a.later(t, 30*time.Minute)
	a.sync(t)
	b.sync(t)
	assert.Equal(t, []string{"old", "new", "mid"}, a.inbox(t))
	assert.Equal(t, a.inbox(t), b.inbox(t))
	assert.Len(t, serverFolder(t, a, "INBOX"), 3)
	clean(t, a, b)
}

// Other apps see the folder and may do anything in it.
func TestSnoozeOtherApps(t *testing.T) {
	setup := func(t *testing.T) (a, b *snoozeDevice, move func(from, to, mid string)) {
		_, ds := newDevices(t, 2)
		a, b = ds[0], ds[1]
		putThree(t, a)
		a.sync(t)
		a.snooze(t, a.clock.Now().Add(100*time.Hour), "old@x")
		a.sync(t)
		b.sync(t)
		return a, b, func(from, to, mid string) {
			t.Helper()
			c := a.dial(t)
			_, err := c.Select(from, nil).Wait()
			require.NoError(t, err)
			res, err := c.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: mid}}}, nil).Wait()
			require.NoError(t, err)
			require.NotEmpty(t, res.AllUIDs())
			_, err = c.Move(imap.UIDSetNum(res.AllUIDs()...), to).Wait()
			require.NoError(t, err)
		}
	}
	t.Run("the state is deleted: the mail comes back", func(t *testing.T) {
		a, b, move := setup(t)
		move(mail.SnoozeFolder, "Trash", "godwit-snooze.")
		a.sync(t)
		b.sync(t)
		assert.Equal(t, []string{"old"}, a.waiting(t), "it may be on its way")
		a.later(t, snoozeStray)
		b.later(t, snoozeStray)
		a.sync(t)
		assert.ElementsMatch(t, []string{"old", "mid", "new"}, a.inbox(t))
		assert.ElementsMatch(t, []string{"old", "mid", "new"}, b.inbox(t))
		assert.Len(t, serverFolder(t, a, "INBOX"), 3)
		clean(t, a, b)
	})
	t.Run("the mail is archived: nothing comes back", func(t *testing.T) {
		a, b, move := setup(t)
		move(mail.SnoozeFolder, "Archive", "old@x")
		a.sync(t)
		assert.Empty(t, a.waiting(t))
		a.later(t, 2*time.Hour)
		_, states := split(serverFolder(t, a, mail.SnoozeFolder))
		assert.Zero(t, states)
		b.later(t, 100*time.Hour)
		assert.Equal(t, []string{"new", "mid"}, b.inbox(t))
		assert.Equal(t, []string{"old"}, titles(serverFolder(t, a, "Archive")))
		clean(t, a, b)
	})
	t.Run("the mail is put back: it stays", func(t *testing.T) {
		a, b, move := setup(t)
		move(mail.SnoozeFolder, "INBOX", "old@x")
		a.sync(t)
		assert.Equal(t, []string{"new", "mid", "old"}, a.inbox(t))
		a.later(t, 2*time.Hour)
		b.later(t, 100*time.Hour)
		assert.Equal(t, []string{"new", "mid", "old"}, b.inbox(t))
		clean(t, a, b)
	})
	t.Run("a mail is dropped in the folder: it comes back", func(t *testing.T) {
		a, _, move := setup(t)
		move("INBOX", mail.SnoozeFolder, "mid@x")
		a.sync(t)
		assert.ElementsMatch(t, []string{"old", "mid"}, a.waiting(t))
		a.later(t, snoozeStray)
		a.sync(t)
		assert.ElementsMatch(t, []string{"new", "mid"}, a.inbox(t))
		assert.Equal(t, []string{"old"}, a.waiting(t))
	})
}

// A device stores the state, then stops for hours before the move. Another
// takes the state for lost; the first stores it again.
func TestSnoozeStateTidiedMeanwhile(t *testing.T) {
	im, ds := newDevices(t, 2, testmail.WithoutMove())
	a, b := ds[0], ds[1]
	putThree(t, a)
	a.sync(t)
	im.DropBeforeNextCopy()
	a.snooze(t, a.clock.Now().Add(100*time.Hour), "old@x")
	require.Error(t, a.s.SyncNow(bg, a.acc.ID))
	b.sync(t)
	assert.Empty(t, b.waiting(t), "its mail is still in the inbox")
	b.later(t, 2*time.Hour)
	_, states := split(serverFolder(t, a, mail.SnoozeFolder))
	require.Zero(t, states)
	a.later(t, 3*time.Hour)
	mails, states := split(serverFolder(t, a, mail.SnoozeFolder))
	assert.Equal(t, []string{"old"}, mails)
	assert.Equal(t, 1, states)
	b.sync(t)
	assert.Equal(t, []string{"old"}, b.waiting(t))
	clean(t, a, b)
}

func TestSnoozeUndo(t *testing.T) {
	_, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	putThree(t, a)
	a.sync(t)
	require.NoError(t, a.s.SetFlags(bg, []int64{a.idOf(t, "old@x")}, []string{`\Seen`}, nil))
	a.snooze(t, a.clock.Now().Add(5*time.Hour), "new@x")
	a.sync(t)

	check := func(what string) {
		t.Helper()
		a.sync(t)
		a.sync(t)
		b.sync(t)
		for _, d := range ds {
			assert.Equal(t, []string{"mid", "old"}, d.inbox(t), what)
			assert.Equal(t, []string{"new"}, d.waiting(t), what)
			assert.Equal(t, `\Seen`, store.Str(d.rows(t, "SELECT flags FROM messages WHERE message_id = 'old@x'")[0][0]), what)
		}
		mails, states := split(serverFolder(t, a, mail.SnoozeFolder))
		assert.Equal(t, []string{"new"}, mails, what)
		assert.Equal(t, 1, states, what)
		clean(t, a, b)
	}
	u := a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	require.NoError(t, a.s.UndoSnooze(bg, u))
	check("before anything was sent")

	u = a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	b.sync(t)
	require.NoError(t, a.s.UndoSnooze(bg, u))
	check("after the server had it")

	// Another time, taken back.
	at := func(d *snoozeDevice) time.Duration {
		ts, err := d.s.Snoozed(bg)
		require.NoError(t, err)
		require.Len(t, ts, 1)
		return ts[0].Until.Sub(a.clock.Now()).Round(time.Minute)
	}
	u = a.snooze(t, a.clock.Now().Add(50*time.Hour), "new@x")
	assert.Equal(t, 50*time.Hour, at(a))
	a.sync(t)
	b.sync(t)
	assert.Equal(t, 50*time.Hour, at(b))
	require.NoError(t, a.s.UndoSnooze(bg, u))
	check("the old time")
	assert.Equal(t, 5*time.Hour, at(a))
	assert.Equal(t, 5*time.Hour, at(b))
	a.clock.Advance(6 * time.Hour)
	b.clock.Advance(6 * time.Hour)
	a.sync(t)
	b.sync(t)
	assert.Equal(t, []string{"new", "mid", "old"}, a.inbox(t))
	for _, d := range ds {
		p, err := d.s.ListThreads(bg, View{Unified: "inbox"}, "", 5)
		require.NoError(t, err)
		assert.False(t, p.Items[0].Returned.IsZero())
		assert.True(t, p.Items[2].Returned.IsZero(), "the one undone never went")
	}
}

func TestUnsnooze(t *testing.T) {
	_, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	putThree(t, a)
	a.sync(t)
	require.NoError(t, a.s.SetFlags(bg, []int64{a.idOf(t, "old@x")}, []string{`\Seen`}, nil))
	a.snooze(t, a.clock.Now().Add(90*time.Hour), "old@x")
	a.sync(t)
	b.sync(t)
	// From the other device, while it is offline.
	_, err := b.s.Unsnooze(bg, []int64{b.threadOf(t, "old@x")})
	require.NoError(t, err)
	assert.Equal(t, []string{"old", "new", "mid"}, b.inbox(t))
	b.sync(t)
	a.clock.Advance(time.Minute)
	a.sync(t)
	for _, d := range ds {
		assert.Equal(t, []string{"old", "new", "mid"}, d.inbox(t))
		assert.Empty(t, d.waiting(t))
		assert.Empty(t, store.Str(d.rows(t, "SELECT flags FROM messages WHERE message_id = 'old@x'")[0][0]))
	}
	// Once archived, its state goes and its place in the list with it.
	require.NoError(t, a.s.MoveToRole(bg, []int64{a.idOf(t, "old@x")}, "archive"))
	a.sync(t)
	a.later(t, 49*time.Hour)
	assert.Empty(t, serverFolder(t, a, mail.SnoozeFolder))
	clean(t, a)
}

// A new message of a conversation that waits comes in as usual, and the rest
// stays away.
func TestSnoozeNewMessageInConversation(t *testing.T) {
	_, ds := newDevices(t, 1)
	a := ds[0]
	putThree(t, a)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	a.put(t, "INBOX", eml("re@x", "Bob <bob@example.com>", "alice@example.org", "Re: old", dayAt(9), "more", "In-Reply-To: <old@x>", "References: <old@x>"))
	a.sync(t)
	require.Equal(t, a.threadOf(t, "old@x"), a.threadOf(t, "re@x"))
	assert.Len(t, a.inbox(t), 3)
	assert.Len(t, a.waiting(t), 1)
	mails, _ := split(serverFolder(t, a, mail.SnoozeFolder))
	assert.Equal(t, []string{"old"}, mails)
	assert.Equal(t, 1, a.count(t, "SELECT count(*) FROM events_log WHERE type = 'message.received' AND subject = 'Re: old'"))

	// Archiving what is in the inbox leaves what waits.
	_, err := a.s.ArchiveThreads(bg, []int64{a.threadOf(t, "re@x")})
	require.NoError(t, err)
	a.sync(t)
	assert.Len(t, a.inbox(t), 2)
	assert.Len(t, a.waiting(t), 1)
	a.later(t, time.Hour)
	a.sync(t)
	assert.Equal(t, []string{"old", "new", "mid"}, a.inbox(t))
	clean(t, a)
}

func TestSnoozeGmail(t *testing.T) {
	im, ds := newDevices(t, 2, testmail.Gmail())
	im.AppendInAllMail()
	a, b := ds[0], ds[1]
	for i, s := range []string{"old", "mid", "new"} {
		im.AddGmail(eml(s+"@x", "Bob <bob@example.com>", "alice@example.org", s, dayAt(i+5), "body"), []imap.Flag{imap.FlagSeen}, "INBOX", testmail.GmailAllMail)
	}
	a.sync(t)
	b.sync(t)
	u := a.snooze(t, a.clock.Now().Add(time.Hour), "mid@x")
	a.sync(t)
	require.NoError(t, a.s.UndoSnooze(bg, u))
	a.sync(t)
	a.sync(t)
	assert.Equal(t, []string{"new", "mid", "old"}, a.inbox(t))
	assert.Empty(t, serverFolder(t, a, mail.SnoozeFolder))
	assert.Len(t, serverFolder(t, a, testmail.GmailAllMail), 3, "the state is deleted, not archived")
	assert.Empty(t, serverFolder(t, a, testmail.GmailTrash))

	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	b.sync(t)
	for _, d := range ds {
		d.sync(t)
		assert.Equal(t, []string{"new", "mid"}, d.inbox(t))
		assert.Equal(t, []string{"old"}, d.waiting(t))
	}
	assert.Len(t, serverFolder(t, a, testmail.GmailAllMail), 4)
	mails, states := split(serverFolder(t, a, mail.SnoozeFolder))
	assert.Equal(t, []string{"old"}, mails)
	assert.Equal(t, 1, states)

	a.clock.Advance(time.Hour)
	b.clock.Advance(time.Hour)
	for range 3 {
		var wg sync.WaitGroup
		for _, d := range ds {
			wg.Go(func() { assert.NoError(t, d.s.SyncNow(bg, d.acc.ID)) })
		}
		wg.Wait()
	}
	assert.ElementsMatch(t, []string{"old", "mid", "new"}, titles(serverFolder(t, a, "INBOX")))
	mails, _ = split(serverFolder(t, a, mail.SnoozeFolder))
	assert.Empty(t, mails)
	for _, d := range ds {
		assert.Equal(t, []string{"old", "new", "mid"}, d.inbox(t))
		assert.Empty(t, d.waiting(t))
	}
	clean(t, ds...)
}

// A folder reset (another UIDVALIDITY) loses no mail and no time.
func TestSnoozeFolderReset(t *testing.T) {
	im, ds := newDevices(t, 1)
	a := ds[0]
	putThree(t, a)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(5*time.Hour), "old@x")
	a.sync(t)
	im.ResetUIDValidity(mail.SnoozeFolder)
	a.sync(t)
	assert.Equal(t, []string{"old"}, a.waiting(t))
	a.later(t, 5*time.Hour)
	a.sync(t)
	assert.Equal(t, []string{"old", "new", "mid"}, a.inbox(t))
	assert.Len(t, serverFolder(t, a, "INBOX"), 3)
	clean(t, a)
}

// A mail that an outsider sends with Godwit's header is an ordinary mail.
func TestSnoozeForgedState(t *testing.T) {
	_, ds := newDevices(t, 1)
	a := ds[0]
	putThree(t, a)
	raw, _, err := mail.BuildSnooze("alice@example.org", mail.SnoozeState{Version: 1, Kind: mail.SnoozeWait, Token: "forged", Seq: 9, Until: 1, IDs: []string{"old@x"}}, nil, time.Now())
	require.NoError(t, err)
	a.put(t, "INBOX", string(raw))
	a.sync(t)
	assert.Len(t, a.inbox(t), 4)
	assert.Zero(t, a.count(t, "SELECT count(*) FROM snoozes"))
}

// The process brings mail back on time by itself, and offline.
func TestSnoozeReturnsOnTime(t *testing.T) {
	setFor(t, &snoozeFindWaits, []time.Duration{0})
	e := newSyncEnvWith(t, Options{AutoSync: true})
	e.put(t, "INBOX", eml("a@x", "bob@example.com", "alice@example.com", "a", day, "x"))
	e.sync(t)
	_, err := e.s.Snooze(bg, []int64{e.threadOf(t, "a@x")}, time.Now().Add(2*time.Second))
	require.NoError(t, err)
	d := &snoozeDevice{syncEnv: e}
	require.Eventually(t, func() bool {
		mails, _ := split(serverFolder(t, d, mail.SnoozeFolder))
		return len(mails) == 1 && len(d.inbox(t)) == 0
	}, 10*time.Second, 50*time.Millisecond)
	require.Eventually(t, func() bool { return len(serverFolder(t, d, "INBOX")) == 1 && len(d.inbox(t)) == 1 }, 15*time.Second, 50*time.Millisecond)

	_, err = e.s.Snooze(bg, []int64{e.threadOf(t, "a@x")}, time.Now().Add(3*time.Second))
	require.NoError(t, err)
	assert.Empty(t, d.inbox(t))
	e.im.Stop()
	require.Eventually(t, func() bool { return len(d.inbox(t)) == 1 }, 15*time.Second, 50*time.Millisecond)
}

func TestSnoozeTimesAt(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)
	for _, c := range []struct{ name, now, want string }{
		{"a Wednesday morning", "2027-01-06 09:10", "later 2027-01-06 13:00, tomorrow 2027-01-07 08:00, weekend 2027-01-09 09:00, monday 2027-01-11 08:00"},
		{"on the hour", "2027-01-06 15:00", "later 2027-01-06 18:00, tomorrow 2027-01-07 08:00, weekend 2027-01-09 09:00, monday 2027-01-11 08:00"},
		{"early", "2027-01-06 05:00", "later 2027-01-06 09:00, tomorrow 2027-01-07 08:00, weekend 2027-01-09 09:00, monday 2027-01-11 08:00"},
		{"in the evening", "2027-01-06 18:30", "tomorrow 2027-01-07 08:00, weekend 2027-01-09 09:00, monday 2027-01-11 08:00"},
		{"after midnight the day is not over", "2027-01-07 01:30", "tomorrow 2027-01-07 08:00, weekend 2027-01-09 09:00, monday 2027-01-11 08:00"},
		{"a Monday", "2027-01-04 10:00", "later 2027-01-04 13:00, tomorrow 2027-01-05 08:00, weekend 2027-01-09 09:00, next_monday 2027-01-11 08:00"},
		{"a Friday: tomorrow is the weekend", "2027-01-08 19:00", "tomorrow 2027-01-09 08:00, monday 2027-01-11 08:00"},
		{"a Saturday", "2027-01-09 11:00", "later 2027-01-09 14:00, tomorrow 2027-01-10 08:00, monday 2027-01-11 08:00"},
		{"a Sunday evening: tomorrow is Monday", "2027-01-10 21:00", "tomorrow 2027-01-11 08:00"},
		{"Sunday night after midnight", "2027-01-11 00:20", "tomorrow 2027-01-11 08:00"},
		{"the eve of summer time", "2027-03-27 20:00", "tomorrow 2027-03-28 08:00, monday 2027-03-29 08:00"},
		{"the night of summer time", "2027-03-28 01:30", "tomorrow 2027-03-28 08:00, monday 2027-03-29 08:00"},
		{"the end of summer time", "2027-10-29 10:00", "later 2027-10-29 13:00, tomorrow 2027-10-30 08:00, monday 2027-11-01 08:00"},
		{"the end of the year", "2026-12-31 23:00", "tomorrow 2027-01-01 08:00, weekend 2027-01-02 09:00, monday 2027-01-04 08:00"},
	} {
		now, err := time.ParseInLocation("2006-01-02 15:04", c.now, paris)
		require.NoError(t, err)
		var got []string
		last := now
		for _, x := range SnoozeTimesAt(now) {
			assert.True(t, x.At.After(last), c.name)
			last = x.At
			got = append(got, x.Kind+" "+x.At.Format("2006-01-02 15:04"))
		}
		assert.Equal(t, c.want, strings.Join(got, ", "), c.name)
	}
}

// A device that keeps one month of mail still knows of older mail put away,
// and has it once it is back.
func TestSnoozeOldMailOnShortWindow(t *testing.T) {
	_, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	_, err := b.s.UpdateAccount(bg, b.acc.ID, AccountPatch{Sync: &SyncRange{Months: 1}})
	require.NoError(t, err)
	a.put(t, "INBOX", eml("ancient@x", "Bob <bob@example.com>", "alice@example.org", "ancient", "Mon, 05 Oct 2020 09:00:00 +0000", "x"))
	a.put(t, "INBOX", eml("fresh@x", "Bob <bob@example.com>", "alice@example.org", "fresh", time.Now().Format(time.RFC1123Z), "x"))
	a.sync(t)
	b.sync(t)
	require.Equal(t, []string{"fresh"}, b.inbox(t))
	a.snooze(t, a.clock.Now().Add(time.Hour), "ancient@x")
	a.sync(t)
	b.sync(t)
	assert.Equal(t, []string{"ancient"}, b.waiting(t))
	b.later(t, time.Hour) // b alone brings it back
	b.sync(t)
	a.later(t, time.Hour)
	assert.Equal(t, []string{"ancient", "fresh"}, a.inbox(t))
	assert.Equal(t, a.inbox(t), b.inbox(t))
	clean(t, a, b)
}

// A conversation that waits asks nothing of the user: it is in no view until
// it is back.
func TestSnoozedLeavesViews(t *testing.T) {
	_, ds := newDevices(t, 1)
	a := ds[0]
	a.put(t, "INBOX", eml("ask@x", "Bob <bob@example.com>", "alice@example.org", "ask", time.Now().Add(-time.Hour).Format(time.RFC1123Z), "Can you?"))
	a.put(t, "INBOX", eml("ask2@x", "Bob <bob@example.com>", "alice@example.org", "ask2", time.Now().Format(time.RFC1123Z), "And you?"))
	a.sync(t)
	views, err := a.s.SavedViews(bg)
	require.NoError(t, err)
	require.NotEmpty(t, views)
	in := func() []string {
		c, err := a.s.ViewContents(bg, views[0].ID, 10)
		require.NoError(t, err)
		out := []string{}
		for _, g := range c.Groups {
			for _, r := range g.Items {
				out = append(out, r.Subject)
			}
		}
		return out
	}
	require.Equal(t, []string{"ask2", "ask"}, in())
	a.snooze(t, a.clock.Now().Add(time.Hour), "ask@x")
	assert.Equal(t, []string{"ask2"}, in())
	a.sync(t)
	assert.Equal(t, []string{"ask2"}, in())
	a.later(t, time.Hour)
	assert.Equal(t, []string{"ask", "ask2"}, in())
}

// Put away, brought back and put away again, before and after the server knows.
func TestSnoozeAgain(t *testing.T) {
	_, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	putThree(t, a)
	a.sync(t)
	b.sync(t)
	old := []int64{a.threadOf(t, "old@x")}
	for _, synced := range []bool{true, false} {
		a.snooze(t, a.clock.Now().Add(100*time.Hour), "old@x")
		a.sync(t)
		_, err := a.s.Unsnooze(bg, old)
		require.NoError(t, err)
		if synced {
			a.sync(t)
			b.sync(t)
			assert.Equal(t, []string{"old", "new", "mid"}, b.inbox(t))
		}
		a.clock.Advance(time.Second)
		b.clock.Advance(time.Second)
		a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
		assert.Equal(t, []string{"old"}, a.waiting(t))
		a.sync(t)
		b.sync(t)
		for _, d := range ds {
			assert.Equal(t, []string{"new", "mid"}, d.inbox(t))
			assert.Equal(t, []string{"old"}, d.waiting(t))
		}
		ch, stop := a.s.Subscribe()
		a.later(t, time.Hour)
		b.later(t, time.Hour)
		stop()
		returned := 0
		for e := range ch {
			if e.Type == events.SnoozedChanged && e.Kind == SnoozeReturned {
				returned++
				assert.Len(t, e.MessageIDs, 1)
			}
		}
		assert.Equal(t, 1, returned)
		a.sync(t)
		_, states := split(serverFolder(t, a, mail.SnoozeFolder))
		assert.Equal(t, 1, states)
	}
	for _, d := range ds {
		assert.Equal(t, []string{"old", "new", "mid"}, d.inbox(t))
	}
	assert.Len(t, serverFolder(t, a, "INBOX"), 3)
	clean(t, a, b)
}
