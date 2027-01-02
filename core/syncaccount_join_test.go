package core

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/core/wittest"
	"github.com/godwit-email/godwit/internal/syncserver"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// What two devices have alike when they join is one thing, not two, and a
// computer's settings are not a phone's to change by joining first.
func TestSyncAccountFirstJoin(t *testing.T) {
	e := newAccountTest(t)
	mac, phone := e.device(t, "mac"), e.device(t, "phone")
	for _, d := range []*device{mac, phone} {
		sig, err := d.s.CreateSignature(bg, "Work")
		require.NoError(t, err)
		html := "Alice"
		_, err = d.s.UpdateSignature(bg, sig.ID, SignaturePatch{HTML: &html})
		require.NoError(t, err)
		_, err = d.s.CreateLabel(bg, LabelInput{Name: "Clients", Color: "red", Icon: "team"})
		require.NoError(t, err)
		_, err = d.s.SaveView(bg, SavedView{Name: "Starred", Icon: "team", Doc: SavedViewDoc{Match: MatchAll, Conditions: []RuleCondition{{Field: FieldStarred, Op: OpIs, Value: RuleYes}}}})
		require.NoError(t, err)
		_, err = d.s.AddIdentity(bg, d.acc.ID, IdentityInput{Name: "Shop", Email: "shop@example.org", SignatureID: sig.ID})
		require.NoError(t, err)
	}
	mac.settings(func(st *Settings) { st.CollapseQuotes, st.ThreadCollapseThreshold = true, 9 })
	_, err := mac.s.CreateLabel(bg, LabelInput{Name: "Only here", Color: "blue", Icon: "team"})
	require.NoError(t, err)
	labels, err := mac.s.ListLabels(bg)
	require.NoError(t, err)
	require.NoError(t, mac.s.DeleteLabel(bg, labels[slices.IndexFunc(labels, func(l Label) bool { return l.Slug == "travel" })].ID))
	mac.write("from the mac", "x")
	phone.write("from the phone", "y")

	asPhone := func(f func()) { onPhone = true; defer func() { onPhone = false }(); f() }
	asPhone(func() {
		phone.join(e.server.url, e.server.key(t))
		phone.sync()
	})
	inv, err := phone.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	mac.join(inv.URL, inv.Key)
	mac.sync()
	settle(mac, phone)
	require.Equal(t, mac.state(), phone.state())
	st := phone.settings(nil)
	require.True(t, st.CollapseQuotes)
	require.Equal(t, 9, st.ThreadCollapseThreshold)
	for what, n := range map[string]int{"signatures": 1, "labels WHERE name = 'Clients'": 1, "saved_views WHERE name = 'Starred'": 1, "identities": 1, "drafts": 2} {
		rows, err := mac.s.db.Query(bg, "SELECT count(*) FROM "+what)
		require.NoError(t, err)
		require.EqualValues(t, n, rows.Values[0][0], what)
	}

	// A label the user had deleted does not come back with the next device.
	require.NoError(t, mac.s.DeleteLabel(bg, labelNamed(t, mac, "Bills")))
	settle(mac, phone)
	pad := e.device(t, "pad")
	inv, err = mac.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	asPhone(func() {
		pad.join(inv.URL, inv.Key)
		pad.sync()
	})
	settle(mac, phone, pad)
	require.NotContains(t, mac.state(), "Bills")
	require.Equal(t, mac.state(), pad.state())
}

func labelNamed(t *testing.T, d *device, name string) int64 {
	l, err := d.s.ListLabels(bg)
	require.NoError(t, err)
	i := slices.IndexFunc(l, func(l Label) bool { return l.Name == name })
	require.GreaterOrEqual(t, i, 0, name)
	return l[i].ID
}

// The first device starts the account without what its user had deleted.
func TestSyncAccountDeletedBefore(t *testing.T) {
	e := newAccountTest(t)
	mac := e.device(t, "mac")
	require.NoError(t, mac.s.DeleteLabel(bg, labelNamed(t, mac, "Travel")))
	mac.join(e.server.url, e.server.key(t))
	mac.sync()
	inv, err := mac.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	other := e.device(t, "other")
	other.join(inv.URL, inv.Key)
	settle(other, mac)
	require.NotContains(t, other.state(), "Travel")
	require.Equal(t, mac.state(), other.state())
}

