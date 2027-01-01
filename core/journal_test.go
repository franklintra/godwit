package core

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"testing"

	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eventTypes reads every event type constant from core/events/bus.go, so a
// new one cannot miss its case in classify.
func eventTypes(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("events", "bus.go"), nil, 0)
	require.NoError(t, err)
	var out []string
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, sp := range g.Specs {
			for _, v := range sp.(*ast.ValueSpec).Values {
				if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					s, err := strconv.Unquote(lit.Value)
					require.NoError(t, err)
					out = append(out, s)
				}
			}
		}
	}
	require.Greater(t, len(out), 20)
	return out
}

func TestJournalKnowsEveryEvent(t *testing.T) {
	for _, typ := range eventTypes(t) {
		ent, ok := classify(events.Event{Type: typ, AccountID: 1})
		assert.False(t, ok && ent.topics&tReset != 0, "classify has no case for %q", typ)
	}
	ent, ok := classify(events.Event{Type: "made.up"})
	assert.True(t, ok)
	assert.NotZero(t, ent.topics&tReset, "an unknown type is a Reset")
}

// covers reports whether d, a delta that is not Reset, includes everything
// event e says changed, judged from e alone (not through classify).
func covers(d Delta, e events.Event) bool {
	has := func(l []int64, id int64) bool { _, ok := slices.BinarySearch(l, id); return ok }
	account := func(id int64) bool { return d.AllAccounts || id != 0 && has(d.Accounts, id) }
	mail := func(id int64) bool { return d.AllMail || id != 0 && has(d.Mail, id) }
	threads := func(ids []int64) bool {
		if d.AllThreads {
			return true
		}
		if len(ids) == 0 {
			return false
		}
		for _, id := range ids {
			if !has(d.Threads, id) {
				return false
			}
		}
		return true
	}
	switch e.Type {
	case events.MessageReceived, events.MessagesChanged, events.SnoozedChanged:
		return mail(e.AccountID) && threads(e.ThreadIDs) && (e.FolderID == 0 || has(d.Folders, e.FolderID))
	case events.LabelsChanged:
		return d.Labels && threads(e.ThreadIDs) && (len(e.ThreadIDs) > 0 || d.Views)
	case events.AccountsChanged:
		return account(e.AccountID)
	case events.SyncFinished:
		return account(e.AccountID) && mail(e.AccountID)
	case events.FoldersChanged:
		return mail(e.AccountID) && d.AllThreads
	case events.IdentitiesChanged:
		return account(e.AccountID) && d.AllThreads
	case events.SimpleLoginChanged:
		return d.AllMail && d.AllThreads
	case events.SettingsChanged:
		return d.Settings && d.SenderLists
	case events.SignaturesChanged:
		return d.Signatures && d.AllAccounts
	case events.AddressBooksChanged:
		return d.AddressBooks && d.AllAccounts
	case events.OutboxChanged:
		return d.Outbox
	case events.DraftsChanged:
		return d.Drafts
	case events.ModelsChanged:
		return d.Models
	case events.SkillsChanged:
		return d.Skills
	case events.PluginsChanged:
		return d.Plugins
	case events.MCPChanged:
		return d.MCP
	case events.ApprovalsChanged:
		return d.Approvals
	case events.RunsChanged:
		return d.Runs
	case events.MCPSendsChanged:
		return d.MCPSends
	}
	return true // a notice or a command: nothing stored changed
}

// randomEvent is any event type with random small ids, sometimes none, and
// now and then more thread ids than an entry keeps.
func randomEvent(r *rand.Rand, types []string) events.Event {
	ids := func() []int64 {
		n := r.IntN(4)
		if r.IntN(40) == 0 {
			n = journalEntryIDs + 1 + r.IntN(100)
		}
		if n == 0 {
			return nil
		}
		out := make([]int64, n)
		for i := range out {
			out[i] = 1 + r.Int64N(500)
		}
		return out
	}
	typ := types[r.IntN(len(types))]
	if r.IntN(500) == 0 {
		typ = "made.up" // a type the journal does not know
	}
	return events.Event{Type: typ, AccountID: r.Int64N(5), FolderID: r.Int64N(3) * (1 + r.Int64N(20)),
		ThreadIDs: ids(), MessageIDs: ids()}
}

