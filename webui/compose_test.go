package webui

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fixture struct {
	e    *coretest.Env
	acc  core.Account
	c    *Compose
	win  int
	page *ComposePage
	pick func() ([]string, error) // what the file dialog returns
	done []int                    // windows OnDone fired for

	evMu sync.Mutex
	evs  map[int][]WitEvent // WitStream events emitted, by window
}

// newFixture is a ready Compose with one account; calls come from f.win.
func newFixture(t *testing.T, opts ...coretest.Option) *fixture {
	t.Helper()
	f := &fixture{e: coretest.New(t, opts...), win: 1, c: NewCompose()}
	f.acc = f.e.AddAccount(t, "alice@example.com")
	f.c.SetService(uiService(t, f.e))
	f.page = NewComposePage(f.c, PageDeps{
		WinOf: func(ctx context.Context) (int, bool) {
			w, ok := ctx.Value(winKey{}).(int)
			return w, ok
		},
		PickFiles: func(context.Context, int) ([]string, error) { return f.pick() },
		Emit: func(tg Target, ev WitEvent) {
			win := tg.Window
			f.evMu.Lock()
			defer f.evMu.Unlock()
			if f.evs == nil {
				f.evs = map[int][]WitEvent{}
			}
			f.evs[win] = append(f.evs[win], ev)
		},
	})
	f.c.OnDone(func(w int) { f.done = append(f.done, w) })
	return f
}

type winKey struct{}

func (f *fixture) ctx(win int) context.Context {
	return context.WithValue(context.Background(), winKey{}, win)
}

// replyDraft is a reply to a delivered mail, with the quote and the
// signature "Alice\nGodwit".
func (f *fixture) replyDraft(t *testing.T) core.Draft {
	t.Helper()
	_, err := f.e.Svc.UpdateAccount(t.Context(), f.acc.ID, core.AccountPatch{Signature: ptr("Alice\nGodwit")})
	require.NoError(t, err)
	f.e.Deliver(t, f.acc.ID, "INBOX", coretest.Msg("Bob <bob@example.com>", "alice@example.com", "plan", "the plan"))
	page, err := f.e.Svc.ListMessages(t.Context(), core.View{Unified: "inbox"}, "", 10)
	require.NoError(t, err)
	require.NotEmpty(t, page.Items)
	return f.draft(t, "reply", page.Items[0].ID)
}

func (f *fixture) draft(t *testing.T, mode string, src int64) core.Draft {
	t.Helper()
	d, err := f.e.Svc.NewDraft(t.Context(), f.acc.ID, mode, src)
	require.NoError(t, err)
	return d
}

func TestComposeLoadOwnDraft(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, d.ID, st.DraftID)
	assert.Equal(t, []Account{{ID: f.acc.ID, Email: "alice@example.com", Identities: []Identity{}, Aliases: []Alias{}}}, st.Accounts)
	assert.Equal(t, f.acc.ID, st.From)
	assert.Equal(t, d.Revision, st.Revision)
	assert.Equal(t, d.UpdatedAt.UnixMilli(), st.UpdatedAt)
	assert.NotZero(t, st.UpdatedAt)
	assert.Zero(t, st.ScheduledFor)
	assert.Equal(t, "system", st.Theme.Mode)
}

func TestComposeLoadScheduledForAfterReopen(t *testing.T) {
	f := newFixture(t, coretest.WithoutAutoSync())
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{To: []string{"bob@example.com"}, Revision: d.Revision})
	require.NoError(t, err)
	at := time.Now().Add(time.Hour).UnixMilli()
	sent, err := f.page.Send(f.ctx(1), res.Revision, "", at)
	require.NoError(t, err)
	require.True(t, sent.Sent)
	f.c.Release(1)
	items, err := f.e.Svc.ListOutbox(t.Context(), f.acc.ID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NoError(t, f.e.Svc.CancelOutbox(t.Context(), items[0].ID))

	for _, win := range []int{2, 3} {
		f.c.Attach(win, d.ID)
		st, err := f.page.Load(f.ctx(win))
		require.NoError(t, err)
		assert.Equal(t, at, st.ScheduledFor)
		f.c.Release(win)
	}
	assert.False(t, f.queued(t, d.ID))
}

func TestComposeSaveThenLoad(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	body := "<p>第一行</p><p></p><p>  第三行</p>"
	res, err := f.page.Save(f.ctx(1), ComposeEdit{Body: body, Subject: "Hi", To: []string{"a@example.com"}, ReplyTo: "r@example.com", Revision: st.Revision})
	require.NoError(t, err)
	assert.False(t, res.Conflict)
	got, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, body, got.Body)
	assert.Equal(t, "Hi", got.Subject)
	assert.Equal(t, []string{"a@example.com"}, got.To)
	assert.Equal(t, "r@example.com", got.ReplyTo)
	assert.Equal(t, res.Revision, got.Revision)
	stored, err := f.e.Svc.GetDraft(t.Context(), d.ID)
	require.NoError(t, err)
	assert.Equal(t, "Hi", stored.Subject)
	assert.Equal(t, []string{"a@example.com"}, stored.To)
	assert.Equal(t, "r@example.com", stored.ReplyTo)
}

// The page shows a program's header fields and read receipt read-only and
// saves without them; its saves, before Load or after, keep both.
func TestComposeSaveKeepsHeadersAndReadReceipt(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	d.Headers, d.ReadReceipt = []mail.Header{{Name: "X-Hermes-Session", Value: "abc"}}, true
	d, err := f.e.Svc.SaveDraft(t.Context(), d)
	require.NoError(t, err)
	f.c.Attach(1, d.ID)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>before load</p>", Revision: d.Revision})
	require.NoError(t, err)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, []Header{{Name: "X-Hermes-Session", Value: "abc"}}, st.Headers)
	assert.True(t, st.ReadReceipt)
	_, err = f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>after load</p>", Revision: res.Revision})
	require.NoError(t, err)
	stored, err := f.e.Svc.GetDraft(t.Context(), d.ID)
	require.NoError(t, err)
	assert.Equal(t, d.Headers, stored.Headers)
	assert.True(t, stored.ReadReceipt)
}