// Two labels that swap their names on one device swap them on the other.
func TestSyncAccountLabelsSwap(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	a, err := mac.s.CreateLabel(bg, LabelInput{Name: "Clients", Color: "red", Icon: "team"})
	require.NoError(t, err)
	b, err := mac.s.CreateLabel(bg, LabelInput{Name: "Suppliers", Color: "blue", Icon: "team"})
	require.NoError(t, err)
	settle(ds...)
	for _, x := range []struct {
		id   int64
		name string
	}{{a.ID, "between"}, {b.ID, "Clients"}, {a.ID, "Suppliers"}} {
		_, err := mac.s.UpdateLabel(bg, x.id, LabelInput{Name: x.name, Color: "red", Icon: "team"})
		require.NoError(t, err)
	}
	settle(ds...)
	require.Equal(t, mac.state(), phone.state())
	require.NotContains(t, phone.state(), "Clients 2")
	require.NotContains(t, phone.state(), "Suppliers 2")

	// Two that got one name on two devices are told apart, alike on both.
	_, err = mac.s.CreateLabel(bg, LabelInput{Name: "Friends 2", Color: "red", Icon: "team"})
	require.NoError(t, err)
	_, err = mac.s.UpdateLabel(bg, a.ID, LabelInput{Name: "Friends", Color: "red", Icon: "team"})
	require.NoError(t, err)
	l, err := phone.s.ListLabels(bg)
	require.NoError(t, err)
	_, err = phone.s.UpdateLabel(bg, l[slices.IndexFunc(l, func(l Label) bool { return l.Name == "Clients" })].ID, LabelInput{Name: "friends", Color: "blue", Icon: "team"})
	require.NoError(t, err)
	settle(ds...)
	require.Equal(t, mac.state(), phone.state())
	require.Equal(t, 3, strings.Count(strings.ToLower(mac.state()), "friends"))
	require.Equal(t, 1, strings.Count(strings.ToLower(mac.state()), "friends 2"))
	require.Equal(t, 1, strings.Count(strings.ToLower(mac.state()), "friends 3"))
}

// A view that names a label that is gone cannot be told, and meets the
// account's of the same name all the same.
func TestSyncAccountViewOfNothing(t *testing.T) {
	e := newAccountTest(t)
	mac, phone := e.device(t, "mac"), e.device(t, "phone")
	for _, d := range []*device{mac, phone} {
		label, err := d.s.CreateLabel(bg, LabelInput{Name: "Clients", Color: "red", Icon: "team"})
		require.NoError(t, err)
		_, err = d.s.SaveView(bg, SavedView{Name: "Work", Icon: "team", Doc: SavedViewDoc{Match: MatchAll, Conditions: []RuleCondition{{Field: FieldLabel, Op: OpIs, Value: label.Slug}}}})
		require.NoError(t, err)
	}
	require.NoError(t, phone.s.exec(bg, sqlite.Statement{SQL: "UPDATE saved_views SET doc = replace(doc, '\"value\":\"', '\"value\":\"gone-') WHERE name = 'Work'"}))
	views := func(d *device) (out []SavedView) {
		l, err := d.s.savedViews(bg, "WHERE name = 'Work'")
		require.NoError(t, err)
		return l
	}
	mac.join(e.server.url, e.server.key(t))
	mac.sync()
	inv, err := mac.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	phone.join(inv.URL, inv.Key)
	settle(mac, phone)
	require.Len(t, views(mac), 1)
	require.Len(t, views(phone), 1)
	rows, err := phone.s.db.Query(bg, "SELECT 1 FROM labels WHERE slug = ?", views(phone)[0].Doc.Conditions[0].Value)
	require.NoError(t, err)
	require.Len(t, rows.Values, 1, "and names what there is")
}

