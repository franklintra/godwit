package core

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/internal/testclock"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// deviceLoopbackNet lets a transfer run on 127.0.0.1, where the test servers
// are: there, only "localhost" is a server another device cannot reach.
func deviceLoopbackNet(t *testing.T) {
	t.Helper()
	SetDeviceHostsForTest(t)
	setFor(t, &deviceLoopback, func(h string) bool { return h == "localhost" })
	setFor(t, &deviceDialTime, 2*time.Second)
	setFor(t, &deviceDialRetry, 20*time.Millisecond)
}

// newDevice is another data directory, as a second device has.
func newDevice(t *testing.T) *syncEnv {
	t.Helper()
	dir := t.TempDir()
	s, err := New(bg, Options{DataDir: dir, ImageClient: loopbackImageClient(), SystemLanguage: "fr"})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return &syncEnv{s: s, dir: dir}
}

type deviceEnv struct {
	*syncEnv
	clock  *testclock.Clock
	phone  *syncEnv
	byHand atomic.Bool // the user's answer is the test's: else every device is allowed
}

// newDeviceEnv is a computer with alice@example.com and a phone with nothing.
func newDeviceEnv(t *testing.T) *deviceEnv {
	t.Helper()
	deviceLoopbackNet(t)
	clock := useTestClock(t)
	e := newSyncEnvWith(t, Options{SystemLanguage: "fr"})
	d := &deviceEnv{syncEnv: e, clock: clock, phone: newDevice(t)}
	d.allow(t)
	return d
}

// allow answers for the user: every device that asks is allowed.
func (d *deviceEnv) allow(t *testing.T) {
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(2 * time.Millisecond):
			}
			if st, _ := d.s.DeviceTransferStatus(bg); st.Phase == DevicePhaseAsking && !d.byHand.Load() {
				_ = d.s.ApproveDeviceTransfer(bg, st.Check) // it may have gone away meanwhile
			}
		}
	}()
}

func (e *deviceEnv) start(t *testing.T) DeviceTransfer {
	t.Helper()
	tr, err := e.s.StartDeviceTransfer(bg, "")
	require.NoError(t, err)
	return tr
}

func (e *deviceEnv) phase(t *testing.T) DeviceTransferState {
	t.Helper()
	st, err := e.s.DeviceTransferStatus(bg)
	require.NoError(t, err)
	return st
}

// setUp hands everything to phone and adds emails.
func (e *deviceEnv) setUp(t *testing.T, emails ...string) (DeviceTransferPreview, DeviceTransferResult) {
	t.Helper()
	p, err := e.phone.s.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPhone")
	require.NoError(t, err)
	res, err := e.phone.s.ApplyDeviceTransfer(bg, p.ID, emails)
	require.NoError(t, err)
	return p, res
}

// add adds email, on the test servers, to the computer.
func (e *deviceEnv) add(t *testing.T, email string) Account {
	t.Helper()
	acc, err := e.s.AddAccount(bg, internalInput(t, e.im.Addr, e.smtpAddr(), email, false))
	require.NoError(t, err)
	return acc
}

func (e *deviceEnv) smtpAddr() string {
	return net.JoinHostPort(e.acc.Sending.Host, strconv.Itoa(e.acc.Sending.Port))
}

func ptr[T any](v T) *T { return &v }

func secretOf(t *testing.T, user string) string {
	t.Helper()
	v, err := keyring.Get(keyringService, user)
	if errors.Is(err, keyring.ErrNotFound) {
		return ""
	}
	require.NoError(t, err)
	return v
}

