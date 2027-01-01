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
}

// stormMail is a mail and what the user did with it last.
type stormMail struct {
	subject, mid string
	where        string // inbox, away, archive or trash
	until        time.Time
	read         bool
}

type storm struct {
	t     *testing.T
	rng   *rand.Rand
	gmail bool
	moves bool // the server has MOVE
	im    *testmail.IMAP
	ds    []*snoozeDevice
	mails []*stormMail
	log   []string
}

func (s *storm) note(format string, args ...any) { s.log = append(s.log, fmt.Sprintf(format, args...)) }

func (s *storm) one(in int) bool { return s.rng.IntN(in) == 0 }

func (s *storm) device() *snoozeDevice { return s.ds[s.rng.IntN(len(s.ds))] }

func (s *storm) name(d *snoozeDevice) int { return slices.Index(s.ds, d) }

// now is the user's watch; the devices' clocks are some minutes off.
func (s *storm) now() time.Time { return s.ds[0].clock.Now() }

func newStorm(t *testing.T, server string, seed uint64) *storm {
	im, ds := newDevices(t, 0, stormServers[server]...)
	s := &storm{t: t, rng: rand.New(rand.NewPCG(seed, 1)), gmail: server == "gmail", moves: server != "copy delete", im: im}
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
	m := &stormMail{subject: fmt.Sprintf("m%d", len(s.mails)), mid: mid, where: "inbox"}
	if raw == "" {
		m.mid = m.subject + "@x"
		raw = delivered(eml(m.mid, "Bob <bob@example.com>", "alice@example.org", m.subject, dayAt(1+len(s.mails)%28), "body of "+m.subject), dayAt(1+len(s.mails)%28))
	} else {
		m.subject = mid
	}
	if s.gmail {
		s.im.AddGmail(raw, nil, "INBOX", testmail.GmailAllMail)
	} else {
		s.ds[0].put(s.t, "INBOX", raw)
	}
	s.mails = append(s.mails, m)
	s.note("%s arrives", m.subject)
	return m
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
	f.on()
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
		if m.where == "away" && !m.until.After(s.now()) {
			m.where, m.read = "inbox", false
		}
	}
}

// wakes has d notice the time, as its timer does before any connection.
func (s *storm) wakes(d *snoozeDevice) {
	s.note("  %d wakes up", s.name(d))
	require.NoError(s.t, d.s.returnSnoozes(bg, 0))
}

func (s *storm) ids(d *snoozeDevice, m *stormMail) (id, thread int64, ok bool) {
	r := d.rows(s.t, "SELECT id, thread_id FROM messages WHERE message_id = ? ORDER BY id LIMIT 1", m.mid)
	if len(r) == 0 {
		return 0, 0, false
	}
	return store.Int(r[0][0]), store.Int(r[0][1]), true
}

// act does one thing the user does to a mail on d. The model follows, which
// holds when d knew all there was to know.
func (s *storm) act(d *snoozeDevice) {
	t := s.t
	m := s.mails[s.rng.IntN(len(s.mails))]
	id, thread, ok := s.ids(d, m)
	if !ok {
		return
	}
	was := *m
	until := s.now().Add(time.Duration(5+s.rng.IntN(600)) * time.Minute).Truncate(time.Second)
	snooze := func() {
		s.note("%d: %s away until %s", s.name(d), m.subject, until.Format("15:04"))
		u, err := d.s.Snooze(bg, []int64{thread}, until)
		if err != nil {
			s.note("  %v", err)
			return
		}
		m.where, m.until = "away", until
		if s.one(5) {
			if s.one(2) {
				s.talk(d)
			}
			s.note("  undone")
			require.NoError(t, d.s.UndoSnooze(bg, u))
			*m = was
		}
	}
	switch m.where {
	case "inbox":
		switch s.rng.IntN(6) {
		case 0:
			s.note("%d: %s archived", s.name(d), m.subject)
			if err := d.s.MoveToRole(bg, []int64{id}, "archive"); err == nil {
				m.where = "archive"
			}
		case 1:
			s.note("%d: %s read", s.name(d), m.subject)
			require.NoError(t, d.s.SetFlags(bg, []int64{id}, []string{`\Seen`}, nil))
			m.read = true
		case 2:
			if !s.one(3) {
				return
			}
			s.note("%d: %s deleted", s.name(d), m.subject)
			require.NoError(t, d.s.Delete(bg, []int64{id}))
			m.where = "trash"
		default:
			snooze()
		}
	case "away":
		if s.one(2) {
			snooze() // another time
			return
		}
		s.note("%d: %s back now", s.name(d), m.subject)
		u, err := d.s.Unsnooze(bg, []int64{thread})
		require.NoError(t, err)
		m.where, m.read = "inbox", false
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
			m.where = "inbox"
		}
	}
}

