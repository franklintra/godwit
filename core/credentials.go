package core

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/zalando/go-keyring"
)

// ErrKeychainUnavailable means the system keychain cannot be used (locked, no
// secret service, access denied). Credentials never fall back to a file; see
// Keyring for the file a user can choose instead.
var ErrKeychainUnavailable = errors.New("system keychain is unavailable")

// Replaced in tests.
var (
	keyringGet    = keyring.Get
	keyringSet    = keyring.Set
	keyringDelete = keyring.Delete
)

var customKeyring atomic.Pointer[Keyring]

// Keyring stores credentials (passwords, refresh tokens, model keys, extension
// secrets), each under a service name and a user key. The default is the
// system keychain through go-keyring; a shell on a platform go-keyring cannot
// reach (iOS, whose keychain is only available in-process) gives its own in
// Options.Keyring. Get returns ErrSecretNotFound for a missing entry; any other
// error makes the keychain unavailable (ErrKeychainUnavailable). Credentials
// never fall back to a file on their own: a file is used only when the shell
// passes one here because the user asked for it (cmd/godwit's encrypted file
// keyring for headless servers, under GODWIT_KEYRING_FILE).
type Keyring interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
	Delete(service, user string) error
}

// ErrSecretNotFound is what a Keyring's Get returns for a missing entry.
var ErrSecretNotFound = keyring.ErrNotFound

// setKeyring 固定首个自定义钥匙串，避免改变已有 Service 的凭据来源。
func setKeyring(k Keyring) {
	customKeyring.CompareAndSwap(nil, &k)
}

// keychainErr passes nil and keyring.ErrNotFound through and wraps anything
// else in ErrKeychainUnavailable.
func keychainErr(err error) error {
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrKeychainUnavailable, err)
}

// keychainValues holds every value read from or written to the keychain
// (passwords, refresh tokens, model keys, extension secrets) and every access
// token, for Redact. ponytail: process-wide, so one Service also redacts
// another's credentials; per-Service if several ever share a process for real.
var keychainValues secretSet

func keychainGet(user string) (string, error) {
	get := keyringGet
	if k := customKeyring.Load(); k != nil {
		get = (*k).Get
	}
	v, err := get(keyringService, user)
	if err == nil {
		keychainValues.Add(v)
	}
	return v, keychainErr(err)
}

func keychainSet(user, secret string) error {
	keychainValues.Add(secret)
	set := keyringSet
	if k := customKeyring.Load(); k != nil {
		set = (*k).Set
	}
	return keychainErr(set(keyringService, user, secret))
}

// Redact replaces every credential and extension secret this Service knows of
// in text. Not for RPC. Values under 8 characters are skipped (ai.Redact):
// replacing them would mangle ordinary text, and the ones that matter (keys,
// tokens) are longer; a short password is a known gap, not leaked by core's
// own errors, which never carry credentials.
func (s *Service) Redact(text string) string {
	return ai.Redact(text, append(s.secrets.Values(), keychainValues.Values()...))
}

func keychainDelete(user string) error {
	del := keyringDelete
	if k := customKeyring.Load(); k != nil {
		del = (*k).Delete
	}
	return keychainErr(del(keyringService, user))
}

// KeychainStatus writes, reads back and deletes a fresh probe entry; any failure is
// ErrKeychainUnavailable. Onboarding calls it before showing the account form.
func (s *Service) KeychainStatus(ctx context.Context) error {
	b := make([]byte, 8)
	rand.Read(b)
	user := s.installID + "/probe/" + hex.EncodeToString(b) // concurrent probes must not delete each other's
	err := keychainSet(user, "probe")
	if err == nil {
		var v string
		v, err = keychainGet(user)
		if err == nil && v != "probe" {
			err = errors.New("probe read back wrong")
		}
		if derr := keychainDelete(user); err == nil {
			err = derr
		}
	}
	if err != nil && !errors.Is(err, ErrKeychainUnavailable) { // ErrNotFound right after a write: broken too
		err = fmt.Errorf("%w: %w", ErrKeychainUnavailable, err)
	}
	return err
}

