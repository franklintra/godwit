package core

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The storm: the user's devices put mail away and bring it back in a random
// order, some asleep for hours, with connections cut at any step and restarts,
// while a stranger sends mail that looks like Godwit's own.
//
// GODWIT_SNOOZE_STORM is how many seeds each server gets, or which ("101-200",
// "7-7" for the one that failed). A failure logs its seed and what happened.

// stormServers are the kinds of servers, by what they can do.
var stormServers = map[string][]testmail.Option{
	"move":        nil,
	"no COPYUID":  {testmail.WithoutCOPYUID()},
	"no UIDPLUS":  {testmail.WithoutUIDPlus()},
	"copy delete": {testmail.WithoutMove()},
	"gmail":       {testmail.Gmail()},
	// With CONDSTORE a device counts what left a folder instead of listing it.
	"move condstore":        {testmail.WithCondStore()},
	"copy delete condstore": {testmail.WithoutMove(), testmail.WithCondStore()},
	"gmail condstore":       {testmail.Gmail(), testmail.WithCondStore()},
}

// stormMail is a mail: every message with its Message-ID, which the states name.
type stormMail struct {
	subject, mid, raw string
	copies            []stormCopy
	until             time.Time // of the copies that are away
	arrived, binned   int       // how many came to the inbox, and how often one may have been archived or deleted
}

// stormCopy is one of its messages and what the user did with it last.
type stormCopy struct {
	where string // inbox, away, archive or trash
	read  bool
}

// live are the indexes of the copies in the inbox or the snooze folder, or in
// one of where.
func (m *stormMail) live(where ...string) (out []int) {
	if where == nil {
		where = []string{"inbox", "away"}
	}
	for i, c := range m.copies {
		if slices.Contains(where, c.where) {
			out = append(out, i)
		}
	}
	return out
}

// put is what the user does to all that is in the inbox or waits, as a Snooze
// and an Unsnooze do.
func (m *stormMail) put(where string, until time.Time, from ...string) {
	for _, i := range m.live(from...) {
		m.copies[i].where = where
		if where == "inbox" {
			m.copies[i].read = false
		}
	}
	m.until = until
}

func (m *stormMail) clone() stormMail {
	c := *m
	c.copies = slices.Clone(m.copies)
	return c
}

type storm struct {
	t     *testing.T
	rng   *rand.Rand
	gmail bool
	moves bool // the server has MOVE
	im    *testmail.IMAP
	ds    []*snoozeDevice
	mails []*stormMail
	cuts  int // how often a server without MOVE was cut off between its two steps
	// labels are Gmail's messages, which tell where each of them is.
	labels map[string][]*testmail.GmailMessage
	log    []string
}

func (s *storm) note(format string, args ...any) { s.log = append(s.log, fmt.Sprintf(format, args...)) }

func (s *storm) one(in int) bool { return s.rng.IntN(in) == 0 }

func (s *storm) device() *snoozeDevice { return s.ds[s.rng.IntN(len(s.ds))] }

func (s *storm) name(d *snoozeDevice) int { return slices.Index(s.ds, d) }

// now is the user's watch; the devices' clocks are some minutes off.
func (s *storm) now() time.Time { return s.ds[0].clock.Now() }

func newStorm(t *testing.T, server string, seed uint64) *storm {
	im, ds := newDevices(t, 0, stormServers[server]...)
	s := &storm{t: t, rng: rand.New(rand.NewPCG(seed, 1)), gmail: strings.HasPrefix(server, "gmail"), moves: !strings.HasPrefix(server, "copy delete"), im: im, labels: map[string][]*testmail.GmailMessage{}}
	smtpAddr, _ := testmail.StartSMTP(t)
	for i := range 2 + s.rng.IntN(2) {
		clock, dir := useTestClock(t), t.TempDir()
		if i > 0 {
			clock.Advance(time.Duration(s.rng.IntN(240)-120) * time.Second)
		}
		svc, err := New(bg, Options{DataDir: dir, ImageClient: loopbackImageClient()})
		require.NoError(t, err)
		acc, err := svc.AddAccount(bg, internalInput(t, im.Addr, smtpAddr, "alice@example.org", true))
		require.NoError(t, err)
		ds = append(ds, &snoozeDevice{&syncEnv{s: svc, im: im, acc: acc, dir: dir}, clock})
	}
	s.ds = ds
	t.Cleanup(func() {
		for _, d := range s.ds {
			d.s.Close()
		}
		if t.Failed() {
			t.Logf("seed %d\n%s", seed, strings.Join(s.log, "\n"))
		}
	})
	if s.gmail {
		im.AppendInAllMail()
	}
	return s
}

// arrive delivers a mail; raw is nil for an ordinary one.
func (s *storm) arrive(mid, raw string) *stormMail {
	m := &stormMail{subject: fmt.Sprintf("m%d", len(s.mails)), mid: mid}
	if raw == "" {
		m.mid = m.subject + "@x"
		raw = s.letter(m, dayAt(1+len(s.mails)%28))
	} else {
		m.subject = mid
	}
	m.raw = raw
	s.mails = append(s.mails, m)
	s.deliver(m, raw, "inbox")
	return m
}

func (s *storm) letter(m *stormMail, date string) string {
	return delivered(eml(m.mid, "Bob <bob@example.com>", "alice@example.org", m.subject, date, "body of "+m.subject), date)
}