func TestComposeConsecutiveSaves(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	r1, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>one</p>", Revision: d.Revision})
	require.NoError(t, err)
	r2, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>two</p>", Revision: r1.Revision})
	require.NoError(t, err)
	assert.False(t, r1.Conflict || r2.Conflict)
	got, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, "<p>two</p>", got.Body)
}

func TestComposeSaveKeepsQuoteAndSignature(t *testing.T) {
	f := newFixture(t)
	d := f.replyDraft(t)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Contains(t, st.Quote, "the plan")
	assert.Contains(t, st.SignatureHTML, "Godwit")
	_, q0, s0 := splitOf(d.HTML)
	require.NotEmpty(t, q0)
	require.NotEmpty(t, s0)
	_, err = f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>thanks</p>", Revision: st.Revision})
	require.NoError(t, err)
	stored, err := f.e.Svc.GetDraft(t.Context(), d.ID)
	require.NoError(t, err)
	ed, q1, s1 := splitOf(stored.HTML)
	assert.Equal(t, q0, q1)
	assert.Equal(t, s0, s1)
	assert.Equal(t, "<p>thanks</p>", ed)
}

func TestComposeStaleRevisionConflicts(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	d.HTML = "<p>elsewhere</p>"
	_, err = f.e.Svc.SaveDraft(t.Context(), d)
	require.NoError(t, err)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "mine", Revision: st.Revision})
	require.NoError(t, err)
	assert.True(t, res.Conflict)
	stored, err := f.e.Svc.GetDraft(t.Context(), d.ID)
	require.NoError(t, err)
	assert.Equal(t, "<p>elsewhere</p>", stored.HTML)
}

func TestComposeZeroRevisionRefused(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	_, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "x", Subject: "s"})
	assert.ErrorIs(t, err, ErrNoRevision)
	stored, err := f.e.Svc.GetDraft(t.Context(), d.ID)
	require.NoError(t, err)
	assert.Equal(t, d.Revision, stored.Revision)
	assert.Empty(t, stored.Subject)
}

func TestComposeCallerWithoutDraftRefused(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	check := func(win int) {
		_, err := f.page.Load(f.ctx(win))
		assert.ErrorIs(t, err, ErrNoDraft)
		_, err = f.page.Save(f.ctx(win), ComposeEdit{Revision: d.Revision})
		assert.ErrorIs(t, err, ErrNoDraft)
		assert.ErrorIs(t, f.page.Closed(f.ctx(win), 1, true), ErrNoDraft)
	}
	check(2)
	f.c.Detach(1)
	check(1)
	_, err := f.page.Load(context.Background()) // no caller window at all
	assert.ErrorIs(t, err, ErrNoDraft)
}

func TestComposeClosedHook(t *testing.T) {
	f := newFixture(t)
	f.c.Attach(1, f.draft(t, "new", 0).ID)
	var win, gen int
	var saved bool
	f.c.OnClosed(func(w, g int, s bool) { win, gen, saved = w, g, s })
	require.NoError(t, f.page.Closed(f.ctx(1), 3, true))
	assert.Equal(t, 1, win)
	assert.Equal(t, 3, gen)
	assert.True(t, saved)
}

func TestComposeNotReady(t *testing.T) {
	c := NewCompose()
	c.Attach(1, 1)
	p := NewComposePage(c, PageDeps{WinOf: func(context.Context) (int, bool) { return 1, true }})
	_, err := p.Load(t.Context())
	assert.ErrorIs(t, err, ErrNotReady)
}

func TestComposeTwoWindowsIsolated(t *testing.T) {
	f := newFixture(t)
	d1, d2 := f.draft(t, "new", 0), f.draft(t, "new", 0)
	f.c.Attach(1, d1.ID)
	f.c.Attach(2, d2.ID)
	var wg sync.WaitGroup
	for win, d := range map[int]core.Draft{1: d1, 2: d2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.page.Save(f.ctx(win), ComposeEdit{Body: "<p>body of " + string(rune('0'+win)) + "</p>", Revision: d.Revision})
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	for win, d := range map[int]core.Draft{1: d1, 2: d2} {
		stored, err := f.e.Svc.GetDraft(t.Context(), d.ID)
		require.NoError(t, err)
		ed, _, _ := splitOf(stored.HTML)
		assert.Equal(t, "<p>body of "+string(rune('0'+win))+"</p>", ed)
	}
}

func TestComposeBoundSurface(t *testing.T) {
	typ := reflect.TypeFor[*ComposePage]()
	var names []string
	for i := range typ.NumMethod() {
		names = append(names, typ.Method(i).Name)
	}
	sort.Strings(names)
	assert.Equal(t, []string{"AddAttachments", "AddImage", "AliasOptions", "Answer", "Ask", "AttachDropped", "CheckCited", "Closed", "Decide",
		"DecideAll", "DecideWithArgs", "Finish", "Follow", "Latest", "Load", "Models", "NewAlias", "OpenAttachment", "OpenCited", "OpenLink", "OpenModels",
		"OpenPGPMissing", "PopupMenu", "RemoveAttachment", "Review", "Rewrite", "Save", "SearchContacts", "SearchMail", "Send", "SendLater", "SetAccount",
		"SetAlias", "SetFormat", "SetFrom", "SetModel", "SetOpenPGP", "SetSignature", "Skill", "Stop", "TitleBar", "Toast", "ToastBar", "Undo", "WitInfo"}, names)
}

func ptr[T any](v T) *T { return &v }

func splitOf(h string) (editable, quote, signature string) { return mail.SplitDraft(h) }

func (f *fixture) stored(t *testing.T, id int64) core.Draft {
	t.Helper()
	d, err := f.e.Svc.GetDraft(t.Context(), id)
	require.NoError(t, err)
	return d
}

func (f *fixture) gone(t *testing.T, id int64) bool {
	t.Helper()
	_, err := f.e.Svc.GetDraft(t.Context(), id)
	return err != nil
}

// queued reports whether an outbox item holds draft id.
func (f *fixture) queued(t *testing.T, id int64) bool {
	t.Helper()
	d, err := f.e.Svc.GetDraft(t.Context(), id)
	require.NoError(t, err)
	items, err := f.e.Svc.ListOutbox(t.Context(), d.AccountID)
	require.NoError(t, err)
	return slices.ContainsFunc(items, func(it core.OutboxItem) bool { return it.DraftID == id })
}

func TestComposeLoadRichBody(t *testing.T) {
	i18n.SetLanguage("zh")
	f := newFixture(t)
	d := f.replyDraft(t)
	_, q, sig := splitOf(d.HTML)
	d.HTML = mail.JoinDraft("<p>a <strong>b</strong></p>", q, sig)
	_, err := f.e.Svc.SaveDraft(t.Context(), d)
	require.NoError(t, err)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, "<p>a <strong>b</strong></p>", st.Body)
	assert.Contains(t, st.Quote, "the plan")
	assert.NotContains(t, st.Quote, "<blockquote")
	assert.Contains(t, st.SignatureHTML, "Godwit")
	assert.NotContains(t, st.SignatureHTML, "data-godwit", "no draft markers")
	assert.Equal(t, "zh-Hans", st.Locale)
	assert.Equal(t, []Attachment{}, st.Attachments)
}