// credentials returns the account's password, or for an OAuth account an access
// token, and records the outcome in its status: a missing keychain entry is
// reauth_required (the worker parks), an unusable keychain is error (the worker
// keeps retrying), and a successful read clears error. rejected is an access
// token the server refused, or "": a token other than it is returned. ver is the
// credential version they belong to; a refusal is recorded only through
// ifCurrent(ver), so a stale one cannot undo UpdatePassword, Reauthorize or a
// newer token refresh.
func (s *Service) credentials(ctx context.Context, acc Account, rejected string) (password, accessToken string, ver uint64, err error) {
	if acc.AuthType == "oauth" {
		tok, ver, err := s.accessToken(ctx, acc, rejected)
		return "", tok, ver, err
	}
	s.credMu.Lock()
	ver = s.credVer[acc.ID]
	s.credMu.Unlock()
	pw, err := s.secret(ctx, acc, ver)
	return pw, "", ver, err
}

// slotCredentials are acc's credentials for its receiving slot or, with send,
// its sending one, as the slot signs in (Server.Auth): an OAuth access token
// (rejected as in credentials), an API token sent as Bearer, or a password.
// A sending slot without a username or password of its own uses the receiving one's.
func (s *Service) slotCredentials(ctx context.Context, acc Account, send bool, rejected string) (backend.Credentials, uint64, error) {
	cr := backend.Credentials{Username: acc.Username}
	pw, tok, ver, err := s.credentials(ctx, acc, rejected)
	if err != nil {
		return cr, ver, err
	}
	switch {
	case acc.AuthType == AuthOAuth:
		cr.Token = tok
	case send && !sendsViaReceiving(acc.Sending.Protocol):
		own, err := s.sendSecret(ctx, acc)
		if err != nil {
			return cr, ver, err
		}
		cr.Username, cr.Password = cmp.Or(acc.SendUsername, acc.Username), cmp.Or(own, pw)
		if own == "" && acc.Receiving.Auth == AuthAPIToken {
			return cr, ver, fmt.Errorf("no sending password in the keychain, and an API token does not sign in to SMTP: %w", backend.ErrAuthFailed)
		}
	case acc.Receiving.Auth == AuthAPIToken:
		cr.Token = pw
	default:
		cr.Password = pw
	}
	return cr, ver, nil
}

// sendSecret is the sending slot's own password, "" when it has none.
func (s *Service) sendSecret(ctx context.Context, acc Account) (string, error) {
	v, err := keychainGet(s.sendUser(acc.ID))
	switch {
	case errors.Is(err, keyring.ErrNotFound):
		return "", nil
	case err != nil:
		return "", errors.Join(err, s.setStatus(ctx, acc.ID, "error", "keychain_unavailable"))
	}
	return v, nil
}

// ifCurrent runs write, a record of a refusal of version ver's credentials,
// unless the account has newer credentials by now.
func (s *Service) ifCurrent(id int64, ver uint64, write func() error) error {
	s.credMu.Lock()
	defer s.credMu.Unlock()
	if s.credVer[id] != ver {
		return nil // the new credentials get their own try
	}
	return write()
}

// newCredentials makes refusals of the account's older credentials stale and
// caches g's access token, if any, as the current one. The caller holds tokMu
// and credMu (always taken in that order).
func (s *Service) newCredentials(id int64, g *auth.Grant) uint64 {
	if s.credVer == nil {
		s.credVer = map[int64]uint64{}
	}
	s.credVer[id]++
	if g != nil {
		if s.tokens == nil {
			s.tokens = map[int64]oauthToken{}
		}
		s.tokens[id] = oauthToken{g.AccessToken, g.Expiry, s.credVer[id]}
		keychainValues.Add(g.AccessToken)
	}
	return s.credVer[id]
}

// cacheToken caches g's access token as the account's current credentials.
func (s *Service) cacheToken(id int64, g auth.Grant) uint64 {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	s.credMu.Lock()
	defer s.credMu.Unlock()
	return s.newCredentials(id, &g)
}

// credentialsUpdated is newCredentials for credentials the user just gave
// (a password in the keychain, or g): it also clears the account's credential
// problems and wakes its worker.
func (s *Service) credentialsUpdated(ctx context.Context, id int64, g *auth.Grant) error {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	s.credMu.Lock()
	defer s.credMu.Unlock()
	s.newCredentials(id, g)
	_, err := s.execAccount(context.WithoutCancel(ctx), id,
		"UPDATE accounts SET status = 'ok', status_detail = '', smtp_reauth = 0 WHERE id = ?", id)
	s.redialWorker(id)
	return err
}