// deliver puts one more message of m on the server.
func (s *storm) deliver(m *stormMail, raw, where string) {
	s.note("%s arrives in the %s", m.subject, where)
	m.copies = append(m.copies, stormCopy{where: where})
	if where == "inbox" {
		m.arrived++
	}
	if !s.gmail {
		s.ds[0].put(s.t, s.folder(where), raw)
		return
	}
	in := []string{testmail.GmailAllMail}
	switch where {
	case "inbox":
		in = append(in, "INBOX")
	case "trash":
		in = []string{testmail.GmailTrash}
	}
	s.labels[m.mid] = append(s.labels[m.mid], s.im.AddGmail(raw, nil, in...))
}

// double delivers a mail once more, to any folder: byte for byte the same, or
// another with the same Message-ID, as a mailing list sends it.
func (s *storm) double() {
	m := s.mails[s.rng.IntN(len(s.mails))]
	if len(m.copies) > 2 || m.mid != m.subject+"@x" {
		return
	}
	raw := m.raw
	if s.one(3) {
		raw = s.letter(m, dayAt(1+s.rng.IntN(28)))
	}
	s.deliver(m, raw, []string{"inbox", "archive", "trash", "trash"}[s.rng.IntN(4)])
}

// forge delivers a stranger's mail that looks like a state, or a claim, about
// another.
func (s *storm) forge() {
	about := s.mails[s.rng.IntN(len(s.mails))].mid
	date := dayAt(1 + len(s.mails)%28)
	if s.one(3) {
		raw, mid, err := mail.BuildSnoozeClaim("alice@example.org", about, map[string]string{"X-Godwit-Claim": "eve"}, time.Now())
		require.NoError(s.t, err)
		if !slices.ContainsFunc(s.mails, func(m *stormMail) bool { return m.mid == mid }) {
			s.arrive(mid, delivered(string(raw), date))
		}
		return
	}
	until := []int64{1, s.now().Add(time.Hour).Unix(), 9_999_999_999}[s.rng.IntN(3)]
	raw, mid := forgedState(s.t, mail.SnoozeState{Token: fmt.Sprintf("forged%d", len(s.mails)), Seq: 9_999_999_999, Until: until, Created: until, IDs: []string{about}}, date)
	s.arrive(mid, raw)
}

// fault breaks the next sync somewhere, but refuses nothing with refusals
// false: what the server refuses to put away is back in the inbox. Nor does a
// server without MOVE refuse, when devices sync at once: with no room for a
// claim, two of them may leave two copies (ADR 0076).
func (s *storm) fault(refusals bool) {
	faults := []struct {
		name string
		on   func()
	}{
		{"cut before append", func() { s.im.DropBeforeAppend(true) }},
		{"cut after append", s.im.DropAfterNextAppend},
		{"stop after append", s.im.StopAfterNextAppend},
		{"refuse append", func() { s.im.RefuseAppend(true) }},
		{"cut before copy", s.im.DropBeforeNextCopy},
		{"cut after copy", s.im.DropAfterNextCopy},
		{"cut at expunge", s.im.DropOnNextUIDExpunge},
		{"cut before move", s.im.DropBeforeNextMove},
		{"cut after move", s.im.DropAfterNextMove},
		{"cut a fetch", func() { s.im.DropFetchAfter(s.rng.IntN(6)) }},
		{"refuse the folder", func() { s.im.RefuseSelect(mail.SnoozeFolder) }},
	}
	f := faults[s.rng.IntN(len(faults))]
	if !refusals && f.name == "refuse append" {
		return
	}
	s.note("  fault: %s", f.name)
	s.cut(f.name)
	f.on()
}

// cut counts a fault that may leave a mail twice.
func (s *storm) cut(name string) {
	if !s.moves && (name == "cut after copy" || name == "cut at expunge") {
		s.cuts++
	}
}

func (s *storm) repair() {
	s.im.ClearFaults()
	if !s.im.Running() {
		s.im.Restart()
	}
}

// talk syncs d, by one of the two calls; what goes wrong is the faults'.
func (s *storm) talk(d *snoozeDevice) {
	if s.one(3) {
		s.note("  %d sends", s.name(d))
		_ = d.s.SyncSnoozed(bg)
		return
	}
	s.note("  %d syncs", s.name(d))
	_ = d.s.SyncNow(bg, d.acc.ID)
}

func (s *storm) restart(d *snoozeDevice) {
	s.note("  %d restarts", s.name(d))
	require.NoError(s.t, d.s.Close())
	old := testClock
	testClock = Clock(d.clock)
	svc, err := New(bg, Options{DataDir: d.dir, ImageClient: loopbackImageClient()})
	testClock = old
	require.NoError(s.t, err)
	d.s = svc
}

// settle has d finish what it began, without faults.
func (s *storm) settle(d *snoozeDevice) {
	s.repair()
	for range 2 {
		require.NoError(s.t, d.s.SyncNow(bg, d.acc.ID))
	}
}

// pass lets time go by on every device.
func (s *storm) pass(by time.Duration) {
	s.note("%v pass", by)
	for _, d := range s.ds {
		d.clock.Advance(by)
	}
	for _, m := range s.mails {
		if len(m.live("away")) > 0 && !m.until.After(s.now()) {
			m.put("inbox", m.until, "away")
		}
	}
}

// wakes has d notice the time, as its timer does before any connection.
func (s *storm) wakes(d *snoozeDevice) {
	s.note("  %d wakes up", s.name(d))
	require.NoError(s.t, d.s.returnSnoozes(bg, 0))
}