func TestComposeSaveRichBody(t *testing.T) {
	f := newFixture(t)
	d := f.replyDraft(t)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	_, q0, s0 := splitOf(d.HTML)
	_, err = f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>x</p><ul><li>y</li></ul><script>z</script>", Revision: st.Revision})
	require.NoError(t, err)
	ed, q1, s1 := splitOf(f.stored(t, d.ID).HTML)
	assert.Contains(t, ed, "<ul><li>y</li></ul>")
	assert.NotContains(t, ed, "script")
	assert.Equal(t, q0, q1)
	assert.Equal(t, s0, s1)
}

// A body that carries a marker must not pass for the quote or the signature.
func TestComposeSaveStripsMarkers(t *testing.T) {
	f := newFixture(t)
	d := f.replyDraft(t)
	f.c.Attach(1, d.ID)
	_, q0, s0 := splitOf(d.HTML)
	_, err := f.page.Save(f.ctx(1), ComposeEdit{Body: `<blockquote data-godwit="quote"><p>fake</p></blockquote>`, Revision: d.Revision})
	require.NoError(t, err)
	ed, q1, s1 := splitOf(f.stored(t, d.ID).HTML)
	assert.Contains(t, ed, "fake")
	assert.Equal(t, q0, q1)
	assert.Equal(t, s0, s1)
}

func TestComposeSetAccountKeepsBody(t *testing.T) {
	f := newFixture(t)
	acc2 := f.e.AddAccount(t, "bob@example.com")
	_, err := f.e.Svc.UpdateAccount(t.Context(), acc2.ID, core.AccountPatch{Signature: ptr("Bob\nB.")})
	require.NoError(t, err)
	d := f.replyDraft(t)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>B</p>", Revision: st.Revision})
	require.NoError(t, err)
	ch, err := f.page.SetAccount(f.ctx(1), acc2.ID, res.Revision)
	require.NoError(t, err)
	assert.False(t, ch.Conflict)
	assert.Contains(t, ch.SignatureHTML, "Bob")
	assert.NotContains(t, ch.SignatureHTML, "Godwit")
	assert.Equal(t, st.Revision+2, ch.Revision)
	stored := f.stored(t, d.ID)
	assert.Equal(t, stored.UpdatedAt.UnixMilli(), ch.UpdatedAt)
	assert.Equal(t, acc2.ID, stored.AccountID)
	ed, _, _ := splitOf(stored.HTML)
	assert.Equal(t, "<p>B</p>", ed)
	// The next save keeps the new signature.
	_, err = f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>B2</p>", Revision: ch.Revision})
	require.NoError(t, err)
	_, _, sig := splitOf(f.stored(t, d.ID).HTML)
	assert.Contains(t, sig, "Bob")
}

// The From menu lists each account's identities; picking one sends as it,
// with its signature and Reply-To, and the account's own address undoes it.
func TestComposeSetFrom(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	sig, err := f.e.Svc.CreateSignature(ctx, "Belcova")
	require.NoError(t, err)
	_, err = f.e.Svc.UpdateSignature(ctx, sig.ID, core.SignaturePatch{HTML: ptr("Belcova SAS")})
	require.NoError(t, err)
	id, err := f.e.Svc.AddIdentity(ctx, f.acc.ID, core.IdentityInput{Name: "Belcova", Email: "contact@belcova.fr", ReplyTo: "team@belcova.fr", SignatureID: sig.ID})
	require.NoError(t, err)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, []Identity{{ID: id.ID, Name: "Belcova", Email: "contact@belcova.fr"}}, st.Accounts[0].Identities)
	assert.Zero(t, st.Identity)

	ch, err := f.page.SetFrom(f.ctx(1), f.acc.ID, id.ID, st.Revision)
	require.NoError(t, err)
	assert.False(t, ch.Conflict)
	assert.Contains(t, ch.SignatureHTML, "Belcova SAS")
	assert.Contains(t, ch.ReplyTo, "team@belcova.fr")
	st, err = f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, id.ID, st.Identity)
	// The next save keeps the identity's signature.
	_, err = f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>B</p>", ReplyTo: ch.ReplyTo, Revision: ch.Revision})
	require.NoError(t, err)
	stored := f.stored(t, d.ID)
	_, _, s := splitOf(stored.HTML)
	assert.Contains(t, s, "Belcova SAS")
	assert.Equal(t, id.ID, stored.IdentityID)

	ch, err = f.page.SetFrom(f.ctx(1), f.acc.ID, 0, stored.Revision)
	require.NoError(t, err)
	assert.NotContains(t, ch.SignatureHTML, "Belcova SAS")
	assert.Empty(t, ch.ReplyTo, "the identity's Reply-To goes with it")
	ch, err = f.page.SetFrom(f.ctx(1), f.acc.ID, id.ID, stored.Revision)
	require.NoError(t, err)
	assert.True(t, ch.Conflict)
}