// secret reads the account's keychain entry: a password or a refresh token.
func (s *Service) secret(ctx context.Context, acc Account, ver uint64) (string, error) {
	v, err := keychainGet(s.keyringUser(acc.ID))
	switch {
	case errors.Is(err, keyring.ErrNotFound):
		err = fmt.Errorf("credentials not found in keychain: %w", err)
		return "", errors.Join(err, s.ifCurrent(acc.ID, ver, func() error {
			return s.setStatus(ctx, acc.ID, "reauth_required", "credentials_missing")
		}))
	case err != nil:
		return "", errors.Join(err, s.setStatus(ctx, acc.ID, "error", "keychain_unavailable"))
	}
	if _, err := s.execAccount(ctx, acc.ID, "UPDATE accounts SET status = 'ok', status_detail = '' WHERE id = ? AND status = 'error'", acc.ID); err != nil {
		return "", err
	}
	return v, nil
}

// refreshLock returns the account's refresh semaphore: send to take it.
func (s *Service) refreshLock(id int64) chan struct{} {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	if s.refreshing == nil {
		s.refreshing = map[int64]chan struct{}{}
	}
	if s.refreshing[id] == nil {
		s.refreshing[id] = make(chan struct{}, 1)
	}
	return s.refreshing[id]
}

// refreshTimeout bounds one OAuth refresh, so a token endpoint that never answers
// cannot hold the account's refresh lock. Tests lower it.
var refreshTimeout = 30 * time.Second

// tokenMargin: a cached access token closer than this to its expiry is refreshed.
const tokenMargin = 2 * time.Minute

func (t oauthToken) fresh() bool {
	return t.access != "" && time.Until(t.expiry) > tokenMargin
}

// accessToken returns a cached access token other than rejected, or refreshes
// it, one refresh per account at a time: callers that waited, or that were
// refused a token someone already replaced, use the cached one. A
// rotated refresh token is saved before the new access token is used; if that
// fails the old one stays in the keychain. A revoked grant is reauth_required
// (token_revoked), and so is a user's own client the provider refuses
// (client_rejected); other failures change no status, so the worker backs off.
// Every new token is a new credential version, returned with it.
func (s *Service) accessToken(ctx context.Context, acc Account, rejected string) (string, uint64, error) {
	s.tokMu.Lock()
	seen := s.tokens[acc.ID]
	s.tokMu.Unlock()
	sem := s.refreshLock(acc.ID)
	if seen.fresh() && seen.access != rejected {
		return seen.access, seen.ver, nil
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return "", 0, ctx.Err()
	}
	s.tokMu.Lock()
	cur := s.tokens[acc.ID]
	if cur.fresh() && cur.access != rejected {
		s.tokMu.Unlock()
		return cur.access, cur.ver, nil // refreshed by someone else
	}
	delete(s.tokens, acc.ID)
	s.tokMu.Unlock()
	s.credMu.Lock()
	ver := s.credVer[acc.ID] // for the statuses below; refreshes are serialised by sem
	s.credMu.Unlock()

	rt, cfg, err := s.refreshCredentials(ctx, acc, ver)
	if err != nil {
		return "", 0, err
	}
	// Not the caller's: a refresh cut off after the server rotated the token would lose the new one.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	var g auth.Grant
	if acc.Receiving.Protocol == auth.Graph {
		g, err = graphReadGrant(rctx, cfg, rt)
	} else {
		g, err = auth.Refresh(rctx, cfg, oauthHTTP(), rt)
	}
	cancel()
	if errors.Is(err, auth.ErrInvalidGrant) {
		return "", 0, errors.Join(err, s.ifCurrent(acc.ID, ver, func() error {
			return s.setStatus(ctx, acc.ID, "reauth_required", "token_revoked")
		}))
	}
	if errors.Is(err, backend.ErrAuthFailed) {
		return "", 0, errors.Join(err, s.ifCurrent(acc.ID, ver, func() error {
			return s.setStatus(ctx, acc.ID, "reauth_required", "auth_rejected")
		}))
	}
	if errors.Is(err, auth.ErrInvalidClient) && acc.OAuthClientID != "" { // the user's own client: its secret was rotated or the client deleted
		return "", 0, errors.Join(err, s.ifCurrent(acc.ID, ver, func() error {
			return s.setStatus(ctx, acc.ID, "reauth_required", "client_rejected")
		}))
	}
	if err != nil {
		return "", 0, err
	}
	if err := s.saveRotated(ctx, acc.ID, g); err != nil {
		return "", 0, err
	}
	return g.AccessToken, s.cacheToken(acc.ID, g), nil
}

