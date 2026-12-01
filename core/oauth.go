package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/auth"
)

// grantTTL is how long a finished flow's Grant waits in memory for the call
// that adds or reauthorizes the account.
var grantTTL = 10 * time.Minute

// oauthConfig returns the provider's OAuth settings; tests point it at testoauth.
var oauthConfig = func(providerID string) (auth.OAuthConfig, error) {
	if providerID == ProviderGoogleCardDAV {
		return auth.GoogleCardDAVOAuth(), nil
	}
	p, ok := auth.ByID(providerID)
	if !ok || p.OAuth == nil {
		return auth.OAuthConfig{}, fmt.Errorf("provider %q does not sign in with OAuth", providerID)
	}
	return *p.OAuth, nil
}

// oauthHTTP is the client of an OAuth token or device-code request: through
// the user's proxy, as mail is (conn.HTTPTransport), so a provider reachable
// only through the system or custom proxy still signs in and refreshes
// (#909). http.DefaultClient would follow *_PROXY only. A transport per
// request keeps no idle connection: token requests are rare.
func oauthHTTP() *http.Client {
	t := conn.HTTPTransport()
	t.DisableKeepAlives = true
	return &http.Client{Transport: t}
}

// OAuthClient is the user's own OAuth client for a mail provider without one of
// Godwit's (Gmail: a Workspace admin's Internal client). The zero value is the provider's.
type OAuthClient struct {
	ID, Secret  string
	Account     int64 // reauthorizing: the client that account was added with, if any
	AddressBook int64 // reauthorizing: the client that address book was added with, if any
}

// BeginOAuth starts an authorization flow for the provider, with client when it
// is not zero, and returns its ID and the URL to open in the browser. The flow
// ends after auth.FlowTimeout.
func (s *Service) BeginOAuth(ctx context.Context, providerID, loginHint string, client OAuthClient) (flowID, authURL string, err error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return "", "", err
	}
	defer end() // Close waits for this, then closes the flow added below
	cfg, err := oauthConfig(providerID)
	if err == nil {
		if client, err = s.resolveClient(ctx, client); err == nil && client.ID != "" {
			cfg.ClientID, cfg.ClientSecret = client.ID, client.Secret
		}
	} else {
		cfg, err = s.modelOAuthConfig(ctx, providerID, loginHint)
	}
	if err != nil {
		return "", "", err
	}
	var f flow
	if cfg.DeviceURL != "" {
		f, err = auth.StartDevice(ctx, cfg, oauthHTTP())
	} else {
		f, err = auth.StartFlow(cfg, loginHint, oauthHTTP())
	}
	if err != nil {
		return "", "", err
	}
	flowID = rand.Text()
	s.oauthMu.Lock()
	if s.flows == nil {
		s.flows = map[string]oauthFlow{}
	}
	s.flows[flowID] = oauthFlow{f, providerID, client}
	s.oauthMu.Unlock()
	// The flow closes itself at auth.FlowTimeout; forget it then too, so a result
	// nobody awaits does not stay in memory. A pending AwaitOAuth gets ErrFlowExpired.
	time.AfterFunc(auth.FlowTimeout, func() {
		s.oauthMu.Lock()
		if s.flows[flowID].flow == f {
			delete(s.flows, flowID)
		}
		s.oauthMu.Unlock()
	})
	return flowID, f.AuthURL(), nil
}

// AwaitOAuth waits for the browser to come back and returns the signed-in email.
// The flow is over either way; on success its Grant stays in memory for grantTTL.
// Cancelling ctx cancels the flow.
func (s *Service) AwaitOAuth(ctx context.Context, flowID string) (email string, err error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return "", err
	}
	defer end()
	s.oauthMu.Lock()
	of := s.flows[flowID]
	s.oauthMu.Unlock()
	f := of.flow
	if f == nil {
		return "", ErrUnknownFlow
	}
	g, err := f.Wait(ctx)
	if afterOAuthWait != nil {
		afterOAuthWait(flowID)
	}
	// Commit only while the flow is still ours: CancelOAuth, the expiry or another
	// AwaitOAuth may have taken it while Wait returned.
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	if s.flows[flowID].flow != f {
		if err == nil {
			err = ErrUnknownFlow
		}
		return "", err
	}
	delete(s.flows, flowID)
	if err != nil {
		return "", err
	}
	if s.grants == nil {
		s.grants = map[string]oauthGrant{}
	}
	s.grants[flowID] = oauthGrant{g, of.provider, of.client}
	time.AfterFunc(grantTTL, func() {
		s.oauthMu.Lock()
		delete(s.grants, flowID)
		s.oauthMu.Unlock()
	})
	return g.Email, nil
}

// CancelOAuth ends the flow (a pending AwaitOAuth returns an error) and drops
// its grant. Unknown IDs are ignored.
func (s *Service) CancelOAuth(flowID string) {
	s.oauthMu.Lock()
	f := s.flows[flowID].flow
	delete(s.flows, flowID)
	delete(s.grants, flowID)
	s.oauthMu.Unlock()
	if f != nil {
		f.Close()
	}
}

type flow interface {
	AuthURL() string
	Wait(context.Context) (auth.Grant, error)
	Close()
}

// oauthFlow is a flow begun for a provider, with the user's own client or not.
type oauthFlow struct {
	flow
	provider string
	client   OAuthClient // Account resolved
}

// oauthGrant is a finished flow's grant and the provider and client it was signed in with.
type oauthGrant struct {
	auth.Grant
	provider string
	client   OAuthClient
}

// resolveClient replaces c.Account or c.AddressBook with the client that entry was added with.
func (s *Service) resolveClient(ctx context.Context, c OAuthClient) (OAuthClient, error) {
	if c.AddressBook != 0 {
		return s.resolveAddressBookClient(ctx, c.AddressBook)
	}
	if c.Account == 0 {
		return c, nil
	}
	acc, err := s.account(ctx, c.Account)
	if err != nil || acc.OAuthClientID == "" {
		return OAuthClient{}, err
	}
	secret, err := keychainGet(s.oauthClientUser(acc.ID))
	if err != nil {
		return OAuthClient{}, fmt.Errorf("read the OAuth client secret from the keychain: %w", err)
	}
	return OAuthClient{ID: acc.OAuthClientID, Secret: secret}, nil
}

// takeGrant removes and returns a finished flow's grant.
func (s *Service) takeGrant(flowID string) (oauthGrant, bool) {
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	g, ok := s.grants[flowID]
	delete(s.grants, flowID)
	return g, ok
}

// closeOAuth ends every flow and drops every grant; Close calls it after the
// calls in flight have ended.
func (s *Service) closeOAuth() {
	s.oauthMu.Lock()
	fs := slices.Collect(maps.Values(s.flows))
	s.flows, s.grants = nil, nil
	s.oauthMu.Unlock()
	for _, f := range fs {
		f.Close()
	}
}

// ErrUnknownFlow: no such flow ID, or it was already awaited, cancelled or expired.
var ErrUnknownFlow = errors.New("no such sign-in flow")

// afterOAuthWait is a test hook between a flow's Wait returning and AwaitOAuth committing its result.
var afterOAuthWait func(flowID string)

// SetOAuthConfigForTest replaces oauthConfig until t ends. Tests only.
func SetOAuthConfigForTest(t interface{ Cleanup(func()) }, fn func(string) (auth.OAuthConfig, error)) {
	prev := oauthConfig
	oauthConfig = fn
	t.Cleanup(func() { oauthConfig = prev })
}