func TestComposeSetAccountStale(t *testing.T) {
	f := newFixture(t)
	acc2 := f.e.AddAccount(t, "bob@example.com")
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	ch, err := f.page.SetAccount(f.ctx(1), acc2.ID, d.Revision+5)
	require.NoError(t, err)
	assert.True(t, ch.Conflict)
	assert.Equal(t, f.acc.ID, f.stored(t, d.ID).AccountID)
}

func TestComposeSetSignature(t *testing.T) {
	f := newFixture(t)
	work, err := f.e.Svc.CreateSignature(t.Context(), "Work")
	require.NoError(t, err)
	_, err = f.e.Svc.UpdateSignature(t.Context(), work.ID, core.SignaturePatch{HTML: ptr("Acme\nCorp")})
	require.NoError(t, err)
	d := f.replyDraft(t)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Contains(t, st.Signatures, SignatureChoice{ID: work.ID, Name: "Work"})
	res, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>B</p>", Revision: st.Revision})
	require.NoError(t, err)

	ch, err := f.page.SetSignature(f.ctx(1), work.ID, res.Revision)
	require.NoError(t, err)
	assert.False(t, ch.Conflict)
	assert.Contains(t, ch.SignatureHTML, "Acme")
	assert.NotContains(t, ch.SignatureHTML, "Godwit")
	stored := f.stored(t, d.ID)
	assert.Equal(t, f.acc.ID, stored.AccountID, "the sender stays")
	ed, _, _ := splitOf(stored.HTML)
	assert.Equal(t, "<p>B</p>", ed)
	// The next save keeps the chosen signature.
	_, err = f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>B2</p>", Revision: ch.Revision})
	require.NoError(t, err)
	_, _, sig := splitOf(f.stored(t, d.ID).HTML)
	assert.Contains(t, sig, "Acme")

	stale, err := f.page.SetSignature(f.ctx(1), 0, res.Revision)
	require.NoError(t, err)
	assert.True(t, stale.Conflict)
}

// A From picked signs with that sender's signature, until the user picks one
// in the window: from then on a From change keeps the user's pick.
func TestComposePickedSignatureWinsOverFrom(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	belcova, err := f.e.Svc.CreateSignature(ctx, "Belcova")
	require.NoError(t, err)
	_, err = f.e.Svc.UpdateSignature(ctx, belcova.ID, core.SignaturePatch{HTML: ptr("Belcova SAS")})
	require.NoError(t, err)
	work, err := f.e.Svc.CreateSignature(ctx, "Work")
	require.NoError(t, err)
	_, err = f.e.Svc.UpdateSignature(ctx, work.ID, core.SignaturePatch{HTML: ptr("Acme Corp")})
	require.NoError(t, err)
	id, err := f.e.Svc.AddIdentity(ctx, f.acc.ID, core.IdentityInput{Name: "Belcova", Email: "contact@belcova.fr", SignatureID: belcova.ID})
	require.NoError(t, err)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)

	ch, err := f.page.SetFrom(f.ctx(1), f.acc.ID, id.ID, st.Revision)
	require.NoError(t, err)
	assert.Contains(t, ch.SignatureHTML, "Belcova SAS", "no pick yet: the sender's signature")

	picked, err := f.page.SetSignature(f.ctx(1), work.ID, ch.Revision)
	require.NoError(t, err)
	require.False(t, picked.Conflict)
	ch, err = f.page.SetFrom(f.ctx(1), f.acc.ID, 0, picked.Revision)
	require.NoError(t, err)
	assert.False(t, ch.Conflict)
	assert.Contains(t, ch.SignatureHTML, "Acme Corp", "the user's pick stays")
	assert.Equal(t, ch.Revision, f.stored(t, d.ID).Revision)
	_, _, sig := splitOf(f.stored(t, d.ID).HTML)
	assert.Contains(t, sig, "Acme Corp")
	assert.NotContains(t, sig, "Belcova SAS")

	none, err := f.page.SetSignature(f.ctx(1), 0, ch.Revision)
	require.NoError(t, err)
	ch, err = f.page.SetFrom(f.ctx(1), f.acc.ID, id.ID, none.Revision)
	require.NoError(t, err)
	assert.Empty(t, ch.SignatureHTML, "no signature, as picked")
}