func TestDeviceTransfer(t *testing.T) {
	e := newDeviceEnv(t)
	s, phone := e.s, e.phone.s
	setFor(t, &onPhone, true)

	// The ids of the two devices must not agree by chance.
	for range 3 {
		sig, err := s.CreateSignature(bg, "gone")
		require.NoError(t, err)
		require.NoError(t, s.DeleteSignature(bg, sig.ID))
		l, err := s.CreateLabel(bg, LabelInput{Name: "gone", Color: "red", Icon: "bill"})
		require.NoError(t, err)
		require.NoError(t, s.DeleteLabel(bg, l.ID))
	}
	first := e.add(t, "first@example.com")
	archive, err := s.AddLocalArchive(bg, "Old mail")
	require.NoError(t, err)
	child := e.add(t, "child@example.com")
	require.NoError(t, s.ReorderAccounts(bg, []int64{child.ID, e.acc.ID, archive.ID, first.ID}))
	_, err = s.UpdateAccount(bg, child.ID, AccountPatch{ParentID: &first.ID, Icon: ptr("label:briefcase-4"), Sync: &SyncRange{Months: 1}})
	require.NoError(t, err)

	html := SignatureHTMLPrefix + `<p>Alice</p><img src="` + dataURL("image/png", logo(t, 1)) + `">`
	work, err := s.CreateSignature(bg, "Work")
	require.NoError(t, err)
	_, err = s.UpdateSignature(bg, work.ID, SignaturePatch{HTML: &html})
	require.NoError(t, err)
	other, err := s.CreateSignature(bg, "Other")
	require.NoError(t, err)
	_, err = s.UpdateAccount(bg, e.acc.ID, AccountPatch{SignatureID: &work.ID, IconImage: logo(t, 9), Alias: ptr("Work"), AIInstructions: ptr("Short."),
		ServerDrafts: ptr(true), ComposeFormat: ptr(FormatPlain), IMAPPollMinutes: ptr(5), Sync: &SyncRange{}, LabelKeywords: ptr(true)})
	require.NoError(t, err)
	_, err = s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Team", Email: "team@example.com", ReplyTo: "reply@example.com", SignatureID: other.ID, IsDefault: true, Mailbox: MailboxAlso})
	require.NoError(t, err)

	// A folder the user gave a role, and one a view names.
	require.NoError(t, e.im.User.Create("Projects", nil))
	require.NoError(t, e.im.User.Create("Old", nil))
	e.sync(t)
	folder := func(s *Service, account int64, name string) (out Folder) {
		fs, err := s.ListFolders(bg, account)
		require.NoError(t, err)
		for _, f := range fs {
			if f.Name == name {
				out = f
			}
		}
		return out
	}
	projects := folder(s, e.acc.ID, "Projects")
	require.NotZero(t, projects.ID)
	require.NoError(t, s.SetRoleFolder(bg, e.acc.ID, "archive", folder(s, e.acc.ID, "Old").ID))

	clients, err := s.CreateLabel(bg, LabelInput{Name: "Clients", Description: "Mail of clients", Color: "teal", Icon: "team"})
	require.NoError(t, err)
	views, err := s.SavedViews(bg)
	require.NoError(t, err)
	for _, v := range views {
		require.NoError(t, s.DeleteView(bg, v.ID))
	}
	_, err = s.SaveView(bg, SavedView{Name: "Everything of it", Icon: "chat-3", Doc: SavedViewDoc{Account: e.acc.ID, Match: MatchAll, Conditions: []RuleCondition{
		{Match: MatchAny, Group: []RuleCondition{{Field: FieldFolder, Op: OpIs, Value: strconv.FormatInt(projects.ID, 10)}, {Field: FieldLabel, Op: OpIs, Value: clients.Slug}}},
		{Match: MatchAll, Group: []RuleCondition{{Field: FieldFolder, Op: OpNotContains, Value: "trash"}, {Field: FieldLabel, Op: OpNotContains, Value: "newsletter"}}}},
		Groups: []ViewGroup{{ID: "c", Name: "Clients", Match: MatchAll, Conditions: []RuleCondition{{Field: FieldLabel, Op: OpIs, Value: clients.Slug}}}}}})
	require.NoError(t, err)
	_, err = s.SaveView(bg, SavedView{Name: "The archive", Icon: "chat-3", Doc: SavedViewDoc{Account: archive.ID}})
	require.NoError(t, err)

	st, err := s.GetSettings(bg)
	require.NoError(t, err)
	st.RemoteImages, st.CollapseQuotes, st.NotifyPreview, st.LocalAPI, st.Theme = "ask", true, false, true, "dark"
	st.NoTranslate, st.TranslateTo, st.TranslateMode = []string{"fr", "es"}, "en", TranslateAuto
	st.NotifyNewMailDisabledAccounts = map[int64]bool{first.ID: true}
	st.ProxyMode, st.ProxyURL, st.ProxyBypass, st.ProxyUser, st.ProxyPassword = ProxyCustom, "http://127.0.0.1:9", []string{"127.0.0.1"}, "pu", "proxy-password"
	_, err = s.SetSettings(bg, st)
	require.NoError(t, err)
	require.NoError(t, s.TrustImageSender(bg, "shop@example.net"))
	require.NoError(t, s.SetPushRelay(bg, PushRelay{URL: "https://push.example/", Key: "relay-key-0123456789"}))
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	sl.AddAlias("shop.cat@sl.example", "Shop", "alice@example.com")
	_, err = s.SetSimpleLogin(bg, SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	_, err = s.SetSimpleLoginMailbox(bg, MailboxOnly)
	require.NoError(t, err)

	ch, stop := s.Subscribe()
	defer stop()
	tr := e.start(t)
	assert.Equal(t, e.clock.Now().Add(3*time.Minute), tr.ExpiresAt)
	host := e.acc.Receiving.Host
	assert.Equal(t, []DeviceTransferAccount{{AccountID: child.ID, Email: "child@example.com", Name: child.Name, Host: host},
		{AccountID: e.acc.ID, Email: "alice@example.com", Name: e.acc.Name, Host: host}, {AccountID: first.ID, Email: "first@example.com", Name: first.Name, Host: host}},
		tr.Accounts, "in the user's order, without the local archive")
	assert.Equal(t, DeviceTransferState{Phase: DevicePhaseWaiting}, e.phase(t))

	p, err := phone.ReceiveDeviceTransfer(bg, tr.URL, " iPhone of\nAlice ")
	require.NoError(t, err)
	assert.Equal(t, deviceHostname(), p.From)
	assert.Equal(t, []int{2, 2}, []int{p.Signatures, p.Views})
	assert.Equal(t, []string{"127.0.0.1:9", urlHost(sl.URL), "push.example", ""}, []string{p.ProxyHost, p.SimpleLoginHost, p.PushHost, p.PushReplaces})
	assert.Empty(t, p.Lowered)
	assert.Len(t, p.Accounts, 3)
	assert.Zero(t, e.phone.count(t, "SELECT count(*) FROM accounts"), "nothing is saved yet")
	require.Eventually(t, func() bool { return e.phase(t).Phase == DevicePhaseTaken }, 5*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return e.phase(t).Confirmed }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, DeviceTransferState{Phase: DevicePhaseTaken, Device: "iPhone ofAlice", Address: "127.0.0.1", Confirmed: true}, e.phase(t))
	for moves := 0; moves < 2; {
		select {
		case ev := <-ch:
			if ev.Type == events.DeviceTransferChanged {
				moves++
			}
		case <-time.After(5 * time.Second):
			t.Fatal("device_transfer.changed did not announce the offer and its end")
		}
	}

	res, err := phone.ApplyDeviceTransfer(bg, p.ID, []string{"Alice@example.com", "child@example.com", "first@example.com"})
	require.NoError(t, err)
	assert.Empty(t, res.Skipped)
	assert.Empty(t, res.Failed)
	require.Len(t, res.Added, 3)
	gotChild, alice, gotFirst := res.Added[0], res.Added[1], res.Added[2]
	assert.Equal(t, []string{"child@example.com", "alice@example.com", "first@example.com"}, []string{gotChild.Email, alice.Email, gotFirst.Email})
	assert.Equal(t, gotFirst.ID, gotChild.ParentID)
	assert.Equal(t, "label:briefcase-4", gotChild.Icon)
	assert.Equal(t, SyncRange{Months: 1}, gotChild.Sync, "less than a phone's most stays")
	assert.Equal(t, SyncRange{Months: 6}, alice.Sync, "all mail is too much for a phone")
	assert.Equal(t, SyncRange{Months: 6}, gotFirst.Sync)
	assert.True(t, alice.IsDefault)
	assert.True(t, alice.ServerDrafts && alice.LabelKeywords)
	assert.Equal(t, []any{"Work", "Short.", FormatPlain, 5, "alice"}, []any{alice.Alias, alice.AIInstructions, alice.ComposeFormat, alice.IMAPPollMinutes, alice.Username})
	icon, err := phone.AccountIcon(bg, alice.ID)
	require.NoError(t, err)
	assert.Equal(t, logo(t, 9), icon.Data)

	inlined, err := phone.portableSignature(bg, alice.Signature)
	require.NoError(t, err)
	assert.Contains(t, inlined, base64.StdEncoding.EncodeToString(logo(t, 1)), "the signature has its image")
	ids, err := phone.ListIdentities(bg, 0)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	otherThere, err := phone.signature(bg, ids[0].SignatureID)
	require.NoError(t, err)
	assert.Equal(t, "Other", otherThere.Name, "the identity's signature is the phone's one of that name")
	assert.Equal(t, Identity{ID: ids[0].ID, AccountID: alice.ID, Name: "Team", Email: "team@example.com", ReplyTo: "<reply@example.com>",
		SignatureID: otherThere.ID, IsDefault: true, Mailbox: MailboxAlso}, ids[0])

	// The accounts sign in with what came along; the folders the views and
	// the roles name keep their ids through the first sync.
	before := folder(phone, alice.ID, "Projects")
	require.NotZero(t, before.ID)
	require.NoError(t, phone.SyncNow(bg, alice.ID))
	assert.Equal(t, before.ID, folder(phone, alice.ID, "Projects").ID)
	assert.Equal(t, "archive", folder(phone, alice.ID, "Old").Role)
	assert.NotZero(t, folder(phone, alice.ID, "INBOX").ID)
	require.NoError(t, phone.TestAccount(bg, AccountInput{Email: alice.Email, Username: alice.Username, Password: secretOf(t, phone.keyringUser(alice.ID)),
		Receiving: alice.Receiving, Sending: alice.Sending}))

	there, err := phone.ListLabels(bg)
	require.NoError(t, err)
	here, err := s.ListLabels(bg)
	require.NoError(t, err)
	require.Len(t, there, len(here))
	got := there[len(there)-1]
	assert.Equal(t, []string{"Clients", "Mail of clients", "teal", "team"}, []string{got.Name, got.Description, got.Color, got.Icon})
	assert.Equal(t, "u"+strconv.FormatInt(got.ID, 10), got.Slug, "a user's label is named by the phone's own id")
	require.NotEqual(t, clients.Slug, got.Slug)
	seen, err := phone.SavedViews(bg)
	require.NoError(t, err)
	require.Len(t, seen, 1, "the seeded view, deleted on the computer, went; the archive's stayed behind")
	v := seen[0].Doc
	assert.Equal(t, alice.ID, v.Account)
	assert.Equal(t, strconv.FormatInt(before.ID, 10), v.Conditions[0].Group[0].Value)
	assert.Equal(t, got.Slug, v.Conditions[0].Group[1].Value)
	assert.Equal(t, []string{"trash", "newsletter"}, []string{v.Conditions[1].Group[0].Value, v.Conditions[1].Group[1].Value})
	assert.Equal(t, got.Slug, v.Groups[0].Conditions[0].Value)

	pst, err := phone.GetSettings(bg)
	require.NoError(t, err)
	assert.Equal(t, []any{"ask", true, false}, []any{pst.RemoteImages, pst.CollapseQuotes, pst.NotifyPreview})
	assert.Equal(t, []any{[]string{"fr", "es"}, "en", TranslateOffer}, []any{pst.NoTranslate, pst.TranslateTo, pst.TranslateMode},
		"no transfer turns on AI that runs unasked")
	assert.Equal(t, []any{"system", false}, []any{pst.Theme, pst.LocalAPI}, "the computer's own settings stay there")
	assert.Equal(t, map[int64]bool{gotFirst.ID: true}, pst.NotifyNewMailDisabledAccounts)
	assert.Equal(t, []any{ProxyCustom, "http://127.0.0.1:9", "pu", true}, []any{pst.ProxyMode, pst.ProxyURL, pst.ProxyUser, pst.ProxyPasswordSet})
	assert.Equal(t, "proxy-password", secretOf(t, phone.proxyKeyringUser()))
	trusted, err := phone.TrustedImageSenders(bg)
	require.NoError(t, err)
	assert.Equal(t, []string{"shop@example.net"}, trusted)
	relay, err := phone.PushRelay(bg)
	require.NoError(t, err)
	assert.Equal(t, PushRelay{URL: "https://push.example", Key: "relay-key-0123456789"}, relay)
	require.Eventually(t, func() bool {
		st, err := phone.SimpleLogin(bg)
		return err == nil && st.Enabled && st.KeySet && st.Mailbox == MailboxOnly && len(st.Mailboxes) == 1
	}, 5*time.Second, 10*time.Millisecond, "SimpleLogin is on, and read in the background")

	_, err = phone.ApplyDeviceTransfer(bg, p.ID, []string{"alice@example.com"})
	assert.ErrorIs(t, err, ErrDeviceTransferCode, "all of it was added: the credentials are forgotten")
}