// meanwhile is something the user does on d while it syncs.
func (s *storm) meanwhile(d *snoozeDevice) func() {
	m := s.mails[s.rng.IntN(len(s.mails))]
	_, thread, ok := s.ids(d, m)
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
	to := []string{"INBOX", s.archive()}[s.rng.IntN(2)]
	s.note("another app moves a message of the folder to %s", to)
	if c.Caps().Has(imap.CapMove) {
		_, _ = c.Move(imap.UIDSetNum(uid), to).Wait()
	}
}

func (s *storm) archive() string {
	if s.gmail {
		return testmail.GmailAllMail
	}
	return "Archive"
}

func (s *storm) trash() string {
	if s.gmail {
		return testmail.GmailTrash
	}
	return "Trash"
}

// places are the folders that hold each Message-ID on the server; on Gmail,
// All Mail only when nothing else does.
func (s *storm) places() map[string][]string {
	out := map[string][]string{}
	folders := []string{"INBOX", mail.SnoozeFolder, s.trash(), s.archive()}
	c := s.ds[0].dial(s.t)
	defer c.Close()
	if _, err := c.Select(mail.SnoozeFolder, nil).Wait(); err != nil {
		folders = slices.Delete(folders, 1, 2)
	}
	for _, f := range folders {
		for _, m := range serverFolder(s.t, s.ds[0], f) {
			if slices.Contains(m.flags, imap.FlagDeleted) {
				continue // without UIDPLUS: gone for every device
			}
			if s.gmail && f == testmail.GmailAllMail && len(out[m.mid]) == 1 {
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
				if f == mail.SnoozeFolder || f == s.trash() && !s.gmail {
					out = append(out, f+" "+mid)
				}
			}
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
	at := map[string]string{"inbox": "INBOX", "away": mail.SnoozeFolder, "archive": s.archive(), "trash": s.trash()}
	places := s.places()
	flags := map[string]bool{}
	for _, m := range serverFolder(t, s.ds[0], "INBOX") {
		flags[m.mid] = slices.Contains(m.flags, imap.FlagSeen)
	}
	waiting := map[string]int64{}
	for _, m := range s.mails {
		if d := m.until.Sub(s.now()).Abs(); m.where != "archive" && m.where != "trash" && d < 5*time.Minute {
			continue // a device whose clock is off may think otherwise
		}
		assert.Equal(t, []string{at[m.where]}, places[m.mid], "%s on the server", m.subject)
		if m.where == "inbox" {
			assert.Equal(t, m.read, flags[m.mid], "%s read", m.subject)
		}
		if m.where == "away" {
			waiting[m.mid] = m.until.Unix()
		}
		for _, d := range s.ds {
			r := d.rows(t, "SELECT f.role FROM message_locations l JOIN folders f ON f.id = l.folder_id JOIN messages m ON m.id = l.message_id WHERE m.message_id = ? AND l.shown AND f.role != 'all'", m.mid)
			var in []string
			for _, v := range r {
				in = append(in, store.Str(v[0]))
			}
			want := []string{map[string]string{"inbox": "inbox", "away": "snoozed", "archive": "archive", "trash": "trash"}[m.where]}
			if m.where == "archive" && s.gmail {
				want = nil
			}
			assert.Equal(t, want, in, "%s on device %d", m.subject, s.name(d))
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
	round(12*time.Hour, 3)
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
		copies += len(places[m.mid])
		if !twice || len(places[m.mid]) != 2 {
			assert.Len(t, places[m.mid], 1, "%s is on the server once", m.subject)
		}
		assert.NotContains(t, places[m.mid], mail.SnoozeFolder, "%s is hidden", m.subject)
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
				if s.one(2) {
					s.forge()
				} else {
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