func TestSyncAccountKeys(t *testing.T) {
	e := newAccountTest(t)
	mac, other := e.device(t, "mac"), e.device(t, "other")
	join := func(d *device, url, key string) error {
		_, err := d.s.JoinSyncAccount(bg, url, key, d.name)
		return err
	}
	first := e.server.key(t)
	require.ErrorIs(t, join(mac, "ftp://x", first), ErrSyncAccountAddress)
	require.ErrorIs(t, join(mac, "http://192.168.1.9", first), ErrSyncAccountAddress)
	for _, k := range []string{"", "gs1.", "hello", first + ".short", "gs1.wrongwrongwrongwrongwrong"} {
		require.ErrorIs(t, join(mac, e.server.url, k), ErrSyncAccountKey, k)
	}
	require.ErrorIs(t, mac.s.SyncAccountNow(bg), ErrSyncAccountOff)

	// The answer got lost: the same key lets the same device in again.
	mac.net.fault = func(r *http.Request) (bool, bool) { return r.URL.Path == "/v1/join", false }
	require.ErrorIs(t, join(mac, e.server.url, first), ErrSyncAccountUnreachable)
	mac.net.fault = nil
	require.NoError(t, join(mac, e.server.url, " "+first+"\n"))
	require.ErrorIs(t, join(mac, e.server.url, first), ErrSyncAccountOn)
	require.ErrorIs(t, join(other, e.server.url, first), ErrSyncAccountKey, "once")
	require.ErrorIs(t, join(other, e.server.url, e.server.key(t)), ErrSyncAccountKeys, "the server's own key starts an account, and knows no other")
	mac.sync()

	acct, err := mac.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.True(t, acct.On)
	require.Equal(t, []any{e.server.url, "mac", "", 0}, []any{acct.URL, acct.DeviceName, acct.Problem, acct.Pending})
	require.False(t, acct.LastSync.IsZero())

	inv, err := mac.s.InviteSyncDevice(bg, true)
	require.NoError(t, err)
	require.Len(t, strings.Split(inv.Key, "."), 3, "a program gets one scope's key")
	require.NotContains(t, mac.s.Redact("the key is "+inv.Key), strings.Split(inv.Key, ".")[2])
}

// A device that another one removes stops, says so, and keeps what it has.
func TestSyncAccountRemoved(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "x")
	settle(ds...)
	l, err := mac.s.ListSyncDevices(bg)
	require.NoError(t, err)
	require.Len(t, l, 2)
	require.Equal(t, []any{"mac", true, "phone", false}, []any{l[0].Name, l[0].This, l[1].Name, l[1].This})
	require.WithinDuration(t, time.Now(), l[1].LastSeen, time.Hour)
	require.NoError(t, mac.s.RemoveSyncDevice(bg, l[1].ID))
	require.ErrorIs(t, phone.s.SyncAccountNow(bg), ErrSyncAccountRevoked)
	check := func() {
		acct, err := phone.s.GetSyncAccount(bg)
		require.NoError(t, err)
		require.False(t, acct.On)
		require.Equal(t, SyncProblemRevoked, acct.Problem)
		require.Len(t, phone.drafts(), 1)
		require.Empty(t, secretOf(t, phone.s.syncAccountUser()))
	}
	check()
	require.NoError(t, phone.s.Close())
	phone.start()
	check()
	phone.send(phone.draft("hello")) // on its own now
	phone.post()
	require.Len(t, e.inbox.Messages(), 1)

	// It may come back, and nothing doubles.
	phone.write("new", "y")
	inv, err := mac.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	phone.join(inv.URL, inv.Key)
	settle(ds...)
	require.Len(t, mac.drafts(), 2)
	require.NoError(t, phone.s.LeaveSyncAccount(bg))
	require.Len(t, phone.drafts(), 2)
	l, err = mac.s.ListSyncDevices(bg)
	require.NoError(t, err)
	require.Len(t, l, 1)
	acct, err := phone.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.Equal(t, SyncAccount{ToConnect: []SyncMailAccount{}}, acct)
}