func TestComposeAttachments(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	dir := t.TempDir()
	small, big := filepath.Join(dir, "notes.txt"), filepath.Join(dir, "big.bin")
	require.NoError(t, os.WriteFile(small, []byte("hello"), 0o600))
	fh, err := os.Create(big)
	require.NoError(t, err)
	require.NoError(t, fh.Truncate(26<<20)) // sparse
	require.NoError(t, fh.Close())
	f.pick = func() ([]string, error) { return []string{small, big}, nil }
	res, err := f.page.AddAttachments(f.ctx(1), d.Revision, false)
	require.NoError(t, err)
	assert.False(t, res.Conflict)
	require.Len(t, res.Attachments, 1)
	assert.Equal(t, "notes.txt", res.Attachments[0].Filename)
	assert.Equal(t, 5, res.Attachments[0].Size)
	assert.Equal(t, []string{"big.bin"}, res.TooLarge)
	assert.Empty(t, res.Failed)
	assert.Equal(t, d.Revision+1, res.Revision)
	assert.Equal(t, f.stored(t, d.ID).UpdatedAt.UnixMilli(), res.UpdatedAt)

	ch, err := f.page.RemoveAttachment(f.ctx(1), res.Attachments[0].ID, res.Revision)
	require.NoError(t, err)
	assert.Empty(t, ch.Attachments)
	assert.Equal(t, res.Revision+1, ch.Revision)
	assert.Empty(t, f.stored(t, d.ID).Attachments)
	assert.Equal(t, f.stored(t, d.ID).UpdatedAt.UnixMilli(), ch.UpdatedAt)

	f.pick = func() ([]string, error) { return nil, nil } // cancelled
	res, err = f.page.AddAttachments(f.ctx(1), ch.Revision, false)
	require.NoError(t, err)
	assert.Equal(t, ch.Revision, res.Revision)
	assert.Empty(t, res.Attachments)
}

// TestComposeAttachDropped checks that files dropped on the window are
// attached as picked ones are, and that a folder, a file over the limit and
// a path never dropped there are refused by name.
func TestComposeAttachDropped(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	f.c.Attach(2, f.draft(t, "new", 0).ID)
	dir := t.TempDir()
	a, b, big, folder := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.png"), filepath.Join(dir, "big.bin"), filepath.Join(dir, "Photos")
	require.NoError(t, os.WriteFile(a, []byte("aa"), 0o600))
	require.NoError(t, os.WriteFile(b, []byte("bbb"), 0o600))
	require.NoError(t, os.Mkdir(folder, 0o700))
	fh, err := os.Create(big)
	require.NoError(t, err)
	require.NoError(t, fh.Truncate(26<<20)) // sparse
	require.NoError(t, fh.Close())
	f.c.Dropped(1, []string{a, b, big, folder})
	f.c.Dropped(2, []string{"/etc/hosts"}) // another window's drop is not this one's

	res, err := f.page.AttachDropped(f.ctx(1), d.Revision, []string{a, b, big, folder, "/etc/hosts"}, false)
	require.NoError(t, err)
	assert.False(t, res.Conflict)
	var names []string
	for _, x := range res.Attachments {
		names = append(names, x.Filename)
	}
	assert.Equal(t, []string{"a.txt", "b.png"}, names)
	assert.Equal(t, []string{"big.bin"}, res.TooLarge)
	assert.Equal(t, []string{"hosts", "Photos"}, res.Failed)
	assert.Equal(t, f.stored(t, d.ID).Revision, res.Revision)

	stale, err := f.page.AttachDropped(f.ctx(1), d.Revision, []string{a}, false)
	require.NoError(t, err)
	assert.True(t, stale.Conflict)
	assert.Len(t, f.stored(t, d.ID).Attachments, 2)
}

func TestComposeAttachStale(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	f.pick = func() ([]string, error) { t.Fatal("no dialog for a stale revision"); return nil, nil }
	res, err := f.page.AddAttachments(f.ctx(1), d.Revision+1, false)
	require.NoError(t, err)
	assert.True(t, res.Conflict)
	ch, err := f.page.RemoveAttachment(f.ctx(1), 1, d.Revision+1)
	require.NoError(t, err)
	assert.True(t, ch.Conflict)
}

func TestComposeAttachPartial(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	dir := t.TempDir()
	ok := filepath.Join(dir, "ok.txt")
	require.NoError(t, os.WriteFile(ok, []byte("ok"), 0o600))
	f.pick = func() ([]string, error) { return []string{ok, filepath.Join(dir, "missing.txt")}, nil }
	res, err := f.page.AddAttachments(f.ctx(1), d.Revision, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"missing.txt"}, res.Failed)
	assert.Empty(t, res.TooLarge)
	stored := f.stored(t, d.ID)
	assert.Equal(t, stored.Revision, res.Revision)
	require.Len(t, res.Attachments, 1)
	assert.Equal(t, Attachment{ID: stored.Attachments[0].ID, Filename: "ok.txt", Size: 2}, res.Attachments[0])
}

func TestComposeReleaseWaitsForSave(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	inSave, resume := make(chan struct{}), make(chan struct{})
	saveHook = func() { close(inSave); <-resume }
	t.Cleanup(func() { saveHook = nil })
	saved := make(chan error)
	go func() {
		_, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>kept</p>", Revision: d.Revision})
		saved <- err
	}()
	<-inSave
	released := make(chan struct{})
	go func() { f.c.Release(1); close(released) }()
	select {
	case <-released:
		t.Fatal("Release did not wait for the save")
	case <-time.After(50 * time.Millisecond):
	}
	close(resume)
	require.NoError(t, <-saved)
	<-released
	assert.False(t, f.gone(t, d.ID), "the saved draft is not empty")
	_, err := f.page.Load(f.ctx(1))
	assert.ErrorIs(t, err, ErrNoDraft)
}

func TestComposeSendSendsLatest(t *testing.T) {
	f := newFixture(t, coretest.WithoutAutoSync()) // the message stays in the outbox
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{To: []string{"bob@example.com"}, Subject: "s", Body: "<p>latestbody</p>", Revision: d.Revision})
	require.NoError(t, err)
	sr, err := f.page.Send(f.ctx(1), res.Revision, "", 0)
	require.NoError(t, err)
	assert.True(t, sr.Sent)
	assert.Equal(t, []int{1}, f.done)
	assert.True(t, f.queued(t, d.ID))
	paths, err := filepath.Glob(filepath.Join(f.e.DataDir, "outbox", strconv.FormatInt(d.ID, 10)+"-*.eml"))
	require.NoError(t, err)
	require.Len(t, paths, 1)
	raw, err := os.ReadFile(paths[0])
	require.NoError(t, err)
	assert.Contains(t, string(raw), "latestbody")
}

