package core

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/internal/testclock"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/syncserver"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// wires is a device's network to the account's server, for tests to cut.
type wires struct {
	mu    sync.Mutex
	down  bool                                                // nothing gets through
	fault func(r *http.Request) (lostAnswer, lostAsk bool)    // for each request
	seen  func(r *http.Request, body []byte, answered []byte) // each request that got through
	asked int
	live  map[*context.CancelFunc]bool // requests under way
	// handler stands in for the server at the other end, if set.
	handler http.Handler
}

var (
	errCut   = errors.New("the network is down")
	wiresFor sync.Map // data directory → *wires
)

func (w *wires) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	down, fault, seen, handler := w.down, w.fault, w.seen, w.handler
	w.asked++
	ctx, cancel := context.WithCancel(r.Context())
	if w.live == nil {
		w.live = map[*context.CancelFunc]bool{}
	}
	w.live[&cancel] = true
	w.mu.Unlock()
	r = r.WithContext(ctx)
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.live, &cancel)
	}()
	if down {
		return nil, errCut
	}
	lostAnswer, lostAsk := false, false
	if fault != nil {
		lostAnswer, lostAsk = fault(r)
	}
	if lostAsk {
		return nil, errCut
	}
	var body []byte
	if r.Body != nil && seen != nil {
		body, _ = io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
	}
	var res *http.Response
	var err error
	if handler != nil {
		rec := httptest.NewRecorder()
		if r.Body == nil {
			r.Body = http.NoBody
		}
		handler.ServeHTTP(rec, r)
		res = rec.Result()
	} else {
		res, err = http.DefaultTransport.RoundTrip(r)
	}
	if err == nil && lostAnswer {
		res.Body.Close()
		return nil, errCut
	}
	if err == nil && seen != nil {
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		res.Body = io.NopCloser(strings.NewReader(string(raw)))
		seen(r, body, raw)
	}
	return res, err
}

func (w *wires) cut(down bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.down = down
	for cancel := range w.live {
		if down {
			(*cancel)()
		}
	}
}

// accountServer is a real account server.
type accountServer struct {
	store *syncserver.Store
	url   string
	dir   string
}

func newAccountServer(t testing.TB) *accountServer {
	ctx, cancel := context.WithCancel(context.Background())
	dir := t.TempDir()
	st, err := syncserver.Open(ctx, dir, 1<<30)
	require.NoError(t, err)
	srv := httptest.NewServer(syncserver.NewServer(ctx, st))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		cancel()
		srv.Close()
		st.Close()
	})
	return &accountServer{st, srv.URL, dir}
}

func (a *accountServer) key(t testing.TB) string {
	code, _, err := a.store.Enrol(bg, syncserver.Scopes, false)
	require.NoError(t, err)
	return syncserver.KeyPrefix + code
}

// device is one of the user's Godwits.
type device struct {
	t     testing.TB
	name  string
	s     *Service
	opts  Options
	net   *wires
	clock *testclock.Clock
	acc   Account
}

type accountTest struct {
	t      testing.TB
	server *accountServer
	im     *testmail.IMAP
	smtp   string
	inbox  *testmail.Inbox
}

func newAccountTest(t *testing.T) *accountTest {
	t.Helper()
	keyring.MockInit()
	old := syncTransport
	syncTransport = func(s *Service) http.RoundTripper {
		w, _ := wiresFor.LoadOrStore(s.dataDir, &wires{})
		return w.(*wires)
	}
	t.Cleanup(func() { syncTransport = old })
	e := &accountTest{t: t, server: newAccountServer(t), im: testmail.StartIMAP(t)}
	e.smtp, e.inbox = testmail.StartSMTP(t)
	return e
}

const testEmail = "alice@example.org"

// device starts a Godwit with the mail account, in no Godwit account yet.
func (e *accountTest) device(t *testing.T, name string) *device {
	t.Helper()
	d := &device{t: t, name: name, opts: Options{DataDir: t.TempDir(), ImageClient: loopbackImageClient(), SystemLanguage: "en"}, clock: testclock.New(time.Now())}
	w, _ := wiresFor.LoadOrStore(d.opts.DataDir, &wires{})
	d.net = w.(*wires)
	d.start()
	t.Cleanup(func() { d.s.Close() })
	acc, err := d.s.AddAccount(bg, internalInput(t, e.im.Addr, e.smtp, testEmail, true))
	require.NoError(t, err)
	d.acc = acc
	return d
}