// Removing a mail account from one device is that device's matter.
func TestSyncAccountMailAccounts(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "x")
	settle(ds...)
	require.NoError(t, phone.s.RemoveAccount(bg, phone.acc.ID))
	settle(ds...)
	require.Len(t, mac.drafts(), 1, "its drafts are not deleted elsewhere")
	_, err := mac.s.account(bg, mac.acc.ID)
	require.NoError(t, err)
	acct, err := phone.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.Equal(t, []SyncMailAccount{{Email: testEmail, Name: acct.ToConnect[0].Name, Provider: acct.ToConnect[0].Provider}}, acct.ToConnect)
	mac.edit(mac.draft("hello"), "<p>changed since</p>")
	settle(ds...)

	// Connected again, it has its drafts.
	phone.acc, err = phone.s.AddAccount(bg, internalInput(t, e.im.Addr, e.smtp, testEmail, true))
	require.NoError(t, err)
	settle(ds...)
	require.Contains(t, phone.draft("hello").HTML, "changed since")
	require.Len(t, mac.drafts(), 1)
	acct, err = phone.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.Empty(t, acct.ToConnect)

	_, err = mac.s.AddAccount(bg, internalInput(t, e.im.Addr, e.smtp, "second@example.org", false))
	require.NoError(t, err)
	settle(ds...)
	acct, err = phone.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.Equal(t, "second@example.org", acct.ToConnect[0].Email)
	require.NoError(t, phone.s.ForgetSyncMailAccount(bg, "Second@example.org"))
	settle(ds...)
	acct, err = phone.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.Empty(t, acct.ToConnect)
}

// opened is every record of the account, opened with d's keys.
func (e *accountTest) opened(d *device) map[string]string {
	_, keys, srv, err := d.s.syncIdentity()
	require.NoError(e.t, err)
	out := map[string]string{}
	c, err := srv.changes(bg, 0)
	require.NoError(e.t, err)
	require.False(e.t, c.More)
	for _, r := range c.Records {
		raw, err := keys[r.Scope].open(r.Data, recordPlace(r.Scope, r.ID, r.Version)...)
		require.NoError(e.t, err)
		out[r.Scope+"/"+r.ID] = string(raw)
	}
	return out
}

// No password, token or key of a mail account is in what travels, in any
// scope, and nothing at all can be read on the server.
func TestSyncAccountNoCredentials(t *testing.T) {
	e := newAccountTest(t)
	mac := e.device(t, "mac")
	secrets := map[string]string{
		mac.s.keyringUser(mac.acc.ID):     "secret",
		mac.s.sendUser(mac.acc.ID):        "send-pass-7f3a",
		mac.s.oauthClientUser(mac.acc.ID): "oauth-client-9b1c",
		mac.s.routeUser(mac.acc.ID):       "route-pass-44d2",
		mac.s.simpleLoginKeyUser():        "simplelogin-key-e5e5",
		mac.s.proxyKeyringUser():          "proxy-pass-a1a1",
	}
	for user, v := range secrets {
		require.NoError(t, keyring.Set(keyringService, user, v))
	}
	require.NoError(t, mac.s.exec(bg, sqlite.Statement{SQL: "UPDATE accounts SET oauth_client_id = 'client-id-1', recv_auth = 'oauth' WHERE id = ?", Args: []any{mac.acc.ID}}))
	mac.s.tokMu.Lock()
	if mac.s.tokens == nil {
		mac.s.tokens = map[int64]oauthToken{}
	}
	mac.s.tokMu.Unlock()
	require.NoError(t, mac.s.exec(bg, simpleLoginRowStmt(simpleLoginRow{Enabled: true, BaseURL: "https://app.simplelogin.io", KeySet: true})))
	mac.settings(func(st *Settings) {
		st.ProxyMode, st.ProxyURL, st.ProxyUser, st.ProxyPassword = ProxyCustom, "http://proxy.example.org:3128", "me", "proxy-pass-a1a1"
	})
	mac.settings(func(st *Settings) { st.ProxyMode = ProxyOff })
	require.NoError(t, mac.s.saveArchiveServer(bg, ArchiveServer{URL: "https://archive.example.org", Key: "archive-key-5150"}))
	dr := mac.write("a private subject", "a private text")
	p := filepath.Join(t.TempDir(), "private.txt")
	require.NoError(t, os.WriteFile(p, []byte("a private file"), 0o600))
	_, err := mac.s.AddAttachment(bg, dr.ID, p, false)
	require.NoError(t, err)
	mac.join(e.server.url, e.server.key(t))
	mac.sync()

	all := e.opened(mac)
	kinds := map[string]bool{}
	for place, text := range all {
		kinds[syncData[syncEnvelope]([]byte(text)).Kind] = true
		for _, v := range secrets {
			if v != "secret" {
				require.NotContains(t, text, v, place)
			}
		}
		for _, word := range []string{`"secret"`, "password", "client-id-1", "127.0.0.1", "refresh"} {
			require.NotContains(t, strings.ToLower(text), word, place)
		}
		if strings.Contains(text, "archive-key-5150") {
			require.True(t, strings.HasPrefix(place, scopePrivate), "the user's own servers are not a program's")
		}
	}
	for _, k := range []string{kindAccount, kindLabel, kindView, kindSetting, kindServer, kindDraft} {
		require.True(t, kinds[k], "%s was looked at", k)
	}

	// On the server's disk.
	copied := filepath.Join(t.TempDir(), "copy.db")
	require.NoError(t, e.server.store.Backup(bg, copied))
	raw, err := os.ReadFile(copied)
	require.NoError(t, err)
	_, keys, srv, err := mac.s.syncIdentity()
	require.NoError(t, err)
	for _, word := range []string{"a private", "private.txt", testEmail, "archive", "CollapseQuotes", "mac.local", srv.token, string(keys[scopeShared].raw), string(keys[scopePrivate].raw)} {
		require.False(t, bytes.Contains(raw, []byte(word)), "%q is on the server", word)
	}
	require.NotContains(t, mac.s.Redact(srv.token), srv.token)
}

