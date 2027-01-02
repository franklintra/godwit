package core

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
)

// The storm: the user's devices write, delete and send drafts and change
// settings in a random order, with clocks that are wrong, offline for hours,
// with answers and requests that get lost, and devices that stop at any step
// and start again. In each second storm devices leave the account too, or are
// removed, and come back. In the end every device has the same; each word that was
// written is in a draft, in a mail that left, or was deleted by someone who
// could see it; and no draft left twice.
//
// GODWIT_SYNC_STORM is how many seeds, or which ("101-200", "7-7" for the one
// that failed). A failure logs its seed and what happened. The names of the
// records come from random keys, so a seed that failed may need a few runs.

type syncStorm struct {
	t     *testing.T
	e     *accountTest
	rng   *rand.Rand
	ds    []*device
	words int
	// gone are the words that the user deleted, with a draft where he saw them.
	gone map[string]bool
	// asked are the words of the mails that the user sent after Godwit told
	// him that another device may have: two of them may be out.
	asked map[string]bool
	// out are the devices that left, or that another one removed.
	out map[*device]bool
	log []string
}

func (s *syncStorm) note(format string, args ...any) {
	s.log = append(s.log, fmt.Sprintf(format, args...))
}

// report says what happened in a storm that failed, and what each device knows
// of the records that matter.
func (s *syncStorm) report(seed uint64) {
	if !s.t.Failed() {
		return
	}
	s.t.Logf("seed %d\n%s", seed, strings.Join(s.log, "\n"))
	for _, d := range s.ds {
		s.t.Log(d.name, "is", d.s.syncDevice())
		rows, _ := d.s.db.Query(bg, `SELECT substr(id, 1, 6), kind, name, local_id, version, base, gone, applied, substr(seen, 1, 6), substr(changed, 1, 6), pushes, substr(pushed, 1, 6),
			outbox_id, leave, held, substr(data, 1, 300) FROM sync_records WHERE kind != 'setting' OR changed != seen ORDER BY kind, id`)
		for _, v := range rows.Values {
			s.t.Log(d.name, fmt.Sprintf("%v", v))
		}
	}
}

func (s *syncStorm) one(in int) bool { return s.rng.IntN(in) == 0 }

var wordRE = regexp.MustCompile(`w\d+w`)

func wordsOf(text string) []string { return wordRE.FindAllString(text, -1) }

// word is one that nobody wrote before.
func (s *syncStorm) word() string { s.words++; return fmt.Sprintf("w%dw", s.words) }

// pick is one of d's drafts that the user can write in, if any.
func (s *syncStorm) pick(d *device) (Draft, bool) {
	l := slices.DeleteFunc(d.drafts(), func(dr Draft) bool { return dr.SendingFrom != "" })
	if len(l) == 0 {
		return Draft{}, false
	}
	return l[s.rng.IntN(len(l))], true
}

func (s *syncStorm) writes(d *device) {
	dr, ok := s.pick(d)
	w := s.word()
	if !ok || s.one(4) {
		s.note("%s writes %s", d.name, w)
		dr = d.write("s"+w, w)
	} else {
		s.note("%s adds %s to %s (%v)", d.name, w, dr.Subject, wordsOf(dr.HTML))
		dr = d.edit(dr, dr.HTML+"<p>"+w+"</p>")
	}
	if s.one(5) {
		s.note("  and a file")
		p := s.t.TempDir() + "/f"
		require.NoError(s.t, os.WriteFile(p, []byte(w), 0o600))
		_, err := d.s.AddAttachment(bg, dr.ID, p, false)
		require.NoError(s.t, err)
	}
}

func (s *syncStorm) deletes(d *device) {
	dr, ok := s.pick(d)
	if !ok {
		return
	}
	s.note("%s deletes %s (%v)", d.name, dr.Subject, wordsOf(dr.HTML))
	require.NoError(s.t, d.s.DeleteDraft(bg, dr.ID))
	for _, w := range wordsOf(dr.HTML) {
		s.gone[w] = true
	}
}

func (s *syncStorm) sends(d *device) {
	dr, ok := s.pick(d)
	if !ok {
		return
	}
	s.note("%s sends %s (%v)", d.name, dr.Subject, wordsOf(dr.HTML))
	d.send(dr)
}

