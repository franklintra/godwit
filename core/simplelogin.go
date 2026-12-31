package core

// SimpleLogin (docs/adr/0053-simplelogin.md): an optional integration with
// the user's SimpleLogin account, simplelogin.io's or a self-hosted one. It
// caches the user's mailboxes and aliases, creates and switches aliases, and
// makes the contacts whose reverse aliases mail from an alias is sent to.
// Its only egress is to the instance's base URL, and only while it is on.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	netmail "net/mail"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/simplelogin"
	"github.com/godwit-email/godwit/core/store"
	"github.com/zalando/go-keyring"
)

// How often the cache is refreshed while the integration is on, how long
// after start the first refresh waits, and how long one request may take.
var (
	simpleLoginEvery   = time.Hour
	simpleLoginFirst   = 2 * time.Minute
	simpleLoginTimeout = 30 * time.Second
)

var (
	// ErrSimpleLoginOff is a SimpleLogin operation while the integration is
	// off, or turning it on without an API key.
	ErrSimpleLoginOff = errors.New("SimpleLogin is not set up")
	// ErrSimpleLoginAuth is SimpleLogin refusing the API key.
	ErrSimpleLoginAuth = errors.New("SimpleLogin refused the API key")
	// ErrSimpleLoginBaseURL is a base URL that is not https (http only for
	// this computer) or names more than a scheme and a host.
	ErrSimpleLoginBaseURL = errors.New("the SimpleLogin address must be an https URL with no path")
	// ErrSimpleLoginAliasNotFound is an alias that is not among the cached
	// ones.
	ErrSimpleLoginAliasNotFound = errors.New("SimpleLogin alias not found")
	// ErrSimpleLoginMailbox refuses mail from an alias through an account
	// whose address is not one of the alias's mailboxes: SimpleLogin would
	// drop it.
	ErrSimpleLoginMailbox = errors.New("the account's address is not a mailbox of the SimpleLogin alias")
	// ErrSimpleLoginRecipient refuses mail from an alias with a recipient
	// that has no reverse alias: sent as it is, it would reach the
	// recipient from the mailbox's own address.
	ErrSimpleLoginRecipient = errors.New("a recipient has no reverse alias for the SimpleLogin alias")
)

// SimpleLoginError is a refusal SimpleLogin explained, such as an alias
// quota reached or a reverse alias that needs a premium plan. Message is
// SimpleLogin's own, fit to show the user as it is.
type SimpleLoginError struct {
	Status  int
	Message string
}

func (e *SimpleLoginError) Error() string {
	return (&simplelogin.Error{Status: e.Status, Message: e.Message}).Error()
}

// SimpleLoginState is the integration's settings and how its cache stands.
type SimpleLoginState struct {
	Enabled bool
	// BaseURL is the instance: simplelogin.DefaultBaseURL or a self-hosted one.
	BaseURL string
	// KeySet: an API key is in the keychain. The key itself is never returned.
	KeySet bool
	// RefreshedAt is when the cache was last refreshed, zero for never.
	RefreshedAt time.Time
	// LastError is why the last refresh failed, "" when it did not.
	LastError string
	// Mailboxes are the cached mailboxes, the default first.
	Mailboxes []SimpleLoginMailbox
	// Mailbox is how the sidebar shows the mail SimpleLogin forwarded:
	// MailboxOff, MailboxAlso (the default) or MailboxOnly
	// (SetSimpleLoginMailbox).
	Mailbox string
}

// SimpleLoginMailbox is a mailbox of the user's SimpleLogin account.
type SimpleLoginMailbox struct {
	ID       int64
	Email    string
	Default  bool
	Verified bool
	// AccountID is the Godwit account whose address it is, 0 for none.
	AccountID int64
}

// SimpleLoginSetup is what SetSimpleLogin saves.
type SimpleLoginSetup struct {
	Enabled bool
	BaseURL string // "": simplelogin.DefaultBaseURL
	// APIKey is a new key ("" keeps the stored one). Write-only.
	APIKey string
	// ForgetKey deletes the stored key; the integration is then off.
	ForgetKey bool
}

// SimpleLoginAlias is a cached alias.
type SimpleLoginAlias struct {
	ID                        int64
	Email, Name, Note         string
	Enabled, Pinned           bool
	Mailboxes                 []SimpleLoginMailbox
	AccountIDs                []int64 // the accounts whose address is one of Mailboxes: those that can send from it
	CreatedAt                 time.Time
	Forwards, Replies, Blocks int
	// LastSentAt is when the alias last sent, through Godwit or (as
	// SimpleLogin last reported) a reply from anywhere; zero for never.
	LastSentAt time.Time
}

// hasMailbox reports whether addr is one of the alias's mailboxes.
func (a SimpleLoginAlias) hasMailbox(addr string) bool {
	k := mail.AddrKey(addr)
	return k != "" && slices.ContainsFunc(a.Mailboxes, func(m SimpleLoginMailbox) bool { return mail.AddrKey(m.Email) == k })
}

// SimpleLoginAliasInput is a new alias. Random makes a random one (Mode
// "word", "uuid" or "" for the account's setting); otherwise Prefix and the
// SignedSuffix of one of SimpleLoginAliasOptions' suffixes make a custom
// one. MailboxIDs are the mailboxes it forwards to (none: the default
// one); Hostname is the website it is for ("" none).
type SimpleLoginAliasInput struct {
	Random               bool
	Mode                 string
	Prefix, SignedSuffix string
	Name, Note, Hostname string
	MailboxIDs           []int64
}