// The server can neither pass one record off as another, nor bring an old
// one back, nor delete: the devices notice, and write what they know again.
func TestSyncAccountServerCheats(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("one", "first")
	mac.write("two", "second")
	settle(ds...)
	db, err := sqlite.Open(bg, filepath.Join(e.server.dir, "sync.db"), sqlite.OpenOptions{})
	require.NoError(t, err)
	defer db.Close()
	run := func(q string, args ...any) {
		_, err := db.Execute(bg, q, args...)
		require.NoError(t, err)
	}
	uid := func(d *device, subject string) string {
		rows, err := d.s.db.Query(bg, "SELECT r.id FROM drafts d JOIN sync_records r ON r.kind = 'draft' AND r.local_id = d.id WHERE d.subject = ?", subject)
		require.NoError(t, err)
		return store.Str(rows.Values[0][0])
	}
	one, two := uid(mac, "one"), uid(mac, "two")
	next := "(SELECT max(seq) + 1 FROM records)"
	same := func(what string) {
		t.Helper()
		settle(ds...)
		for _, d := range ds {
			require.Len(t, d.drafts(), 2, "%s: %s", what, d.name)
			require.Contains(t, d.draft("one").HTML, "newer", "%s: %s", what, d.name)
			require.Contains(t, d.draft("two").HTML, "second", "%s: %s", what, d.name)
		}
		require.Len(t, e.opened(mac), len(e.opened(phone)))
	}
	old, err := db.Query(bg, "SELECT data, version FROM records WHERE id = ?", one)
	require.NoError(t, err)
	mac.edit(mac.draft("one"), "<p>newer</p>")
	same("before")

	run("UPDATE records SET data = (SELECT data FROM records WHERE id = ?), seq = "+next+" WHERE id = ?", two, one)
	same("one passed off as the other")
	told := ""
	for _, d := range ds {
		acct, err := d.s.GetSyncAccount(bg)
		require.NoError(t, err)
		told += acct.Problem
	}
	require.Contains(t, told, SyncProblemDamaged, "and the user is told")

	run("UPDATE records SET data = ?, version = ?, seq = "+next+" WHERE id = ?", old.Values[0][0], old.Values[0][1], one)
	same("an old version brought back")
	run("UPDATE records SET data = ?, version = version + 5, seq = "+next+" WHERE id = ?", old.Values[0][0], one)
	same("an old version as a new one")
	run("UPDATE records SET deleted = 1, seq = "+next+" WHERE id = ?", one)
	same("deleted by the server")
}