// duel has two devices send one draft before they hear of each other.
func (s *syncStorm) duel() {
	i := s.rng.Perm(len(s.ds))
	a, b := s.ds[i[0]], s.ds[i[1]]
	dr, ok := s.pick(a)
	if !ok {
		return
	}
	for _, other := range b.drafts() {
		if other.Subject == dr.Subject && other.HTML == dr.HTML && other.SendingFrom == "" {
			s.note("%s and %s send %s (%v)", a.name, b.name, dr.Subject, wordsOf(dr.HTML))
			a.send(dr)
			b.send(other)
			if s.one(2) {
				s.posts(a)
			}
			s.posts(b)
			return
		}
	}
}

// outbox has the user look at d's outbox: he undoes, or answers what it asks.
func (s *syncStorm) outbox(d *device) {
	for _, it := range d.outbox() {
		switch {
		case it.State == "queued" && s.one(3):
			s.note("%s undoes %s", d.name, it.Subject)
			_ = d.s.CancelOutbox(bg, it.ID)
		case it.State == "failed" && it.Failure != nil && it.Failure.Reason == OutboxUnconfirmed:
			action := []string{"edit", "resend"}[s.rng.IntN(2)]
			s.note("%s is asked about %s: %s", d.name, it.Subject, action)
			if action == "resend" || s.out[d] { // out, the draft he edits is one of two
				for _, w := range s.itemWords(d, it.ID) {
					s.asked[w] = true
				}
			}
			require.NoError(s.t, d.s.ResolveOutbox(bg, it.ID, action))
		}
	}
}

func (s *syncStorm) itemWords(d *device, item int64) []string {
	rows, err := d.s.db.Query(bg, "SELECT raw_path FROM outbox WHERE id = ?", item)
	require.NoError(s.t, err)
	raw, err := os.ReadFile(store.Str(rows.Values[0][0]))
	require.NoError(s.t, err)
	return wordsOf(string(raw))
}

func (s *syncStorm) takes(d *device) {
	for _, dr := range d.drafts() {
		if dr.SendingFrom == "" || d.net.down {
			continue
		}
		s.note("%s takes %s back from %s (started %v)", d.name, dr.Subject, dr.SendingFrom, dr.SendingStarted)
		err := d.s.TakeDraftBack(bg, dr.ID)
		s.note("  %v", err)
		if err == nil && dr.SendingStarted {
			for _, w := range wordsOf(dr.HTML) {
				s.asked[w] = true
			}
		}
		return
	}
}

func (s *syncStorm) sets(d *device) {
	switch s.rng.IntN(6) {
	case 0, 1:
		d.settings(func(st *Settings) {
			switch s.rng.IntN(3) {
			case 0:
				st.CollapseQuotes = !st.CollapseQuotes
			case 1:
				st.ThreadCollapseThreshold = 2 + s.rng.IntN(50)
			default:
				st.LabelDisplay = []string{LabelDisplayBoth, LabelDisplayIcon, LabelDisplayText}[s.rng.IntN(3)]
			}
		})
		s.note("%s sets", d.name)
	case 2:
		name := fmt.Sprintf("label %d", s.rng.IntN(6))
		_, err := d.s.CreateLabel(bg, LabelInput{Name: name, Color: "red", Icon: "team"})
		s.note("%s makes %s: %v", d.name, name, err)
	case 3:
		l, err := d.s.ListLabels(bg)
		require.NoError(s.t, err)
		if len(l) == 0 {
			return
		}
		x := l[s.rng.IntN(len(l))]
		if s.one(3) {
			s.note("%s deletes the label %s", d.name, x.Name)
			require.NoError(s.t, d.s.DeleteLabel(bg, x.ID))
			return
		}
		name := fmt.Sprintf("label %d", s.rng.IntN(6))
		_, err = d.s.UpdateLabel(bg, x.ID, LabelInput{Name: name, Color: LabelColors[s.rng.IntN(len(LabelColors))], Icon: "team"})
		s.note("%s names the label %s %s: %v", d.name, x.Name, name, err)
	case 4:
		l, err := d.s.ListLabels(bg)
		require.NoError(s.t, err)
		ids := []int64{}
		for _, i := range s.rng.Perm(len(l)) {
			ids = append(ids, l[i].ID)
		}
		s.note("%s orders the labels", d.name)
		require.NoError(s.t, d.s.ReorderLabels(bg, ids))
	default:
		addr := fmt.Sprintf("p%d@example.com", s.rng.IntN(5))
		if s.one(3) {
			require.NoError(s.t, d.s.UntrustImageSender(bg, addr))
		} else {
			require.NoError(s.t, d.s.TrustImageSender(bg, addr))
		}
		s.note("%s trusts or not %s", d.name, addr)
	}
}