func (d *device) start() {
	old := testClock
	testClock = Clock(d.clock)
	defer func() { testClock = old }()
	s, err := New(bg, d.opts)
	require.NoError(d.t, err)
	d.s = s
}

// devices are n Godwits in one account.
func (e *accountTest) devices(t *testing.T, names ...string) []*device {
	t.Helper()
	var out []*device
	for i, n := range names {
		d := e.device(t, n)
		key := ""
		if i == 0 {
			key = e.server.key(t)
		} else {
			inv, err := out[0].s.InviteSyncDevice(bg, false)
			require.NoError(t, err)
			key = inv.Key
		}
		d.join(e.server.url, key)
		d.sync()
		out = append(out, d)
	}
	settle(out...)
	return out
}

func (d *device) join(url, key string) {
	d.t.Helper()
	_, err := d.s.JoinSyncAccount(bg, url, key, d.name)
	require.NoError(d.t, err, d.name)
}

func (d *device) sync() {
	d.t.Helper()
	require.NoError(d.t, d.s.SyncAccountNow(bg), d.name)
}

// settle has the devices hear all there is from each other.
func settle(ds ...*device) {
	for range 3 {
		for _, d := range ds {
			d.t.Helper()
			d.sync()
		}
	}
}

func (d *device) write(subject, text string) Draft {
	d.t.Helper()
	dr, err := d.s.NewDraft(bg, d.acc.ID, "new", 0)
	require.NoError(d.t, err)
	dr.To, dr.Subject, dr.HTML = []string{"bob@example.com"}, subject, "<p>"+text+"</p>"
	dr, err = d.s.SaveDraft(bg, dr)
	require.NoError(d.t, err)
	return dr
}

func (d *device) drafts() []Draft {
	d.t.Helper()
	l, err := d.s.ListDrafts(bg, d.acc.ID)
	require.NoError(d.t, err)
	slices.SortFunc(l, func(a, b Draft) int { return strings.Compare(a.Subject+a.HTML, b.Subject+b.HTML) })
	return l
}

func (d *device) draft(subject string) Draft {
	d.t.Helper()
	for _, dr := range d.drafts() {
		if dr.Subject == subject {
			return dr
		}
	}
	require.Fail(d.t, "no draft "+subject, "on "+d.name)
	return Draft{}
}

func (d *device) edit(dr Draft, html string) Draft {
	d.t.Helper()
	dr.HTML = html
	dr, err := d.s.SaveDraft(bg, dr)
	require.NoError(d.t, err)
	return dr
}

// told are the conflicts that d tells its user of while f runs.
func (d *device) told(f func()) []events.Event {
	ch, stop := d.s.Subscribe()
	f()
	time.Sleep(20 * time.Millisecond)
	stop()
	var out []events.Event
	for ev := range ch {
		if ev.Type == events.DraftConflict {
			out = append(out, ev)
		}
	}
	return out
}