// A copy of the server put back loses nothing: the devices have it all.
func TestSyncAccountServerRestored(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("old", "x")
	mac.write("changed", "x")
	mac.write("deleted", "x")
	settle(ds...)
	copied := filepath.Join(t.TempDir(), "sync.db")
	require.NoError(t, e.server.store.Backup(bg, copied))
	mac.edit(mac.draft("changed"), "<p>after the copy</p>")
	require.NoError(t, mac.s.DeleteDraft(bg, mac.draft("deleted").ID))
	phone.write("new", "x")
	mac.settings(func(st *Settings) { st.CollapseQuotes = true })
	settle(ds...)

	st, err := syncserver.Open(bg, filepath.Dir(copied), 1<<30)
	require.NoError(t, err)
	defer st.Close()
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	srv := &http.Server{Handler: syncserver.NewServer(ctx, st)}
	back := func(d *device) { // the same address, the other database
		d.net.mu.Lock()
		defer d.net.mu.Unlock()
		d.net.handler = srv.Handler
	}
	back(mac)
	back(phone)
	phone.edit(phone.draft("old"), "<p>before it hears</p>")
	settle(ds...)
	for _, d := range ds {
		l := d.drafts()
		require.Len(t, l, 3, d.name)
		require.Contains(t, d.draft("changed").HTML, "after the copy", d.name)
		require.Contains(t, d.draft("old").HTML, "before it hears", d.name)
		require.True(t, d.settings(nil).CollapseQuotes)
	}
	pad := e.device(t, "pad")
	back(pad)
	inv, err := mac.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	pad.join(inv.URL, inv.Key)
	settle(pad)
	require.Len(t, pad.drafts(), 3, "the server has it all again")
}

// The set-up code lets the device into the account by itself.
func TestDeviceTransferJoinsAccount(t *testing.T) {
	old := syncTransport
	syncTransport = func(s *Service) http.RoundTripper {
		w, _ := wiresFor.LoadOrStore(s.dataDir, &wires{})
		return w.(*wires)
	}
	t.Cleanup(func() { syncTransport = old })
	e := newDeviceEnv(t)
	server := newAccountServer(t)
	_, err := e.s.JoinSyncAccount(bg, server.url, server.key(t), "Mac")
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.Subject = "hello"
	_, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.SyncAccountNow(bg))

	p, res := e.setUp(t, e.acc.Email)
	require.Equal(t, urlHost(server.url), p.SyncHost)
	require.Empty(t, p.SyncReplaces)
	require.True(t, res.SyncJoined)
	require.Empty(t, res.SyncProblem)
	require.NoError(t, e.phone.s.SyncAccountNow(bg))
	l, err := e.phone.s.ListDrafts(bg, res.Added[0].ID)
	require.NoError(t, err)
	require.Len(t, l, 1)
	acct, err := e.phone.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.Equal(t, "iPhone", acct.DeviceName)
	require.Empty(t, acct.ToConnect)

	// In already: the next code changes nothing.
	p, _ = e.setUp(t, e.acc.Email)
	require.Empty(t, p.SyncHost)

	// A server out of reach of the computer: the code goes without, and says so.
	net, _ := wiresFor.Load(e.s.dataDir)
	net.(*wires).cut(true)
	require.Equal(t, SyncProblemUnreachable, e.start(t).SyncProblem)
	net.(*wires).cut(false)

	// Out of reach of the phone (Tailscale is off): it joins when it can.
	setFor(t, &syncJoinRetry, 20*time.Millisecond)
	late := newDevice(t)
	w, _ := wiresFor.LoadOrStore(late.dir, &wires{})
	w.(*wires).cut(true)
	pr, err := late.s.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPad")
	require.NoError(t, err)
	res, err = late.s.ApplyDeviceTransfer(bg, pr.ID, []string{e.acc.Email})
	require.NoError(t, err)
	require.Len(t, res.Added, 1)
	require.False(t, res.SyncJoined)
	require.Equal(t, SyncProblemUnreachable, res.SyncProblem)
	w.(*wires).cut(false)
	require.Eventually(t, func() bool { a, _ := late.s.GetSyncAccount(bg); return a.On }, 5*time.Second, 10*time.Millisecond)
}