// thread is the conversation of m on d, and the message of it there that is in
// one of the folders of role, 0 for none.
func (s *storm) thread(d *snoozeDevice, m *stormMail, role ...string) (thread, id int64, ok bool) {
	r := d.rows(s.t, "SELECT thread_id FROM messages WHERE message_id = ? ORDER BY id LIMIT 1", m.mid)
	if len(r) == 0 {
		return 0, 0, false
	}
	thread = store.Int(r[0][0])
	for _, role := range role {
		// In Gmail's All Mail alone when it is archived.
		if r = d.rows(s.t, `SELECT m.id FROM messages m JOIN message_locations l ON l.message_id = m.id AND l.shown JOIN folders f ON f.id = l.folder_id
			WHERE m.message_id = ? AND f.role = ? AND (f.role != 'all' OR (SELECT count(*) FROM message_locations o WHERE o.message_id = m.id AND o.shown) = 1)
			ORDER BY m.id LIMIT 1`, m.mid, role); len(r) > 0 {
			return thread, store.Int(r[0][0]), true
		}
	}
	return thread, 0, true
}

// roles are the folders on a device, by where the model has a mail.
func (s *storm) role(where string) string {
	if where == "archive" && s.gmail {
		return "all"
	}
	return map[string]string{"inbox": "inbox", "away": mailsync.RoleSnoozed, "archive": "archive", "trash": "trash"}[where]
}

// deed is one thing the user does to all of m that is in the inbox or waits, as
// d shows it. undo takes it back.
func (s *storm) deed(d *snoozeDevice, m *stormMail, what string, until time.Time) (undo func() error) {
	t := s.t
	thread, id, ok := s.thread(d, m, "inbox", mailsync.RoleSnoozed)
	require.True(t, ok)
	require.NotZero(t, id, "%s on device %d", m.subject, s.name(d))
	s.note("%d: %s %s %s", s.name(d), m.subject, what, until.Format("2 Jan 15:04"))
	switch what {
	case "away":
		u, err := d.s.Snooze(bg, []int64{thread}, until)
		require.NoError(t, err)
		return func() error { return d.s.UndoSnooze(bg, u) }
	case "inbox":
		u, err := d.s.Unsnooze(bg, []int64{thread})
		require.NoError(t, err)
		return func() error { return d.s.UndoUnsnooze(bg, u) }
	case "archive":
		require.NoError(t, d.s.MoveToRole(bg, []int64{id}, "archive"))
	case "trash":
		require.NoError(t, d.s.Delete(bg, []int64{id}))
	}
	return nil
}

