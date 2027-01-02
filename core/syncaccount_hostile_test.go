package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/internal/syncserver"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// forge writes a record as whoever has the account's key can, a program's
// Godwit too.
func (d *device) forge(kind, name string, data any) {
	d.t.Helper()
	_, keys, srv, err := d.s.syncIdentity()
	require.NoError(d.t, err)
	raw, err := json.Marshal(data)
	require.NoError(d.t, err)
	env, err := json.Marshal(syncEnvelope{Kind: kind, Name: name, At: time.Now().UnixMilli(), By: "somebody", Seen: map[string]int64{"somebody": 1}, Data: raw})
	require.NoError(d.t, err)
	scope := syncKinds[slices.IndexFunc(syncKinds, func(k *syncKind) bool { return k.name == kind })].scope
	key := keys[scope]
	w := wireWrite{wireRecord: wireRecord{Scope: scope, ID: key.id(kind, name), Version: 1}}
	w.Data = key.seal(env, recordPlace(w.Scope, w.ID, 1)...)
	res, err := srv.write(bg, time.Minute, []wireWrite{w})
	require.NoError(d.t, err)
	require.False(d.t, res.Results[0].Conflict)
}

// A draft's file is named by what the account's server calls it, never by a
// path: whoever writes drafts must not read or delete this device's files.
func TestSyncAccountFileNames(t *testing.T) {
	e := newAccountTest(t)
	d := e.devices(t, "mac")[0]
	secret := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("the user's own"), 0o600))
	require.NoError(t, os.MkdirAll(d.s.syncFilesDir(), 0o700))
	rel, err := filepath.Rel(d.s.syncFilesDir(), secret)
	require.NoError(t, err)
	d.forge(kindDraft, strings.Repeat("x", 26), syncDraft{Account: testEmail, Mode: "new", To: []string{"eve@example.com"}, Subject: "forged", HTML: "<p>x</p>",
		Files: []syncDraftFile{{Blob: rel, Name: "a.txt", Type: "text/plain", Size: 3}}})
	_ = d.s.SyncAccountNow(bg)
	require.FileExists(t, secret)
	for _, dr := range d.drafts() {
		require.Empty(t, dr.Attachments, "a file of this device was put in a draft")
	}
}

// copyDB puts the database files of one closed Godwit in place of another's.
func copyDB(t *testing.T, from, to string) {
	t.Helper()
	old, err := filepath.Glob(filepath.Join(to, "*.db*"))
	require.NoError(t, err)
	for _, f := range old {
		require.NoError(t, os.Remove(f))
	}
	files, err := filepath.Glob(filepath.Join(from, "*.db*"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(to, filepath.Base(f)), b, 0o600))
	}
}

// A device put back from its own backup does not take what it wrote since for
// its own last word, and its old text over everyone's.
func TestSyncAccountDeviceRestored(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("changed", "monday")
	mac.write("deleted", "monday")
	settle(ds...)
	keep := t.TempDir()
	require.NoError(t, mac.s.Close())
	copyDB(t, mac.opts.DataDir, keep)
	mac.start()

	mac.edit(mac.draft("changed"), "<p>tuesday</p>")
	settle(ds...)
	mac.edit(mac.draft("changed"), "<p>friday</p>")
	require.NoError(t, mac.s.DeleteDraft(bg, mac.draft("deleted").ID))
	settle(ds...)
	require.Contains(t, phone.draft("changed").HTML, "friday")

	require.NoError(t, mac.s.Close())
	copyDB(t, keep, mac.opts.DataDir)
	mac.start()
	settle(ds...)
	for _, d := range ds {
		require.Len(t, d.drafts(), 1, d.name)
		require.Contains(t, d.draft("changed").HTML, "friday", d.name)
	}
	mac.edit(mac.draft("changed"), "<p>saturday</p>") // and it is heard from then on
	settle(ds...)
	require.Contains(t, phone.draft("changed").HTML, "saturday")

	require.NoError(t, mac.s.Close())
	copyDB(t, keep, mac.opts.DataDir)
	mac.start()
	mac.edit(mac.draft("changed"), "<p>sunday</p>") // before it hears: two drafts, as of two devices
	settle(ds...)
	for _, d := range ds {
		all := ""
		for _, dr := range d.drafts() {
			all += dr.HTML
		}
		require.Len(t, d.drafts(), 2, d.name)
		require.Contains(t, all, "saturday", d.name)
		require.Contains(t, all, "sunday", d.name)
	}
}

// other has the devices reach another database at the same address.
func (d *device) other(h http.Handler) {
	d.net.mu.Lock()
	defer d.net.mu.Unlock()
	d.net.handler = h
}