// With the loop running, what one device does shows on the other by itself.
func TestSyncAccountLive(t *testing.T) {
	setFor(t, &syncSettle, 30*time.Millisecond)
	setFor(t, &syncSettled, 100*time.Millisecond)
	setFor(t, &syncRetry, []time.Duration{20 * time.Millisecond, 50 * time.Millisecond})
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	for _, d := range ds {
		require.NoError(t, d.s.Close())
		d.opts.AutoSync = true
		d.start()
	}
	soon := func(what string, ok func() bool) {
		t.Helper()
		require.Eventually(t, ok, 10*time.Second, 5*time.Millisecond, what)
	}
	ch, stop := phone.s.Subscribe()
	defer stop()
	dr := mac.write("hello", "one")
	soon("a new draft", func() bool { return len(phone.drafts()) == 1 })
	id := phone.draft("hello").ID
	for len(ch) > 0 {
		<-ch
	}
	mac.edit(mac.draft("hello"), "<p>two</p>")
	soon("an edit", func() bool { return strings.Contains(phone.draft("hello").HTML, "two") })
	told := false
	for !told {
		select {
		case ev := <-ch:
			told = ev.Type == events.DraftsChanged && ev.DraftID == id
		case <-time.After(5 * time.Second):
			t.Fatal("the window open on the draft was not told")
		}
	}
	phone.settings(func(st *Settings) { st.CollapseQuotes = true })
	soon("a setting", func() bool { return mac.settings(nil).CollapseQuotes })

	// Offline, then back.
	phone.net.cut(true)
	soon("the phone says so", func() bool {
		a, err := phone.s.GetSyncAccount(bg)
		return err == nil && a.Problem == SyncProblemUnreachable
	})
	phone.edit(phone.draft("hello"), "<p>three</p>")
	soon("it waits", func() bool { a, _ := phone.s.GetSyncAccount(bg); return a.Pending == 1 })
	phone.net.cut(false)
	soon("it goes", func() bool { return strings.Contains(mac.draft("hello").HTML, "three") })
	soon("and all is well", func() bool {
		a, _ := phone.s.GetSyncAccount(bg)
		return a.Pending == 0 && a.Problem == ""
	})
	require.NoError(t, mac.s.DeleteDraft(bg, dr.ID))
	soon("a deletion", func() bool { return len(phone.drafts()) == 0 })

	// The servers' addresses and keys, which no event tells of.
	require.NoError(t, mac.s.savePushRelay(bg, PushRelay{URL: "https://push.example.org", Key: "relay-key"}))
	soon("a server", func() bool { r, err := phone.s.PushRelay(bg); return err == nil && r.Key == "relay-key" })

	// Quiet, each device has one request waiting, and no more: nor does a view
	// that waits for an account have the phone look again and again.
	second, err := mac.s.AddAccount(bg, internalInput(t, e.im.Addr, e.smtp, "second@example.org", false))
	require.NoError(t, err)
	_, err = mac.s.SaveView(bg, SavedView{Name: "Second", Icon: "team", Doc: SavedViewDoc{Account: second.ID, Match: MatchAll,
		Conditions: []RuleCondition{{Field: FieldSubject, Op: OpContains, Value: "x"}}}})
	require.NoError(t, err)
	soon("the view waits", func() bool {
		rows, err := phone.s.db.Query(bg, "SELECT 1 FROM sync_records WHERE kind = 'view' AND applied = 0")
		return err == nil && len(rows.Values) == 1
	})
	time.Sleep(500 * time.Millisecond)
	asked := func() (n int) {
		for _, d := range ds {
			d.net.mu.Lock()
			n += d.net.asked
			d.net.mu.Unlock()
		}
		return n
	}
	before := asked()
	for len(ch) > 0 {
		<-ch
	}
	time.Sleep(700 * time.Millisecond)
	require.Equal(t, before, asked(), "a device that has nothing to say is quiet")
	for len(ch) > 0 {
		ev := <-ch
		require.NotContains(t, []string{events.LabelsChanged, events.DraftsChanged, events.SignaturesChanged, events.SettingsChanged, events.AccountsChanged}, ev.Type)
	}

	l, err := mac.s.ListSyncDevices(bg)
	require.NoError(t, err)
	require.NoError(t, mac.s.RemoveSyncDevice(bg, l[1].ID))
	soon("the removed device stops at once", func() bool { a, _ := phone.s.GetSyncAccount(bg); return !a.On && a.Problem == SyncProblemRevoked })
}