// A program's change while the window is open is not sent unseen: the send
// reports the conflict and queues nothing (ADR 0043).
func TestComposeSendRefusesAProgramsChange(t *testing.T) {
	f := newFixture(t, coretest.WithoutAutoSync())
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{To: []string{"bob@example.com"}, Subject: "s", Body: "<p>shown</p>", Revision: d.Revision})
	require.NoError(t, err)
	d, err = f.e.Svc.GetDraft(t.Context(), d.ID)
	require.NoError(t, err)
	d.HTML = "<p>swapped</p>"
	_, err = f.e.Svc.SaveDraft(core.WithExternalSource(t.Context(), core.AuditMCP), d)
	require.NoError(t, err)
	sr, err := f.page.Send(f.ctx(1), res.Revision, "", 0)
	require.NoError(t, err)
	assert.True(t, sr.Conflict)
	assert.False(t, sr.Sent)
	assert.False(t, f.queued(t, d.ID))
}

func TestComposeSendWarnings(t *testing.T) {
	f := newFixture(t)
	f.e.InstallPlugin(t, "send-warn")
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{To: []string{"bob@example.com"}, Subject: "report", Body: "<p>x</p>", Revision: d.Revision})
	require.NoError(t, err)
	r1, err := f.page.Save(f.ctx(1), ComposeEdit{To: []string{"bob@example.com"}, Subject: "report", Body: "<p>y</p>", Revision: res.Revision})
	require.NoError(t, err)
	sr, err := f.page.Send(f.ctx(1), r1.Revision, "", 0)
	require.NoError(t, err)
	assert.False(t, sr.Sent)
	assert.Equal(t, []SendWarning{{Plugin: "send-warn", Message: "check before sending: report"}}, sr.Warnings)
	require.NotEmpty(t, sr.Digest)
	assert.Empty(t, f.done)

	old, err := f.page.Send(f.ctx(1), res.Revision, sr.Digest, 0)
	require.NoError(t, err)
	assert.True(t, old.Conflict)
	assert.False(t, old.Sent)
	assert.False(t, f.gone(t, d.ID), "nothing sent")

	sr, err = f.page.Send(f.ctx(1), r1.Revision, sr.Digest, 0)
	require.NoError(t, err)
	assert.True(t, sr.Sent)
	assert.True(t, f.queued(t, d.ID))
	assert.Equal(t, []int{1}, f.done)
}

func TestComposeSendBlocked(t *testing.T) {
	f := newFixture(t)
	f.e.InstallPlugin(t, "send-block")
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{To: []string{"bob@example.com"}, Subject: "report", Body: "<p>x</p>", Revision: d.Revision})
	require.NoError(t, err)
	sr, err := f.page.Send(f.ctx(1), res.Revision, "", 0)
	require.NoError(t, err)
	assert.False(t, sr.Sent)
	assert.Equal(t, &SendWarning{Plugin: "send-block", Message: "blocked: report"}, sr.Blocked)
	assert.False(t, f.gone(t, d.ID))
	assert.Empty(t, f.done)
}

func TestComposeLatest(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	_, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	d.HTML = "<p>elsewhere</p>"
	d, err = f.e.Svc.SaveDraft(t.Context(), d)
	require.NoError(t, err)
	st, err := f.page.Latest(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, "<p>elsewhere</p>", st.Body)
	assert.Equal(t, d.Revision, st.Revision)
	assert.False(t, st.FromProgram)

	// A program's change since: the page asks for a check (ADR 0043).
	d.HTML = "<p>a program's</p>"
	_, err = f.e.Svc.SaveDraft(core.WithExternalSource(t.Context(), core.AuditMCP), d)
	require.NoError(t, err)
	st, err = f.page.Latest(f.ctx(1))
	require.NoError(t, err)
	assert.True(t, st.FromProgram)
}

func TestComposeReleaseDeletesEmpty(t *testing.T) {
	f := newFixture(t)
	edit := func(d core.Draft, fn func(*core.Draft)) core.Draft {
		fn(&d)
		d, err := f.e.Svc.SaveDraft(t.Context(), d)
		require.NoError(t, err)
		return d
	}
	reply := f.replyDraft(t)
	withAttachment := f.draft(t, "new", 0)
	src := filepath.Join(t.TempDir(), "a.txt")
	require.NoError(t, os.WriteFile(src, []byte("a"), 0o600))
	_, err := f.e.Svc.AddAttachment(t.Context(), withAttachment.ID, src, false)
	require.NoError(t, err)
	deleted := map[string]core.Draft{
		"new":              f.draft(t, "new", 0),
		"reply":            reply,
		"blank paragraphs": edit(f.draft(t, "new", 0), func(d *core.Draft) { d.HTML = "<p></p><p> </p><p>&nbsp;</p>" + d.HTML }),
	}
	kept := map[string]core.Draft{
		"subject":               edit(f.draft(t, "new", 0), func(d *core.Draft) { d.Subject = "s" }),
		"reply, subject edited": edit(f.replyDraft(t), func(d *core.Draft) { d.Subject = "other" }),
		"bcc":                   edit(f.draft(t, "new", 0), func(d *core.Draft) { d.Bcc = []string{"x@example.com"} }),
		"attachment":            withAttachment,
		"body":                  edit(f.draft(t, "new", 0), func(d *core.Draft) { d.HTML = "<p>text</p>" + d.HTML }),
	}
	win := 0
	for _, set := range []map[string]core.Draft{deleted, kept} {
		for _, d := range set {
			win++
			f.c.Attach(win, d.ID)
			f.c.Release(win)
			_, err := f.page.Load(f.ctx(win))
			assert.ErrorIs(t, err, ErrNoDraft)
		}
	}
	for name, d := range deleted {
		assert.True(t, f.gone(t, d.ID), name)
	}
	for name, d := range kept {
		assert.False(t, f.gone(t, d.ID), name)
	}
}