func TestSyncAccountDrafts(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	dr := mac.write("hello", "one")
	file := filepath.Join(t.TempDir(), "plan.txt")
	require.NoError(t, os.WriteFile(file, []byte("the plan"), 0o600))
	_, err := mac.s.AddAttachment(bg, dr.ID, file, false)
	require.NoError(t, err)
	png := filepath.Join(t.TempDir(), "dot.png")
	require.NoError(t, os.WriteFile(png, testPNG(t), 0o600))
	img, err := mac.s.AddAttachment(bg, dr.ID, png, true)
	require.NoError(t, err)
	dr = mac.draft("hello")
	dr.Cc, dr.ReadReceipt, dr.Headers = []string{"Carol <carol@example.com>"}, true, []mail.Header{{Name: "X-Case", Value: "7"}}
	mac.edit(dr, `<p>one <img src="cid:`+img.ContentID+`"></p>`)
	settle(ds...)

	got := phone.draft("hello")
	want := mac.draft("hello")
	require.Equal(t, want.HTML, got.HTML)
	require.Equal(t, []any{want.To, want.Cc, want.ReadReceipt, want.Headers, want.Format, want.Mode}, []any{got.To, got.Cc, got.ReadReceipt, got.Headers, got.Format, got.Mode})
	require.Len(t, got.Attachments, 2)
	files, err := phone.s.DraftAttachmentFiles(bg, got.ID, []int64{got.Attachments[0].ID})
	require.NoError(t, err)
	data, err := os.ReadFile(files[0].Path)
	require.NoError(t, err)
	require.Equal(t, "the plan", string(data))

	// Back the other way: the file goes, the text changes, the image stays.
	require.NoError(t, phone.s.RemoveAttachment(bg, got.ID, got.Attachments[0].ID))
	keep := got.Attachments[1].ID
	phone.edit(phone.draft("hello"), got.HTML+"<p>two</p>")
	settle(ds...)
	back := mac.draft("hello")
	require.Equal(t, dr.ID, back.ID, "the same draft, not another")
	require.Contains(t, back.HTML, "two")
	require.Len(t, back.Attachments, 1)
	require.Equal(t, keep, phone.draft("hello").Attachments[0].ID)

	// Deleted on one, deleted on both.
	require.NoError(t, mac.s.DeleteDraft(bg, back.ID))
	settle(ds...)
	require.Empty(t, phone.drafts())
	require.NoDirExists(t, phone.s.draftDir(got.ID))

	// A draft that was only opened is nobody's business.
	_, err = mac.s.NewDraft(bg, mac.acc.ID, "new", 0)
	require.NoError(t, err)
	settle(ds...)
	require.Empty(t, phone.drafts())
}

// A draft that two devices changed is two drafts, on both.
func TestSyncAccountDraftConflict(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "one")
	settle(ds...)
	mac.edit(mac.draft("hello"), "<p>one from the mac</p>")
	phone.edit(phone.draft("hello"), "<p>one from the phone</p>")
	var told []events.Event
	mac.sync()
	told = phone.told(phone.sync)
	settle(ds...)
	for _, d := range ds {
		l := d.drafts()
		require.Len(t, l, 2, d.name)
		require.Contains(t, l[0].HTML, "mac")
		require.Contains(t, l[1].HTML, "phone")
	}
	require.Len(t, told, 1)
	require.Contains(t, []string{DraftDeviceNewer, DraftDeviceOlder}, told[0].Kind)
	other, err := phone.s.GetDraft(bg, told[0].DraftID)
	require.NoError(t, err)
	require.Contains(t, other.HTML, "from the mac")
	own, err := phone.s.GetDraft(bg, told[0].OwnDraftID)
	require.NoError(t, err)
	require.Contains(t, own.HTML, "from the phone")

	// Both wrote the same: one draft.
	d := mac.write("same", "x")
	settle(ds...)
	mac.edit(d, "<p>the same words</p>")
	phone.edit(phone.draft("same"), "<p>the same words</p>")
	settle(ds...)
	require.Len(t, mac.drafts(), 3)
	require.Len(t, phone.drafts(), 3)

	// Deleted here, edited there: it is back.
	require.NoError(t, mac.s.DeleteDraft(bg, mac.draft("same").ID))
	phone.edit(phone.draft("same"), "<p>more words</p>")
	settle(ds...)
	require.Contains(t, mac.draft("same").HTML, "more words")
	require.NoError(t, phone.s.DeleteDraft(bg, phone.draft("same").ID))
	mac.edit(mac.draft("same"), "<p>even more</p>")
	settle(ds...)
	require.Contains(t, phone.draft("same").HTML, "even more")
}

// An answer that got lost is no conflict.
func TestSyncAccountLostAnswer(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "one")
	lose := func(d *device) {
		d.net.fault = func(r *http.Request) (bool, bool) { return r.Method == "POST", false }
		require.ErrorIs(t, d.s.SyncAccountNow(bg), ErrSyncAccountUnreachable)
		d.net.fault = nil
	}
	lose(mac)
	phone.sync()
	require.Contains(t, phone.draft("hello").HTML, "one", "it was written")
	mac.edit(mac.draft("hello"), "<p>two</p>")
	lose(mac)
	phone.sync()
	phone.edit(phone.draft("hello"), "<p>two and three</p>")
	settle(ds...)
	for _, d := range ds {
		require.Len(t, d.drafts(), 1, d.name)
		require.Contains(t, d.draft("hello").HTML, "three", d.name)
	}
}