// Of the devices that keep their drafts on the mail server too, one stores
// them there, and none shows a draft twice.
func TestSyncAccountServerDrafts(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	require.NoError(t, e.im.User.Create("Drafts", nil))
	on := true
	for _, d := range ds {
		require.NoError(t, d.s.SyncNow(bg, d.acc.ID)) // its folders
		_, err := d.s.UpdateAccount(bg, d.acc.ID, AccountPatch{ServerDrafts: &on})
		require.NoError(t, err)
	}
	settle(ds...)
	round := func() {
		t.Helper()
		for range 2 {
			for _, d := range ds {
				d.sync()
				d.clock.Advance(ServerDraftIdle + time.Hour)
				require.NoError(t, d.s.SyncNow(bg, d.acc.ID))
			}
		}
	}
	copies := func() (out []mail.Parsed) {
		for _, raw := range (&sendEnv{syncEnv: &syncEnv{im: e.im}}).rawOnServer(t, "Drafts") {
			out = append(out, parsed(t, raw))
		}
		return out
	}
	shown := func(d *device) int { // as mails, in the Drafts folder
		rows, err := d.s.db.Query(bg, "SELECT count(*) FROM messages m WHERE "+notPurgedCond+" AND "+shownFolder+" IN (SELECT id FROM folders WHERE role = 'drafts')")
		require.NoError(t, err)
		return int(store.Int(rows.Values[0][0]))
	}
	phone.write("hello", "one")
	round()
	require.Len(t, copies(), 1)
	require.True(t, strings.HasPrefix(copies()[0].MessageID, draftCopyID))
	for _, d := range ds {
		require.Len(t, d.drafts(), 1, d.name)
		require.Zero(t, shown(d), d.name)
	}
	phone.edit(phone.draft("hello"), "<p>two</p>")
	round()
	require.Len(t, copies(), 1)
	require.Contains(t, copies()[0].HTML, "two")

	// The device that kept them leaves: the other takes over, and cleans up.
	owner, me, err := mac.s.copiesOwner(bg, testEmail)
	require.NoError(t, err)
	keeper, other := mac, phone
	if owner != me {
		keeper, other = phone, mac
	}
	id, err := other.s.ListSyncDevices(bg)
	require.NoError(t, err)
	require.NoError(t, other.s.RemoveSyncDevice(bg, id[1].ID))
	require.NoError(t, keeper.s.Close())
	ds = []*device{other}
	round()
	other.edit(other.draft("hello"), "<p>three</p>")
	round()
	require.Len(t, copies(), 1)
	require.Contains(t, copies()[0].HTML, "three")
	require.Zero(t, shown(other))
	other.send(other.draft("hello"))
	other.post()
	round()
	require.Empty(t, copies())
}

// Wit's server follows the account as the others do, and leaves with it: a
// new key given on one device is enough for all.
func TestSyncAccountWitServer(t *testing.T) {
	setFor(t, &deviceLoopback, func(string) bool { return false })
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	door := wittest.Start(t, witKey, lookup)
	require.NoError(t, mac.s.SetWitServer(bg, WitServer{URL: door.URL, Key: witKey}))
	settle(ds...)
	w, _, err := phone.s.witServer(bg)
	require.NoError(t, err)
	require.Equal(t, []any{door.URL, witKey, wittest.Models}, []any{w.URL, w.Key, w.Models})

	require.NoError(t, mac.s.SetWitServer(bg, WitServer{}))
	settle(ds...)
	w, _, err = phone.s.witServer(bg)
	require.NoError(t, err)
	require.Empty(t, w.URL+w.Key)
}