// apart has the user do things to one mail on devices that do not hear of each
// other for a while: one thing, or one on each of two. Connections come back in
// any order, some after a day. What he did last holds, by his watch. Only when
// the mail had left both the inbox and the snooze folder may it stay there, and
// then the device that came too late says so.
func (s *storm) apart() {
	t := s.t
	s.repair()
	for range 2 {
		for _, d := range s.ds {
			require.NoError(t, d.s.SyncNow(bg, d.acc.ID))
		}
	}
	var m *stormMail
	for _, i := range s.rng.Perm(len(s.mails)) {
		// States name a Message-ID: with two in the lists it is not one thing.
		if c := s.mails[i]; len(c.live()) == 1 && (len(c.live("away")) == 0 || c.until.Sub(s.now()) > 4*time.Hour) {
			m = c
			break
		}
	}
	if m == nil {
		return
	}
	devices := s.rng.Perm(len(s.ds))
	x, y := s.ds[devices[0]], s.ds[devices[1]]
	type deed struct {
		where string
		until time.Time
	}
	at := m.live()[0]
	read, was := m.copies[at].read, deed{m.copies[at].where, m.until}
	m.copies[at].where = "apart"
	s.note("apart: %s, %s until %s, devices %d and %d", m.subject, was.where, was.until.Format("2 Jan 15:04"), s.name(x), s.name(y))
	pick := func() deed {
		what := []string{"away", "away", "away", "inbox", "archive", "trash"}[s.rng.IntN(6)]
		if what == "away" || what == was.where {
			return deed{"away", s.now().Add(time.Duration(90+s.rng.IntN(1500)) * time.Minute).Truncate(time.Second)}
		}
		return deed{what, time.Time{}}
	}
	minutes := func(n int) { s.pass(time.Duration(n) * time.Minute) }

	// One thing on x, perhaps; it holds unless y does another later.
	first, two := was, s.one(2)
	if two {
		next := pick()
		if undo := s.deed(x, m, next.where, next.until); undo != nil && s.one(6) {
			s.note("  undone")
			require.NoError(t, undo())
		} else {
			first = next
		}
	}
	minutes(10 + s.rng.IntN(60))

	// Another on y, perhaps told at once over a bad connection.
	told := failures(y)
	last, logins := pick(), s.im.Logins()
	undo := s.deed(y, m, last.where, last.until)
	tried, left := s.im.Logins() != logins, false // a device's first Snooze asks the server at once
	try := func() {
		if s.one(2) {
			s.fault(false)
		}
		s.talk(y)
		s.repair()
		in := s.places()[m.mid]
		tried, left = true, left || !slices.Contains(in, "INBOX") || was.where == "inbox" && slices.Contains(in, mail.SnoozeFolder)
	}
	if s.one(3) {
		try()
	}
	ends := []deed{last} // any of them
	undone := undo != nil && s.one(6)
	if undone {
		// Before any server knew, it was nothing. Later the mail is as y showed
		// it, unless the attempt told nobody.
		s.note("  undone")
		require.NoError(t, undo())
		if ends = []deed{first}; tried {
			ends = append(ends, was)
		}
	}
	minutes(6)

	// The others go on, and read the mail where they see it in the inbox.
	late := two && s.one(2)
	for range s.rng.IntN(4) {
		minutes(20 + s.rng.IntN(400))
		for _, d := range s.ds {
			if d == y || d == x && late || s.one(3) {
				continue
			}
			s.note("  %d syncs", s.name(d))
			require.NoError(t, d.s.SyncNow(bg, d.acc.ID))
			if _, id, _ := s.thread(d, m, "inbox"); id != 0 && s.one(2) {
				read = s.one(2)
				s.note("  %d: read %v", s.name(d), read)
				add, remove := []string{`\Seen`}, []string(nil)
				if !read {
					add, remove = remove, add
				}
				require.NoError(t, d.s.SetFlags(bg, []int64{id}, add, remove))
				require.NoError(t, d.s.SyncNow(bg, d.acc.ID))
			}
		}
		if s.one(3) {
			s.wakes(y)
		}
		if s.one(4) {
			try()
		}
	}
	for slices.ContainsFunc([]deed{was, first, last}, func(d deed) bool { return d.until.Sub(s.now()).Abs() < 10*time.Minute }) {
		minutes(20) // the devices' clocks differ
	}
	if s.one(3) {
		s.wakes(y)
	}
	for _, d := range append([]*snoozeDevice{y, x, y}, s.ds...) {
		s.settle(d)
	}

	// Where it is now, without the copies that nobody touched.
	places := s.places()[m.mid]
	rest := map[string]int{}
	for i, c := range m.copies {
		if i != at {
			rest[s.folder(c.where)]++
		}
	}
	places = slices.DeleteFunc(slices.Clone(places), func(f string) bool {
		rest[f]--
		return rest[f] >= 0
	})
	now := func(d deed) deed {
		if d.where == "away" && !d.until.After(s.now()) {
			d.where = "inbox"
		}
		return d
	}
	is := func(d deed) bool { return slices.Contains(places, s.folder(now(d).where)) }
	end := ends[0]
	if i := slices.IndexFunc(ends, is); i >= 0 {
		end = ends[i]
	}
	problems := told()
	if two && !undone && (first.where == "archive" || first.where == "trash") && !is(end) && is(first) {
		assert.NotEmpty(t, problems, "%s was moved to the %s, and the user is not told that it did not go to the %s", m.subject, first.where, end.where)
		end = first
	}
	m.until = end.until
	if len(ends) > 1 && end.where == "away" {
		ts, err := y.s.Snoozed(bg)
		require.NoError(t, err)
		for _, x := range ts {
			if thread, _, _ := s.thread(y, m); x.Thread.ID == thread && slices.ContainsFunc(ends, func(d deed) bool { return d.until.Equal(x.Until) }) {
				m.until = x.Until
			}
		}
	}
	m.copies[at].where = now(end).where
	if end.where == "archive" || end.where == "trash" {
		m.binned++
	}
	if !s.moves && tried && len(places) == 2 && is(end) { // cut off between the two steps, hours ago
		other := places[0]
		if other == s.folder(now(end).where) {
			other = places[1]
		}
		for _, where := range []string{"inbox", "away", "archive", "trash"} {
			if s.folder(where) == other {
				s.note("  twice now, %s", where)
				m.copies, two = append(m.copies, stormCopy{where: where}), true
				if where == "away" && end.where != "away" {
					m.until = first.until
				}
				if where == "inbox" || where == "away" {
					m.arrived++
				}
			}
		}
	}
	switch {
	case !two && !undone && last.where == "away" && was.where == "inbox" && !left:
		m.copies[at].read = read // it never left, and is as he left it elsewhere
	case !two && !undone && last.where == "away" && !tried && was.until.After(s.now()) && was.where == "away":
		m.copies[at].read = false // it was marked as it came back
	default: // as things crossed
		for _, where := range []string{"inbox", "away", "archive", "trash"} {
			if len(m.live(where)) == 0 {
				continue // perhaps there is no such folder yet
			}
			reads := s.reads(where)[m.mid]
			for _, i := range m.live(where) {
				if len(reads) > 0 {
					m.copies[i].read, reads = reads[0], reads[1:]
				}
			}
		}
	}
	s.check()
}

// acquaint has every device know the snooze folder, and some of them do their
// first Snooze, which asks the server: later ones need no connection. A device
// that has not seen the folder yet does not know that mail can be put away.
func (s *storm) acquaint() {
	m, until := s.mails[0], s.now().Add(time.Hour)
	for i, d := range s.ds {
		if i == 0 || s.one(2) {
			undo := s.deed(d, m, "away", until)
			require.NoError(s.t, undo())
			s.settle(d)
		}
	}
	s.check()
}

