package app

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

// graphSwitchSvc records SwitchToGraph and Reauthorize; each switch fails
// with the next of errs, then succeeds.
type graphSwitchSvc struct {
	Service
	mu       sync.Mutex
	errs     []error
	switches int
	reauths  int
}

func (s *graphSwitchSvc) SwitchToGraph(_ context.Context, id int64) (core.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.switches++
	var err error
	if len(s.errs) > 0 {
		err, s.errs = s.errs[0], s.errs[1:]
	}
	return core.Account{ID: id}, err
}

func (s *graphSwitchSvc) Reauthorize(context.Context, int64, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reauths++
	return nil
}

func (s *graphSwitchSvc) calls() (switches, reauths int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.switches, s.reauths
}

func offersGraph(h syncHealth) bool {
	return slices.ContainsFunc(h.actions, func(b syncButton) bool { return b.label == i18n.T("settings.account.graph.switch") })
}

// An Outlook account on IMAP whose server refuses its sign-in (#981) offers
// 改用 Microsoft Graph in its alert, by its servers and in the sync status. A
// sign-in that does not allow Graph signs in again in the browser, then
// switches.
func TestSettingsSwitchToGraph(t *testing.T) {
	h, acc := withAccount(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	svc := &graphSwitchSvc{Service: h.app.svc, errs: []error{core.ErrGraphConsent}}
	h.app.svc = svc
	live.Bump()
	fetch := h.app.fetch
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx)
		for i := range accs {
			accs[i].Provider, accs[i].AuthType, accs[i].Status, accs[i].StatusDetail = "outlook", "oauth", "reauth_required", "auth_rejected"
		}
		return st, accs, err
	}
	h.app.load()
	live.Bump()
	h.until("the IMAP server refuses the account", func() bool { a, _ := h.app.accountByID(acc.ID); return oauthRefused(a) })
	refused, _ := h.app.accountByID(acc.ID)
	if !offersGraph(h.app.syncHealth(refused)) {
		t.Fatalf("the sync status offers no switch: %+v", h.app.syncHealth(refused).actions)
	}
	p := h.openSettings(accountRoute(acc.ID))
	h.see(i18n.T("settings.account.graph.help")) // by the servers

	h.click(i18n.T("settings.account.graph.switch")) // the alert's
	h.until("the sign-in Graph asks for opens", func() bool { return len(fo.began()) == 1 })
	if got := fo.began()[0]; got != (core.OAuthClient{Account: acc.ID}) {
		t.Fatalf("client %+v, want the account's own sign-in", got)
	}
	if s, _ := svc.calls(); s != 1 || !p.toGraph[acc.ID] {
		t.Fatalf("%d switches, waiting %v: one, waiting for the sign-in", s, p.toGraph[acc.ID])
	}
	fo.finish("f1", acc.Email)
	h.until("it switches once signed in", func() bool {
		h.drain()
		s, r := svc.calls()
		return s == 2 && r == 1 && !p.toGraph[acc.ID]
	})

	refused.Provider = "gmail" // no Graph to move to
	if offersGraph(h.app.syncHealth(refused)) {
		t.Fatal("a Gmail account offers Microsoft Graph")
	}
}