// SimpleLoginAliasOptions is what a new alias can be.
type SimpleLoginAliasOptions struct {
	CanCreate        bool
	PrefixSuggestion string
	Suffixes         []SimpleLoginSuffix
}

// SimpleLoginSuffix is a suffix a custom alias can end with.
type SimpleLoginSuffix struct {
	Suffix, SignedSuffix string
	Custom, Premium      bool
}

// SimpleLoginContact is a correspondent of an alias: mail from the alias to
// Contact goes to ReverseAliasAddress.
type SimpleLoginContact struct {
	AliasID             int64
	Contact             string // the contact's address, lower case
	Name                string
	ReverseAlias        string // as a header address
	ReverseAliasAddress string
}

// SimpleLoginForward is what Godwit knows of a mail SimpleLogin forwarded.
type SimpleLoginForward struct {
	MessageID int64
	// Alias is the alias it was sent to (lower case); AliasID its id, 0 when
	// the alias is not among the cached ones.
	Alias   string
	AliasID int64
	// SenderName and SenderEmail are the real sender SimpleLogin names;
	// either may be "".
	SenderName, SenderEmail string
	// ReverseAlias is the address it came from: replies go there.
	ReverseAlias string
	// Trusted: the alias is one of the user's and the reverse alias is at a
	// domain their SimpleLogin forwards from. Untrusted, the sender is only
	// what the mail claims, and the interface shows its From as it is.
	Trusted bool
}

// simpleLoginState is the Service's part of the integration.
type simpleLoginState struct {
	mu     sync.Mutex   // the settings row read then written, a refresh, cache writes and a backfill: one at a time
	maskMu sync.Mutex   // a masked draft's alias is chosen, or made, one at a time (chooseMask)
	client *http.Client // tests' client; nil goes through the user's proxy
}

// simpleLoginRow is the integration's settings row (settings key
// 'simplelogin').
type simpleLoginRow struct {
	Enabled     bool
	BaseURL     string
	KeySet      bool
	RefreshedAt int64
	LastError   string
	// Backfilled is the aliases and domains the last backfill looked for
	// (simpleLoginBackfill); the next one runs only once they change.
	Backfilled string
	// Mailbox is how the SimpleLogin mailbox shows (SetSimpleLoginMailbox):
	// "" is MailboxAlso.
	Mailbox string
}

// mailbox is r's Mailbox, MailboxAlso when unset.
func (r simpleLoginRow) mailbox() string {
	if r.Mailbox == "" {
		return MailboxAlso
	}
	return r.Mailbox
}

func (s *Service) publishSimpleLogin() { s.bus.Publish(events.Event{Type: events.SimpleLoginChanged}) }

func (s *Service) simpleLoginKeyUser() string { return s.installID + "/simplelogin" }

func (s *Service) simpleLoginRow(ctx context.Context) (simpleLoginRow, error) {
	r := simpleLoginRow{BaseURL: simplelogin.DefaultBaseURL}
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = 'simplelogin'")
	if err != nil || len(rows.Values) == 0 {
		return r, err
	}
	if err := json.Unmarshal([]byte(store.Str(rows.Values[0][0])), &r); err != nil {
		return r, fmt.Errorf("simplelogin settings: %w", err)
	}
	r.BaseURL = cmp.Or(r.BaseURL, simplelogin.DefaultBaseURL)
	return r, nil
}