func TestComposeSaveAfterDeleteRefused(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	require.NoError(t, f.e.Svc.DeleteDraft(t.Context(), d.ID))
	_, err = f.page.Save(f.ctx(1), ComposeEdit{Subject: "s", Body: "<p>x</p>", Revision: st.Revision})
	assert.Error(t, err)
	assert.True(t, f.gone(t, d.ID))
}

// A write from elsewhere while the dialog is open: nothing is added, and the
// page hears Conflict, not the other writer's revision as its own.
func TestComposeAttachExternalEditConflicts(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	src := filepath.Join(t.TempDir(), "a.txt")
	require.NoError(t, os.WriteFile(src, []byte("a"), 0o600))
	for _, picked := range [][]string{{src}, nil} {
		cur := f.stored(t, d.ID)
		f.pick = func() ([]string, error) {
			cur.Subject = "elsewhere"
			_, err := f.e.Svc.SaveDraft(t.Context(), cur)
			require.NoError(t, err)
			return picked, nil
		}
		res, err := f.page.AddAttachments(f.ctx(1), cur.Revision, false)
		require.NoError(t, err)
		assert.True(t, res.Conflict, "%v", picked)
		assert.Empty(t, f.stored(t, d.ID).Attachments)
	}
}

// Closing while the dialog is open: Release does not wait for the dialog,
// and the files picked afterwards are dropped.
func TestComposeReleaseDuringDialog(t *testing.T) {
	f := newFixture(t)
	empty := f.draft(t, "new", 0)
	kept := f.draft(t, "new", 0)
	kept.Subject = "s"
	kept, err := f.e.Svc.SaveDraft(t.Context(), kept)
	require.NoError(t, err)
	src := filepath.Join(t.TempDir(), "a.txt")
	require.NoError(t, os.WriteFile(src, []byte("a"), 0o600))
	for win, d := range map[int]core.Draft{1: empty, 2: kept} {
		f.c.Attach(win, d.ID)
		inDialog, picked := make(chan struct{}), make(chan struct{})
		f.pick = func() ([]string, error) { close(inDialog); <-picked; return []string{src}, nil }
		done := make(chan error)
		go func() {
			_, err := f.page.AddAttachments(f.ctx(win), d.Revision, false)
			done <- err
		}()
		<-inDialog
		f.c.Release(win) // returns while the dialog is still open
		close(picked)
		assert.ErrorIs(t, <-done, ErrNoDraft)
	}
	assert.True(t, f.gone(t, empty.ID))
	assert.Empty(t, f.stored(t, kept.ID).Attachments)
}

// SendLater opens send later on the calling window at the page's time and
// passes the time chosen back, 0 for none; a page with no window to show it
// on gets none.
func TestComposeSendLater(t *testing.T) {
	var win int
	var initial int64
	p := NewComposePage(NewCompose(), PageDeps{
		WinOf: func(context.Context) (int, bool) { return 3, true },
		SendLater: func(w int, at int64) int64 {
			win, initial = w, at
			return at + 60_000
		},
	})
	at, err := p.SendLater(t.Context(), 1_800_000_000_000)
	require.NoError(t, err)
	assert.Equal(t, int64(1_800_000_060_000), at)
	assert.Equal(t, 3, win)
	assert.Equal(t, int64(1_800_000_000_000), initial)

	p = NewComposePage(NewCompose(), PageDeps{WinOf: func(context.Context) (int, bool) { return 0, false }})
	at, err = p.SendLater(t.Context(), 1_800_000_000_000)
	assert.ErrorIs(t, err, ErrNoDraft)
	assert.Zero(t, at)
}

// PopupMenu shows the page's entries on the calling window and passes the
// choice back; a menu past the limits, or a page with no window to show it
// on, gets none.
func TestComposePopupMenu(t *testing.T) {
	type shown struct {
		win, x, y int
		entries   []MenuEntry
	}
	var got shown
	p := NewComposePage(NewCompose(), PageDeps{
		WinOf: func(context.Context) (int, bool) { return 3, true },
		PopupMenu: func(win int, entries []MenuEntry, x, y int) string {
			got = shown{win, x, y, entries}
			return "later"
		},
	})
	entries := []MenuEntry{{ID: "now", Label: "now"}, {Separator: true}, {ID: "later", Label: "later…", Radio: true, Checked: true}}
	id, err := p.PopupMenu(t.Context(), entries, 10, 20)
	require.NoError(t, err)
	assert.Equal(t, "later", id)
	assert.Equal(t, shown{3, 10, 20, entries}, got)

	_, err = p.PopupMenu(t.Context(), []MenuEntry{{ID: "x", Label: "x", Icon: "not-an-icon"}}, 0, 0)
	assert.ErrorIs(t, err, ErrBadMenu)

	p = NewComposePage(NewCompose(), PageDeps{WinOf: func(context.Context) (int, bool) { return 0, false }})
	id, err = p.PopupMenu(t.Context(), entries, 0, 0)
	assert.ErrorIs(t, err, ErrNoDraft)
	assert.Equal(t, "", id)
}