// talks exchanges over a bad network: each request may get lost, or its answer.
func (s *syncStorm) talks(d *device) {
	bad := s.rng.IntN(3)
	d.net.fault = func(*http.Request) (bool, bool) { return bad > 0 && s.one(4), bad > 1 && s.one(5) }
	err := d.s.SyncAccountNow(bg)
	d.net.fault = nil
	s.note("%s talks: %v", d.name, err)
}

func (s *syncStorm) posts(d *device) {
	bad := s.rng.IntN(3)
	d.net.fault = func(*http.Request) (bool, bool) { return bad > 0 && s.one(4), bad > 1 && s.one(5) }
	d.clock.Advance(time.Duration(s.rng.IntN(20)) * time.Second)
	err := d.s.SyncNow(bg, d.acc.ID)
	d.net.fault = nil
	s.note("%s posts: %v; %d mails are out", d.name, err, len(s.e.inbox.Messages()))
}

// stops ends a device wherever it is: what it was doing fails at a random
// request, and then it starts anew from its disk.
func (s *syncStorm) stops(d *device) {
	if s.one(2) { // in the middle of an exchange
		left := s.rng.IntN(4)
		d.net.fault = func(*http.Request) (bool, bool) { left--; return left == 0, left < 0 }
		_ = d.s.SyncAccountNow(bg)
		d.net.fault = nil
	}
	s.note("%s stops and starts", d.name)
	require.NoError(s.t, d.s.Close())
	d.start()
}

// in is a device other than d that can speak for the account, if any.
func (s *syncStorm) in(d *device) *device {
	for _, i := range s.rng.Perm(len(s.ds)) {
		if o := s.ds[i]; o != d && !s.out[o] && !o.net.down {
			return o
		}
	}
	return nil
}

// leaves takes d out of the account, or has another device do it. What d has
// is the user's twice from then on, but for what is in d's outbox.
func (s *syncStorm) leaves(d *device) {
	o := s.in(d)
	if s.out[d] || o == nil {
		return
	}
	queued := map[string]bool{}
	for _, it := range d.outbox() {
		if it.State == "queued" {
			for _, w := range s.itemWords(d, it.ID) {
				queued[w] = true
			}
		}
	}
	for _, dr := range d.drafts() {
		for _, w := range wordsOf(dr.HTML) {
			s.asked[w] = s.asked[w] || !queued[w]
		}
	}
	if s.one(2) {
		bad := s.rng.IntN(3)
		d.net.fault = func(*http.Request) (bool, bool) { return bad > 0 && s.one(4), bad > 1 && s.one(5) }
		require.NoError(s.t, d.s.LeaveSyncAccount(bg))
		d.net.fault = nil
		s.note("%s leaves, offline: %v", d.name, d.net.down)
	} else {
		err := o.s.RemoveSyncDevice(bg, d.s.syncDevice())
		s.note("%s removes %s: %v", o.name, d.name, err)
		require.NoError(s.t, err)
	}
	s.out[d] = true
}

func (s *syncStorm) returns(d *device) {
	o := s.in(d)
	if !s.out[d] || o == nil || d.net.down {
		return
	}
	if d.s.syncDevice() != "" { // it may not know yet
		require.ErrorIs(s.t, d.s.SyncAccountNow(bg), ErrSyncAccountRevoked)
	}
	inv, err := o.s.InviteSyncDevice(bg, false)
	require.NoError(s.t, err)
	d.join(inv.URL, inv.Key)
	s.note("%s comes back, asked by %s", d.name, o.name)
	delete(s.out, d)
}