func (d *device) send(dr Draft) {
	d.t.Helper()
	require.NoError(d.t, d.s.Send(bg, dr.ID))
}

// post lets the undo window pass and sends what may go.
func (d *device) post() {
	d.t.Helper()
	d.clock.Advance(UndoSendWindow + time.Second)
	require.NoError(d.t, d.s.SyncNow(bg, d.acc.ID))
}

func (d *device) outbox() []OutboxItem {
	d.t.Helper()
	l, err := d.s.ListOutbox(bg, d.acc.ID)
	require.NoError(d.t, err)
	return l
}

func TestSyncAccountSend(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "one")
	settle(ds...)

	// While the mac's outbox has it, the phone can only read it.
	mac.send(mac.draft("hello"))
	settle(ds...)
	held := phone.draft("hello")
	require.Equal(t, "mac", held.SendingFrom)
	require.False(t, held.SendingStarted)
	_, err := phone.s.SaveDraft(bg, held)
	require.ErrorIs(t, err, ErrDraftElsewhere)
	require.ErrorIs(t, phone.s.Send(bg, held.ID), ErrDraftElsewhere)
	require.ErrorIs(t, phone.s.DeleteDraft(bg, held.ID), ErrDraftElsewhere)

	// Undone on the mac, it is free again.
	require.NoError(t, mac.s.CancelOutbox(bg, mac.outbox()[0].ID))
	settle(ds...)
	require.Empty(t, phone.draft("hello").SendingFrom)

	mac.send(mac.draft("hello"))
	mac.post()
	require.Len(t, e.inbox.Messages(), 1)
	settle(ds...)
	require.Empty(t, phone.drafts())
	require.Empty(t, mac.drafts())
}

// Two devices send one draft while they cannot hear of each other: one mail.
func TestSyncAccountTwoSend(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "one", "two")
	one, two := ds[0], ds[1]
	one.write("hello", "text")
	settle(ds...)
	one.send(one.draft("hello"))
	two.send(two.draft("hello"))
	one.post()
	require.Len(t, e.inbox.Messages(), 1)
	told := two.told(two.post)
	require.Len(t, e.inbox.Messages(), 1, "the second device stops")
	require.Len(t, told, 1)
	require.Equal(t, DraftSentElsewhere, told[0].Kind)
	require.Zero(t, told[0].DraftID)
	settle(ds...)
	require.Empty(t, one.drafts())
	require.Empty(t, two.drafts())

	// The second one had more text: it is kept, and not sent.
	one.write("again", "text")
	settle(ds...)
	two.edit(two.draft("again"), "<p>text, and more</p>")
	one.send(one.draft("again"))
	two.send(two.draft("again"))
	one.post()
	told = two.told(two.post)
	require.Len(t, told, 1)
	require.Equal(t, DraftSentElsewhere, told[0].Kind)
	settle(ds...)
	require.Len(t, e.inbox.Messages(), 2)
	for _, d := range ds {
		require.Contains(t, d.draft("again").HTML, "and more", d.name)
		require.Empty(t, d.outbox(), d.name)
	}

	// Changed on one while the other sends it: both versions are named.
	one.write("third", "text")
	settle(ds...)
	two.edit(two.draft("third"), "<p>text, changed</p>")
	two.sync()
	own := one.draft("third").ID
	one.send(one.draft("third"))
	told = one.told(one.sync)
	require.Len(t, told, 1)
	require.Equal(t, []any{DraftDeviceNewer, own}, []any{told[0].Kind, told[0].OwnDraftID})
	other, err := one.s.GetDraft(bg, told[0].DraftID)
	require.NoError(t, err)
	require.Contains(t, other.HTML, "changed")
}