// refreshCredentials returns the account's refresh token and the OAuth
// settings to refresh it with: its provider's, with its own client if any.
func (s *Service) refreshCredentials(ctx context.Context, acc Account, ver uint64) (string, auth.OAuthConfig, error) {
	rt, err := s.secret(ctx, acc, ver)
	if err != nil {
		return "", auth.OAuthConfig{}, err
	}
	cfg, err := oauthConfig(acc.Provider)
	if err != nil {
		return "", auth.OAuthConfig{}, err
	}
	if acc.OAuthClientID != "" {
		c, err := s.resolveClient(ctx, OAuthClient{Account: acc.ID})
		switch {
		case errors.Is(err, keyring.ErrNotFound):
			return "", auth.OAuthConfig{}, errors.Join(err, s.ifCurrent(acc.ID, ver, func() error {
				return s.setStatus(ctx, acc.ID, "reauth_required", "credentials_missing")
			}))
		case err != nil:
			return "", auth.OAuthConfig{}, errors.Join(err, s.setStatus(ctx, acc.ID, "error", "keychain_unavailable"))
		}
		if c.ID != "" { // acc may predate a Reauthorize back to Godwit's client
			cfg.ClientID, cfg.ClientSecret = c.ID, c.Secret
		}
	}
	return rt, cfg, nil
}

// saveRotated saves g's refresh token, if the server rotated it, before its
// access token is used; if that fails the old one stays in the keychain.
func (s *Service) saveRotated(ctx context.Context, id int64, g auth.Grant) error {
	if g.RefreshToken == "" {
		return nil
	}
	if err := keychainSet(s.keyringUser(id), g.RefreshToken); err != nil {
		err = fmt.Errorf("save rotated refresh token: %w", err)
		return errors.Join(err, s.setStatus(ctx, id, "error", "keychain_unavailable"))
	}
	return nil
}

// graphToken returns a Microsoft Graph access token that sends as the account
// (its provider's GraphSend, and GraphRead for a Graph receiving account), refreshed on every call: a send round asks once.
// Without that consent it is backend.ErrAuthFailed and pauses the outbox
// (smtp_reauth) like a refused SMTP login; the account's status is left alone,
// IMAP still works.
// ver is the account's credential version.
func (s *Service) graphToken(ctx context.Context, acc Account) (string, uint64, error) {
	sem := s.refreshLock(acc.ID) // a rotated refresh token must not race accessToken's
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return "", 0, ctx.Err()
	}
	s.credMu.Lock()
	ver := s.credVer[acc.ID]
	s.credMu.Unlock()
	rt, cfg, err := s.refreshCredentials(ctx, acc, ver)
	if err != nil {
		return "", 0, err
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	grant := graphGrant
	if acc.Receiving.Protocol == auth.Graph { // consented at sign-in; graph.NewReadWrite makes drafts with it
		grant = graphAccountGrant
	}
	g, err := grant(rctx, cfg, rt)
	cancel()
	if errors.Is(err, backend.ErrAuthFailed) {
		return "", 0, errors.Join(err, s.ifCurrent(acc.ID, ver, func() error {
			_, err := s.execAccount(ctx, acc.ID, "UPDATE accounts SET smtp_reauth = 1 WHERE id = ? AND smtp_reauth = 0", acc.ID)
			return err
		}))
	}
	if err != nil {
		return "", 0, err
	}
	if err := s.saveRotated(ctx, acc.ID, g); err != nil {
		return "", 0, err
	}
	keychainValues.Add(g.AccessToken)
	return g.AccessToken, ver, nil
}

// grantsScope reports whether a token response's scope names want, in full
// or, as Microsoft answers, by its name relative to the resource (Mail.Send).
func grantsScope(scope, want string) bool {
	short := want[strings.LastIndex(want, "/")+1:]
	return slices.ContainsFunc(strings.Fields(scope), func(f string) bool { return strings.EqualFold(f, want) || strings.EqualFold(f, short) })
}