func (s *syncStorm) step() {
	d := s.ds[s.rng.IntN(len(s.ds))]
	if s.out != nil && s.one(12) {
		if s.out[d] {
			s.returns(d)
		} else {
			s.leaves(d)
		}
		return
	}
	d.clock.Advance(time.Duration(s.rng.IntN(5)) * time.Second)
	switch n := s.rng.IntN(20); {
	case n < 5:
		s.writes(d)
	case n < 6:
		s.deletes(d)
	case n < 7:
		s.sends(d)
	case n < 8:
		s.duel()
	case n < 11:
		s.posts(d)
	case n < 15:
		s.talks(d)
	case n < 16:
		s.sets(d)
	case n < 17:
		s.outbox(d)
	case n < 18:
		s.takes(d)
	case n < 19:
		d.net.cut(!d.net.down)
		s.note("%s is offline: %v", d.name, d.net.down)
	default:
		s.stops(d)
	}
}

// calm has everything reach everyone, and every mail leave.
func (s *syncStorm) calm() {
	for _, d := range s.ds {
		d.net.cut(false)
	}
	for _, d := range s.ds {
		s.returns(d)
	}
	for range 4 {
		for _, d := range s.ds {
			d.sync()
			d.clock.Advance(leavePatience + UndoSendWindow)
			require.NoError(s.t, d.s.SyncNow(bg, d.acc.ID))
			for _, it := range d.outbox() {
				if it.State == "failed" {
					require.Equal(s.t, OutboxUnconfirmed, it.Failure.Reason)
					s.note("%s edits %s again", d.name, it.Subject)
					require.NoError(s.t, d.s.ResolveOutbox(bg, it.ID, "edit"))
				}
			}
		}
	}
	settle(s.ds...)
	if s.out != nil { // what a device had in its outbox as it went
		for range 10 {
			s.takes(s.ds[0])
		}
		settle(s.ds...)
	}
}

func (s *syncStorm) check() {
	t := s.t
	type seen struct {
		Subject string
		Words   string
		Files   int
	}
	shown := func(d *device) []seen {
		out := []seen{}
		for _, dr := range d.drafts() {
			require.Empty(t, dr.SendingFrom, d.name)
			out = append(out, seen{dr.Subject, strings.Join(wordsOf(dr.HTML), " "), len(dr.Attachments)})
		}
		slices.SortFunc(out, func(a, b seen) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		return out
	}
	first := shown(s.ds[0])
	for _, d := range s.ds[1:] {
		require.Equal(t, first, shown(d), "drafts of %s and %s", s.ds[0].name, d.name)
		require.Equal(t, s.ds[0].state(), d.state(), "the rest of %s and %s", s.ds[0].name, d.name)
	}
	for _, d := range s.ds {
		acct, err := d.s.GetSyncAccount(bg)
		require.NoError(t, err)
		require.Zero(t, acct.Pending, d.name)
		require.Empty(t, acct.Problem, d.name)
		require.Empty(t, d.outbox(), d.name)
	}
	kept := map[string]bool{}
	for _, x := range first {
		for _, w := range wordsOf(x.Words) {
			kept[w] = true
		}
	}
	out := map[string]int{}
	for _, m := range s.e.inbox.Messages() {
		words := map[string]bool{}
		for _, w := range wordsOf(string(m.Data)) {
			words[w] = true
		}
		out[strings.Join(slices.Sorted(maps.Keys(words)), " ")]++
		for w := range words {
			kept[w] = true
		}
	}
	for i := 1; i <= s.words; i++ {
		w := fmt.Sprintf("w%dw", i)
		require.True(t, kept[w] || s.gone[w], "%s is lost", w)
	}
	for words, n := range out {
		if n > 1 && !slices.ContainsFunc(strings.Fields(words), func(w string) bool { return s.asked[w] }) {
			t.Errorf("sent %d times: %s", n, words)
		}
	}
}

func syncStormSeeds(t *testing.T) (from, to uint64) {
	v := os.Getenv("GODWIT_SYNC_STORM")
	if v == "" {
		return 1, 6
	}
	a, b, ok := strings.Cut(v, "-")
	if !ok {
		a, b = "1", v
	}
	x, err := strconv.ParseUint(a, 10, 64)
	require.NoError(t, err)
	y, err := strconv.ParseUint(b, 10, 64)
	require.NoError(t, err)
	return x, y
}

func TestSyncAccountStorm(t *testing.T) {
	from, to := syncStormSeeds(t)
	sent, drafts, asked := 0, 0, 0
	for seed := from; seed <= to; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			e := newAccountTest(t)
			s := &syncStorm{t: t, e: e, rng: rand.New(rand.NewPCG(seed, 7)), gone: map[string]bool{}, asked: map[string]bool{}}
			if seed%2 == 0 {
				s.out = map[*device]bool{}
			}
			s.ds = e.devices(t, []string{"mac", "phone", "pad"}[:2+s.rng.IntN(2)]...)
			defer s.report(seed)
			for i, d := range s.ds {
				d.clock.Advance(time.Duration(s.rng.IntN(7200)-3600*min(i, 1)) * time.Second)
				ch, stop := d.s.Subscribe()
				defer stop()
				go func() {
					for range ch {
					}
				}()
			}
			settle(s.ds...)
			for range 60 + s.rng.IntN(60) {
				s.step()
			}
			s.calm()
			s.check()
			sent, drafts, asked = sent+len(e.inbox.Messages()), drafts+len(s.ds[0].drafts()), asked+len(s.asked)
		})
	}
	t.Logf("%d storms: %d mails sent, %d drafts left, %d words in mails the user was asked about", to-from+1, sent, drafts, asked)
}