// Without an answer from the account, a mail that another device may have
// waits, and then the user is asked. One that none has just goes.
func TestSyncAccountSendUnanswered(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("shared", "text")
	settle(ds...)
	phone.net.cut(true)
	phone.write("mine", "text")
	phone.send(phone.draft("mine"))
	phone.post()
	require.Len(t, e.inbox.Messages(), 1, "nobody else ever had it")

	phone.send(phone.draft("shared"))
	phone.post()
	require.Equal(t, "queued", phone.outbox()[0].State)
	phone.clock.Advance(leavePatience)
	require.NoError(t, phone.s.SyncNow(bg, phone.acc.ID))
	it := phone.outbox()[0]
	require.Equal(t, "failed", it.State)
	require.Equal(t, OutboxUnconfirmed, it.Failure.Reason)
	require.Len(t, e.inbox.Messages(), 1)

	// The user sends it all the same.
	require.NoError(t, phone.s.ResolveOutbox(bg, it.ID, "resend"))
	require.NoError(t, phone.s.SyncNow(bg, phone.acc.ID))
	require.Len(t, e.inbox.Messages(), 2)
	phone.net.cut(false)
	settle(ds...)
	require.Empty(t, mac.drafts(), "it left, so it goes")
	require.Empty(t, phone.drafts())

	// He may also find out that another device did.
	mac.write("third", "text")
	settle(ds...)
	phone.net.cut(true)
	phone.send(phone.draft("third"))
	phone.post()
	phone.clock.Advance(leavePatience)
	require.NoError(t, phone.s.SyncNow(bg, phone.acc.ID))
	mac.send(mac.draft("third"))
	mac.post()
	require.Len(t, e.inbox.Messages(), 3)
	require.NoError(t, phone.s.ResolveOutbox(bg, phone.outbox()[0].ID, "resend"))
	phone.net.cut(false)
	require.NoError(t, phone.s.SyncNow(bg, phone.acc.ID))
	require.Len(t, e.inbox.Messages(), 3)
	settle(ds...)
	require.Empty(t, phone.drafts())
}

// The user takes a draft back from a device that does not get to send it.
func TestSyncAccountTakeDraftBack(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	file := filepath.Join(t.TempDir(), "plan.txt")
	require.NoError(t, os.WriteFile(file, []byte("the plan"), 0o600))
	_, err := mac.s.AddAttachment(bg, mac.write("hello", "text").ID, file, false)
	require.NoError(t, err)
	settle(ds...)
	mac.send(mac.draft("hello"))
	settle(ds...)
	mac.net.cut(true)
	held := phone.draft("hello")
	require.Equal(t, "mac", held.SendingFrom)
	require.NoError(t, phone.s.exec(bg, sqlite.Statement{SQL: "DELETE FROM sync_blobs"})) // not sure that the server has the file
	require.NoError(t, phone.s.TakeDraftBack(bg, held.ID))
	require.Empty(t, phone.draft("hello").SendingFrom)
	phone.edit(phone.draft("hello"), "<p>better text</p>")
	phone.sync()
	mac.net.cut(false)
	told := mac.told(mac.post)
	require.Empty(t, e.inbox.Messages(), "the mac heard first")
	require.Len(t, told, 1)
	require.Equal(t, DraftTakenBack, told[0].Kind)
	settle(ds...)
	require.Empty(t, mac.outbox())
	require.Len(t, mac.drafts(), 1)
	require.Contains(t, mac.draft("hello").HTML, "better")
	phone.send(phone.draft("hello"))
	phone.post()
	require.Len(t, e.inbox.Messages(), 1)
}

// A mail whose device stopped after it was given leave asks again.
func TestSyncAccountLeaveAfterCrash(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "text")
	settle(ds...)
	e.inbox.RejectAuth(false)
	mac.send(mac.draft("hello"))
	mac.clock.Advance(UndoSendWindow + time.Second)
	item := mac.outbox()[0]
	ok, err := mac.s.mayLeave(bg, outboxRow{id: item.ID, draftID: item.DraftID, state: "queued"})
	require.NoError(t, err)
	require.True(t, ok)
	phone.sync()
	held := phone.draft("hello")
	require.True(t, held.SendingStarted)
	require.NoError(t, mac.s.Close())
	require.NoError(t, phone.s.TakeDraftBack(bg, held.ID))
	mac.start()
	require.NoError(t, mac.s.SyncNow(bg, mac.acc.ID))
	require.Empty(t, e.inbox.Messages())
	require.Empty(t, mac.outbox())
	settle(ds...)
	require.Len(t, mac.drafts(), 1)
	require.Empty(t, phone.draft("hello").SendingFrom)
}

func testPNG(t testing.TB) []byte {
	b, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	require.NoError(t, err)
	return b
}

func (d *device) settings(change func(*Settings)) Settings {
	d.t.Helper()
	st, err := d.s.GetSettings(bg)
	require.NoError(d.t, err)
	if change != nil {
		change(&st)
		st, err = d.s.SetSettings(bg, st)
		require.NoError(d.t, err)
	}
	return st
}