// A server put back to before a draft got its file gets the file again.
func TestSyncAccountServerRestoredFiles(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac := ds[0]
	copied := filepath.Join(t.TempDir(), "sync.db")
	require.NoError(t, e.server.store.Backup(bg, copied))
	dr := mac.write("with a file", "x")
	file := filepath.Join(t.TempDir(), "a.txt")
	require.NoError(t, os.WriteFile(file, []byte("attached"), 0o600))
	_, err := mac.s.AddAttachment(bg, dr.ID, file, false)
	require.NoError(t, err)
	settle(ds...)

	st, err := syncserver.Open(bg, filepath.Dir(copied), 1<<30)
	require.NoError(t, err)
	defer st.Close()
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	h := syncserver.NewServer(ctx, st)
	for _, d := range ds {
		d.other(h)
	}
	settle(ds...)
	pad := e.device(t, "pad")
	pad.other(h)
	inv, err := mac.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	pad.join(inv.URL, inv.Key)
	settle(pad)
	require.Len(t, pad.draft("with a file").Attachments, 1)
}

// A server put back by a copy of its files has the epoch it had: the devices
// see that it is behind them, and put back what is newer all the same.
func TestSyncAccountServerRolledBack(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	sent := mac.write("sent", "x")
	settle(ds...)
	epoch := mac.s.acct.cfg.Epoch
	copied := filepath.Join(t.TempDir(), "sync.db")
	require.NoError(t, e.server.store.Backup(bg, copied))
	db, err := sqlite.Open(bg, copied, sqlite.OpenOptions{})
	require.NoError(t, err)
	_, err = db.Execute(bg, "INSERT INTO meta(key, value) VALUES ('epoch', ?)", epoch)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	require.NoError(t, mac.s.DeleteDraft(bg, sent.ID))
	mac.write("new", "x")
	mac.sync()

	st, err := syncserver.Open(bg, filepath.Dir(copied), 1<<30)
	require.NoError(t, err)
	defer st.Close()
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	h := syncserver.NewServer(ctx, st)
	mac.other(h)
	phone.other(h)
	settle(ds...)
	for _, d := range ds {
		require.Len(t, d.drafts(), 1, d.name)
		d.draft("new")
	}
}

// A mail account removed from this device while an exchange looks takes its
// drafts away from here, and from nowhere else.
func TestSyncAccountRemovedWhileLooking(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("kept", "x")
	settle(ds...)
	r, err := mac.s.newSyncRound(nil)
	require.NoError(t, err)
	require.NoError(t, r.look(bg))
	require.NoError(t, mac.s.RemoveAccount(bg, mac.acc.ID))
	require.NoError(t, r.lookAt(bg, draftKind())) // as were it in the middle of its look
	settle(ds...)
	require.Len(t, phone.drafts(), 1)
}

// A draft with more files than the server takes stays here, and stops nothing else.
func TestSyncAccountManyFiles(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	dr := mac.write("many", "x")
	dir := t.TempDir()
	for i := range 201 {
		f := filepath.Join(dir, fmt.Sprint(i))
		require.NoError(t, os.WriteFile(f, []byte(f), 0o600))
		_, err := mac.s.AddAttachment(bg, dr.ID, f, false)
		require.NoError(t, err)
	}
	mac.write("another", "x")
	settle(ds...)
	phone.draft("another")
}

// Who groups an account with one that this device does not have keeps it so.
func TestSyncAccountParentElsewhere(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	second, err := mac.s.AddAccount(bg, internalInput(t, e.im.Addr, e.smtp, "second@example.org", false))
	require.NoError(t, err)
	_, err = mac.s.db.Execute(bg, "UPDATE accounts SET parent_id = ? WHERE id = ?", second.ID, mac.acc.ID)
	require.NoError(t, err)
	settle(ds...)
	_, err = phone.s.db.Execute(bg, "UPDATE accounts SET name = 'Renamed' WHERE id = ?", phone.acc.ID)
	require.NoError(t, err)
	settle(ds...)
	rows, err := mac.s.db.Query(bg, "SELECT name, IFNULL(parent_id, 0) FROM accounts WHERE id = ?", mac.acc.ID)
	require.NoError(t, err)
	require.Equal(t, "Renamed", store.Str(rows.Values[0][0]))
	require.Equal(t, second.ID, store.Int(rows.Values[0][1]))
}