// TestJournalFuzz publishes random sequences through a Bus with the journal
// tapped, past the entry and id bounds, and checks after each step that
// Changes(since) covers every event published after since, for random
// earlier generations; that it holds no thread no event named (it is not
// "everything" in disguise); and that Reset comes only from a rollover, an
// unknown type or a generation not of this journal.
func TestJournalFuzz(t *testing.T) {
	types := eventTypes(t)
	for seed := range uint64(4) {
		r := rand.New(rand.NewPCG(seed, 54))
		const base = 1_000
		j := newJournal(base)
		b := events.New()
		b.Tap(j.record)
		ch, unsub := b.Subscribe() // never read: the bus drops for it, the journal must not
		_ = ch
		type pub struct {
			gen uint64
			e   events.Event
		}
		var log []pub
		steps := 3 * journalEntries
		if testing.Short() {
			steps = journalEntries + 500
		}
		for step := range steps {
			e := randomEvent(r, types)
			b.Publish(e)
			if _, ok := classify(e); ok {
				log = append(log, pub{j.changes(0).Generation, e})
			}
			if step%151 != 0 && step < steps-1 {
				continue
			}
			gen := j.changes(0).Generation
			for range 6 {
				since := uint64(base) + uint64(r.IntN(int(gen-base)+1))
				d := j.changes(since)
				require.Equal(t, gen, d.Generation)
				if d.Reset {
					unknown := slices.ContainsFunc(log, func(p pub) bool {
						ent, _ := classify(p.e)
						return p.gen > since && ent.topics&tReset != 0
					})
					require.True(t, since < j.floor || unknown, "seed %d step %d: Reset without cause (since %d floor %d)", seed, step, since, j.floor)
					continue
				}
				named := map[int64]bool{}
				first := sort.Search(len(log), func(i int) bool { return log[i].gen > since })
				for _, p := range log[first:] {
					require.True(t, covers(d, p.e), "seed %d step %d: Changes(%d) misses %+v at %d", seed, step, since, p.e, p.gen)
					for _, id := range p.e.ThreadIDs {
						named[id] = true
					}
				}
				for _, id := range d.Threads {
					require.True(t, named[id], "thread %d in the delta but in no event after since", id)
				}
			}
			assert.Empty(t, j.changes(gen).Threads, "nothing after the newest generation")
		}
		unsub()
	}
}

func TestJournalReset(t *testing.T) {
	j := newJournal(100)
	d := j.changes(0)
	assert.True(t, d.Reset, "a client with nothing re-reads all")
	assert.Equal(t, uint64(100), d.Generation)
	assert.False(t, j.changes(100).Reset, "nothing changed since the start")

	j.record(events.Event{Type: events.MessagesChanged, AccountID: 1, ThreadIDs: []int64{7}})
	d = j.changes(100)
	assert.False(t, d.Reset)
	assert.Equal(t, []int64{7}, d.Threads)
	assert.Equal(t, []int64{1}, d.Mail)
	assert.True(t, j.changes(500).Reset, "a generation from a later journal is not this one's")
	assert.True(t, j.changes(50).Reset, "an earlier backend's generation")

	// A rollover: the oldest entry goes, so its generation's clients reset.
	for i := range journalEntries {
		j.record(events.Event{Type: events.MessagesChanged, AccountID: 2, ThreadIDs: []int64{int64(1000 + i)}})
	}
	assert.True(t, j.changes(100).Reset, "the first entry rolled out")
	d = j.changes(101)
	require.False(t, d.Reset, "every entry after 101 is still held")
	assert.Len(t, d.Threads, journalEntries)
	assert.Equal(t, uint64(101+journalEntries), d.Generation)

	// The id bound rolls entries out before the entry bound does.
	k := newJournal(0)
	big := make([]int64, journalEntryIDs)
	for i := range big {
		big[i] = int64(i + 1)
	}
	for range journalIDs/journalEntryIDs + 2 {
		k.record(events.Event{Type: events.MessagesChanged, AccountID: 1, ThreadIDs: big})
	}
	assert.LessOrEqual(t, k.ids, journalIDs)
	assert.True(t, k.changes(1).Reset)
	assert.False(t, k.changes(k.floor).Reset)
}

func TestJournalCoarsensLargeEvents(t *testing.T) {
	j := newJournal(0)
	many := make([]int64, journalEntryIDs+1)
	for i := range many {
		many[i] = int64(i + 1)
	}
	j.record(events.Event{Type: events.MessageReceived, AccountID: 3, FolderID: 9, ThreadIDs: many, MessageIDs: many})
	d := j.changes(0)
	require.False(t, d.Reset)
	assert.True(t, d.AllThreads)
	assert.Empty(t, d.Threads)
	assert.Empty(t, d.Messages)
	assert.Equal(t, []int64{3}, d.Mail)
	assert.Equal(t, []int64{9}, d.Folders)
	assert.Zero(t, j.ids)
}

