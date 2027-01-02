package app

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/syncserver"
	"github.com/stretchr/testify/require"
)

// accountFor starts an account server, and returns its address and a first key.
func accountFor(t *testing.T) (url, key string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st, err := syncserver.Open(ctx, t.TempDir(), 1<<30)
	require.NoError(t, err)
	srv := httptest.NewServer(syncserver.NewServer(ctx, st))
	t.Cleanup(func() { srv.CloseClientConnections(); cancel(); srv.Close(); st.Close() })
	code, _, err := st.Enrol(ctx, syncserver.Scopes, false)
	require.NoError(t, err)
	return srv.URL, syncserver.KeyPrefix + code
}

// The page joins, shows the devices, makes a key, removes one and leaves.
func TestSettingsSync(t *testing.T) {
	url, key := accountFor(t)
	h, _ := quietAccount(t)
	p := h.openSettings("sync")
	h.see(i18n.T("settings.sync.help"))
	h.see(i18n.T("settings.sync.join"))
	h.post(func() {
		p.sync.url, p.sync.key, p.sync.name = url, "gs1.nothing", "My Mac"
	})
	h.drain()
	h.clickEnabled(i18n.T("settings.sync.join"))
	h.see(i18n.T("error.sync_account_key"))
	h.post(func() { p.sync.key = key })
	h.drain()
	h.clickEnabled(i18n.T("settings.sync.join"))
	h.see(strings.TrimPrefix(url, "https://"))
	h.see("My Mac")
	h.see(i18n.T("settings.sync.this"))

	// A program joins with a key made here, and the page shows it by itself.
	h.post(func() {
		p.actSync(func(ctx context.Context) error {
			inv, err := h.app.svc.InviteSyncDevice(ctx, true)
			p.sync.invite = &inv
			return err
		}, nil)
	})
	var invite core.SyncInvite
	h.until("the key", func() bool {
		if inv := p.sync.invite; inv != nil {
			invite = *inv
		}
		return invite.Key != "" && h.tt.HasText(invite.Key)
	})
	hermes, err := core.New(t.Context(), core.Options{DataDir: t.TempDir(), Peer: true, Program: "Hermes", SystemLanguage: "en"})
	require.NoError(t, err)
	defer hermes.Close()
	_, err = hermes.JoinSyncAccount(t.Context(), invite.URL, invite.Key, "Hermes")
	require.NoError(t, err)
	h.clickEnabled(i18n.T("settings.account.sync_now")) // the test's Godwit does not follow the account by itself
	h.until("Hermes", func() bool { return len(p.sync.devices) == 2 })
	h.until("what it is", func() bool {
		return strings.Contains(strings.Join(h.tt.Texts(), "\n"), i18n.T("settings.sync.program"))
	})

	h.click(i18n.T("settings.sync.remove"))
	h.see(i18n.Tf("settings.sync.remove.help", "Hermes"))
	h.post(func() {
		p.sync.asks = false
		p.actSync(func(ctx context.Context) error { return h.app.svc.RemoveSyncDevice(ctx, p.sync.removes.ID) }, nil)
	})
	h.until("Hermes gone", func() bool { return len(p.sync.devices) == 1 })
	h.click(i18n.T("settings.sync.leave"))
	h.see(i18n.T("settings.sync.leave.help"))
	h.post(func() {
		p.sync.leaving = false
		p.actSync(h.app.svc.LeaveSyncAccount, nil)
	})
	h.see(i18n.T("settings.sync.join"))
}

// A program's drafts have a row in the sidebar with their count, a heading in
// Drafts, and change as the program writes.
func TestProgramDraftsGroup(t *testing.T) {
	h, ds := draftsHarness(t, "My own")
	hermes := core.WithProgramName(core.WithExternalSource(context.Background(), core.AuditMCP), "Hermes")
	write := func(subject string) core.Draft {
		d, err := h.env.Svc.NewDraft(hermes, ds[0].AccountID, "new", 0)
		require.NoError(t, err)
		d.To, d.Subject, d.HTML = []string{"carol@example.com"}, subject, "<p>body of "+subject+"</p>"
		d, err = h.env.Svc.SaveDraft(hermes, d)
		require.NoError(t, err)
		return d
	}
	d := write("For you")
	shown := func(what string, ok func() bool) { // the refresh waits on the interface's clock
		t.Helper()
		h.until(what, func() bool { h.advance(refreshEvery); return ok() })
	}
	heading := i18n.Tf("mail.draft.by_program", "Hermes")
	shown("the heading", func() bool { return h.tt.HasText(heading) })
	h.see(i18n.T("mail.draft.others"))
	h.see("For you")
	h.see(i18n.Tf("mail.draft.written_by", "Hermes"))
	shown("the count", func() bool { return len(h.app.mail.byProgram) == 1 && h.app.mail.byProgram[0].Count == 1 })

	h.navigate(Route{Page: PageMail, View: draftsBy("Hermes")})
	shown("only Hermes's", func() bool { return h.tt.HasText("For you") && !h.tt.HasText("My own") })
	h.click("For you")
	h.see("body of For you")
	d.HTML = "<p>a better text</p>"
	_, err := h.env.Svc.SaveDraft(hermes, d)
	require.NoError(t, err)
	shown("what it writes", func() bool { return h.tt.HasText("a better text") })
	write("And another")
	shown("two", func() bool { return h.app.mail.byProgram[0].Count == 2 && h.tt.HasText("And another") })
	require.NoError(t, h.env.Svc.DeleteDraft(hermes, d.ID))
	shown("one again", func() bool { return h.app.mail.byProgram[0].Count == 1 && !h.tt.HasText("For you") })
}

// A key opens all that the account holds, and joining shares what this device
// has: an unlocked computer in other hands is enough for neither.
func TestSettingsSyncAsksForOwner(t *testing.T) {
	url, key := accountFor(t)
	h, _ := quietAccount(t)
	p := h.openSettings("sync")
	h.see(i18n.T("settings.sync.join"))
	h.post(func() { p.sync.url, p.sync.key, p.sync.name = url, key, "My Mac" })
	h.drain()
	h.plat.stranger.Store(true)
	h.clickEnabled(i18n.T("settings.sync.join"))
	h.until("the system asked", func() bool { return h.callArg("Authenticate") != "" && !p.sync.busy })
	acct, err := h.app.svc.GetSyncAccount(t.Context())
	require.NoError(t, err)
	require.False(t, acct.On, "joined without the user")
	h.plat.stranger.Store(false)
	h.clickEnabled(i18n.T("settings.sync.join"))
	h.see("My Mac")

	for _, program := range []bool{false, true} {
		h.plat.stranger.Store(true)
		h.post(func() { p.makeSyncKey(program) })
		h.until("the system asked", func() bool { return !p.sync.busy })
		require.Nil(t, p.sync.invite, "a key without the user")
		h.plat.stranger.Store(false)
		h.post(func() { p.makeSyncKey(program) })
		h.until("the key", func() bool { return p.sync.invite != nil && h.tt.HasText(p.sync.invite.Key) })
	}
}