// state is what d has of all that travels but drafts, as text.
func (d *device) state() string {
	d.t.Helper()
	var b strings.Builder
	st := d.settings(nil)
	all, err := settingsMap(st)
	require.NoError(d.t, err)
	for _, n := range syncSettingNames {
		fmt.Fprintf(&b, "%s=%s\n", n, all[n])
	}
	q := func(sql string) {
		rows, err := d.s.db.Query(bg, sql)
		require.NoError(d.t, err)
		for _, r := range rows.Values {
			fmt.Fprintln(&b, r...)
		}
	}
	q("SELECT 'label', name, description, color, icon, builtin FROM labels ORDER BY position, id")
	q("SELECT 'view', name, icon FROM saved_views ORDER BY position, id")
	q("SELECT 'signature', name, html FROM signatures ORDER BY name, html")
	q("SELECT 'account', a.email, a.name, a.alias, a.ai_instructions, s.name FROM accounts a LEFT JOIN signatures s ON s.id = a.signature_id ORDER BY a.email")
	q("SELECT 'identity', i.name, i.email, i.reply_to, i.is_default, s.name FROM identities i LEFT JOIN signatures s ON s.id = i.signature_id ORDER BY i.email, i.name")
	for _, key := range []string{trustedSenders, blockedSenders} {
		l, err := d.s.readList(bg, key)
		require.NoError(d.t, err)
		slices.Sort(l)
		fmt.Fprintln(&b, key, l)
	}
	return b.String()
}

func TestSyncAccountTheRest(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	sig, err := mac.s.CreateSignature(bg, "Work")
	require.NoError(t, err)
	html := SignatureHTMLPrefix + `<p>Alice <img src="data:image/png;base64,` + base64.StdEncoding.EncodeToString(testPNG(t)) + `"></p>`
	_, err = mac.s.UpdateSignature(bg, sig.ID, SignaturePatch{HTML: &html})
	require.NoError(t, err)
	name, about := "Alice A.", "I sell boats."
	_, err = mac.s.UpdateAccount(bg, mac.acc.ID, AccountPatch{Name: &name, SignatureID: &sig.ID, AIInstructions: &about})
	require.NoError(t, err)
	_, err = mac.s.AddIdentity(bg, mac.acc.ID, IdentityInput{Name: "Shop", Email: "shop@example.org", SignatureID: sig.ID, IsDefault: true})
	require.NoError(t, err)
	label, err := mac.s.CreateLabel(bg, LabelInput{Name: "Clients", Color: "red", Icon: "team"})
	require.NoError(t, err)
	_, err = mac.s.SaveView(bg, SavedView{Name: "Clients", Icon: "team", Doc: SavedViewDoc{Account: mac.acc.ID, Match: MatchAll,
		Conditions: []RuleCondition{{Field: FieldLabel, Op: OpIs, Value: label.Slug}}}})
	require.NoError(t, err)
	mac.settings(func(st *Settings) { st.CollapseQuotes, st.ListRowOrder = true, ListRowSubject })
	require.NoError(t, mac.s.TrustImageSender(bg, "bob@example.com"))
	require.NoError(t, phone.s.TrustImageSender(bg, "carol@example.com"))
	require.NoError(t, phone.s.BlockSender(bg, "spam@example.com"))
	require.NoError(t, mac.s.savePushRelay(bg, PushRelay{URL: "https://push.example.org", Key: "relay-key"}))
	settle(ds...)
	require.Equal(t, mac.state(), phone.state())
	require.Contains(t, phone.state(), "Clients")
	relay, err := phone.s.PushRelay(bg)
	require.NoError(t, err)
	require.Equal(t, "relay-key", relay.Key)
	views, err := phone.s.savedViews(bg, "WHERE name = 'Clients'")
	require.NoError(t, err)
	require.Equal(t, phone.acc.ID, views[0].Doc.Account)
	labels, err := phone.s.ListLabels(bg)
	require.NoError(t, err)
	require.Equal(t, labels[slices.IndexFunc(labels, func(l Label) bool { return l.Name == "Clients" })].Slug, views[0].Doc.Conditions[0].Value)

	// Each setting on its own, the newest wins; an order, a name and a deletion too.
	mac.settings(func(st *Settings) { st.CollapseQuotes = false })
	phone.settings(func(st *Settings) { st.ThreadView = false })
	phone.clock.Advance(time.Minute)
	mac.clock.Advance(time.Minute)
	ids := []int64{}
	for _, l := range labels {
		ids = append([]int64{l.ID}, ids...)
	}
	require.NoError(t, phone.s.ReorderLabels(bg, ids))
	_, err = mac.s.UpdateLabel(bg, label.ID, LabelInput{Name: "Customers", Color: "blue", Icon: "team"})
	require.NoError(t, err)
	require.NoError(t, phone.s.UntrustImageSender(bg, "bob@example.com"))
	settle(ds...)
	require.Equal(t, mac.state(), phone.state())
	st := phone.settings(nil)
	require.False(t, st.CollapseQuotes)
	require.False(t, mac.settings(nil).ThreadView)
	require.Contains(t, phone.state(), "Customers")
	require.NotContains(t, mac.state(), "bob@example.com")
	require.NoError(t, phone.s.DeleteView(bg, views[0].ID))
	require.NoError(t, mac.s.DeleteSignature(bg, sig.ID))
	settle(ds...)
	require.Equal(t, mac.state(), phone.state())
	require.NotContains(t, phone.state(), "Work")

	// What is a device's own stays.
	mac.settings(func(st *Settings) { st.NotifyNewMail, st.SidebarWidth, st.Theme = false, 300, "dark" })
	settle(ds...)
	st = phone.settings(nil)
	require.True(t, st.NotifyNewMail)
	require.Zero(t, st.SidebarWidth)
	require.Equal(t, "system", st.Theme)

	// Nothing new is one request.
	settle(ds...)
	before := mac.net.asked
	mac.sync()
	require.Equal(t, before+1, mac.net.asked)
}