// TestJournalMemory fills the journal to both bounds and measures the heap
// it holds: at most 1 MiB.
func TestJournalMemory(t *testing.T) {
	measure := func(fill func(j *journal)) uint64 {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		j := newJournal(0)
		fill(j)
		runtime.GC()
		runtime.ReadMemStats(&after)
		runtime.KeepAlive(j)
		return after.HeapAlloc - min(after.HeapAlloc, before.HeapAlloc)
	}
	// Worst case: every entry full, ids at their bound.
	worst := measure(func(j *journal) {
		ids := make([]int64, journalIDs/journalEntries/2)
		for i := range 2 * journalEntries {
			for k := range ids {
				ids[k] = int64(i*len(ids) + k)
			}
			j.record(events.Event{Type: events.MessagesChanged, AccountID: 1, FolderID: 2, ThreadIDs: ids, MessageIDs: ids})
		}
		require.Equal(t, journalEntries, j.n)
	})
	// Typical: a sync round names a handful of threads.
	typical := measure(func(j *journal) {
		for i := range 2 * journalEntries {
			j.record(events.Event{Type: events.MessagesChanged, AccountID: 1, ThreadIDs: []int64{int64(i)}, MessageIDs: []int64{int64(i)}})
		}
	})
	t.Logf("journal heap at %d entries: worst %d bytes, typical %d bytes", journalEntries, worst, typical)
	assert.LessOrEqual(t, worst, uint64(1<<20))
	assert.LessOrEqual(t, typical, uint64(1<<20))
}

// TestPublishOverhead: the tap costs a publish at most 5 µs, measured on a
// full journal (evicting) with a subscriber that reads.
func TestPublishOverhead(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("timing")
	}
	ev := events.Event{Type: events.MessagesChanged, AccountID: 1, FolderID: 2,
		ThreadIDs: []int64{1, 2, 3, 4, 5, 6, 7, 8}, MessageIDs: []int64{11, 12, 13, 14, 15, 16, 17, 18}}
	run := func(tap bool) float64 {
		res := testing.Benchmark(func(bb *testing.B) {
			b := events.New()
			if tap {
				j := newJournal(0)
				for range journalEntries {
					j.record(ev)
				}
				b.Tap(j.record)
			}
			ch, unsub := b.Subscribe()
			defer unsub()
			go func() {
				for range ch {
				}
			}()
			bb.ResetTimer()
			for range bb.N {
				b.Publish(ev)
			}
		})
		return float64(res.T.Nanoseconds()) / float64(res.N)
	}
	plain, tapped := run(false), run(true)
	t.Logf("Publish: %.0f ns plain, %.0f ns with the journal", plain, tapped)
	assert.Less(t, tapped-plain, 5000.0)
}

// TestServiceChanges: the Service's bus feeds its journal, and its Changes
// answers by generation.
func TestServiceChanges(t *testing.T) {
	s := newMailContextService(t)
	d, err := s.Changes(t.Context(), 0)
	require.NoError(t, err)
	assert.True(t, d.Reset)
	s.bus.Publish(events.Event{Type: events.MessagesChanged, AccountID: 1, ThreadIDs: []int64{42}})
	d2, err := s.Changes(t.Context(), d.Generation)
	require.NoError(t, err)
	assert.False(t, d2.Reset)
	assert.Contains(t, d2.Threads, int64(42))
	assert.Greater(t, d2.Generation, d.Generation)
}