// SetFormat turns the window's draft plain and back: a plain draft's body is
// its text's paragraphs, its quote the "> " lines it is sent with and its
// signature text; a save of the page's text keeps it plain. A stale
// revision is a Conflict.
func TestComposeSetFormat(t *testing.T) {
	f := newFixture(t, coretest.WithoutAutoSync())
	d := f.replyDraft(t)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, core.FormatHTML, st.Format)
	res, err := f.page.Save(f.ctx(1), ComposeEdit{To: st.To, Subject: st.Subject, Body: "<p><b>Sure</b>, see <a href=\"https://e.com\">this</a></p>", Revision: st.Revision})
	require.NoError(t, err)

	stale, err := f.page.SetFormat(f.ctx(1), core.FormatPlain, st.Revision)
	require.NoError(t, err)
	assert.True(t, stale.Conflict)
	_, err = f.page.SetFormat(f.ctx(1), "rtf", res.Revision)
	require.Error(t, err)

	ch, err := f.page.SetFormat(f.ctx(1), core.FormatPlain, res.Revision)
	require.NoError(t, err)
	require.False(t, ch.Conflict)
	assert.Equal(t, core.FormatPlain, ch.Format)
	assert.Equal(t, mail.PlainHTML("Sure, see this (https://e.com)"), ch.Body)
	assert.Regexp(t, `(?m)^> the plan$`, ch.Quote)
	assert.Equal(t, "Alice\nGodwit", ch.SignatureHTML, "the text it is sent as, for a pre-wrap block")
	assert.Greater(t, ch.Revision, res.Revision)

	res, err = f.page.Save(f.ctx(1), ComposeEdit{To: st.To, Subject: st.Subject, Body: mail.PlainHTML("Sure.\n\n  Two spaces"), Revision: ch.Revision})
	require.NoError(t, err)
	st, err = f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, core.FormatPlain, st.Format)
	assert.Equal(t, "Sure.\n\n  Two spaces", mail.PlainText(st.Body))

	ch, err = f.page.SetFormat(f.ctx(1), core.FormatHTML, res.Revision)
	require.NoError(t, err)
	assert.Equal(t, core.FormatHTML, ch.Format)
	assert.Equal(t, mail.PlainHTML("Sure.\n\n  Two spaces"), ch.Body, "the paragraphs, now HTML")
	assert.Contains(t, ch.SignatureHTML, "Godwit")
}

// OpenAttachment opens an attachment of the calling window's draft only.
func TestComposeOpenAttachment(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	type opened struct{ draft, id int64 }
	var got []opened
	page := NewComposePage(f.c, PageDeps{
		WinOf: func(ctx context.Context) (int, bool) {
			w, ok := ctx.Value(winKey{}).(int)
			return w, ok
		},
		OpenAttachment: func(_ context.Context, draftID, id int64) error {
			got = append(got, opened{draftID, id})
			return nil
		},
	})
	require.NoError(t, page.OpenAttachment(f.ctx(1), 5))
	assert.Equal(t, []opened{{d.ID, 5}}, got)
	assert.ErrorIs(t, page.OpenAttachment(f.ctx(2), 5), ErrNoDraft, "a window without a draft opens nothing")
	assert.Len(t, got, 1)
}

// An image for the body: picked or pasted, it is shown from Images, never
// listed with the files, and survives a save and a reopen as cid:.
func TestComposeInlineImages(t *testing.T) {
	f := newFixture(t)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewGray(image.Rect(0, 0, 2, 2))))
	dir := t.TempDir()
	shot, notes := filepath.Join(dir, "shot.png"), filepath.Join(dir, "notes.txt")
	require.NoError(t, os.WriteFile(shot, b.Bytes(), 0o600))
	require.NoError(t, os.WriteFile(notes, []byte("notes"), 0o600))
	f.pick = func() ([]string, error) { return []string{shot, notes}, nil }
	res, err := f.page.AddAttachments(f.ctx(1), d.Revision, true)
	require.NoError(t, err)
	assert.False(t, res.Conflict)
	assert.Equal(t, []string{"notes.txt"}, res.NotImage)
	require.Len(t, res.Images, 1)
	img := res.Images[0]
	assert.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(b.Bytes()), img.URL)
	assert.Empty(t, res.Attachments, "shown in the body, not listed")

	var g bytes.Buffer
	require.NoError(t, png.Encode(&g, image.NewGray(image.Rect(0, 0, 3, 3))))
	pasted, err := f.page.AddImage(f.ctx(1), res.Revision, "../../Pasted.png", base64.StdEncoding.EncodeToString(g.Bytes()))
	require.NoError(t, err)
	require.Len(t, pasted.Images, 1)
	assert.Equal(t, pasted.Revision, f.stored(t, d.ID).Revision)
	names := []string{}
	for _, a := range f.stored(t, d.ID).Attachments {
		names = append(names, a.Filename)
	}
	assert.Equal(t, []string{"shot.png", "Pasted.png"}, names, "a base name only")

	// An image dropped on the body from the file manager.
	dropped := filepath.Join(dir, "dropped.png")
	var h bytes.Buffer
	require.NoError(t, png.Encode(&h, image.NewGray(image.Rect(0, 0, 4, 4))))
	require.NoError(t, os.WriteFile(dropped, h.Bytes(), 0o600))
	f.c.Dropped(1, []string{dropped})
	drop, err := f.page.AttachDropped(f.ctx(1), pasted.Revision, []string{dropped}, true)
	require.NoError(t, err)
	require.Len(t, drop.Images, 1)
	assert.Empty(t, drop.Attachments)
	pasted.Revision = drop.Revision

	body := `<p>See:</p><img src="cid:` + img.CID + `"><img src="cid:` + pasted.Images[0].CID + `">`
	saved, err := f.page.Save(f.ctx(1), ComposeEdit{To: []string{"bob@example.com"}, Body: body, Revision: pasted.Revision})
	require.NoError(t, err)
	assert.False(t, saved.Conflict)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Equal(t, []string{img.CID, pasted.Images[0].CID}, mail.CIDs(st.Body))
	assert.Equal(t, map[string]string{img.CID: img.URL, pasted.Images[0].CID: pasted.Images[0].URL}, st.Images)
	assert.Empty(t, st.Attachments)
}