// doubled has the user deal with a mail of which one waits while another comes, to
// the inbox or where he never looks. He gives both another time, or has one back,
// and takes that back once the server knows. Or the time comes, over a bad
// connection. No copy says anything about another.
func (s *storm) doubled() {
	t := s.t
	d := s.device()
	s.settle(d)
	var m *stormMail
	for _, i := range s.rng.Perm(len(s.mails)) {
		if c := s.mails[i]; c.mid == c.subject+"@x" && len(c.copies) < 4 && len(c.live()) > 0 && (len(c.live("away")) == 0 || c.until.Sub(s.now()) > time.Hour) {
			m = c
			break
		}
	}
	if m == nil {
		return
	}
	later := func() time.Time {
		return s.now().Add(time.Duration(60+s.rng.IntN(900)) * time.Minute).Truncate(time.Second)
	}
	s.note("doubled: %s", m.subject)
	if len(m.live("away")) == 0 {
		until := later()
		s.deed(d, m, "away", until)
		m.put("away", until)
		s.settle(d)
	}
	raw := m.raw
	if s.one(3) {
		raw = s.letter(m, dayAt(1+s.rng.IntN(28)))
	}
	s.deliver(m, raw, []string{"inbox", "inbox", "archive", "trash"}[s.rng.IntN(4)])
	d = s.device()
	s.settle(d)

	if s.one(2) {
		was, what, until := m.clone(), "away", later()
		if s.one(3) {
			what, until = "inbox", s.now()
		}
		undo := s.deed(d, m, what, until)
		if what == "away" {
			m.put("away", until)
		} else {
			m.put("inbox", until, "away")
		}
		s.talk(d)
		s.pass(time.Minute)
		if s.one(3) {
			s.settle(d)
			return
		}
		s.note("  undone")
		require.NoError(t, undo())
		*m = was
		s.settle(d)
		return
	}
	s.pass(m.until.Sub(s.now()) + 6*time.Minute)
	d = s.device()
	s.wakes(d)
	cuts := []struct {
		name string
		on   func()
	}{
		{"cut before copy", s.im.DropBeforeNextCopy},
		{"cut after copy", s.im.DropAfterNextCopy},
		{"cut at expunge", s.im.DropOnNextUIDExpunge},
		{"cut before move", s.im.DropBeforeNextMove},
		{"cut after move", s.im.DropAfterNextMove},
	}
	cut := cuts[s.rng.IntN(len(cuts))]
	s.note("  fault: %s", cut.name)
	s.cut(cut.name)
	cut.on()
	s.talk(d)
	s.settle(d)
}

// snoozes has the user put m away on d, and perhaps take that back.
func (s *storm) snoozes(d *snoozeDevice, m *stormMail, thread int64, until time.Time) {
	was := m.clone()
	s.note("%d: %s away until %s", s.name(d), m.subject, until.Format("2 Jan 15:04"))
	u, err := d.s.Snooze(bg, []int64{thread}, until)
	if err != nil {
		s.note("  %v", err)
		return
	}
	m.put("away", until)
	if s.one(5) {
		if s.one(2) {
			s.talk(d)
		}
		s.note("  undone")
		require.NoError(s.t, d.s.UndoSnooze(bg, u))
		*m = was
	}
}

// act does one thing the user does to a mail on d. The model follows, which
// holds when d knew all there was to know.
func (s *storm) act(d *snoozeDevice) {
	t := s.t
	m := s.mails[s.rng.IntN(len(s.mails))]
	c := s.rng.IntN(len(m.copies))
	where := m.copies[c].where
	thread, id, ok := s.thread(d, m, s.role(where))
	if !ok || where != "away" && id == 0 {
		return
	}
	until := s.now().Add(time.Duration(5+s.rng.IntN(600)) * time.Minute).Truncate(time.Second)
	if id != 0 { // any of the same mails there: the model does not tell them apart
		read := strings.Contains(store.Str(d.rows(t, "SELECT flags FROM messages WHERE id = ?", id)[0][0]), `\Seen`)
		for _, i := range m.live(where) {
			if m.copies[i].read == read {
				c = i
			}
		}
	}
	switch where {
	case "inbox":
		switch s.rng.IntN(6) {
		case 0:
			s.note("%d: %s archived", s.name(d), m.subject)
			if err := d.s.MoveToRole(bg, []int64{id}, "archive"); err == nil {
				m.copies[c].where = "archive"
				m.binned++
			}
		case 1:
			s.note("%d: %s read", s.name(d), m.subject)
			require.NoError(t, d.s.SetFlags(bg, []int64{id}, []string{`\Seen`}, nil))
			m.copies[c].read = true
		case 2:
			if !s.one(3) {
				return
			}
			s.note("%d: %s deleted", s.name(d), m.subject)
			require.NoError(t, d.s.Delete(bg, []int64{id}))
			m.copies[c].where = "trash"
			m.binned++
		default:
			s.snoozes(d, m, thread, until)
		}
	case "away":
		if s.one(2) {
			s.snoozes(d, m, thread, until) // another time
			return
		}
		s.note("%d: %s back now", s.name(d), m.subject)
		was := m.clone()
		u, err := d.s.Unsnooze(bg, []int64{thread})
		require.NoError(t, err)
		m.put("inbox", s.now(), "away")
		if s.one(3) {
			if s.one(2) {
				s.talk(d)
			}
			s.note("  undone")
			require.NoError(t, d.s.UndoUnsnooze(bg, u))
			*m = was
		}
	case "archive":
		if s.one(3) {
			s.note("%d: %s to the inbox", s.name(d), m.subject)
			require.NoError(t, d.s.MoveToRole(bg, []int64{id}, "inbox"))
			m.copies[c].where = "inbox"
		}
	}
}