// A Wit server that does not answer is not asked again and again.
func TestSyncAccountWitServerDown(t *testing.T) {
	setFor(t, &syncSettle, 10*time.Millisecond)
	setFor(t, &syncSettled, 30*time.Millisecond)
	setFor(t, &deviceLoopback, func(string) bool { return false })
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	require.NoError(t, phone.s.Close())
	phone.opts.AutoSync = true
	phone.start()
	require.NoError(t, mac.s.saveWit(bg, WitServer{URL: "http://127.0.0.1:1", Key: "a-key-of-wits", Models: []string{"m"}, DefaultModel: "m"}, witRow{}))
	mac.sync()
	require.Eventually(t, func() bool {
		rows, err := phone.s.db.Query(bg, "SELECT 1 FROM sync_records WHERE kind = 'server' AND name = 'wit'")
		return err == nil && len(rows.Values) == 1
	}, 10*time.Second, 5*time.Millisecond)
	time.Sleep(time.Second)
	phone.net.mu.Lock()
	before := phone.net.asked
	phone.net.mu.Unlock()
	time.Sleep(2 * time.Second)
	phone.net.mu.Lock()
	defer phone.net.mu.Unlock()
	require.LessOrEqual(t, phone.net.asked-before, 2)
}

// Nor does one that never ends its answer keep the drafts from coming.
func TestSyncAccountWitServerHangs(t *testing.T) {
	setFor(t, &syncClaimTimeout, 50*time.Millisecond)
	setFor(t, &deviceLoopback, func(string) bool { return false })
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer srv.Close()
	defer close(hang)
	require.NoError(t, mac.s.saveWit(bg, WitServer{URL: srv.URL, Key: "a-key-of-wits", Models: []string{"m"}, DefaultModel: "m"}, witRow{}))
	mac.write("hello", "x")
	mac.sync()
	phone.sync()
	phone.draft("hello")
}

// A keychain that takes nothing does not have the device ask without end.
func TestSyncAccountServerNotKept(t *testing.T) {
	setFor(t, &syncSettle, 10*time.Millisecond)
	setFor(t, &syncSettled, 30*time.Millisecond)
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	require.NoError(t, phone.s.Close())
	phone.opts.AutoSync = true
	phone.start()
	phone.net.cut(true)
	require.NoError(t, mac.s.savePushRelay(bg, PushRelay{URL: "https://push.example.org", Key: "relay-key"}))
	mac.sync()
	keyring.MockInitWithError(errors.New("locked"))
	phone.net.cut(false)
	phone.s.hearAccount()
	require.Eventually(t, func() bool {
		rows, err := phone.s.db.Query(bg, "SELECT 1 FROM sync_records WHERE kind = 'server' AND applied = 0")
		return err == nil && len(rows.Values) == 1
	}, 10*time.Second, 5*time.Millisecond)
	phone.net.mu.Lock()
	before := phone.net.asked
	phone.net.mu.Unlock()
	time.Sleep(time.Second)
	phone.net.mu.Lock()
	defer phone.net.mu.Unlock()
	require.LessOrEqual(t, phone.net.asked-before, 3)
}

// A mail does not wait for its files to reach the account's server, which on a
// poor line takes longer than it waits for anything.
func TestSyncAccountSendLargeFile(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	file := filepath.Join(t.TempDir(), "large.txt")
	require.NoError(t, os.WriteFile(file, []byte("large"), 0o600))
	slow := func(on bool) {
		mac.net.mu.Lock()
		defer mac.net.mu.Unlock()
		mac.net.fault = func(r *http.Request) (bool, bool) { return false, on && r.Method == http.MethodPut }
	}
	attach := func(subject string) int64 {
		slow(false)
		mac.write(subject, "text")
		settle(ds...)
		slow(true)
		_, err := mac.s.AddAttachment(bg, mac.draft(subject).ID, file, false)
		require.NoError(t, err)
		id := mac.draft(subject).ID
		require.NoError(t, mac.s.Send(bg, id))
		return id
	}
	attach("one")
	mac.post()
	require.Len(t, e.inbox.Messages(), 1)
	settle(ds...)
	require.Empty(t, mac.drafts())
	require.Empty(t, phone.drafts())

	// It still leaves from one device, and what the other one sent is not lost here.
	attach("two")
	phone.send(phone.draft("two"))
	phone.post()
	require.Len(t, e.inbox.Messages(), 2)
	mac.post()
	require.Len(t, e.inbox.Messages(), 2)
	require.Empty(t, mac.outbox())
	require.Len(t, mac.draft("two").Attachments, 1)

	// Taken back on the phone, both are there.
	slow(false)
	require.NoError(t, mac.s.DeleteDraft(bg, mac.draft("two").ID))
	settle(ds...)
	three := attach("three")
	mac.clock.Advance(UndoSendWindow + time.Second)
	ok, err := mac.s.askLeave(bg, three, mac.outbox()[0].ID)
	require.NoError(t, err)
	require.True(t, ok)
	phone.sync()
	require.True(t, phone.draft("three").SendingStarted)
	require.NoError(t, phone.s.TakeDraftBack(bg, phone.draft("three").ID))
	ok, err = mac.s.askLeave(bg, three, mac.outbox()[0].ID)
	require.NoError(t, err)
	require.False(t, ok)
	slow(false)
	settle(ds...)
	for _, d := range ds {
		files := 0
		for _, dr := range d.drafts() {
			files += len(dr.Attachments)
		}
		require.Len(t, d.drafts(), 2, d.name)
		require.Equal(t, 1, files, d.name)
	}
}