// An OAuth account takes its refresh token and the user's own client along.
func TestDeviceTransferOAuth(t *testing.T) {
	deviceLoopbackNet(t)
	src := newOwnClientEnv(t)
	acc, err := src.s.AddAccount(bg, src.input(t, "alice@example.com", src.signInWith(t, "alice@example.com", ownClient)))
	require.NoError(t, err)
	e := &deviceEnv{syncEnv: &syncEnv{s: src.s, im: src.im, acc: acc}, phone: newDevice(t)}
	e.allow(t)
	_, res := e.setUp(t, acc.Email)
	require.Len(t, res.Added, 1)
	got := res.Added[0]
	assert.Equal(t, []string{AuthOAuth, ownClient.ID, "outlook"}, []string{got.AuthType, got.OAuthClientID, got.Provider})
	assert.Equal(t, ownClient.Secret, secretOf(t, e.phone.s.oauthClientUser(got.ID)))
	require.NoError(t, e.phone.s.SyncNow(bg, got.ID), "the phone refreshes with the token and the client")

	// Without its client's secret the account cannot go.
	require.NoError(t, keyring.Delete(keyringService, src.s.oauthClientUser(acc.ID)))
	assert.Equal(t, DeviceProblemCredentials, e.start(t).Accounts[0].Problem)
}

// wiretap forwards connections to a sender and keeps what the receivers
// sent and what came back.
type wiretap struct {
	port     int
	mu       sync.Mutex
	up, down bytes.Buffer
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func record(t *testing.T, port int) *wiretap {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	r := &wiretap{port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			d, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err != nil {
				c.Close()
				continue
			}
			go func() {
				io.Copy(io.MultiWriter(d, lockedWriter{&r.mu, &r.up}), c)
				d.(*net.TCPConn).CloseWrite()
			}()
			go func() { io.Copy(io.MultiWriter(c, lockedWriter{&r.mu, &r.down}), d); c.Close(); d.Close() }()
		}
	}()
	return r
}

func (r *wiretap) sent() (up, down []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return bytes.Clone(r.up.Bytes()), bytes.Clone(r.down.Bytes())
}

func link(t *testing.T, raw string) deviceLink {
	t.Helper()
	l, err := parseDeviceLink(raw)
	require.NoError(t, err)
	return l
}

func TestDeviceTransferWrongKey(t *testing.T) {
	e := newDeviceEnv(t)
	l := link(t, e.start(t).URL)
	good := l.String()
	r := record(t, l.port)
	bad := deviceLink{hosts: l.hosts, port: r.port, key: bytes.Repeat([]byte{7}, 32)}
	for i := range deviceTransferTries {
		assert.Equal(t, DevicePhaseWaiting, e.phase(t).Phase, i)
		_, err := e.phone.s.ReceiveDeviceTransfer(bg, bad.String(), "stranger")
		assert.ErrorIs(t, err, ErrDeviceTransferCode)
	}
	require.Eventually(t, func() bool { return e.phase(t).Phase == DevicePhaseFailed }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, DeviceTransferState{Phase: DevicePhaseFailed, Error: DeviceFailedAttempts}, e.phase(t))
	_, down := r.sent()
	assert.Less(t, len(down), 5*300, "a greeting and a refusal each time, never a payload")
	_, err := e.phone.s.ReceiveDeviceTransfer(bg, good, "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferCode, "the good code is over too")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM audit_log WHERE tool = 'HandOverDevice'"))
}

// Only looking, as a receiver does on the hosts it does not choose, is no attempt.
func TestDeviceTransferLooksAreNoAttempts(t *testing.T) {
	e := newDeviceEnv(t)
	tr := e.start(t)
	l := link(t, tr.URL)
	for range 2 * deviceTransferTries {
		c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(l.port)))
		require.NoError(t, err)
		_, err = readMessage(c)
		require.NoError(t, err)
		c.Close()
	}
	_, err := e.phone.s.ReceiveDeviceTransfer(bg, tr.URL, "iPhone")
	require.NoError(t, err)
}

// proveCode connects to l as a receiver called iPhone and proves the code.
// Once the user allowed it, the payload is next on the connection.
func proveCode(t *testing.T, l deviceLink) (c net.Conn, own *ecdh.PrivateKey, sender []byte, keys deviceKeys) {
	t.Helper()
	c, own, sender, keys, _ = askWith(t, l)
	m, err := readMessage(c)
	require.NoError(t, err)
	require.Equal(t, keys.mac(deviceAllow, ""), m.MAC)
	return c, own, sender, keys
}

// askWith is proveCode up to the user's answer, with the number to compare.
func askWith(t *testing.T, l deviceLink) (c net.Conn, own *ecdh.PrivateKey, sender []byte, keys deviceKeys, check string) {
	t.Helper()
	c, hello, err := reachDevice(bg, l)
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	own, err = ecdh.X25519().GenerateKey(rand.Reader)
	require.NoError(t, err)
	pub := own.PublicKey().Bytes()
	keys, err = newDeviceKeys(l.key, own, hello.Key, slices.Concat(hello.Key, pub))
	require.NoError(t, err)
	require.NoError(t, writeMessage(c, deviceMessage{Key: pub, Name: "iPhone", MAC: keys.mac(deviceProof, "iPhone")}))
	m, err := readMessage(c)
	require.NoError(t, err)
	require.Empty(t, m.Error)
	require.Equal(t, keys.mac(deviceSender, string(m.Nonce)), m.MAC)
	commit, nonce := m.Nonce, bytes.Repeat([]byte{5}, deviceNonceSize)
	require.NoError(t, writeMessage(c, deviceMessage{Nonce: nonce, MAC: keys.mac(deviceNonce, string(nonce))}))
	m, err = readMessage(c)
	require.NoError(t, err)
	require.Equal(t, commit, commitDevice(m.Nonce), "the sender is bound to its number before it knows ours")
	require.Equal(t, keys.mac(deviceReveal, string(m.Nonce)), m.MAC)
	return c, own, hello.Key, keys, keys.check(m.Nonce, nonce)
}

// Whoever has the code and takes everything has used it up, even without a
// last word: the user sees that a device took it.
func TestDeviceTransferTakenInSilence(t *testing.T) {
	e := newDeviceEnv(t)
	tr := e.start(t)
	c, _, _, keys := proveCode(t, link(t, tr.URL))
	sealed, err := readFrame(c, devicePayloadMax)
	require.NoError(t, err)
	_, err = openDevice(keys.seal, sealed)
	assert.Error(t, err, "nothing can be read before the last message, the payload's key")
	once, err := readFrame(c, deviceHelloMax)
	require.NoError(t, err)
	once, err = openDevice(keys.seal, once)
	require.NoError(t, err)
	seal, err := newDeviceSeal(once)
	require.NoError(t, err)
	payload, err := openDevice(seal, sealed)
	require.NoError(t, err)
	assert.Contains(t, string(payload), "alice@example.com")
	taken := DeviceTransferState{Phase: DevicePhaseTaken, Device: "iPhone", Address: "127.0.0.1"}
	assert.Equal(t, taken, e.phase(t), "at once, while it waits for the last word")
	c.Close()
	_, err = e.phone.s.ReceiveDeviceTransfer(bg, tr.URL, "second")
	assert.ErrorIs(t, err, ErrDeviceTransferCode)
	assert.Equal(t, taken, e.phase(t))
}