// Labels alone, with few names for many: each clash of names ends the same on
// every device, and no two labels have one name.
func TestSyncAccountLabelStorm(t *testing.T) {
	from, to := syncStormSeeds(t)
	for seed := from; seed <= to; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			e := newAccountTest(t)
			ds := e.devices(t, "mac", "phone", "pad")
			s := &syncStorm{t: t, e: e, rng: rand.New(rand.NewPCG(seed, 11)), ds: ds}
			defer s.report(seed)
			name := func() string { return []string{"Red", "red", "Blue", "Blue 2", "Green", "Green 3"}[s.rng.IntN(6)] }
			for range 60 {
				d := ds[s.rng.IntN(len(ds))]
				d.clock.Advance(time.Second)
				l, err := d.s.ListLabels(bg)
				require.NoError(t, err)
				switch n := s.rng.IntN(10); {
				case n < 3 || len(l) == 0:
					in := LabelInput{Name: name(), Color: "red", Icon: "team"}
					_, err := d.s.CreateLabel(bg, in)
					s.note("%s makes %s: %v", d.name, in.Name, err)
				case n < 6:
					x, in := l[s.rng.IntN(len(l))], LabelInput{Name: name(), Color: "blue", Icon: "team"}
					_, err := d.s.UpdateLabel(bg, x.ID, in)
					s.note("%s names %s %s: %v", d.name, x.Name, in.Name, err)
				case n < 7:
					x := l[s.rng.IntN(len(l))]
					s.note("%s deletes %s", d.name, x.Name)
					require.NoError(t, d.s.DeleteLabel(bg, x.ID))
				case n < 8:
					ids := []int64{}
					for _, i := range s.rng.Perm(len(l)) {
						ids = append(ids, l[i].ID)
					}
					s.note("%s orders them", d.name)
					require.NoError(t, d.s.ReorderLabels(bg, ids))
				default:
					s.talks(d)
				}
			}
			for range 4 {
				settle(ds...)
			}
			for _, d := range ds {
				require.Equal(t, ds[0].state(), d.state(), "%s and %s", ds[0].name, d.name)
				names := map[string]bool{}
				l, err := d.s.ListLabels(bg)
				require.NoError(t, err)
				for _, x := range l {
					key := strings.ToLower(x.Name)
					require.False(t, names[key], "two labels are %s", x.Name)
					names[key] = true
				}
				acct, err := d.s.GetSyncAccount(bg)
				require.NoError(t, err)
				require.Zero(t, acct.Pending)
			}
		})
	}
}