// TestPublishSitesCarryIDs runs each write the change journal needed a new or
// fuller event for (ADR 0051) and checks the event it publishes, and that a
// guarded write that changes nothing publishes nothing.
func TestPublishSitesCarryIDs(t *testing.T) {
	ctx := t.Context()
	s := newMailContextService(t)
	exec := func(t *testing.T, q string, args ...any) {
		t.Helper()
		_, err := s.db.Execute(ctx, q, args...)
		require.NoError(t, err)
	}
	gen := func() uint64 { return s.journal.changes(0).Generation }
	// published runs f and returns the journal's events after it.
	published := func(t *testing.T, f func()) Delta {
		t.Helper()
		g := gen()
		f()
		d := s.journal.changes(g)
		require.False(t, d.Reset)
		return d
	}

	t.Run("SetLabel names the threads", func(t *testing.T) {
		exec(t, "INSERT INTO threads(id, account_id, subject) VALUES (5, 1, 't')")
		m := addMessage(t, s, "s", "a@x", "b", "", 1)
		exec(t, "UPDATE messages SET thread_id = 5 WHERE id = ?", m)
		l, err := s.CreateLabel(ctx, LabelInput{Name: "L", Color: "gray", Icon: "folder-3"})
		require.NoError(t, err)
		d := published(t, func() { require.NoError(t, s.SetLabel(ctx, []int64{m}, l.ID, true)) })
		assert.Equal(t, []int64{5}, d.Threads)
		assert.Equal(t, []int64{m}, d.Messages)
		assert.True(t, d.Labels)
		assert.False(t, d.AllThreads, "the label went on named threads only")
	})

	t.Run("status writes", func(t *testing.T) {
		d := published(t, func() { require.NoError(t, s.setStatus(ctx, 1, "reauth_required", "auth_rejected")) })
		assert.Equal(t, []int64{1}, d.Accounts)
		g := gen()
		require.NoError(t, s.setStatus(ctx, 1, "reauth_required", "auth_rejected"))
		assert.Equal(t, g, gen(), "the same status again writes and publishes nothing")

		exec(t, "UPDATE accounts SET status = 'error' WHERE id = 1")
		require.NoError(t, keychainSet(s.keyringUser(1), "pw"))
		d = published(t, func() {
			_, err := s.secret(ctx, Account{ID: 1}, 0)
			require.NoError(t, err)
		})
		assert.Equal(t, []int64{1}, d.Accounts)
		g = gen()
		_, err := s.secret(ctx, Account{ID: 1}, 0)
		require.NoError(t, err)
		assert.Equal(t, g, gen(), "a status already ok publishes nothing")

		d = published(t, func() { require.NoError(t, s.credentialsUpdated(ctx, 1, nil)) })
		assert.Equal(t, []int64{1}, d.Accounts)
	})

	t.Run("features write", func(t *testing.T) {
		exec(t, `INSERT INTO accounts(id, email, provider, recv_host, recv_port, recv_security) VALUES (2, 'g@x', 'gmail', 'imap.gmail.com', 993, 'tls')`)
		exec(t, "UPDATE accounts SET features = NULL WHERE id = 2")
		d := published(t, func() {
			_, err := s.gmailAccount(ctx, 2)
			require.NoError(t, err)
		})
		assert.Equal(t, []int64{2}, d.Accounts)
	})

	t.Run("account edits", func(t *testing.T) {
		name := "N"
		d := published(t, func() {
			_, err := s.UpdateAccount(ctx, 1, AccountPatch{Name: &name})
			require.NoError(t, err)
		})
		assert.Equal(t, []int64{1}, d.Accounts)
		d = published(t, func() { require.NoError(t, s.ReorderAccounts(ctx, []int64{2, 1})) })
		assert.True(t, d.AllAccounts)
		var arch Account
		d = published(t, func() {
			var err error
			arch, err = s.AddLocalArchive(ctx, "A")
			require.NoError(t, err)
		})
		assert.Equal(t, []int64{arch.ID}, d.Accounts)
		var f Folder
		d = published(t, func() {
			var err error
			f, err = s.CreateLocalFolder(ctx, arch.ID, "F")
			require.NoError(t, err)
		})
		assert.Equal(t, []int64{arch.ID}, d.Mail)
		assert.Equal(t, []int64{f.ID}, d.Folders)
		assert.True(t, d.AllThreads)
		d = published(t, func() { require.NoError(t, s.RenameLocalFolder(ctx, f.ID, "G")) })
		assert.Equal(t, []int64{f.ID}, d.Folders)
		d = published(t, func() { require.NoError(t, s.DeleteLocalFolder(ctx, f.ID)) })
		assert.Equal(t, []int64{f.ID}, d.Folders)
		d = published(t, func() { require.NoError(t, s.RemoveAccount(ctx, arch.ID)) })
		assert.True(t, d.AllAccounts)
		assert.Equal(t, []int64{arch.ID}, d.Mail)
		assert.True(t, d.AllThreads, "its threads went")
	})

	t.Run("import with no signature", func(t *testing.T) {
		raw, err := json.Marshal(AccountExport{Version: AccountExportVersion, Accounts: []ExportedAccount{{
			Email: "imp@example.com", Username: "imp", Provider: "other",
			Receiving: ExportedServer{Protocol: auth.IMAP, Host: "127.0.0.1", Port: 993, Security: SecurityNone, Auth: AuthPassword},
			Sending:   ExportedServer{Protocol: auth.SMTP, Host: "127.0.0.1", Port: 587, Security: SecurityNone, Auth: AuthPassword},
			Sync:      ExportedSyncRange{Limit: 2000},
		}}})
		require.NoError(t, err)
		d := published(t, func() {
			_, err := s.ImportAccounts(ctx, raw)
			require.NoError(t, err)
		})
		assert.True(t, d.AllAccounts, "the imported rows are announced")
	})
}