var errNoGraph = errors.New("the provider does not send through Microsoft Graph")

// graphGrant trades rt for an access token to cfg.GraphSend. A refusal, or a
// grant without that scope (the user never consented to it), is backend.ErrAuthFailed.
func graphGrant(ctx context.Context, cfg auth.OAuthConfig, rt string) (auth.Grant, error) {
	if cfg.GraphSend == "" {
		return auth.Grant{}, errNoGraph
	}
	cfg.TokenParams = map[string]string{"scope": cfg.GraphSend + " offline_access"}
	if cfg.ClientSecret != "" {
		cfg.TokenParams["client_secret"] = cfg.ClientSecret
	}
	g, err := auth.RefreshForm(ctx, cfg, oauthHTTP(), rt)
	if errors.Is(err, auth.ErrInvalidGrant) || err == nil && g.Scope != "" && !grantsScope(g.Scope, cfg.GraphSend) {
		return auth.Grant{}, fmt.Errorf("graph token: %w", backend.ErrAuthFailed)
	}
	return g, err
}

var errNoGraphRead = errors.New("the provider does not receive through Microsoft Graph")

// graphReadGrant trades rt for an access token to cfg.GraphRead (and
// cfg.GraphSend when set). A grant without cfg.GraphRead is
// backend.ErrAuthFailed; auth.ErrInvalidGrant stays as is for accessToken.
func graphReadGrant(ctx context.Context, cfg auth.OAuthConfig, rt string) (auth.Grant, error) {
	if cfg.GraphRead == "" {
		return auth.Grant{}, errNoGraphRead
	}
	scope := cfg.GraphRead
	if cfg.GraphSend != "" {
		scope += " " + cfg.GraphSend
	}
	cfg.TokenParams = map[string]string{"scope": scope + " offline_access"}
	if cfg.ClientSecret != "" {
		cfg.TokenParams["client_secret"] = cfg.ClientSecret
	}
	g, err := auth.RefreshForm(ctx, cfg, oauthHTTP(), rt)
	if err == nil && g.Scope != "" && !grantsScope(g.Scope, cfg.GraphRead) {
		return auth.Grant{}, fmt.Errorf("graph token: %w", backend.ErrAuthFailed)
	}
	return g, err
}

// graphAccountGrant checks a Graph receiving account's token exchange during
// onboarding/recheck: both GraphRead and GraphSend (when set) must be granted.
func graphAccountGrant(ctx context.Context, cfg auth.OAuthConfig, rt string) (auth.Grant, error) {
	g, err := graphReadGrant(ctx, cfg, rt)
	if errors.Is(err, auth.ErrInvalidGrant) ||
		err == nil && g.Scope != "" && cfg.GraphSend != "" && !grantsScope(g.Scope, cfg.GraphSend) {
		return auth.Grant{}, fmt.Errorf("graph token: %w", backend.ErrAuthFailed)
	}
	return g, err
}

// ErrWrongAccount: the OAuth sign-in was for another address than the account's.
var ErrWrongAccount = errors.New("signed in with a different account")

// ErrProviderMismatch: AccountInput.Provider names another provider than the
// one the OAuth flow signed in with.
var ErrProviderMismatch = errors.New("signed in with a different provider")

// oauthToken is an access token held in memory only.
type oauthToken struct {
	access string
	expiry time.Time
	ver    uint64 // its credential version
}

var serializeKeyring sync.Once

// SerializeKeyringForTest makes keychain calls one at a time. Tests only:
// go-keyring's mock (keyring.MockInit) is not safe for concurrent use, and
// sync workers read credentials while a test writes them. Call it before any
// Service starts; later calls do nothing.
func SerializeKeyringForTest() {
	serializeKeyring.Do(func() {
		var mu sync.Mutex
		get, set, del := keyringGet, keyringSet, keyringDelete
		keyringGet = func(svc, user string) (string, error) { mu.Lock(); defer mu.Unlock(); return get(svc, user) }
		keyringSet = func(svc, user, v string) error { mu.Lock(); defer mu.Unlock(); return set(svc, user, v) }
		keyringDelete = func(svc, user string) error { mu.Lock(); defer mu.Unlock(); return del(svc, user) }
	})
}