func simpleLoginRowStmt(r simpleLoginRow) sqlite.Statement {
	b, _ := json.Marshal(r)
	return sqlite.Statement{SQL: `INSERT INTO settings(key, value) VALUES ('simplelogin', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{string(b)}}
}

// cleanSimpleLoginURL is raw as a base URL: https, or http to this computer
// (a self-hosted instance under test), a host and nothing more.
func cleanSimpleLoginURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return simplelogin.DefaultBaseURL, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", ErrSimpleLoginBaseURL
	}
	switch u.Scheme {
	case "https":
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", ErrSimpleLoginBaseURL
		}
	default:
		return "", ErrSimpleLoginBaseURL
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// simpleLoginHost is the host (and port, if any) of baseURL: an audit row's
// destination.
func simpleLoginHost(baseURL string) string {
	if u, err := url.Parse(baseURL); err == nil {
		return u.Host
	}
	return ""
}

// simpleLoginClient is a client of baseURL with key, through the user's
// proxy.
func (s *Service) simpleLoginClient(baseURL, key string) *simplelogin.Client {
	h := s.sl.client
	if h == nil { // through the user's proxy, as mail is (Service.Proxy)
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = func(r *http.Request) (*url.URL, error) { return s.Proxy(r.URL), nil }
		h = &http.Client{Transport: t, Timeout: simpleLoginTimeout}
	}
	return &simplelogin.Client{BaseURL: baseURL, Key: key, HTTP: h}
}

// simpleLoginOn is the client of the integration while it is on, else
// ErrSimpleLoginOff.
func (s *Service) simpleLoginOn(ctx context.Context) (*simplelogin.Client, simpleLoginRow, error) {
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return nil, r, err
	}
	if !r.Enabled || !r.KeySet {
		return nil, r, ErrSimpleLoginOff
	}
	key, err := keychainGet(s.simpleLoginKeyUser())
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, r, ErrSimpleLoginOff
	}
	if err != nil {
		return nil, r, err
	}
	return s.simpleLoginClient(r.BaseURL, key), r, nil
}

// simpleLoginErr turns the client's errors into core's.
func simpleLoginErr(err error) error {
	var e *simplelogin.Error
	switch {
	case errors.Is(err, simplelogin.ErrUnauthorized):
		return ErrSimpleLoginAuth
	case errors.As(err, &e):
		return &SimpleLoginError{Status: e.Status, Message: e.Message}
	}
	return err
}

// SimpleLogin returns the integration's settings and its cached mailboxes.
func (s *Service) SimpleLogin(ctx context.Context) (SimpleLoginState, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginState{}, err
	}
	defer end()
	return s.simpleLoginState(ctx)
}

func (s *Service) simpleLoginState(ctx context.Context) (SimpleLoginState, error) {
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return SimpleLoginState{}, err
	}
	st := SimpleLoginState{Enabled: r.Enabled, BaseURL: r.BaseURL, KeySet: r.KeySet, LastError: r.LastError, Mailbox: r.mailbox()}
	if r.RefreshedAt > 0 {
		st.RefreshedAt = time.Unix(r.RefreshedAt, 0)
	}
	if st.Mailboxes, err = s.simpleLoginMailboxes(ctx); err != nil {
		return SimpleLoginState{}, err
	}
	return st, nil
}

// SetSimpleLogin saves the integration's settings. Turning it on (or
// changing its key or base URL while on) reads the mailboxes and aliases
// with the key first: a key SimpleLogin refuses is ErrSimpleLoginAuth and
// nothing is saved. Turning it off forgets the cached aliases, mailboxes
// and contacts; mail already marked as forwarded keeps its mark. While it is
// on, Godwit refreshes the cache by itself (hourly) from BaseURL's host:
// over the Local API this is audited with that host.
func (s *Service) SetSimpleLogin(ctx context.Context, in SimpleLoginSetup) (SimpleLoginState, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginState{}, err
	}
	defer end()
	base, err := cleanSimpleLoginURL(in.BaseURL)
	if err != nil {
		return SimpleLoginState{}, err
	}
	key := strings.TrimSpace(in.APIKey)
	if strings.ContainsAny(key, "\r\n") {
		return SimpleLoginState{}, ErrSimpleLoginAuth
	}
	s.sl.mu.Lock()
	defer s.sl.mu.Unlock()
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return SimpleLoginState{}, err
	}
	if key == "" && r.KeySet && base != r.BaseURL {
		// The stored key is the old instance's: it never goes to another
		// host. A new address comes with its key, or the stored one goes.
		if in.Enabled {
			return SimpleLoginState{}, fmt.Errorf("%w: a new SimpleLogin address needs its API key", ErrSimpleLoginOff)
		}
		in.ForgetKey = true
	}
	if in.ForgetKey && key == "" {
		in.Enabled = false
	}
	next := simpleLoginRow{Enabled: in.Enabled, BaseURL: base, KeySet: key != "" || r.KeySet && !in.ForgetKey,
		RefreshedAt: r.RefreshedAt, LastError: r.LastError, Backfilled: r.Backfilled, Mailbox: r.Mailbox}
	var mbs []simplelogin.Mailbox
	var aliases []simplelogin.Alias
	if next.Enabled {
		if !next.KeySet {
			return SimpleLoginState{}, ErrSimpleLoginOff
		}
		use := key
		if use == "" {
			if use, err = keychainGet(s.simpleLoginKeyUser()); errors.Is(err, keyring.ErrNotFound) {
				return SimpleLoginState{}, ErrSimpleLoginOff
			} else if err != nil {
				return SimpleLoginState{}, err
			}
		}
		if err := s.auditAPI(ctx, "SetSimpleLogin", 0, simpleLoginHost(base)); err != nil {
			return SimpleLoginState{}, err
		}
		c := s.simpleLoginClient(base, use)
		if mbs, err = c.Mailboxes(ctx); err == nil {
			aliases, err = c.Aliases(ctx)
		}
		if err != nil {
			return SimpleLoginState{}, simpleLoginErr(err)
		}
		next.RefreshedAt, next.LastError = s.clk().Now().Unix(), ""
	}
	var kerr error
	switch {
	case key != "":
		kerr = keychainSet(s.simpleLoginKeyUser(), key)
	case in.ForgetKey && r.KeySet:
		if kerr = keychainDelete(s.simpleLoginKeyUser()); errors.Is(kerr, keyring.ErrNotFound) {
			kerr = nil
		}
	}
	if kerr != nil {
		return SimpleLoginState{}, fmt.Errorf("save the SimpleLogin key to keychain: %w", kerr)
	}
	stmts := []sqlite.Statement{simpleLoginRowStmt(next)}
	if next.Enabled {
		stmts = append(stmts, simpleLoginCacheStmts(mbs, aliases)...)
	} else {
		stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM simplelogin_aliases"},
			sqlite.Statement{SQL: "DELETE FROM simplelogin_mailboxes"}, sqlite.Statement{SQL: "DELETE FROM simplelogin_contacts"})
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return SimpleLoginState{}, err
	}
	s.bus.Publish(events.Event{Type: events.SimpleLoginChanged})
	if next.Enabled {
		if err := s.simpleLoginBackfill(ctx); err != nil {
			slog.Warn("simplelogin: marking forwarded mail", "err", err)
		}
	}
	return s.simpleLoginState(ctx)
}

// RefreshSimpleLogin reads the mailboxes and aliases from SimpleLogin now.
// Over the Local API it is audited with the instance's host.
func (s *Service) RefreshSimpleLogin(ctx context.Context) (SimpleLoginState, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginState{}, err
	}
	defer end()
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return SimpleLoginState{}, err
	}
	if !r.Enabled {
		return SimpleLoginState{}, ErrSimpleLoginOff
	}
	if err := s.auditAPI(ctx, "RefreshSimpleLogin", 0, simpleLoginHost(r.BaseURL)); err != nil {
		return SimpleLoginState{}, err
	}
	if err := s.refreshSimpleLogin(ctx); err != nil {
		return SimpleLoginState{}, err
	}
	return s.simpleLoginState(ctx)
}

// refreshSimpleLogin replaces the cache with SimpleLogin's mailboxes and
// aliases, then marks the forwarded mail that new aliases or domains
// reveal. A failure keeps the cache and is recorded as LastError.
func (s *Service) refreshSimpleLogin(ctx context.Context) error {
	s.sl.mu.Lock()
	defer s.sl.mu.Unlock()
	c, r, err := s.simpleLoginOn(ctx)
	if err != nil {
		return err
	}
	mbs, err := c.Mailboxes(ctx)
	var aliases []simplelogin.Alias
	if err == nil {
		aliases, err = c.Aliases(ctx)
	}
	if err != nil {
		err = simpleLoginErr(err)
		if ctx.Err() == nil {
			r.LastError = s.Redact(err.Error())
			if _, werr := s.db.Transaction(ctx, []sqlite.Statement{simpleLoginRowStmt(r)}); werr != nil {
				err = errors.Join(err, werr)
			}
			s.bus.Publish(events.Event{Type: events.SimpleLoginChanged})
		}
		return err
	}
	before, err := s.simpleLoginCached(ctx)
	if err != nil {
		return err
	}
	failed := r.LastError != ""
	r.RefreshedAt, r.LastError = s.clk().Now().Unix(), ""
	if _, err := s.db.Transaction(ctx, append([]sqlite.Statement{simpleLoginRowStmt(r)}, simpleLoginCacheStmts(mbs, aliases)...)); err != nil {
		return err
	}
	after, err := s.simpleLoginCached(ctx)
	if err != nil {
		return err
	}
	if failed || after != before { // the hourly refresh of an unchanged cache announces nothing
		s.bus.Publish(events.Event{Type: events.SimpleLoginChanged})
	}
	return s.simpleLoginBackfill(ctx)
}

// simpleLoginCached is the cached mailboxes and aliases as one value, to
// tell whether a refresh changed them.
func (s *Service) simpleLoginCached(ctx context.Context) (string, error) {
	rows, err := s.db.Query(ctx, `SELECT (SELECT json_group_array(json_array(id, email, is_default, verified)) FROM (SELECT * FROM simplelogin_mailboxes ORDER BY id)),
		(SELECT json_group_array(json_array(id, email, name, note, enabled, pinned, mailboxes, created_at, forwards, replies, blocks, reverse_domain, last_reply_at))
			FROM (SELECT * FROM simplelogin_aliases ORDER BY id))`)
	if err != nil {
		return "", err
	}
	return store.Str(rows.Values[0][0]) + store.Str(rows.Values[0][1]), nil
}

// simpleLoginCacheStmts replace the cached mailboxes and aliases, and drop
// the contacts of aliases that are gone.
func simpleLoginCacheStmts(mbs []simplelogin.Mailbox, aliases []simplelogin.Alias) []sqlite.Statement {
	stmts := []sqlite.Statement{{SQL: "DELETE FROM simplelogin_mailboxes"}, {SQL: "DELETE FROM simplelogin_aliases"}}
	for _, m := range mbs {
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT OR REPLACE INTO simplelogin_mailboxes(id, email, is_default, verified) VALUES (?, ?, ?, ?)",
			Args: []any{m.ID, strings.ToLower(m.Email), b2i(m.Default), b2i(m.Verified)}})
	}
	for _, a := range aliases {
		stmts = append(stmts, simpleLoginAliasStmt(a))
	}
	return append(stmts, sqlite.Statement{SQL: "DELETE FROM simplelogin_contacts WHERE alias_id NOT IN (SELECT id FROM simplelogin_aliases)"})
}

// simpleLoginAliasStmt writes alias a to the cache.
func simpleLoginAliasStmt(a simplelogin.Alias) sqlite.Statement {
	type mb struct {
		ID    int64
		Email string
	}
	mbs := make([]mb, 0, len(a.Mailboxes))
	for _, m := range a.Mailboxes {
		mbs = append(mbs, mb{m.ID, strings.ToLower(m.Email)})
	}
	b, _ := json.Marshal(mbs)
	domain, replied := "", int64(0)
	if a.LatestActivity != nil {
		domain = addrDomain(a.LatestActivity.Contact.ReverseAlias)
		if a.LatestActivity.Action == "reply" {
			replied = a.LatestActivity.Timestamp
		}
	}
	return sqlite.Statement{SQL: `INSERT OR REPLACE INTO simplelogin_aliases(id, email, name, note, enabled, pinned, mailboxes,
		created_at, forwards, replies, blocks, reverse_domain, last_reply_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		Args: []any{a.ID, strings.ToLower(a.Email), a.Name, a.Note, b2i(a.Enabled), b2i(a.Pinned), string(b),
			a.Created, a.Forwards, a.Replies, a.Blocks, domain, replied}}
}

// addrDomain is the domain of the address addr ("Name <x@d>" or bare),
// lower case; "" when it is none.
func addrDomain(addr string) string {
	k := mail.AddrKey(addr)
	if i := strings.LastIndexByte(k, '@'); i > 0 && !strings.ContainsAny(k, " <>") {
		return k[i+1:]
	}
	return ""
}

// accountsByAddress are the IDs of the accounts that send (not local
// archives), by address (AddrKey).
func (s *Service) accountsByAddress(ctx context.Context) (map[string][]int64, error) {
	rows, err := s.db.Query(ctx, "SELECT id, email FROM accounts WHERE kind IS NOT ? ORDER BY id", KindLocalArchive)
	if err != nil {
		return nil, err
	}
	out := map[string][]int64{}
	for _, r := range rows.Values {
		k := mail.AddrKey(store.Str(r[1]))
		out[k] = append(out[k], store.Int(r[0]))
	}
	return out, nil
}

func (s *Service) simpleLoginMailboxes(ctx context.Context) ([]SimpleLoginMailbox, error) {
	accs, err := s.accountsByAddress(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, "SELECT id, email, is_default, verified FROM simplelogin_mailboxes ORDER BY is_default DESC, email")
	if err != nil {
		return nil, err
	}
	out := make([]SimpleLoginMailbox, 0, len(rows.Values))
	for _, r := range rows.Values {
		m := SimpleLoginMailbox{ID: store.Int(r[0]), Email: store.Str(r[1]), Default: store.Int(r[2]) != 0, Verified: store.Int(r[3]) != 0}
		if ids := accs[m.Email]; len(ids) > 0 {
			m.AccountID = ids[0]
		}
		out = append(out, m)
	}
	return out, nil
}

const simpleLoginAliasCols = "id, email, name, note, enabled, pinned, mailboxes, created_at, forwards, replies, blocks, " +
	"max(last_reply_at, COALESCE((SELECT at FROM simplelogin_sent WHERE simplelogin_sent.alias = simplelogin_aliases.email), 0))"

// simpleLoginAliases are the cached aliases matching where (with args),
// pinned first, then by address, each with the accounts that can send from
// it.
func (s *Service) simpleLoginAliases(ctx context.Context, where string, args ...any) ([]SimpleLoginAlias, error) {
	accs, err := s.accountsByAddress(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, "SELECT "+simpleLoginAliasCols+" FROM simplelogin_aliases WHERE "+where+" ORDER BY pinned DESC, email", args...)
	if err != nil {
		return nil, err
	}
	out := make([]SimpleLoginAlias, 0, len(rows.Values))
	for _, r := range rows.Values {
		a := SimpleLoginAlias{ID: store.Int(r[0]), Email: store.Str(r[1]), Name: store.Str(r[2]), Note: store.Str(r[3]),
			Enabled: store.Int(r[4]) != 0, Pinned: store.Int(r[5]) != 0, Forwards: int(store.Int(r[8])),
			Replies: int(store.Int(r[9])), Blocks: int(store.Int(r[10]))}
		if c := store.Int(r[7]); c > 0 {
			a.CreatedAt = time.Unix(c, 0)
		}
		if at := store.Int(r[11]); at > 0 {
			a.LastSentAt = time.Unix(at, 0)
		}
		var mbs []struct {
			ID    int64
			Email string
		}
		_ = json.Unmarshal([]byte(store.Str(r[6])), &mbs)
		a.AccountIDs = []int64{}
		for _, m := range mbs {
			mb := SimpleLoginMailbox{ID: m.ID, Email: m.Email}
			if ids := accs[mail.AddrKey(m.Email)]; len(ids) > 0 {
				mb.AccountID = ids[0]
				for _, id := range ids {
					if !slices.Contains(a.AccountIDs, id) {
						a.AccountIDs = append(a.AccountIDs, id)
					}
				}
			}
			a.Mailboxes = append(a.Mailboxes, mb)
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *Service) simpleLoginAlias(ctx context.Context, where string, args ...any) (SimpleLoginAlias, error) {
	l, err := s.simpleLoginAliases(ctx, where, args...)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if len(l) == 0 {
		return SimpleLoginAlias{}, ErrSimpleLoginAliasNotFound
	}
	return l[0], nil
}

// ListSimpleLoginAliases returns the cached aliases, pinned first and then
// by address; accountID > 0 keeps those the account can send from (its
// address is one of their mailboxes). It reads only the cache: nothing is
// asked of SimpleLogin.
func (s *Service) ListSimpleLoginAliases(ctx context.Context, accountID int64) ([]SimpleLoginAlias, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return nil, err
	}
	if !r.Enabled {
		return nil, ErrSimpleLoginOff
	}
	all, err := s.simpleLoginAliases(ctx, "1")
	if err != nil {
		return nil, err
	}
	// To the mcp role, only the aliases of the accounts in its scope, which
	// name only those accounts and their mailboxes (ADR 0045).
	sc := s.accessScope(ctx)
	var in map[int64]bool
	if sc != nil {
		rows, err := s.db.Query(ctx, "SELECT id, email FROM accounts WHERE "+sc.accounts("id"))
		if err != nil {
			return nil, err
		}
		in = map[int64]bool{}
		shown := map[string]bool{}
		for _, r := range rows.Values {
			in[store.Int(r[0])] = true
			shown[mail.AddrKey(store.Str(r[1]))] = true
		}
		for i := range all {
			all[i].AccountIDs = slices.DeleteFunc(all[i].AccountIDs, func(id int64) bool { return !in[id] })
			all[i].Mailboxes = slices.DeleteFunc(all[i].Mailboxes, func(m SimpleLoginMailbox) bool { return !shown[mail.AddrKey(m.Email)] })
		}
	}
	out := []SimpleLoginAlias{}
	for _, a := range all {
		if accountID != 0 && !slices.Contains(a.AccountIDs, accountID) || in != nil && len(a.AccountIDs) == 0 {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// SimpleLoginAliasOptions asks SimpleLogin what a new alias can be: whether
// one can be created, the suffixes a custom one can end with, and a prefix
// suggested for hostname ("" none). Over the Local API it is audited with
// the instance's host.
func (s *Service) SimpleLoginAliasOptions(ctx context.Context, hostname string) (SimpleLoginAliasOptions, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginAliasOptions{}, err
	}
	defer end()
	c, r, err := s.simpleLoginOn(ctx)
	if err != nil {
		return SimpleLoginAliasOptions{}, err
	}
	if err := s.auditAPI(ctx, "SimpleLoginAliasOptions", 0, simpleLoginHost(r.BaseURL)); err != nil {
		return SimpleLoginAliasOptions{}, err
	}
	o, err := c.Options(ctx, strings.TrimSpace(hostname))
	if err != nil {
		return SimpleLoginAliasOptions{}, simpleLoginErr(err)
	}
	out := SimpleLoginAliasOptions{CanCreate: o.CanCreate, PrefixSuggestion: o.PrefixSuggestion, Suffixes: []SimpleLoginSuffix{}}
	for _, x := range o.Suffixes {
		out.Suffixes = append(out.Suffixes, SimpleLoginSuffix{Suffix: x.Suffix, SignedSuffix: x.SignedSuffix, Custom: x.Custom, Premium: x.Premium})
	}
	return out, nil
}

// CreateSimpleLoginAlias creates an alias in the user's SimpleLogin account
// and caches it. Over the Local API it is audited with the instance's host.
func (s *Service) CreateSimpleLoginAlias(ctx context.Context, in SimpleLoginAliasInput) (SimpleLoginAlias, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	defer end()
	in.Prefix, in.Name, in.Note, in.Hostname = strings.TrimSpace(in.Prefix), strings.TrimSpace(in.Name), strings.TrimSpace(in.Note), strings.TrimSpace(in.Hostname)
	if strings.ContainsAny(in.Name, "\r\n") || utf8.RuneCountInString(in.Name) > MaxIdentityName {
		return SimpleLoginAlias{}, fmt.Errorf("%w: name", ErrIdentityInvalid)
	}
	if !in.Random && (in.Prefix == "" || in.SignedSuffix == "") {
		return SimpleLoginAlias{}, errors.New("a custom alias needs a prefix and a suffix")
	}
	if in.Mode != "" && in.Mode != "word" && in.Mode != "uuid" {
		return SimpleLoginAlias{}, fmt.Errorf("unknown random alias mode %q", in.Mode)
	}
	c, r, err := s.simpleLoginOn(ctx)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if err := s.auditAPI(ctx, "CreateSimpleLoginAlias", 0, simpleLoginHost(r.BaseURL)); err != nil {
		return SimpleLoginAlias{}, err
	}
	var a simplelogin.Alias
	if in.Random {
		if a, err = c.CreateRandom(ctx, in.Note, in.Mode, in.Hostname); err == nil && (in.Name != "" || len(in.MailboxIDs) > 0) {
			p := simplelogin.AliasPatch{MailboxIDs: in.MailboxIDs}
			if in.Name != "" {
				p.Name = &in.Name
			}
			if err = c.Update(ctx, a.ID, p); err == nil {
				a, err = c.Alias(ctx, a.ID)
			}
		}
	} else {
		mbs := in.MailboxIDs
		if len(mbs) == 0 {
			rows, qerr := s.db.Query(ctx, "SELECT id FROM simplelogin_mailboxes WHERE is_default = 1 LIMIT 1")
			if qerr != nil {
				return SimpleLoginAlias{}, qerr
			}
			if len(rows.Values) == 0 {
				return SimpleLoginAlias{}, errors.New("SimpleLogin has no default mailbox; name the alias's mailboxes")
			}
			mbs = []int64{store.Int(rows.Values[0][0])}
		}
		a, err = c.CreateCustom(ctx, simplelogin.CustomAlias{Prefix: in.Prefix, SignedSuffix: in.SignedSuffix, MailboxIDs: mbs,
			Note: in.Note, Name: in.Name}, in.Hostname)
	}
	if err != nil {
		return SimpleLoginAlias{}, simpleLoginErr(err)
	}
	return s.cacheSimpleLoginAlias(ctx, a)
}

// cacheSimpleLoginAlias writes alias a, as SimpleLogin returned it, to the
// cache and returns it as cached.
func (s *Service) cacheSimpleLoginAlias(ctx context.Context, a simplelogin.Alias) (SimpleLoginAlias, error) {
	s.sl.mu.Lock()
	err := s.exec(ctx, simpleLoginAliasStmt(a))
	s.sl.mu.Unlock()
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	s.bus.Publish(events.Event{Type: events.SimpleLoginChanged})
	return s.simpleLoginAlias(ctx, "id = ?", a.ID)
}

// ToggleSimpleLoginAlias turns the alias on or off in SimpleLogin (off, it
// forwards nothing) and caches it as it then is. Over the Local API it is
// audited with the instance's host.
func (s *Service) ToggleSimpleLoginAlias(ctx context.Context, aliasID int64, enabled bool) (SimpleLoginAlias, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	defer end()
	c, r, err := s.simpleLoginOn(ctx)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if _, err := s.simpleLoginAlias(ctx, "id = ?", aliasID); err != nil {
		return SimpleLoginAlias{}, err
	}
	if err := s.auditAPI(ctx, "ToggleSimpleLoginAlias", aliasID, simpleLoginHost(r.BaseURL)); err != nil {
		return SimpleLoginAlias{}, err
	}
	// The toggle flips: read the alias first, so a stale cache cannot turn
	// it the wrong way.
	a, err := c.Alias(ctx, aliasID)
	if err == nil && a.Enabled != enabled {
		a.Enabled, err = c.Toggle(ctx, aliasID)
	}
	if err != nil {
		return SimpleLoginAlias{}, simpleLoginErr(err)
	}
	return s.cacheSimpleLoginAlias(ctx, a)
}

// ReverseAliasFor returns the reverse alias mail from the alias to contact
// ("Name <address>" or an address) goes to, creating the contact in
// SimpleLogin when Godwit knows of none. Over the Local API it is audited
// with the instance's host.
func (s *Service) ReverseAliasFor(ctx context.Context, aliasID int64, contact string) (SimpleLoginContact, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginContact{}, err
	}
	defer end()
	a, err := netmail.ParseAddress(strings.TrimSpace(contact))
	if err != nil {
		return SimpleLoginContact{}, fmt.Errorf("invalid address %q", contact)
	}
	alias, err := s.simpleLoginAlias(ctx, "id = ?", aliasID)
	if err != nil {
		return SimpleLoginContact{}, err
	}
	if c, ok, err := s.cachedSimpleLoginContact(ctx, aliasID, a.Address); err != nil || ok {
		return c, err
	}
	_, r, err := s.simpleLoginOn(ctx)
	if err != nil {
		return SimpleLoginContact{}, err
	}
	if err := s.auditAPI(ctx, "ReverseAliasFor", aliasID, simpleLoginHost(r.BaseURL)); err != nil {
		return SimpleLoginContact{}, err
	}
	return s.createSimpleLoginContact(ctx, alias, a)
}

// cachedSimpleLoginContact is the cached contact addr of the alias.
func (s *Service) cachedSimpleLoginContact(ctx context.Context, aliasID int64, addr string) (SimpleLoginContact, bool, error) {
	rows, err := s.db.Query(ctx, "SELECT contact, name, reverse_alias, reverse_alias_address FROM simplelogin_contacts WHERE alias_id = ? AND contact = ?",
		aliasID, strings.ToLower(addr))
	if err != nil || len(rows.Values) == 0 {
		return SimpleLoginContact{}, false, err
	}
	r := rows.Values[0]
	return SimpleLoginContact{AliasID: aliasID, Contact: store.Str(r[0]), Name: store.Str(r[1]), ReverseAlias: store.Str(r[2]),
		ReverseAliasAddress: store.Str(r[3])}, true, nil
}

// createSimpleLoginContact asks SimpleLogin for the contact a of the alias
// (made, or the one it has) and caches its reverse alias.
func (s *Service) createSimpleLoginContact(ctx context.Context, alias SimpleLoginAlias, a *netmail.Address) (SimpleLoginContact, error) {
	c, _, err := s.simpleLoginOn(ctx)
	if err != nil {
		return SimpleLoginContact{}, err
	}
	got, err := c.CreateContact(ctx, alias.ID, mail.FormatAddress(a.Name, a.Address))
	if err != nil {
		return SimpleLoginContact{}, simpleLoginErr(err)
	}
	addr := strings.ToLower(strings.TrimSpace(got.ReverseAliasAddress))
	if addr == "" {
		if ra, err := netmail.ParseAddress(got.ReverseAlias); err == nil {
			addr = strings.ToLower(ra.Address)
		}
	}
	if _, err := netmail.ParseAddress(addr); err != nil {
		return SimpleLoginContact{}, fmt.Errorf("SimpleLogin returned no reverse alias for %s", a.Address)
	}
	out := SimpleLoginContact{AliasID: alias.ID, Contact: strings.ToLower(a.Address), Name: a.Name,
		ReverseAlias: cmp.Or(got.ReverseAlias, addr), ReverseAliasAddress: addr}
	s.sl.mu.Lock()
	err = s.exec(ctx, sqlite.Statement{SQL: `INSERT OR REPLACE INTO simplelogin_contacts(alias_id, contact, name, reverse_alias, reverse_alias_address)
		VALUES (?, ?, ?, ?, ?)`, Args: []any{out.AliasID, out.Contact, out.Name, out.ReverseAlias, out.ReverseAliasAddress}})
	s.sl.mu.Unlock()
	return out, err
}

// simpleLoginDomains are the domains reverse aliases of the user's
// SimpleLogin are at: those of the reverse aliases its API named (aliases'
// latest activity, contacts Godwit made). Mail from another domain is not
// believed to be forwarded by it, whatever its headers say.
func (s *Service) simpleLoginDomains(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.Query(ctx, `SELECT reverse_domain FROM simplelogin_aliases WHERE reverse_domain != ''
		UNION SELECT lower(substr(reverse_alias_address, instr(reverse_alias_address, '@') + 1)) FROM simplelogin_contacts`)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows.Values {
		if d := store.Str(r[0]); d != "" {
			out[d] = true
		}
	}
	return out, nil
}

// GetSimpleLoginForward returns what Godwit knows of the message as mail
// SimpleLogin forwarded; Alias is "" for other mail. It reads only stored
// data.
func (s *Service) GetSimpleLoginForward(ctx context.Context, messageID int64) (SimpleLoginForward, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginForward{}, err
	}
	defer end()
	if messageID, err = s.resolveID(ctx, messageID); err != nil {
		return SimpleLoginForward{}, err
	}
	return s.simpleLoginForward(ctx, messageID)
}

func (s *Service) simpleLoginForward(ctx context.Context, messageID int64) (SimpleLoginForward, error) {
	rows, err := s.db.Query(ctx, `SELECT f.alias, f.sender_name, f.sender_email, f.reverse_alias, COALESCE(a.id, 0), `+slAuthFailed("f")+`
		FROM simplelogin_mail f LEFT JOIN simplelogin_aliases a ON a.email = f.alias WHERE f.message_id = ?`, messageID)
	if err != nil || len(rows.Values) == 0 {
		return SimpleLoginForward{}, err
	}
	r := rows.Values[0]
	f := SimpleLoginForward{MessageID: messageID, Alias: store.Str(r[0]), SenderName: store.Str(r[1]), SenderEmail: store.Str(r[2]),
		ReverseAlias: store.Str(r[3]), AliasID: store.Int(r[4])}
	if f.AliasID != 0 && store.Int(r[5]) == 0 {
		domains, err := s.simpleLoginDomains(ctx)
		if err != nil {
			return SimpleLoginForward{}, err
		}
		f.Trusted = domains[addrDomain(f.ReverseAlias)]
	}
	return f, nil
}

// simpleLoginBackfill marks the mail synced before Godwit fetched
// SimpleLogin's headers: mail from a reverse-alias domain (simpleLoginDomains)
// to one of the cached aliases. It looks only through the full-text index
// of senders, and only when the aliases or domains changed since it last
// ran. The caller holds s.sl.mu.
func (s *Service) simpleLoginBackfill(ctx context.Context) error {
	domains, err := s.simpleLoginDomains(ctx)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(ctx, "SELECT email FROM simplelogin_aliases")
	if err != nil {
		return err
	}
	aliases := map[string]bool{}
	sig := []string{}
	for _, r := range rows.Values {
		aliases[store.Str(r[0])] = true
		sig = append(sig, store.Str(r[0]))
	}
	for d := range domains {
		sig = append(sig, "@"+d)
	}
	sort.Strings(sig)
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return err
	}
	stamp := strings.Join(sig, ",")
	if r.Backfilled == stamp || len(domains) == 0 || len(aliases) == 0 {
		return nil
	}
	var stmts []sqlite.Statement
	for d := range domains {
		q := `"@` + strings.ReplaceAll(d, `"`, `""`) + `"`
		found, err := s.db.Query(ctx, `SELECT m.id, m.from_addr, m.to_addrs, m.cc_addrs, COALESCE(m.auth_results, '') FROM messages m
			WHERE m.id IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ?)
			AND NOT EXISTS (SELECT 1 FROM simplelogin_mail f WHERE f.message_id = m.id)`, "from_addr : "+q)
		if err != nil {
			return err
		}
		for _, m := range found.Values {
			from := store.Str(m[1])
			if addrDomain(from) != d {
				continue
			}
			alias := ""
			for _, a := range append(jsonList(store.Str(m[2])), jsonList(store.Str(m[3]))...) {
				if k := mail.AddrKey(a); aliases[k] {
					alias = k
					break
				}
			}
			if alias == "" {
				continue
			}
			name, addr := mail.SimpleLoginSender(from, "")
			stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR IGNORE INTO simplelogin_mail(message_id, alias, sender_name, sender_email, reverse_alias, auth_failed)
				VALUES (?, ?, ?, ?, ?, ?)`, Args: []any{store.Int(m[0]), alias, name, addr, mail.AddrKey(from), mail.AuthFailed(from, store.Str(m[4]))}})
		}
	}
	for len(stmts) > 0 {
		n := min(len(stmts), 500)
		if _, err := s.db.Transaction(ctx, stmts[:n]); err != nil {
			return err
		}
		stmts = stmts[n:]
	}
	r.Backfilled = stamp
	return s.exec(ctx, simpleLoginRowStmt(r))
}

// startSimpleLogin refreshes the cache while the integration is on: a while
// after start, then hourly. Off, the loop asks nothing of anyone.
func (s *Service) startSimpleLogin() {
	ctx, end, err := s.begin(context.Background(), 0)
	if err != nil {
		return
	}
	go func() {
		defer end()
		t := time.NewTimer(simpleLoginFirst)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if err := s.refreshSimpleLogin(ctx); err != nil && !errors.Is(err, ErrSimpleLoginOff) && ctx.Err() == nil {
				slog.Warn("simplelogin: refresh failed", "err", s.Redact(err.Error()))
			}
			t.Reset(simpleLoginEvery)
		}
	}()
}