// A connection that broke before the end took nothing it can read, and the code
// is over: whoever broke it may wait with the same one.
func TestDeviceTransferBroken(t *testing.T) {
	e := newDeviceEnv(t)
	big := SignatureHTMLPrefix + strings.Repeat("<p>x</p>", 1<<20) // more than the network buffers
	sig, err := e.s.CreateSignature(bg, "Big")
	require.NoError(t, err)
	_, err = e.s.db.Execute(bg, "UPDATE signatures SET html = ? WHERE id = ?", big, sig.ID)
	require.NoError(t, err)
	tr := e.start(t)
	c, _, _, _ := proveCode(t, link(t, tr.URL))
	_, err = io.ReadFull(c, make([]byte, 1<<10))
	require.NoError(t, err)
	c.Close()
	require.Eventually(t, func() bool { return e.phase(t).Error == DeviceFailedGone }, 5*time.Second, 2*time.Millisecond)
	_, err = e.phone.s.ReceiveDeviceTransfer(bg, tr.URL, "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferCode)
}

// Closing does not wait for a device that has everything and says nothing.
func TestDeviceTransferSilentDeviceDoesNotHoldUp(t *testing.T) {
	e := newDeviceEnv(t)
	for _, end := range []func() error{func() error { return e.s.StopDeviceTransfer(bg) }, e.s.Close} {
		c, _, _, _ := proveCode(t, link(t, e.start(t).URL))
		_, err := readFrame(c, devicePayloadMax)
		require.NoError(t, err)
		_, err = readFrame(c, deviceHelloMax)
		require.NoError(t, err)
		start := time.Now()
		require.NoError(t, end())
		assert.Less(t, time.Since(start), deviceHelloTime/2)
	}
}

// asking waits for a device that asks, and returns the state.
func (e *deviceEnv) asking(t *testing.T) DeviceTransferState {
	t.Helper()
	require.Eventually(t, func() bool { return e.phase(t).Phase == DevicePhaseAsking }, 5*time.Second, 2*time.Millisecond)
	return e.phase(t)
}

// receiving has the phone take url, and waits for the number it shows.
func (e *deviceEnv) receiving(t *testing.T, ctx context.Context, url string) (check string, done chan error) {
	t.Helper()
	done = make(chan error, 1)
	go func() {
		_, err := e.phone.s.ReceiveDeviceTransfer(ctx, url, "iPhone")
		done <- err
	}()
	require.Eventually(t, func() bool {
		st, err := e.phone.s.DeviceTransferStatus(bg)
		check = st.ReceivingCheck
		return err == nil && check != ""
	}, 5*time.Second, 2*time.Millisecond)
	return check, done
}

func (e *deviceEnv) handOvers(t *testing.T) int {
	t.Helper()
	return int(e.count(t, "SELECT count(*) FROM audit_log WHERE tool = 'HandOverDevice'"))
}

// Nothing leaves before the user allows the device whose number he read.
func TestDeviceTransferAsksTheUser(t *testing.T) {
	e := newDeviceEnv(t)
	e.byHand.Store(true)
	assert.ErrorIs(t, e.s.ApproveDeviceTransfer(bg, ""), ErrDeviceTransferCode, "nothing is offered")
	tr := e.start(t)
	assert.ErrorIs(t, e.s.ApproveDeviceTransfer(bg, ""), ErrDeviceTransferCode, "nobody asks")
	check, done := e.receiving(t, bg, tr.URL)
	st := e.asking(t)
	assert.Equal(t, DeviceTransferState{Phase: DevicePhaseAsking, Device: "iPhone", Address: "127.0.0.1", Check: check}, st)
	assert.Regexp(t, `^[0-9]{6}$`, check)
	assert.ErrorIs(t, e.s.ApproveDeviceTransfer(bg, "x"+check), ErrDeviceTransferCode, "another number is another device")
	assert.Zero(t, e.handOvers(t))
	select {
	case err := <-done:
		t.Fatalf("the phone did not wait: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	require.NoError(t, e.s.ApproveDeviceTransfer(bg, check))
	require.NoError(t, <-done)
	assert.Equal(t, 1, e.handOvers(t))
	require.Eventually(t, func() bool { return e.phase(t).Confirmed }, 5*time.Second, 2*time.Millisecond)
	got, err := e.phone.s.DeviceTransferStatus(bg)
	require.NoError(t, err)
	assert.Empty(t, got.ReceivingCheck)
	assert.ErrorIs(t, e.s.ApproveDeviceTransfer(bg, check), ErrDeviceTransferCode)
}

// A refused device gets nothing, and neither does the next one with the code.
func TestDeviceTransferRefused(t *testing.T) {
	e := newDeviceEnv(t)
	e.byHand.Store(true)
	tr := e.start(t)
	require.NoError(t, e.s.RefuseDeviceTransfer(bg), "nobody asks")
	assert.Equal(t, DevicePhaseWaiting, e.phase(t).Phase)
	_, done := e.receiving(t, bg, tr.URL)
	e.asking(t)
	require.NoError(t, e.s.RefuseDeviceTransfer(bg))
	assert.ErrorIs(t, <-done, ErrDeviceTransferRefused)
	assert.Equal(t, DeviceTransferState{Phase: DevicePhaseFailed, Error: DeviceFailedRefused, Device: "iPhone", Address: "127.0.0.1"}, e.phase(t))
	_, err := e.phone.s.ReceiveDeviceTransfer(bg, tr.URL, "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferCode)
	assert.Zero(t, e.handOvers(t))
}

// Without an answer the offer ends, and nothing left.
func TestDeviceTransferNoAnswer(t *testing.T) {
	e := newDeviceEnv(t)
	e.byHand.Store(true)
	_, done := e.receiving(t, bg, e.start(t).URL)
	check := e.asking(t).Check
	e.clock.Advance(deviceApproveTTL)
	assert.Equal(t, DevicePhaseExpired, e.phase(t).Phase)
	assert.ErrorIs(t, <-done, ErrDeviceTransferCode)
	assert.ErrorIs(t, e.s.ApproveDeviceTransfer(bg, check), ErrDeviceTransferCode)

	// Taking the code back ends it too.
	_, done = e.receiving(t, bg, e.start(t).URL)
	e.asking(t)
	require.NoError(t, e.s.StopDeviceTransfer(bg))
	assert.ErrorIs(t, <-done, ErrDeviceTransferCode)
	assert.Equal(t, DeviceTransferState{}, e.phase(t))
	assert.Zero(t, e.handOvers(t))
}

// When the device that the user was asked about goes away, its code goes with
// it. Another one that waits with the same code must never take its place: the
// user has just read the first one's number.
func TestDeviceTransferAskerGoesAway(t *testing.T) {
	e := newDeviceEnv(t)
	e.byHand.Store(true)
	tr := e.start(t)
	ctx, cancel := context.WithCancel(bg)
	check, done := e.receiving(t, ctx, tr.URL)
	e.asking(t)
	second := make(chan error, 1)
	go func() {
		_, err := newDevice(t).s.ReceiveDeviceTransfer(bg, tr.URL, "iPhone")
		second <- err
	}()
	require.Eventually(t, func() bool { // it has proved the code, and waits
		e.s.devices.mu.Lock()
		defer e.s.devices.mu.Unlock()
		return len(e.s.devices.offer.conns) == 2
	}, 5*time.Second, 2*time.Millisecond)
	cancel()
	assert.ErrorIs(t, <-done, context.Canceled)
	assert.ErrorIs(t, <-second, ErrDeviceTransferCode)
	assert.Equal(t, DeviceTransferState{Phase: DevicePhaseFailed, Error: DeviceFailedGone, Device: "iPhone", Address: "127.0.0.1"}, e.phase(t))
	assert.ErrorIs(t, e.s.ApproveDeviceTransfer(bg, check), ErrDeviceTransferCode)
	assert.Zero(t, e.handOvers(t))
}

// One that proves the code and goes no further holds up the others only for a
// moment, and a few times.
func TestDeviceTransferStopsHalfway(t *testing.T) {
	e := newDeviceEnv(t)
	setFor(t, &deviceNumberTime, 50*time.Millisecond)
	l := link(t, e.start(t).URL)
	half := func() {
		c, hello, err := reachDevice(bg, l)
		require.NoError(t, err)
		t.Cleanup(func() { c.Close() })
		own, err := ecdh.X25519().GenerateKey(rand.Reader)
		require.NoError(t, err)
		pub := own.PublicKey().Bytes()
		keys, err := newDeviceKeys(l.key, own, hello.Key, slices.Concat(hello.Key, pub))
		require.NoError(t, err)
		require.NoError(t, writeMessage(c, deviceMessage{Key: pub, Name: "iPhone", MAC: keys.mac(deviceProof, "iPhone")}))
	}
	for range deviceTransferTries - 1 {
		half()
	}
	_, err := e.phone.s.ReceiveDeviceTransfer(bg, l.String(), "iPhone")
	require.NoError(t, err, "the user's device gets its turn")
	l = link(t, e.start(t).URL)
	for range deviceTransferTries {
		half()
	}
	require.Eventually(t, func() bool { return e.phase(t).Error == DeviceFailedAttempts }, 5*time.Second, 2*time.Millisecond)
}

// A computer that slept past the end hands nothing over when it wakes, though
// its timers did not run.
func TestDeviceTransferAfterSleep(t *testing.T) {
	e := newDeviceEnv(t)
	e.byHand.Store(true)
	slept := func() {
		e.s.devices.mu.Lock()
		defer e.s.devices.mu.Unlock()
		e.s.devices.offer.until = e.clock.Now().Add(-time.Second)
	}
	tr := e.start(t)
	slept()
	_, err := e.phone.s.ReceiveDeviceTransfer(bg, tr.URL, "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferCode)
	assert.Equal(t, DevicePhaseExpired, e.phase(t).Phase)

	check, done := e.receiving(t, bg, e.start(t).URL)
	e.asking(t)
	slept()
	assert.ErrorIs(t, e.s.ApproveDeviceTransfer(bg, check), ErrDeviceTransferCode)
	assert.Zero(t, e.handOvers(t))
	require.NoError(t, e.s.StopDeviceTransfer(bg))
	assert.Error(t, <-done)
}

// A device that says its last word before the answer is not handed anything.
func TestDeviceTransferAskerSpeaksEarly(t *testing.T) {
	e := newDeviceEnv(t)
	e.byHand.Store(true)
	c, _, _, keys, _ := askWith(t, link(t, e.start(t).URL))
	require.NoError(t, writeMessage(c, deviceMessage{MAC: keys.mac(deviceDone, "")}))
	require.Eventually(t, func() bool { return e.phase(t).Error == DeviceFailedGone }, 5*time.Second, 2*time.Millisecond)
	_, err := readMessage(c)
	assert.Error(t, err)
	assert.Zero(t, e.handOvers(t))
}

// Someone between the two devices, who has the code, cannot have both show
// the same number: each connection has its own.
func TestDeviceTransferNumberIsTheConnections(t *testing.T) {
	e := newDeviceEnv(t)
	e.byHand.Store(true)
	seen := map[string]bool{}
	for range 4 { // the receiver's number is the same each time
		l := link(t, e.start(t).URL)
		_, _, _, _, check := askWith(t, l)
		assert.Equal(t, check, e.asking(t).Check)
		seen[check] = true
	}
	assert.Greater(t, len(seen), 1)
}

// What a connection carried opens nothing and proves nothing elsewhere, even
// with the code.
func TestDeviceTransferReplay(t *testing.T) {
	e := newDeviceEnv(t)
	l := link(t, e.start(t).URL)
	r := record(t, l.port)
	l.port = r.port
	c, _, sender, _ := proveCode(t, l)
	_, err := readFrame(c, deviceHelloMax*1024)
	require.NoError(t, err)
	once, err := readFrame(c, deviceHelloMax)
	require.NoError(t, err)
	c.Close()
	up, down := r.sent()
	for _, secret := range []string{"secret", "alice", string(l.key)} {
		assert.NotContains(t, string(down), secret)
	}
	assert.NotContains(t, string(up)+string(down), string(l.key))
	assert.NotContains(t, string(up)+string(down), base64.StdEncoding.EncodeToString(l.key))

	// The code's key and both public keys are not enough: each side's
	// private key is gone with the connection.
	var said deviceMessage
	b, err := readFrame(bytes.NewReader(up), deviceHelloMax)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &said))
	other, err := ecdh.X25519().GenerateKey(rand.Reader)
	require.NoError(t, err)
	for _, peer := range [][]byte{sender, said.Key} {
		keys, err := newDeviceKeys(l.key, other, peer, slices.Concat(sender, said.Key))
		require.NoError(t, err)
		_, err = openDevice(keys.seal, once)
		assert.Error(t, err)
	}

	// The recorded proof is for another connection. Each offer has its own
	// code: give the new one the old one's.
	next := link(t, e.start(t).URL)
	e.s.devices.mu.Lock()
	copy(e.s.devices.offer.key, l.key)
	e.s.devices.mu.Unlock()
	c, err = net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(next.port)))
	require.NoError(t, err)
	defer c.Close()
	again, err := readMessage(c)
	require.NoError(t, err)
	assert.NotEqual(t, sender, again.Key)
	_, err = c.Write(up)
	require.NoError(t, err)
	m, err := readMessage(c)
	require.NoError(t, err)
	assert.Equal(t, deviceRefusedCode, m.Error)
	assert.Equal(t, DevicePhaseWaiting, e.phase(t).Phase)
}

// A sender without the code gets no preview: the receiver has it prove itself.
func TestDeviceTransferFalseSender(t *testing.T) {
	e := newDeviceEnv(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		own, _ := ecdh.X25519().GenerateKey(rand.Reader)
		writeMessage(c, deviceMessage{Key: own.PublicKey().Bytes()})
		readMessage(c)
		writeMessage(c, deviceMessage{Nonce: make([]byte, 32), MAC: make([]byte, 32)})
		readMessage(c) // until it hangs up
	}()
	l := deviceLink{hosts: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, port: ln.Addr().(*net.TCPAddr).Port, key: make([]byte, 32)}
	_, err = e.phone.s.ReceiveDeviceTransfer(bg, l.String(), "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferCode)
}

func TestDeviceTransferEnds(t *testing.T) {
	e := newDeviceEnv(t)
	tr := e.start(t)
	e.clock.Advance(3*time.Minute - time.Second)
	assert.Equal(t, DevicePhaseWaiting, e.phase(t).Phase)
	e.clock.Advance(time.Second)
	assert.Equal(t, DevicePhaseExpired, e.phase(t).Phase)
	_, err := e.phone.s.ReceiveDeviceTransfer(bg, tr.URL, "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferCode)

	old := e.start(t)
	tr = e.start(t)
	_, err = e.phone.s.ReceiveDeviceTransfer(bg, old.URL, "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferCode, "a second offer replaces the first")
	require.NoError(t, e.s.StopDeviceTransfer(bg))
	assert.Equal(t, DeviceTransferState{}, e.phase(t))
	_, err = e.phone.s.ReceiveDeviceTransfer(bg, tr.URL, "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferCode)

	// What was received waits ten minutes.
	p, err := e.phone.s.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPhone")
	require.NoError(t, err)
	e.clock.Advance(10 * time.Minute)
	_, err = e.phone.s.ApplyDeviceTransfer(bg, p.ID, []string{e.acc.Email})
	assert.ErrorIs(t, err, ErrDeviceTransferCode)
	assert.Zero(t, e.phone.count(t, "SELECT count(*) FROM accounts"))

	e.start(t)
	require.NoError(t, e.s.Close(), "an open offer does not hold up closing")
}

func TestDeviceTransferNotReachable(t *testing.T) {
	e := newDeviceEnv(t)
	setFor(t, &deviceDialTime, 200*time.Millisecond)
	// TEST-NET hosts are not private; a listener that never greets stands in.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	l := deviceLink{hosts: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, port: ln.Addr().(*net.TCPAddr).Port, key: make([]byte, 32)}
	_, err = e.phone.s.ReceiveDeviceTransfer(bg, l.String(), "iPhone")
	assert.ErrorIs(t, err, ErrDeviceTransferUnreachable)
}

func TestDeviceTransferKeepsWhatIsThere(t *testing.T) {
	e := newDeviceEnv(t)
	bob := e.add(t, "bob@example.com")
	in := internalInput(t, e.im.Addr, e.smtpAddr(), "alice@example.com", true)
	in.Name = "Alice on the phone"
	mine, err := e.phone.s.AddAccount(bg, in)
	require.NoError(t, err)
	st, err := e.phone.s.GetSettings(bg)
	require.NoError(t, err)
	st.RemoteImages = "trusted"
	_, err = e.phone.s.SetSettings(bg, st)
	require.NoError(t, err)
	views := e.phone.count(t, "SELECT count(*) FROM saved_views")
	_, err = e.s.SaveView(bg, SavedView{Name: "Bob", Icon: "chat-3", Doc: SavedViewDoc{Account: bob.ID}})
	require.NoError(t, err)
	_, err = e.s.SaveView(bg, SavedView{Name: "Alice", Icon: "chat-3", Doc: SavedViewDoc{Account: e.acc.ID}})
	require.NoError(t, err)

	p, res := e.setUp(t, "ALICE@example.com", "nobody@example.com")
	assert.True(t, p.Accounts[0].Exists)
	assert.False(t, p.Accounts[1].Exists)
	assert.Equal(t, []string{"alice@example.com"}, res.Skipped)
	assert.Empty(t, res.Added)
	require.Len(t, res.Failed, 1)
	assert.Equal(t, "nobody@example.com", res.Failed[0].Email)
	acc, err := e.phone.s.account(bg, mine.ID)
	require.NoError(t, err)
	assert.Equal(t, "Alice on the phone", acc.Name)
	st, err = e.phone.s.GetSettings(bg)
	require.NoError(t, err)
	assert.Equal(t, "trusted", st.RemoteImages, "a phone in use keeps its settings")
	assert.Equal(t, views+1, e.phone.count(t, "SELECT count(*) FROM saved_views"), "the view on the account both have; Bob's stays behind")
	assert.Equal(t, 1, e.phone.count(t, "SELECT count(*) FROM saved_views WHERE name = 'Alice' AND json_extract(doc, '$.account') = ?", mine.ID))

	_, res = e.setUp(t, "bob@example.com")
	require.Len(t, res.Added, 1)
	assert.False(t, res.Added[0].IsDefault, "the phone's default stays")
	assert.Equal(t, views+2, e.phone.count(t, "SELECT count(*) FROM saved_views"), "each view once")
}

func TestDeviceTransferUndoesAFailedAccount(t *testing.T) {
	e := newDeviceEnv(t)
	bob := e.add(t, "bob@example.com")
	_, err := e.s.AddIdentity(bg, bob.ID, IdentityInput{Email: "team@example.com"})
	require.NoError(t, err)
	in := internalInput(t, e.im.Addr, e.smtpAddr(), "carol@example.com", false)
	_, err = e.s.AddAccount(bg, in)
	require.NoError(t, err)
	require.NoError(t, keychainSet(e.s.sendUser(bob.ID), "bobs-sending-password"))
	p, err := e.phone.s.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPhone")
	require.NoError(t, err)

	set := keyringSet
	var bobs string // the entry of bob's receiving password, written before the one that fails
	last := ""
	keyringSet = func(service, user, v string) error {
		if v == "bobs-sending-password" {
			bobs = last
			return errors.New("the keychain is locked")
		}
		last = user
		return set(service, user, v)
	}
	emails := []string{"alice@example.com", "bob@example.com", "carol@example.com"}
	res, err := e.phone.s.ApplyDeviceTransfer(bg, p.ID, emails)
	keyringSet = set
	require.NoError(t, err)
	require.Len(t, res.Added, 2, "one failure does not stop the others")
	require.Len(t, res.Failed, 1)
	assert.Equal(t, []string{"bob@example.com", DeviceFailureKeychain}, []string{res.Failed[0].Email, res.Failed[0].Code})
	assert.NotContains(t, res.Failed[0].Error, "bobs-sending-password")
	assert.Zero(t, e.phone.count(t, "SELECT count(*) FROM accounts WHERE email = 'bob@example.com'"))
	assert.Zero(t, e.phone.count(t, "SELECT count(*) FROM identities"))
	require.NotEmpty(t, bobs)
	assert.Empty(t, secretOf(t, bobs), "its first password went back out")
	assert.True(t, res.Added[0].IsDefault)

	res, err = e.phone.s.ApplyDeviceTransfer(bg, p.ID, emails)
	require.NoError(t, err)
	assert.Equal(t, []string{"alice@example.com", "carol@example.com"}, res.Skipped)
	require.Len(t, res.Added, 1, "the user can try the failed one again")
	assert.Equal(t, 1, e.phone.count(t, "SELECT count(*) FROM identities"))
}

// The server of a new account is not asked: a phone off Tailscale adds it all the same.
func TestDeviceTransferServerOutOfReach(t *testing.T) {
	e := newDeviceEnv(t)
	e.im.Stop()
	_, res := e.setUp(t, "alice@example.com")
	require.Len(t, res.Added, 1)
	assert.Equal(t, "ok", res.Added[0].Status)
	require.Error(t, e.phone.s.SyncNow(bg, res.Added[0].ID))
	e.im.Restart()
	require.NoError(t, e.phone.s.SyncNow(bg, res.Added[0].ID))
}

func TestDeviceRoutes(t *testing.T) {
	e := newDeviceEnv(t)
	bridge := e.acc
	_, err := e.s.db.Execute(bg, "UPDATE accounts SET recv_host = 'localhost', send_host = 'localhost' WHERE id = ?", bridge.ID)
	require.NoError(t, err)
	e.add(t, "bob@example.com")
	tr := e.start(t)
	assert.Equal(t, []string{DeviceProblemLoopback, ""}, []string{tr.Accounts[0].Problem, tr.Accounts[1].Problem})
	p, res := e.setUp(t, "alice@example.com", "bob@example.com")
	assert.Equal(t, DeviceProblemLoopback, p.Accounts[0].Problem, "the phone can say why it is not there")
	require.Len(t, res.Added, 1)
	require.Len(t, res.Failed, 1)
	assert.Equal(t, []string{"alice@example.com", DeviceProblemLoopback}, []string{res.Failed[0].Email, res.Failed[0].Code})

	route := DeviceRoute{AccountID: bridge.ID, Receiving: Server{Host: " mail.tail.example ", Port: 993, Security: SecurityTLS},
		Sending: Server{Host: "mail.tail.example", Port: 465, Security: SecurityTLS}, Username: "alice@bridge", Password: "bridge-password"}
	for name, bad := range map[string]func(r *DeviceRoute){
		"plaintext":     func(r *DeviceRoute) { r.Sending.Security = SecurityNone },
		"this computer": func(r *DeviceRoute) { r.Receiving.Host = "localhost" },
		"port":          func(r *DeviceRoute) { r.Receiving.Port = 0 },
		"no sending":    func(r *DeviceRoute) { r.Sending = Server{} },
	} {
		r := route
		bad(&r)
		assert.ErrorIs(t, e.s.SetDeviceRoute(bg, r), ErrDeviceRoute, name)
	}
	routes, err := e.s.DeviceRoutes(bg)
	require.NoError(t, err)
	assert.Empty(t, routes)

	require.NoError(t, e.s.SetDeviceRoute(bg, route))
	routes, err = e.s.DeviceRoutes(bg)
	require.NoError(t, err)
	stored := DeviceRoute{AccountID: bridge.ID, Receiving: Server{Protocol: auth.IMAP, Host: "mail.tail.example", Port: 993, Security: SecurityTLS, Auth: AuthPassword},
		Sending: Server{Protocol: auth.SMTP, Host: "mail.tail.example", Port: 465, Security: SecurityTLS, Auth: AuthPassword}, Username: "alice@bridge", PasswordSet: true}
	assert.Equal(t, []DeviceRoute{stored}, routes, "never with the password")
	assert.Equal(t, "bridge-password", secretOf(t, e.s.routeUser(bridge.ID)))

	stored.Receiving.Port = 1993
	require.NoError(t, e.s.SetDeviceRoute(bg, stored), "saved again without typing the password")
	assert.Equal(t, "bridge-password", secretOf(t, e.s.routeUser(bridge.ID)))
	tr = e.start(t)
	assert.Equal(t, DeviceTransferAccount{AccountID: bridge.ID, Email: bridge.Email, Name: bridge.Name, Host: "mail.tail.example"}, tr.Accounts[0])
	_, res = e.setUp(t, "alice@example.com")
	require.Len(t, res.Added, 1)
	got := res.Added[0]
	assert.Equal(t, Server{Protocol: auth.IMAP, Host: "mail.tail.example", Port: 1993, Security: SecurityTLS, Auth: AuthPassword}, got.Receiving)
	assert.Equal(t, stored.Sending, got.Sending)
	assert.Equal(t, "alice@bridge", got.Username)
	assert.Equal(t, "bridge-password", secretOf(t, e.phone.s.keyringUser(got.ID)))
	assert.Empty(t, secretOf(t, e.phone.s.sendUser(got.ID)))
	assert.Equal(t, "secret", secretOf(t, e.s.keyringUser(bridge.ID)), "the computer's own sign-in is untouched")

	// Without a password of its own, a route signs in with the account's.
	stored.PasswordSet = false
	require.NoError(t, e.s.SetDeviceRoute(bg, stored))
	assert.Empty(t, secretOf(t, e.s.routeUser(bridge.ID)))
	pl, _, err := e.s.gatherDevicePayload(bg)
	require.NoError(t, err)
	assert.Equal(t, "secret", pl.Accounts[0].Secret)

	stored.Password = "again-a-password"
	require.NoError(t, e.s.SetDeviceRoute(bg, stored))
	require.NoError(t, e.s.SetDeviceRoute(bg, DeviceRoute{AccountID: bridge.ID}))
	assert.Empty(t, secretOf(t, e.s.routeUser(bridge.ID)))
	require.NoError(t, e.s.SetDeviceRoute(bg, stored))
	require.NoError(t, e.s.RemoveAccount(bg, bridge.ID))
	assert.Empty(t, secretOf(t, e.s.routeUser(bridge.ID)), "it goes with the account")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM device_routes"))
}

func TestPushRelay(t *testing.T) {
	e := newDeviceEnv(t)
	for _, bad := range []PushRelay{{URL: "http://push.example", Key: "k"}, {URL: "https://push.example"}, {Key: "k"}, {URL: "https://u:p@push.example", Key: "k"}, {URL: "https://push.example?a=b", Key: "k"}} {
		assert.ErrorIs(t, e.s.SetPushRelay(bg, bad), ErrPushRelay, bad.URL)
	}
	r := PushRelay{URL: "https://push.example/godwit", Key: "relay-key-0123456789"}
	require.NoError(t, e.s.SetPushRelay(bg, r))
	got, err := e.s.PushRelay(bg)
	require.NoError(t, err)
	assert.Equal(t, r, got)
	assert.NotContains(t, string(store.Str(e.rows(t, "SELECT value FROM settings WHERE key = 'push_relay'")[0][0])), r.Key)
	require.NoError(t, e.s.SetPushRelay(bg, PushRelay{}))
	got, err = e.s.PushRelay(bg)
	require.NoError(t, err)
	assert.Zero(t, got)
	assert.Empty(t, secretOf(t, e.s.pushRelayUser()))
}

func TestDeviceLink(t *testing.T) {
	k := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xfb}, 32))
	good := "godwit://setup?v=2&h=192.168.1.20,100.100.1.2&p=50123&k=" + k
	l := link(t, good)
	assert.Equal(t, good, l.String())
	assert.Equal(t, 50123, l.port)
	for name, raw := range map[string]string{
		"empty": "", "web": strings.Replace(good, "godwit", "https", 1), "host": strings.Replace(good, "setup", "compose", 1),
		"public": strings.Replace(good, "192.168.1.20", "8.8.8.8", 1), "loopback": strings.Replace(good, "192.168.1.20", "127.0.0.1", 1),
		"past tailscale": strings.Replace(good, "100.100.1.2", "100.128.0.1", 1), "ipv6": strings.Replace(good, "192.168.1.20", "fd00::1", 1),
		"name": strings.Replace(good, "192.168.1.20", "mac.local", 1), "no host": strings.Replace(good, "192.168.1.20,100.100.1.2", "", 1),
		"port": strings.Replace(good, "50123", "70000", 1), "short key": good[:len(good)-2], "padded key": good + "=", "more": good + "&x=1", "twice": good + "&p=1",
		"no version": strings.Replace(good, "v=2&", "", 1), "fragment": good + "#a", "path": strings.Replace(good, "setup?", "setup/a?", 1),
		"nine hosts": strings.Replace(good, "100.100.1.2", strings.Repeat("10.0.0.1,", 7)+"10.0.0.2", 1),
	} {
		_, err := parseDeviceLink(raw)
		assert.ErrorIs(t, err, ErrDeviceTransferCode, name)
		if err != nil {
			assert.NotContains(t, err.Error(), k, name)
		}
	}
	_, err := parseDeviceLink(strings.Replace(good, "v=2", "v=3", 1) + "&new=1")
	assert.ErrorIs(t, err, ErrDeviceTransferVersion)

	s := newDevice(t).s
	u, err := url.Parse(good)
	require.NoError(t, err)
	assert.NotContains(t, s.Redact("opening "+good), u.Query().Get("k"), "a scanned key is never printed")
}

func TestPickDeviceHosts(t *testing.T) {
	var all []netip.Addr
	for _, a := range []string{"8.8.8.8", "100.91.1.1", "fe80::1", "192.168.1.2", "169.254.1.1", "172.32.0.1", "10.0.0.1", "172.16.0.1", "127.0.0.1"} {
		all = append(all, netip.MustParseAddr(a))
	}
	var got []string
	for _, a := range pickDeviceHosts(all) {
		got = append(got, a.String())
	}
	assert.Equal(t, []string{"192.168.1.2", "10.0.0.1", "172.16.0.1", "100.91.1.1"}, got)
	for i := range 12 {
		all = append(all, netip.AddrFrom4([4]byte{10, 1, 0, byte(i)}))
	}
	hosts := pickDeviceHosts(all)
	assert.Len(t, hosts, deviceMaxHosts)
	assert.Equal(t, "100.91.1.1", hosts[len(hosts)-1].String(), "Tailscale's address keeps its place")
}

// The key is hidden from the moment it is made, and no log or file has it.
func TestDeviceTransferKeyIsSecret(t *testing.T) {
	e := newDeviceEnv(t)
	tr := e.start(t)
	key := tr.URL[strings.LastIndex(tr.URL, "k=")+2:]
	assert.NotContains(t, e.s.Redact(tr.URL), key)
	files, err := filepath.Glob(filepath.Join(e.dir, "godwit.db*"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM audit_log WHERE instr(COALESCE(reason, '') || COALESCE(destination, ''), ?) > 0", key))
}

// A hand-over whose audit row cannot be written does not happen.
func TestDeviceTransferIsAudited(t *testing.T) {
	e := newDeviceEnv(t)
	e.setUp(t, "alice@example.com")
	assert.Equal(t, [][]any{{"ui", "device", "127.0.0.1", `1 accounts to "iPhone"`}},
		e.rows(t, "SELECT source, target_kind, destination, reason FROM audit_log WHERE tool = 'HandOverDevice'"))

	tr := e.start(t)
	_, err := e.s.db.Execute(bg, "DROP TABLE audit_log")
	require.NoError(t, err)
	_, err = newDevice(t).s.ReceiveDeviceTransfer(bg, tr.URL, "iPhone")
	require.Error(t, err)
	require.Eventually(t, func() bool { return e.phase(t).Phase == DevicePhaseFailed }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, DeviceFailedAudit, e.phase(t).Error)
}

// The preview names every server the phone would use, and what gets weaker.
func TestDeviceTransferPreviewsServers(t *testing.T) {
	e := newDeviceEnv(t)
	_, err := e.s.db.Execute(bg, "UPDATE accounts SET recv_host = 'imap.other.example', send_host = 'smtp.other.example'")
	require.NoError(t, err)
	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	st.SecurityWarnings, st.ProxyMode, st.ProxyURL = false, ProxyCustom, "socks5://proxy.example:1080"
	_, err = e.s.SetSettings(bg, st)
	require.NoError(t, err)
	st, err = e.phone.s.GetSettings(bg)
	require.NoError(t, err)
	st.RemoteImages = "ask"
	_, err = e.phone.s.SetSettings(bg, st)
	require.NoError(t, err)
	p, err := e.phone.s.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPhone")
	require.NoError(t, err)
	assert.Equal(t, []string{"imap.other.example", "smtp.other.example"}, []string{p.Accounts[0].Host, p.Accounts[0].SendHost})
	assert.Equal(t, "proxy.example:1080", p.ProxyHost)
	assert.Equal(t, []string{"SecurityWarnings", "RemoteImages"}, p.Lowered)

	// A phone in use keeps its settings: nothing to show, nothing applied.
	_, err = e.phone.s.AddLocalArchive(bg, "Old mail")
	require.NoError(t, err)
	p, err = e.phone.s.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPhone")
	require.NoError(t, err)
	assert.Empty(t, p.ProxyHost)
	assert.Empty(t, p.Lowered)
	_, err = e.phone.s.ApplyDeviceTransfer(bg, p.ID, nil)
	require.NoError(t, err)
	st, err = e.phone.s.GetSettings(bg)
	require.NoError(t, err)
	assert.Equal(t, []any{"ask", ProxySystem, true}, []any{st.RemoteImages, st.ProxyMode, st.SecurityWarnings})
}

// A new relay, or a new key of the same, replaces the phone's.
func TestDeviceTransferReplacesTheRelay(t *testing.T) {
	e := newDeviceEnv(t)
	_, err := e.phone.s.AddLocalArchive(bg, "Old mail")
	require.NoError(t, err)
	require.NoError(t, e.phone.s.SetPushRelay(bg, PushRelay{URL: "https://old.example", Key: "old-key-0123456789"}))
	for _, r := range []PushRelay{{URL: "https://push.example", Key: "relay-key-0123456789"}, {URL: "https://push.example", Key: "rotated-key-0123456789"}} {
		before, err := e.phone.s.PushRelay(bg)
		require.NoError(t, err)
		require.NoError(t, e.s.SetPushRelay(bg, r))
		p, _ := e.setUp(t)
		assert.Equal(t, []string{"push.example", urlHost(before.URL)}, []string{p.PushHost, p.PushReplaces})
		got, err := e.phone.s.PushRelay(bg)
		require.NoError(t, err)
		assert.Equal(t, r, got)
	}
	p, _ := e.setUp(t)
	assert.Empty(t, p.PushHost, "it has this one already")
	require.NoError(t, e.s.SetPushRelay(bg, PushRelay{}))
	e.setUp(t)
	got, err := e.phone.s.PushRelay(bg)
	require.NoError(t, err)
	assert.Equal(t, "https://push.example", got.URL, "a computer without a relay takes none away")
}

// The payload of a hostile or newer sender is refused before anything is
// saved, and a failure on this device leaves the settings as they were.
func TestDeviceTransferAllOrNothing(t *testing.T) {
	e := newDeviceEnv(t)
	good := func() devicePayload {
		return devicePayload{Settings: map[string]json.RawMessage{"ProxyMode": json.RawMessage(`"custom"`), "ProxyURL": json.RawMessage(`"http://proxy.example:8080"`), "RemoteImages": json.RawMessage(`"ask"`)},
			ProxyPassword: "proxy-password", TrustedSenders: []string{"shop@example.net"}, AppleRelay: MailboxOff,
			SimpleLogin: &deviceSimpleLogin{BaseURL: "https://sl.example", Key: "sl-key-0123456789"}, Push: &PushRelay{URL: "https://push.example", Key: "relay-key-0123456789"}}
	}
	for name, bad := range map[string]func(p *devicePayload){
		"simplelogin": func(p *devicePayload) { p.SimpleLogin.BaseURL = "http://x.example" },
		"its mailbox": func(p *devicePayload) { p.SimpleLogin.Mailbox = "x" },
		"relay":       func(p *devicePayload) { p.Push.URL = "http://x.example" },
		"proxy":       func(p *devicePayload) { p.Settings["ProxyURL"] = json.RawMessage(`"ftp://x.example:1"`) },
		"setting":     func(p *devicePayload) { p.Settings["RemoteImages"] = json.RawMessage(`"x"`) },
		"type":        func(p *devicePayload) { p.Settings["RemoteImages"] = json.RawMessage(`1`) },
		"apple":       func(p *devicePayload) { p.AppleRelay = "x" },
	} {
		p := good()
		bad(&p)
		_, err := e.phone.s.fitDevicePayload(bg, &p)
		assert.ErrorIs(t, err, ErrDeviceTransferVersion, name)
	}

	s := e.phone.s
	shared := func() []any {
		st, err := s.GetSettings(bg)
		require.NoError(t, err)
		sl, err := s.simpleLoginRow(bg)
		require.NoError(t, err)
		relay, err := s.PushRelay(bg)
		require.NoError(t, err)
		return []any{st, sl, relay, e.phone.rows(t, "SELECT key, value FROM settings WHERE key NOT IN ('app') ORDER BY key"),
			secretOf(t, s.proxyKeyringUser()), secretOf(t, s.simpleLoginKeyUser()), secretOf(t, s.pushRelayUser()), s.Proxy(&url.URL{Scheme: "https", Host: "mail.example"})}
	}
	apply := func() error {
		p := good()
		_, err := s.fitDevicePayload(bg, &p)
		require.NoError(t, err)
		s.devices.received = &receivedTransfer{id: "x", payload: p, stop: func() bool { return true }}
		_, err = s.ApplyDeviceTransfer(bg, "x", nil)
		return err
	}
	set := keyringSet
	t.Cleanup(func() { keyringSet = set })
	for _, before := range []PushRelay{{}, {URL: "https://old.example", Key: "old-key-0123456789"}} {
		require.NoError(t, s.SetPushRelay(bg, before))
		was := shared()
		keyringSet = func(service, user, v string) error { // the last of the three secrets
			if v == "relay-key-0123456789" {
				return errors.New("the keychain is locked")
			}
			return set(service, user, v)
		}
		assert.ErrorIs(t, apply(), ErrKeychainUnavailable)
		keyringSet = set
		assert.Equal(t, was, shared())
	}
	require.NoError(t, apply())
	st, err := s.GetSettings(bg)
	require.NoError(t, err)
	assert.Equal(t, []any{"ask", "http://proxy.example:8080", "proxy-password"}, []any{st.RemoteImages, st.ProxyURL, secretOf(t, s.proxyKeyringUser())})
}

// A sender that does not change "auto" itself cannot turn it on either, and
// the settings compared with the new ones stay as they are.
func TestDeviceTransferNeverTurnsOnAutoTranslation(t *testing.T) {
	s := settingsService(t, t.TempDir(), "")
	st, err := s.GetSettings(t.Context())
	require.NoError(t, err)
	st.NoTranslate = []string{"fr", "it"}
	_, err = s.SetSettings(t.Context(), st)
	require.NoError(t, err)
	cur, next, err := s.deviceSettings(t.Context(), devicePayload{Settings: map[string]json.RawMessage{
		"TranslateMode": json.RawMessage(`"auto"`), "NoTranslate": json.RawMessage(`["es","pt"]`)}})
	require.NoError(t, err)
	assert.Equal(t, TranslateOffer, next.TranslateMode)
	assert.Equal(t, [][]string{{"fr", "it"}, {"es", "pt"}}, [][]string{cur.NoTranslate, next.NoTranslate})
}