// Signatures, identities, views and what an account says: each change reaches
// every device, and what was made alike on two is one.
func TestSyncAccountThingStorm(t *testing.T) {
	from, to := syncStormSeeds(t)
	for seed := from; seed <= to; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			e := newAccountTest(t)
			ds := e.devices(t, "mac", "phone", "pad")
			s := &syncStorm{t: t, e: e, rng: rand.New(rand.NewPCG(seed, 13)), ds: ds}
			defer s.report(seed)
			name := func() string { return []string{"Work", "work", "Home", "Club"}[s.rng.IntN(4)] }
			for range 70 {
				d := ds[s.rng.IntN(len(ds))]
				d.clock.Advance(time.Second)
				sigs, err := d.s.ListSignatures(bg)
				require.NoError(t, err)
				ids, err := d.s.ListIdentities(bg, 0)
				require.NoError(t, err)
				views, err := d.s.savedViews(bg, "")
				require.NoError(t, err)
				labels, err := d.s.ListLabels(bg)
				require.NoError(t, err)
				sig := int64(0)
				if len(sigs) > 0 && s.one(2) {
					sig = sigs[s.rng.IntN(len(sigs))].ID
				}
				n, what := name(), ""
				switch op := s.rng.IntN(16); {
				case op == 0:
					_, err = d.s.CreateSignature(bg, n)
					what = "makes the signature " + n
				case op == 1 && len(sigs) > 0:
					html := "<p>" + s.word() + "</p>"
					_, err = d.s.UpdateSignature(bg, sigs[s.rng.IntN(len(sigs))].ID, SignaturePatch{Name: &n, HTML: &html})
					what = "changes a signature to " + n + html
				case op == 2 && len(sigs) > 0 && s.one(2):
					x := sigs[s.rng.IntN(len(sigs))]
					err, what = d.s.DeleteSignature(bg, x.ID), "deletes the signature "+x.Name
				case op == 3 || op == 4:
					in := IdentityInput{Name: n, Email: []string{"shop@example.org", "club@example.org"}[s.rng.IntN(2)], SignatureID: sig, IsDefault: s.one(2)}
					_, err = d.s.AddIdentity(bg, d.acc.ID, in)
					what = fmt.Sprintf("adds the identity %s %s default %v", in.Name, in.Email, in.IsDefault)
				case op == 5 && len(ids) > 0:
					def := s.one(2)
					x := ids[s.rng.IntN(len(ids))]
					_, err = d.s.UpdateIdentity(bg, x.ID, IdentityPatch{Name: &n, SignatureID: &sig, IsDefault: &def})
					what = fmt.Sprintf("names the identity %s %s %s default %v", x.Name, x.Email, n, def)
				case op == 6 && len(ids) > 0:
					x := ids[s.rng.IntN(len(ids))]
					err, what = d.s.RemoveIdentity(bg, x.ID), "removes the identity "+x.Name+" "+x.Email
				case op == 7 && len(labels) > 0:
					l := labels[s.rng.IntN(len(labels))]
					_, err = d.s.SaveView(bg, SavedView{Name: n, Icon: "team", Doc: SavedViewDoc{Account: d.acc.ID, Match: MatchAll, Conditions: []RuleCondition{{Field: FieldLabel, Op: OpIs, Value: l.Slug}}}})
					what = "makes the view " + n + " of " + l.Name
				case op == 8 && len(views) > 0:
					x := views[s.rng.IntN(len(views))]
					what = "names the view " + x.Name + " " + n
					x.Name = n
					_, err = d.s.SaveView(bg, x)
				case op == 9 && len(views) > 0 && s.one(2):
					x := views[s.rng.IntN(len(views))]
					err, what = d.s.DeleteView(bg, x.ID), "deletes the view "+x.Name
				case op == 10:
					_, err = d.s.UpdateAccount(bg, d.acc.ID, AccountPatch{Name: &n, SignatureID: &sig, AIInstructions: &n})
					what = "says " + n + " of the account"
				case op == 11 && len(labels) > 0 && s.one(3):
					x := labels[s.rng.IntN(len(labels))]
					err, what = d.s.DeleteLabel(bg, x.ID), "deletes the label "+x.Name
				default:
					s.talks(d)
					continue
				}
				s.note("%s %s: %v", d.name, what, err)
			}
			for range 4 {
				settle(ds...)
			}
			for _, d := range ds {
				require.Equal(t, ds[0].state(), d.state(), "%s and %s", ds[0].name, d.name)
				acct, err := d.s.GetSyncAccount(bg)
				require.NoError(t, err)
				require.Zero(t, acct.Pending, d.name)
				rows, err := d.s.db.Query(bg, "SELECT kind, name FROM sync_records WHERE applied = 0")
				require.NoError(t, err)
				require.Empty(t, rows.Values, "what waits on %s", d.name)
			}
		})
	}
}