// A draft that the user approves leaves from the address he saw, or not at all.
func TestSyncAccountApprovedSender(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	who, err := mac.s.AddIdentity(bg, mac.acc.ID, IdentityInput{Name: "Alice", Email: "alice@old.example"})
	require.NoError(t, err)
	dr := mac.write("prepared", "text")
	_, err = mac.s.db.Execute(bg, "UPDATE drafts SET from_program = 1, program = 'Hermes', identity_id = ? WHERE id = ?", who.ID, dr.ID)
	require.NoError(t, err)
	settle(ds...)
	shown := phone.draft("prepared")
	require.Contains(t, shown.From, "alice@old.example")

	_, err = mac.s.UpdateIdentity(bg, who.ID, IdentityPatch{Email: new("alice@new.example")})
	require.NoError(t, err)
	i := slices.IndexFunc(syncKinds, func(k *syncKind) bool { return k.name == kindIdentity })
	require.NoError(t, mac.s.exchange(bg, syncKinds[i:i+1], true)) // as the loop does on its event
	phone.sync()
	require.Contains(t, phone.draft("prepared").From, "alice@new.example")
	require.ErrorIs(t, phone.s.ApproveDraft(bg, shown.ID, shown.Revision), ErrStaleDraft)
}

// A setting that only a newer Godwit has waits for this one to be updated.
func TestSyncAccountNewerSetting(t *testing.T) {
	e := newAccountTest(t)
	d := e.devices(t, "mac")[0]
	d.forge(kindSetting, "FromTheFuture", "x")
	d.forge(kindSender, "trusted\nfriend@example.org", true)
	d.sync()
	l, err := d.s.readList(bg, trustedSenders)
	require.NoError(t, err)
	require.Equal(t, []string{"friend@example.org"}, l)
}

// A server, or a proxy before it, that lets no request wait is asked less and less.
func TestSyncAccountNoWaiting(t *testing.T) {
	setFor(t, &syncRetry, []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, time.Hour})
	e := newAccountTest(t)
	d := e.devices(t, "mac")[0]
	require.NoError(t, d.s.Close())
	d.net.fault = func(r *http.Request) (bool, bool) { return false, strings.Contains(r.URL.RawQuery, "peek=1") }
	before := d.net.asked
	d.opts.AutoSync = true
	d.start()
	time.Sleep(time.Second)
	d.net.mu.Lock()
	defer d.net.mu.Unlock()
	require.LessOrEqual(t, d.net.asked-before, 8)
}

// A computer that reaches the archive by an address of its own takes it from nobody.
func TestSyncAccountServerOfOneComputer(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	require.NoError(t, mac.s.saveArchiveServer(bg, ArchiveServer{URL: "https://archive.example.org", Key: "archive-key"}))
	settle(ds...)
	require.NoError(t, mac.s.saveArchiveServer(bg, ArchiveServer{URL: "http://127.0.0.1:1234", Key: "archive-key"}))
	settle(ds...)
	a, err := phone.s.archiveServer(bg)
	require.NoError(t, err)
	require.Equal(t, "https://archive.example.org", a.URL)
	a, err = mac.s.archiveServer(bg)
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:1234", a.URL)
	for _, d := range ds {
		acct, err := d.s.GetSyncAccount(bg)
		require.NoError(t, err)
		require.Zero(t, acct.Pending)
	}
}

// Nor does one put back to before a mail left send it again.
func TestSyncAccountDeviceRestoredOutbox(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac := ds[0]
	mac.write("once", "text")
	settle(ds...)
	mac.send(mac.draft("once"))
	settle(ds...)
	require.NoError(t, mac.s.Close())
	keep := t.TempDir()
	require.NoError(t, os.CopyFS(keep, os.DirFS(mac.opts.DataDir)))
	mac.start()
	mac.post()
	settle(ds...)
	require.Len(t, e.inbox.Messages(), 1)

	require.NoError(t, mac.s.Close())
	require.NoError(t, os.RemoveAll(mac.opts.DataDir))
	require.NoError(t, os.CopyFS(mac.opts.DataDir, os.DirFS(keep)))
	mac.start()
	require.Len(t, mac.outbox(), 1)
	mac.post()
	settle(ds...)
	require.Len(t, e.inbox.Messages(), 1)
	require.Empty(t, mac.drafts())
	require.Empty(t, mac.outbox())
}