// meanwhile is something the user does on d while it syncs.
func (s *storm) meanwhile(d *snoozeDevice) func() {
	m := s.mails[s.rng.IntN(len(s.mails))]
	thread, _, ok := s.thread(d, m)
	if !ok {
		return func() {}
	}
	wait := time.Duration(s.rng.IntN(30)) * time.Millisecond
	until := s.now().Add(time.Duration(5+s.rng.IntN(300)) * time.Minute)
	back, undo := s.one(2), s.one(2)
	s.note("  %d: meanwhile %s, back %v, undone %v", s.name(d), m.subject, back, undo)
	return func() {
		time.Sleep(wait)
		if back {
			u, err := d.s.Unsnooze(bg, []int64{thread})
			if err == nil && undo {
				_ = d.s.UndoUnsnooze(bg, u)
			}
			return
		}
		u, err := d.s.Snooze(bg, []int64{thread}, until)
		if err == nil && undo {
			_ = d.s.UndoSnooze(bg, u)
		}
	}
}

// elsewhere does in the snooze folder what another app may.
func (s *storm) elsewhere() {
	d := s.ds[0]
	c := d.dial(s.t)
	if _, err := c.Select(mail.SnoozeFolder, nil).Wait(); err != nil {
		return // none yet
	}
	found, err := c.UIDSearch(&imap.SearchCriteria{}, nil).Wait()
	if err != nil || len(found.AllUIDs()) == 0 {
		return
	}
	uids := found.AllUIDs()
	uid := uids[s.rng.IntN(len(uids))]
	to := []string{"INBOX", s.folder("archive")}[s.rng.IntN(2)]
	s.note("another app moves a message of the folder to %s", to)
	if c.Caps().Has(imap.CapMove) {
		for _, m := range s.mails {
			m.binned++ // any of them
		}
		_, _ = c.Move(imap.UIDSetNum(uid), to).Wait()
	}
}

// folder is the server's name of where the model has a mail.
func (s *storm) folder(where string) string {
	switch {
	case where == "inbox":
		return "INBOX"
	case where == "away":
		return mail.SnoozeFolder
	case s.gmail:
		return map[string]string{"archive": testmail.GmailAllMail, "trash": testmail.GmailTrash}[where]
	}
	return map[string]string{"archive": "Archive", "trash": "Trash"}[where]
}

// places are the folders that hold each Message-ID on the server, one for each
// message; on Gmail, All Mail only for a mail that nothing else holds.
func (s *storm) places() map[string][]string {
	out := map[string][]string{}
	folders := []string{s.folder("inbox"), s.folder("away"), s.folder("trash"), s.folder("archive")}
	c := s.ds[0].dial(s.t)
	defer c.Close()
	if _, err := c.Select(mail.SnoozeFolder, nil).Wait(); err != nil {
		folders = slices.Delete(folders, 1, 2)
	}
	for mid, ms := range s.labels {
		for _, m := range ms {
			in := m.Folders()
			if len(in) > 1 {
				in = slices.DeleteFunc(in, func(f string) bool { return f == testmail.GmailAllMail })
			}
			out[mid] = append(out[mid], in...)
		}
	}
	for _, f := range folders {
		for _, m := range serverFolder(s.t, s.ds[0], f) {
			if slices.Contains(m.flags, imap.FlagDeleted) {
				continue // without UIDPLUS: gone for every device
			}
			if s.labels[m.mid] != nil && (m.delivered || !strings.HasPrefix(m.mid, "godwit-snooze.")) || s.gmail && f == testmail.GmailAllMail {
				continue
			}
			if strings.HasPrefix(m.mid, "godwit-snooze.claim.") && !m.delivered {
				m.mid += " of ours" // a stranger's may have the same Message-ID
			}
			out[m.mid] = append(out[m.mid], f)
		}
	}
	return out
}

// ours lists Godwit's own messages in the snooze folder and the Trash, but for
// Gmail's, which it empties itself.
func (s *storm) ours(places map[string][]string) []string {
	out := []string{}
	for mid, in := range places {
		if strings.HasPrefix(mid, "godwit-snooze.") && !slices.ContainsFunc(s.mails, func(m *stormMail) bool { return m.mid == mid }) {
			for _, f := range in {
				if f == mail.SnoozeFolder || f == s.folder("trash") && !s.gmail {
					out = append(out, f+" "+mid)
				}
			}
		}
	}
	return out
}

// reads are the read marks of the mail in a folder of the server.
func (s *storm) reads(where string) map[string][]bool {
	out := map[string][]bool{}
	if s.gmail { // All Mail has those of the other folders too
		for mid, ms := range s.labels {
			for _, m := range ms {
				if in := m.Folders(); slices.Contains(in, s.folder(where)) && (where != "archive" || len(in) == 1) {
					out[mid] = append(out[mid], m.Seen())
				}
			}
		}
		return out
	}
	for _, m := range serverFolder(s.t, s.ds[0], s.folder(where)) {
		if !slices.Contains(m.flags, imap.FlagDeleted) {
			out[m.mid] = append(out[m.mid], slices.Contains(m.flags, imap.FlagSeen))
		}
	}
	return out
}