func TestSyncAccountSameClock(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	phone.clock.Advance(-3 * time.Hour) // its clock is late
	settle(ds...)
	mac.settings(func(st *Settings) { st.ReadingLanguage = "en" })
	require.NoError(t, mac.s.lookForTest(bg))
	mac.clock.Advance(time.Minute)
	phone.clock.Advance(time.Minute)
	phone.settings(func(st *Settings) { st.ReadingLanguage = "fr" }) // a minute later
	require.NoError(t, phone.s.lookForTest(bg))
	settle(phone, mac, phone)
	require.Equal(t, "fr", mac.settings(nil).ReadingLanguage)
	require.Equal(t, "fr", phone.settings(nil).ReadingLanguage)
}

// lookForTest notes what changed here, asking the server nothing, as the loop
// does offline.
func (s *Service) lookForTest(ctx context.Context) error {
	r, err := s.newSyncRound(nil)
	if err != nil {
		return err
	}
	return r.look(ctx)
}

// What a draft is made of is known here: a column or a table that upstream
// adds has to travel (syncDraft, draftNow, putDraft), or be a device's own.
func TestSyncAccountDraftColumns(t *testing.T) {
	d := newAccountTest(t).device(t, "mac")
	names := func(sql string) (out []string) {
		rows, err := d.s.db.Query(bg, sql)
		require.NoError(t, err)
		for _, r := range rows.Values {
			out = append(out, r[0].(string))
		}
		return out
	}
	travel := []string{"account_id", "bcc_addrs", "body_html", "cc_addrs", "format", "from_program", "group_cc", "headers", "identity_id", "mode", "openpgp_encrypt",
		"openpgp_sign", "program", "read_receipt", "reply_to", "source_message_id", "subject", "to_addrs", "uid", "updated_at"}
	own := []string{"id", "revision", "scheduled_for", "ai_approval_id", // of Wit here
		"body_text"} // no longer written
	require.ElementsMatch(t, append(travel, own...), names("SELECT name FROM pragma_table_info('drafts')"))
	require.ElementsMatch(t, []string{"apple_relay_drafts", "archived_drafts", "draft_attachments", "masked_drafts", "simplelogin_drafts", // these travel
		"outbox", "server_drafts", "conversations"}, // and these do not
		names("SELECT DISTINCT m.name FROM sqlite_master m JOIN pragma_foreign_key_list(m.name) f WHERE m.type = 'table' AND f.\"table\" = 'drafts'"))
}