// check compares the server and every device with what the user did.
func (s *storm) check() {
	t := s.t
	s.repair()
	for range 3 {
		for _, d := range s.ds {
			require.NoError(t, d.s.SyncNow(bg, d.acc.ID))
		}
	}
	s.note("check")
	places, reads := s.places(), s.reads("inbox")
	waiting := map[string]int64{}
	for _, m := range s.mails {
		if d := m.until.Sub(s.now()).Abs(); len(m.live()) > 0 && d < 5*time.Minute {
			continue // a device whose clock is off may think otherwise
		}
		var want, roles []string
		var read []bool
		for _, c := range m.copies {
			want = append(want, s.folder(c.where))
			if c.where == "inbox" {
				read = append(read, c.read)
			}
			if r := s.role(c.where); r != "all" {
				roles = append(roles, r)
			}
		}
		ok := s.same(want, places[m.mid], "%s on the server", m.subject)
		ok = s.same(read, reads[m.mid], "%s read", m.subject) && ok
		if len(m.live("away")) > 0 {
			waiting[m.mid] = m.until.Unix()
		}
		for _, d := range s.ds {
			r := d.rows(t, "SELECT f.role FROM message_locations l JOIN folders f ON f.id = l.folder_id JOIN messages m ON m.id = l.message_id WHERE m.message_id = ? AND l.shown AND f.role != 'all'", m.mid)
			var in []string
			for _, v := range r {
				in = append(in, store.Str(v[0]))
			}
			ok = s.same(roles, in, "%s on device %d", m.subject, s.name(d)) && ok
		}
		if !ok {
			s.rows(m.mid)
		}
	}
	for _, d := range s.ds {
		ts, err := d.s.Snoozed(bg)
		require.NoError(t, err)
		for _, x := range ts {
			mid := store.Str(d.rows(t, "SELECT message_id FROM messages WHERE thread_id = ?", x.Thread.ID)[0][0])
			if want, ok := waiting[mid]; ok {
				assert.Equal(t, want, x.Until.Unix(), "%s on device %d", mid, s.name(d))
			}
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

// same compares two lists in any order, on one line.
func (s *storm) same(want, got any, format string, args ...any) bool {
	if assert.ElementsMatch(new(quiet), want, got) {
		return true
	}
	s.t.Errorf("%s: %v, and it must be %v", fmt.Sprintf(format, args...), got, want)
	return false
}

type quiet struct{}

func (*quiet) Errorf(string, ...any) {}

// end lets every time come, and then the months after which no state is of
// use, and checks what must hold whatever happened: each mail is on the server
// once and none still waits, every device shows what the server has, no mail
// was taken for a state nor a state for mail, and nothing of Godwit's is left.
// With twice, a mail may be there twice: without MOVE, one device copies a mail
// before it deletes it, and may be cut off there as another moves the same.
func (s *storm) end(twice bool) {
	t := s.t
	s.repair()
	if !s.moves { // the claims of devices that were cut off hold no more
		setFor(t, &mailsync.ClaimLease, 0)
		time.Sleep(time.Second)
	}
	round := func(by time.Duration, n int) {
		s.pass(by)
		for range n {
			for _, d := range s.ds {
				require.NoError(t, d.s.SyncNow(bg, d.acc.ID))
			}
		}
	}
	round(0, 2)
	round(30*time.Hour, 3)
	round(snoozeStray+time.Minute, 2)
	round(snoozeStray+time.Minute, 2)
	places := s.places()
	inbox := []string{}
	for _, m := range serverFolder(t, s.ds[0], "INBOX") {
		if !slices.Contains(m.flags, imap.FlagDeleted) {
			inbox = append(inbox, m.mid)
		}
	}
	copies := 0
	for _, m := range s.mails {
		in, n := places[m.mid], len(m.copies)
		copies += len(in)
		if !twice {
			assert.Len(t, in, n, "%s is on the server as often as it came", m.subject)
		}
		assert.GreaterOrEqual(t, len(in), n, "%s is on the server", m.subject)
		assert.LessOrEqual(t, len(in), 2*n+s.cuts, "%s is on the server", m.subject)
		assert.NotContains(t, in, mail.SnoozeFolder, "%s is hidden", m.subject)
		// A copy elsewhere is no reason to keep one from the inbox.
		back := 0
		for _, f := range in {
			if f == "INBOX" {
				back++
			}
		}
		assert.GreaterOrEqual(t, back, m.arrived-m.binned, "%s is in the inbox", m.subject)
	}
	for _, d := range s.ds {
		shown := []string{}
		for _, r := range d.rows(t, "SELECT m.message_id FROM messages m JOIN message_locations l ON l.message_id = m.id AND l.shown JOIN folders f ON f.id = l.folder_id WHERE f.role = 'inbox' AND "+notPurgedCond) {
			shown = append(shown, store.Str(r[0]))
		}
		assert.ElementsMatch(t, inbox, shown, "device %d", s.name(d))
		assert.Empty(t, d.waiting(t), "device %d", s.name(d))
		assert.Zero(t, d.count(t, "SELECT count(*) FROM ops WHERE state IN ('pending', 'awaiting_claim')"), "device %d", s.name(d))
		for _, m := range s.mails {
			assert.Equal(t, len(places[m.mid]), d.count(t, "SELECT count(*) FROM messages m WHERE m.message_id = ? AND "+notPurgedCond, m.mid), "%s on device %d", m.subject, s.name(d))
		}
		// One that another app moved to the inbox shows there, as anything does.
		assert.Equal(t, copies, d.count(t, `SELECT count(*) FROM messages m WHERE `+notPurgedCond+` AND NOT (m.message_id LIKE 'godwit-snooze.%' AND m.message_id NOT LIKE '%forged%'
			AND m.message_id NOT LIKE '%.claim.%' AND EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id WHERE l.message_id = m.id AND f.role = 'inbox'))`),
			"a state is no mail on device %d", s.name(d))
	}
	if t.Failed() {
		for _, m := range s.mails {
			s.rows(m.mid)
		}
		return
	}
	round(snoozeKept, 2)
	round(25*time.Hour, 2)
	assert.Empty(t, s.ours(s.places()), "nothing of Godwit's is left on the server")
	left := s.places()
	for _, m := range s.mails {
		assert.Len(t, left[m.mid], len(places[m.mid]), "%s is still there", m.subject)
	}
}

// rows logs what each device keeps of a mail that is not as it must be.
func (s *storm) rows(mid string) {
	for _, d := range s.ds {
		if d.count(s.t, "SELECT count(*) FROM messages WHERE message_id = ?", mid) == 0 {
			s.note("device %d, %s: none; folders %v, changes of mail gone %v", s.name(d), mid,
				d.rows(s.t, "SELECT id, name, cursor, snapshot_needed FROM folders ORDER BY id"),
				d.rows(s.t, "SELECT id, kind, state, attempts, src_folder_id, dst_folder_id, payload, last_error FROM ops WHERE message_id IS NULL ORDER BY id DESC LIMIT 12"))
		}
		for _, r := range d.rows(s.t, "SELECT id FROM messages WHERE message_id = ?", mid) {
			s.note("device %d, %s, row %v: at %v, changes %v", s.name(d), mid, r[0],
				d.rows(s.t, "SELECT f.name, l.shown, l.server_ref, m.flags FROM message_locations l JOIN folders f ON f.id = l.folder_id JOIN messages m ON m.id = l.message_id WHERE l.message_id = ?", r[0]),
				d.rows(s.t, "SELECT id, kind, state, attempts, src_folder_id, dst_folder_id, payload, last_error FROM ops WHERE message_id = ? ORDER BY id DESC LIMIT 8", r[0]))
		}
	}
}

func stormSeeds(t *testing.T, n int) []uint64 {
	first, last := 1, n
	if v := os.Getenv("GODWIT_SNOOZE_STORM"); v != "" {
		from, to, ranged := strings.Cut(v, "-")
		var err error
		if !ranged {
			from, to = "1", v
		}
		first, err = strconv.Atoi(from)
		require.NoError(t, err)
		last, err = strconv.Atoi(to)
		require.NoError(t, err)
	}
	var seeds []uint64
	for i := first; i <= last; i++ {
		seeds = append(seeds, uint64(i))
	}
	return seeds
}

func eachStorm(t *testing.T, seeds int, run func(s *storm)) {
	for server := range stormServers {
		t.Run(server, func(t *testing.T) {
			for _, seed := range stormSeeds(t, seeds) {
				t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
					s := newStorm(t, server, seed)
					for range 4 + s.rng.IntN(4) {
						s.arrive("", "")
					}
					s.check()
					run(s)
				})
			}
		})
	}
}

// The user picks up one device after the other, and each has read what the
// others did before he touches it; the rest sleep, wake up late and act on what
// they knew. Every mail is then exactly where he put it, as he left it.
func TestSnoozeStormInOrder(t *testing.T) {
	eachStorm(t, 1, func(s *storm) {
		s.acquaint()
		for range 30 {
			if s.one(3) {
				s.pass(time.Duration(1+s.rng.IntN(150)) * time.Minute)
			}
			if s.one(8) {
				s.arrive("", "")
			}
			if s.one(8) {
				s.forge()
			}
			if s.one(6) {
				s.double()
			}
			for range s.rng.IntN(3) { // a sleeper
				d := s.device()
				s.wakes(d)
				if s.one(2) {
					s.fault(true)
				}
				s.talk(d)
				if s.one(4) {
					s.restart(d)
				}
				s.settle(d)
			}
			switch s.rng.IntN(10) {
			case 0, 1:
				s.apart()
			case 2, 3:
				s.doubled()
			}
			d := s.device()
			s.settle(d)
			s.act(d)
			if s.one(3) {
				s.fault(false)
				s.talk(d)
				s.repair()
			}
			if s.one(6) {
				s.restart(d)
			}
			s.settle(d)
			if s.one(6) {
				s.check()
			}
		}
		s.check()
		s.end(false)
	})
}

// The devices do anything at any time, also at once and without knowing of each
// other, and other apps reach into the folder.
func TestSnoozeStorm(t *testing.T) {
	eachStorm(t, 1, func(s *storm) {
		for range 50 {
			switch s.rng.IntN(12) {
			case 0, 1:
				s.pass(time.Duration(1+s.rng.IntN(150)) * time.Minute)
			case 2:
				switch s.rng.IntN(3) {
				case 0:
					s.forge()
				case 1:
					s.double()
				default:
					s.arrive("", "")
				}
			case 3:
				s.wakes(s.device())
			case 4:
				s.repair()
				s.restart(s.device())
			case 5:
				s.repair()
				switch s.rng.IntN(6) {
				case 0, 1:
					s.elsewhere()
				case 2:
					s.note("the server numbers the folder anew")
					s.im.ResetUIDValidity(mail.SnoozeFolder)
				}
			case 6, 7:
				s.repair()
				if s.one(2) {
					s.fault(s.moves)
				}
				s.note("all at once")
				var wg sync.WaitGroup
				for _, d := range s.ds {
					wg.Go(func() { _ = d.s.SyncNow(bg, d.acc.ID) })
					if s.one(3) {
						wg.Go(func() { _ = d.s.SyncSnoozed(bg) })
					}
					if s.one(3) {
						wg.Go(s.meanwhile(d))
					}
				}
				wg.Wait()
			case 8:
				s.repair()
				if s.one(2) {
					s.fault(true)
				}
				s.talk(s.device())
			default:
				s.act(s.device())
			}
			if !s.im.Running() {
				s.im.Restart()
			}
		}
		s.end(!s.moves)
	})
}
