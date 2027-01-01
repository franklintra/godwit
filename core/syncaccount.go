package core

// The Godwit account (docs/adr/0078-godwit-account.md): the user's own server
// keeps drafts, signatures, views, labels and settings the same on all their
// Godwits. It stores ciphertext and never sees a key.
//
//   - syncaccount.go: the calls
//   - syncaccount_wire.go: the key, the seal and the server's calls
//   - syncaccount_round.go: one exchange: look, pull, apply, push
//   - syncaccount_items.go: what travels, and how it is applied
//   - syncaccount_drafts.go: drafts, and which device may send one

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
	"github.com/zalando/go-keyring"
)

// SyncAccount is the Godwit account as this device knows it.
type SyncAccount struct {
	On         bool
	URL        string // the server's address, "" for no account
	DeviceName string // what the user's other devices call this one
	// LastSync is when this device last heard from the server, zero for never.
	LastSync time.Time
	// Problem is why it does not hear from it now: "" or one of SyncProblem….
	// With SyncProblemRevoked, On is false: the device stopped, and keeps all
	// it has.
	Problem string
	Pending int // what changed here and is not on the server yet
	// ToConnect are the mail accounts of the user's other devices that this
	// one cannot open: their passwords never travel. A set-up code of a device
	// that has them brings them.
	ToConnect []SyncMailAccount
}

// Why a device does not hear from its account (SyncAccount.Problem).
const (
	SyncProblemUnreachable = "unreachable" // no connection to the server (Tailscale?)
	SyncProblemRevoked     = "revoked"     // another device removed this one
	SyncProblemServer      = "server"      // it answered as no account server does
	SyncProblemFull        = "full"        // the server has no room left
	SyncProblemDamaged     = "damaged"     // something it holds was not written by the user's devices, or is older than it was
)

// SyncMailAccount is a mail account that another device has and this one does not.
type SyncMailAccount struct {
	Email, Name string
	Provider    string // as Account.Provider
}

// SyncDevice is a device of the Godwit account.
type SyncDevice struct {
	ID   string
	Name string
	// Kind is "mac", "windows", "linux", "iphone", "ipad" or "program".
	Kind     string
	LastSeen time.Time
	This     bool
	// Program names the program whose Godwit it is ("Hermes"), "" for a
	// device of the user's. A program's has the accounts' names, the
	// signatures and the drafts, nothing else.
	Program string
}

// SyncInvite is what another device joins with: once, before ExpiresAt.
type SyncInvite struct {
	URL       string
	Key       string // a secret: whoever has it reads the account
	ExpiresAt time.Time
}

var (
	ErrSyncAccountOff         = errors.New("this device has no Godwit account")
	ErrSyncAccountOn          = errors.New("this device has a Godwit account already")
	ErrSyncAccountAddress     = errors.New("the Godwit account needs an https address")
	ErrSyncAccountKey         = errors.New("the key of the Godwit account is wrong, used or expired")
	ErrSyncAccountKeys        = errors.New("the key must be made on a device that is in the account")
	ErrSyncAccountRevoked     = errors.New("this device was removed from the Godwit account")
	ErrSyncAccountUnreachable = errors.New("the Godwit account's server cannot be reached")
	ErrSyncAccountServer      = errors.New("no Godwit account server answers there")
	ErrSyncAccountFull        = errors.New("the Godwit account's server has no room left")
	// ErrDraftElsewhere: another device is sending the draft (Draft.SendingFrom),
	// so it is read-only here. TakeDraftBack ends that.
	ErrDraftElsewhere = errors.New("another device is sending this draft")
)

// syncConfig is what this device keeps of the account, in the settings row
// sync_account. Its token and the scopes' keys are in the keychain.
type syncConfig struct {
	URL, Device, Name string
	Epoch             string // the server's database, and how far this device read it
	Cursor, Devices   int64
	Head              int64 // the last change this device knows it has
	Offset            int64 // the server's clock less this one's, in milliseconds
	LastSync          int64 // Unix seconds
	Fresh             bool  // the first exchange is not over
	Revoked           bool  // another device removed this one: only URL says anything
	Program           bool  // a program's Godwit: the shared scope alone
	Roster            []syncPeer
	Unwanted          []string // mail accounts that the user does not want to connect here
}

// syncPeer is a device as the server listed it last, with its name opened.
type syncPeer struct {
	ID, Name, Kind string
	Program        bool
	Seen           int64
}

// syncSecret is the keychain's part.
type syncSecret struct {
	Token string            `json:"token"`
	Keys  map[string][]byte `json:"keys"`
}

// syncAccountState is the Service's part of the account.
type syncAccountState struct {
	clientOnce sync.Once
	client     *http.Client

	turn chan struct{} // 1-slot: one exchange at a time. Before sigMu and editMu, after an account's outbox lock
	// Under the turn: each draft as the last look had it.
	looked map[int64]lookedDraft
	// Likewise: the Wit server that an exchange asked last, and when.
	witAsked syncOwnServer
	witAt    time.Time

	mu      sync.Mutex // guards what follows
	cfg     *syncConfig
	keys    map[string]*scopeKey
	token   string
	problem string
	round   time.Time // when the server answered last, by the wall clock: the other one stops while a phone sleeps
	asked   time.Time // when a mail account's sync had it asked last, by the same

	granted, waiting sync.Map // outbox item → when it got its leave, or was first refused an answer
	parted           sync.Map // record → the draft that was made of what was here (part)

	joinMu  sync.Mutex // one join at a time
	joining *joinUnderWay

	wake chan struct{} // look: something changed here
	hear chan struct{} // ask the server too, now
	stop context.CancelFunc
	done chan struct{}
}

func (s *Service) syncAccountUser() string { return s.installID + "/sync-account" }

func (s *Service) initSyncAccount() {
	s.acct.turn, s.acct.looked = make(chan struct{}, 1), map[int64]lookedDraft{}
	s.acct.wake, s.acct.hear = make(chan struct{}, 1), make(chan struct{}, 1)
}

// loadSyncAccount reads the account, if the device has one.
func (s *Service) loadSyncAccount(ctx context.Context) error {
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = 'sync_account'")
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	cfg := new(syncConfig)
	if err := json.Unmarshal([]byte(store.Str(rows.Values[0][0])), cfg); err != nil {
		return fmt.Errorf("the Godwit account's settings: %w", err)
	}
	if cfg.Revoked {
		return s.useSyncAccount(cfg, syncSecret{})
	}
	sec, err := s.syncAccountSecret()
	if errors.Is(err, keyring.ErrNotFound) { // restored without its keychain: it has to join again
		if err := s.useSyncAccount(cfg, syncSecret{}); err != nil {
			return err
		}
		s.endSyncAccount(ctx, true)
		return nil
	}
	if err != nil {
		// A keychain that is locked: the account is there, and out of reach. A
		// mail that other devices may have waits (mayLeave).
		return errors.Join(err, s.useSyncAccount(cfg, syncSecret{}))
	}
	return s.useSyncAccount(cfg, sec)
}

func (s *Service) syncAccountSecret() (sec syncSecret, err error) {
	raw, err := keychainGet(s.syncAccountUser())
	if err == nil && json.Unmarshal([]byte(raw), &sec) != nil {
		err = errors.New("the Godwit account's keychain entry cannot be read") // never its text
	}
	return sec, err
}

// syncDevice is this device's name in the account, "" for none.
func (s *Service) syncDevice() string {
	s.acct.mu.Lock()
	defer s.acct.mu.Unlock()
	if s.acct.cfg == nil {
		return ""
	}
	return s.acct.cfg.Device
}

// scopeKeys are sec's keys, with all of it hidden by Redact.
func scopeKeys(sec syncSecret) (map[string]*scopeKey, error) {
	keys := map[string]*scopeKey{}
	for scope, raw := range sec.Keys {
		k, err := newScopeKey(raw)
		if err != nil {
			return nil, err
		}
		keys[scope] = k
		keychainValues.Add(base64.RawURLEncoding.EncodeToString(raw))
	}
	if sec.Token != "" {
		keychainValues.Add(sec.Token)
	}
	return keys, nil
}

func (s *Service) useSyncAccount(cfg *syncConfig, sec syncSecret) error {
	keys, err := scopeKeys(sec)
	if err != nil {
		return err
	}
	a := &s.acct
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg, a.keys, a.token, a.problem = cfg, keys, sec.Token, ""
	if cfg.Revoked {
		a.problem = SyncProblemRevoked
	}
	return nil
}

// syncIdentity is the account as it stands: a copy of its settings, its keys
// and its server. ErrSyncAccountOff: none, or none any more.
func (s *Service) syncIdentity() (*syncConfig, map[string]*scopeKey, *syncServer, error) {
	a := &s.acct
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil || a.cfg.Revoked {
		return nil, nil, nil, ErrSyncAccountOff
	}
	cfg := *a.cfg
	if len(a.keys) == 0 { // the keychain was locked as Godwit started
		sec, err := s.syncAccountSecret()
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%w: %w", ErrSyncAccountUnreachable, err)
		}
		if a.keys, err = scopeKeys(sec); err != nil {
			return nil, nil, nil, err
		}
		a.token = sec.Token
	}
	return &cfg, a.keys, s.syncServerAt(cfg.URL, a.token), nil
}

// saveSyncConfig keeps cfg, unless the account ended meanwhile.
func (s *Service) saveSyncConfig(ctx context.Context, cfg *syncConfig) error {
	a := &s.acct
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil || a.cfg.Revoked || a.cfg.Device != cfg.Device {
		return ErrSyncAccountOff
	}
	c := *cfg
	c.LastSync, c.Unwanted = a.cfg.LastSync, a.cfg.Unwanted
	if err := s.exec(ctx, syncConfigRow(&c)); err != nil {
		return err
	}
	a.cfg = &c
	return nil
}

func syncConfigRow(cfg *syncConfig) sqlite.Statement {
	b, _ := json.Marshal(cfg)
	return sqlite.Statement{SQL: "INSERT INTO settings(key, value) VALUES ('sync_account', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", Args: []any{string(b)}}
}

// syncTurn waits for the exchange under way.
func (s *Service) syncTurn(ctx context.Context) (unlock func(), err error) {
	select {
	case s.acct.turn <- struct{}{}:
		return func() { <-s.acct.turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) newSyncRound(kinds []*syncKind) (*syncRound, error) {
	cfg, keys, srv, err := s.syncIdentity()
	if err != nil {
		return nil, err
	}
	if kinds == nil {
		kinds = syncKinds
	}
	r := &syncRound{s: s, cfg: cfg, keys: keys, srv: srv, rows: map[string][]*syncRow{}, items: map[string][]*syncItem{}}
	for _, k := range syncKinds { // in their order, and only those this device has the key of
		if keys[k.scope] != nil && slices.Contains(kinds, k) {
			r.kinds = append(r.kinds, k)
		}
	}
	return r, nil
}

// heardFromAccount notes that the server answered.
func (s *Service) heardFromAccount(ctx context.Context) {
	a := &s.acct
	a.mu.Lock()
	now := s.clk().Now().Round(0)
	well := a.problem != "" && a.problem != SyncProblemRevoked && a.problem != SyncProblemDamaged
	if well {
		a.problem = ""
	}
	a.round = now
	old := int64(0)
	if a.cfg != nil && !a.cfg.Revoked {
		if old = a.cfg.LastSync; now.Unix()-old >= 60 || now.Unix() < old { // no write for each round
			a.cfg.LastSync = now.Unix()
			_ = s.exec(ctx, syncConfigRow(a.cfg))
		}
	}
	a.mu.Unlock()
	if well {
		s.bus.Publish(events.Event{Type: events.SyncAccountChanged})
	}
}

func (s *Service) setSyncProblem(p string) {
	a := &s.acct
	a.mu.Lock()
	changed := a.problem != p
	a.problem = p
	a.mu.Unlock()
	if changed {
		s.bus.Publish(events.Event{Type: events.SyncAccountChanged})
	}
}

// syncFailed notes why an exchange failed, which was device's: this one may be
// in another account by now. A device that was removed stops: it forgets the
// keys, and keeps all it has.
func (s *Service) syncFailed(ctx context.Context, device string, err error) {
	s.acct.mu.Lock()
	now := s.acct.cfg != nil && s.acct.cfg.Device == device
	s.acct.mu.Unlock()
	if !now {
		return
	}
	switch {
	case ctx.Err() != nil, errors.Is(err, ErrSyncAccountOff), errors.Is(err, ErrClosed):
	case errors.Is(err, ErrSyncAccountRevoked):
		s.endSyncAccount(context.WithoutCancel(ctx), true)
	case errors.Is(err, ErrSyncAccountUnreachable):
		s.setSyncProblem(SyncProblemUnreachable)
	case errors.Is(err, ErrSyncAccountFull):
		s.setSyncProblem(SyncProblemFull)
	case errors.Is(err, ErrSyncAccountServer):
		s.setSyncProblem(SyncProblemServer)
	default:
		slog.Warn("the Godwit account: an exchange failed", "err", s.Redact(err.Error()))
	}
}

// endSyncAccount forgets the account here: its keys, and what this device
// knew of its records. The drafts get names of their own, as they are this
// device's alone from now on.
func (s *Service) endSyncAccount(ctx context.Context, revoked bool) {
	s.acct.turn <- struct{}{}
	defer func() { <-s.acct.turn }()
	s.dropSyncAccount(ctx, revoked, false)
}

// dropSyncAccount is endSyncAccount for who has the turn. told: the others
// know that what waits in this device's outbox leaves from here. Else they may
// send it, and the user decides.
func (s *Service) dropSyncAccount(ctx context.Context, revoked, told bool) {
	s.editMu.Lock()
	a := &s.acct
	a.mu.Lock()
	cfg := a.cfg
	if cfg == nil || cfg.Revoked && revoked {
		a.mu.Unlock()
		s.editMu.Unlock()
		return
	}
	next, problem := (*syncConfig)(nil), ""
	row := sqlite.Statement{SQL: "DELETE FROM settings WHERE key = 'sync_account'"}
	if revoked {
		next, problem = &syncConfig{URL: cfg.URL, Name: cfg.Name, Revoked: true}, SyncProblemRevoked
		row = syncConfigRow(next)
	}
	unconfirmed, _ := json.Marshal(OutboxFailure{Reason: OutboxUnconfirmed})
	// Before mayLeave hears that there is no account to ask any more.
	_, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: `UPDATE outbox SET state = 'failed', failure = ?, last_error = 'send: no longer in the Godwit account' WHERE ? AND state = 'queued'
			AND draft_id IN (SELECT local_id FROM sync_records WHERE kind = 'draft' AND (version > 0 OR pushes > 0) AND leave != 'forced')`, Args: []any{string(unconfirmed), b2i(!told)}},
		row, {SQL: "DELETE FROM sync_records"}, {SQL: "DELETE FROM sync_blobs"}, {SQL: "DELETE FROM sync_files"},
		{SQL: "UPDATE drafts SET uid = ''"},
		// Its copies on a mail server are other devices' too: this one makes its own.
		{SQL: "UPDATE server_drafts SET token = lower(hex(randomblob(13))), revision = 0 WHERE draft_id IS NOT NULL"}})
	a.cfg, a.keys, a.token, a.problem, a.looked = next, nil, "", problem, map[int64]lookedDraft{}
	a.mu.Unlock()
	s.editMu.Unlock()
	if err = errors.Join(err, deleteSecret(s.syncAccountUser())); err != nil {
		slog.Warn("leaving the Godwit account", "err", err)
	}
	s.bus.Publish(events.Event{Type: events.SyncAccountChanged})
	s.bus.Publish(events.Event{Type: events.DraftsChanged}) // none is held elsewhere any more
	s.bus.Publish(events.Event{Type: events.OutboxChanged})
}

// readRoster lists the account's devices anew.
func (s *Service) readRoster(ctx context.Context, srv *syncServer, keys map[string]*scopeKey, cfg *syncConfig) error {
	var out struct {
		Devices []struct {
			ID, Name, Kind string
			Program        bool
			LastSeen       int64 `json:"last_seen"`
		}
	}
	if err := srv.json(ctx, syncCallTimeout, http.MethodGet, "/v1/devices", nil, &out); err != nil {
		return err
	}
	was := cfg.Roster
	cfg.Roster = nil
	for _, d := range out.Devices {
		name := "Godwit"
		if sealed, err := base64.StdEncoding.DecodeString(d.Name); err == nil {
			if raw, err := keys[scopeShared].open(sealed, "name"); err == nil {
				name = cmp.Or(cleanDeviceName(string(raw)), name)
			}
		}
		cfg.Roster = append(cfg.Roster, syncPeer{ID: d.ID, Name: name, Kind: d.Kind, Program: d.Program, Seen: d.LastSeen})
	}
	// Not for when each was seen: whoever lists them on this event would list for ever.
	if !slices.EqualFunc(was, cfg.Roster, func(a, b syncPeer) bool { a.Seen, b.Seen = 0, 0; return a == b }) {
		s.bus.Publish(events.Event{Type: events.SyncAccountChanged})
	}
	return nil
}

func phoneKind(kind string) bool { return kind == "iphone" || kind == "ipad" }

// syncDeviceKind is what this device is.
func (s *Service) syncDeviceKind(name string) string {
	switch {
	case s.opts.Peer:
		return "program"
	case onPhone && strings.Contains(strings.ToLower(name), "ipad"):
		return "ipad"
	case onPhone:
		return "iphone"
	}
	return cmp.Or(map[string]string{"darwin": "mac"}[runtime.GOOS], runtime.GOOS)
}

// GetSyncAccount is the Godwit account of this device. syncaccount.changed
// announces a change of it or of its devices.
func (s *Service) GetSyncAccount(ctx context.Context) (SyncAccount, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SyncAccount{}, err
	}
	defer end()
	out := SyncAccount{ToConnect: []SyncMailAccount{}}
	s.acct.mu.Lock()
	cfg := s.acct.cfg
	if cfg != nil {
		out.On, out.URL, out.DeviceName, out.Problem = !cfg.Revoked, cfg.URL, cfg.Name, s.acct.problem
		if last := max(cfg.LastSync, s.acct.round.Unix()); last > 0 {
			out.LastSync = time.Unix(last, 0)
		}
	}
	s.acct.mu.Unlock()
	if !out.On {
		return out, nil
	}
	rows, err := s.db.Query(ctx, "SELECT count(*) FROM sync_records WHERE applied = 1 AND changed != '' AND changed != seen AND leave != 'free'")
	if err != nil {
		return out, err
	}
	out.Pending = int(store.Int(rows.Values[0][0]))
	accs, err := s.syncRows(ctx, "kind = ? AND local_id = 0 AND gone = 0 AND version > 0 ORDER BY name", kindAccount)
	if err != nil {
		return out, err
	}
	have, _, err := s.existingAccountProtocols(ctx)
	if err != nil {
		return out, err
	}
	for _, row := range accs {
		in := syncData[syncMailAccount](row.env.Data)
		if _, here := have[emailKey(in.Email)]; !here && !slices.Contains(cfg.Unwanted, emailKey(in.Email)) {
			out.ToConnect = append(out.ToConnect, SyncMailAccount{Email: in.Email, Name: in.Name, Provider: in.Provider})
		}
	}
	return out, nil
}

// JoinSyncAccount puts this device in the account at url. key is the one that
// the server's own command gave, for the first device, or a device's
// (InviteSyncDevice). What both have is matched, so nothing doubles, and a
// computer's own settings are kept over those that a phone began with.
// ErrSyncAccountAddress, ErrSyncAccountKey, ErrSyncAccountKeys,
// ErrSyncAccountUnreachable, ErrSyncAccountServer and ErrSyncAccountOn say why not.
// It returns once the device is in; what both have is exchanged from then on.
func (s *Service) JoinSyncAccount(ctx context.Context, url, key, deviceName string) (SyncAccount, error) {
	call := ctx
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SyncAccount{}, err
	}
	defer end()
	if _, _, _, err := s.syncIdentity(); err == nil {
		return SyncAccount{}, ErrSyncAccountOn
	}
	u, err := cleanArchiveURL(url)
	if err != nil {
		return SyncAccount{}, ErrSyncAccountAddress
	}
	k, err := parseJoinKey(key)
	if err != nil {
		return SyncAccount{}, err
	}
	keychainValues.Add(k.code)
	// A program's Godwit takes a key made for one, which opens the shared scope
	// alone, and no other Godwit takes that.
	if s.opts.Peer && len(k.keys) != 1 {
		return SyncAccount{}, ErrSyncAccountKeys
	} else if !s.opts.Peer && len(k.keys) == 1 {
		return SyncAccount{}, ErrSyncAccountKey
	}
	if err := s.auditAPI(ctx, "JoinSyncAccount", 0, u); err != nil {
		return SyncAccount{}, err
	}
	if err := s.joinAccount(ctx, u, k, deviceName); err != nil {
		return SyncAccount{}, err
	}
	s.hearAccount()
	return s.GetSyncAccount(call)
}

// joinAccount lets this device in with k. It saves what it needs before it
// asks: should the answer be lost, the same key lets the same device in again.
func (s *Service) joinAccount(ctx context.Context, url string, k joinKey, deviceName string) error {
	s.acct.joinMu.Lock()
	defer s.acct.joinMu.Unlock()
	sec := syncSecret{Token: rand.Text() + rand.Text(), Keys: k.keys}
	if p := s.acct.joining; p != nil && p.code == k.code { // its answer was lost
		sec = p.secret
	}
	if len(sec.Keys) == 0 { // the first device makes them
		sec.Keys = map[string][]byte{}
		for _, scope := range []string{scopeShared, scopePrivate} {
			key := make([]byte, 32)
			rand.Read(key)
			sec.Keys[scope] = key
		}
	}
	s.acct.joining = &joinUnderWay{k.code, sec}
	keychainValues.Add(sec.Token)
	marks, keys := map[string]string{}, map[string]*scopeKey{}
	for scope, raw := range sec.Keys {
		key, err := newScopeKey(raw)
		if err != nil {
			return err
		}
		keys[scope], marks[scope] = key, key.mark
	}
	if keys[scopeShared] == nil {
		return ErrSyncAccountKey
	}
	srv := s.syncServerAt(url, sec.Token)
	if err := srv.health(ctx); err != nil {
		return err
	}
	name := cmp.Or(cleanDeviceName(deviceName), deviceHostname())
	var out struct {
		Device  string
		Program bool
	}
	if err := srv.json(ctx, syncCallTimeout, http.MethodPost, "/v1/join", map[string]any{"code": k.code, "keys": marks, "kind": s.syncDeviceKind(name),
		"name": base64.StdEncoding.EncodeToString(keys[scopeShared].seal([]byte(name), "name"))}, &out); err != nil {
		return err
	}
	if out.Device == "" {
		return ErrSyncAccountServer
	}
	s.endSyncAccount(ctx, false) // what is left of one that removed this device
	cfg := &syncConfig{URL: url, Device: out.Device, Name: name, Fresh: true, Program: out.Program}
	raw, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	if err := s.writeSecret(s.syncAccountUser(), string(raw), false, func() error { return s.exec(ctx, syncConfigRow(cfg)) }); err != nil {
		_, _ = srv.do(ctx, syncCallTimeout, http.MethodDelete, "/v1/devices/self", nil, syncAnswerMax)
		return err
	}
	s.acct.joining = nil
	if err := s.useSyncAccount(cfg, sec); err != nil {
		return err
	}
	s.bus.Publish(events.Event{Type: events.SyncAccountChanged})
	return nil
}

// joinUnderWay is the last key this device tried, and what it gave the server.
type joinUnderWay struct {
	code   string
	secret syncSecret
}

// LeaveSyncAccount takes this device out of the account. It keeps all it has.
// Without an answer from the server the device leaves all the same, and stays
// in the others' list until one of them removes it.
func (s *Service) LeaveSyncAccount(ctx context.Context) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	if err := s.auditAPI(ctx, "LeaveSyncAccount", 0); err != nil {
		return err
	}
	// Without the turn an exchange would give the others back what takeAlong took.
	unlock, err := s.syncTurn(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	told := false
	if _, _, srv, err := s.syncIdentity(); err == nil {
		if err := s.takeAlong(ctx); err != nil {
			slog.Warn("the other devices were not told which drafts this one sends", "err", err)
		} else {
			told = true
		}
		if _, err := srv.do(ctx, syncClaimTimeout, http.MethodDelete, "/v1/devices/self", nil, syncAnswerMax); err != nil {
			slog.Warn("the Godwit account's server was not told that this device left", "err", err)
		}
	}
	s.dropSyncAccount(context.WithoutCancel(ctx), false, told)
	return nil
}

// takeAlong tells the others what they do not know of the drafts yet, and that
// those in this device's outbox leave with it: it sends them, and nobody else
// does.
func (s *Service) takeAlong(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*syncClaimTimeout)
	defer cancel()
	for range 4 {
		r, err := s.newSyncRound([]*syncKind{draftKind()})
		if err != nil {
			return err
		}
		if err := r.look(ctx); err != nil {
			return err
		}
		held, waits := map[*syncRow]bool{}, false
		for _, row := range r.rows[kindDraft] {
			if row.outbox == 0 || row.local == 0 || row.version == 0 && row.pushes == 0 {
				continue
			}
			waits = waits || !row.applied
			held[row] = true
		}
		if waits { // what another device said of it, or this one without hearing the answer
			if _, err := r.apply(ctx); err != nil {
				return err
			}
			if err := s.fetchNow(ctx, r); err != nil {
				return err
			}
			continue
		}
		for row := range held {
			row.changed, row.changedAt = syncSent, r.now()
		}
		if _, err = r.push(ctx, syncClaimTimeout, func(row *syncRow) bool { return held[row] || row.outbox == 0 || row.local == 0 }); err != nil {
			return err
		}
		told := true
		for row := range held {
			told = told && !row.dirty()
		}
		if told {
			return nil
		}
	}
	return ErrStaleDraft
}

// ListSyncDevices are the account's devices, this one first.
func (s *Service) ListSyncDevices(ctx context.Context) ([]SyncDevice, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	cfg, keys, srv, err := s.syncIdentity()
	if err != nil {
		return nil, err
	}
	if err := s.readRoster(ctx, srv, keys, cfg); errors.Is(err, ErrSyncAccountUnreachable) && len(cfg.Roster) > 0 {
		// as last listed
	} else if err != nil {
		s.syncFailed(ctx, s.syncDevice(), err)
		return nil, err
	} else if err := s.saveRoster(ctx, cfg.Roster); err != nil {
		return nil, err
	}
	out := []SyncDevice{}
	for _, p := range cfg.Roster {
		d := SyncDevice{ID: p.ID, Name: p.Name, Kind: p.Kind, LastSeen: time.Unix(p.Seen, 0), This: p.ID == cfg.Device}
		if p.Program {
			d.Kind, d.Program = "program", p.Name
		}
		out = append(out, d)
	}
	slices.SortStableFunc(out, func(a, b SyncDevice) int { return b2i(b.This) - b2i(a.This) })
	return out, nil
}

func (s *Service) saveRoster(ctx context.Context, l []syncPeer) error {
	a := &s.acct
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil || a.cfg.Revoked {
		return ErrSyncAccountOff
	}
	c := *a.cfg
	c.Roster = l
	a.cfg = &c
	return s.exec(ctx, syncConfigRow(&c))
}

// RemoveSyncDevice takes another device out of the account: it stops at once,
// and keeps what it had.
func (s *Service) RemoveSyncDevice(ctx context.Context, id string) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	_, _, srv, err := s.syncIdentity()
	if err != nil {
		return err
	}
	if err := s.auditAPI(ctx, "RemoveSyncDevice", 0); err != nil {
		return err
	}
	if _, err := srv.do(ctx, syncCallTimeout, http.MethodDelete, "/v1/devices/"+url.PathEscape(id), nil, syncAnswerMax); err != nil && !errors.Is(err, errSyncMissing) {
		s.syncFailed(ctx, s.syncDevice(), err)
		return err
	}
	s.hearAccount()
	s.bus.Publish(events.Event{Type: events.SyncAccountChanged})
	return nil
}

// InviteSyncDevice makes a key for another device to join with, by hand; the
// set-up code (StartDeviceTransfer) carries one by itself. With program, the
// key is for a program's own Godwit, which gets the accounts' names, the
// signatures and the drafts, and no more.
func (s *Service) InviteSyncDevice(ctx context.Context, program bool) (SyncInvite, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SyncInvite{}, err
	}
	defer end()
	if err := s.auditAPI(ctx, "InviteSyncDevice", 0); err != nil {
		return SyncInvite{}, err
	}
	url, k, expires, err := s.inviteDevice(ctx, program)
	if err != nil {
		s.syncFailed(ctx, s.syncDevice(), err)
		return SyncInvite{}, err
	}
	return SyncInvite{URL: url, Key: k.String(), ExpiresAt: expires}, nil
}

func (s *Service) inviteDevice(ctx context.Context, program bool) (string, joinKey, time.Time, error) {
	cfg, keys, srv, err := s.syncIdentity()
	if err != nil {
		return "", joinKey{}, time.Time{}, err
	}
	k := joinKey{keys: map[string][]byte{}}
	scopes := []string{}
	for scope, key := range keys {
		if scope == scopeShared || !program {
			scopes, k.keys[scope] = append(scopes, scope), key.raw
		}
	}
	var out struct {
		Code      string `json:"code"`
		ExpiresAt int64  `json:"expires_at"`
	}
	err = srv.json(ctx, syncCallTimeout, http.MethodPost, "/v1/invites", map[string]any{"scopes": scopes, "program": program}, &out)
	if err == nil && out.Code == "" {
		err = ErrSyncAccountServer
	}
	k.code = out.Code
	return cfg.URL, k, time.Unix(out.ExpiresAt, 0), err
}

// inviteByTransfer puts a key to join with in a set-up code. Without an answer
// from the server the code goes without, and the user is told.
func (s *Service) inviteByTransfer(ctx context.Context, p *devicePayload) (problem string) {
	ctx, cancel := context.WithTimeout(ctx, syncClaimTimeout)
	defer cancel()
	url, k, _, err := s.inviteDevice(ctx, false)
	switch {
	case err == nil && deviceLoopback(hostOnly(urlHost(url))): // only this computer reaches it
	case err == nil:
		keychainValues.Add(k.code)
		p.Sync = &deviceSync{URL: url, Key: k.String()}
	case errors.Is(err, ErrSyncAccountOff):
	case errors.Is(err, ErrSyncAccountRevoked):
		s.syncFailed(context.WithoutCancel(ctx), s.syncDevice(), err)
		return SyncProblemRevoked
	case errors.Is(err, ErrSyncAccountServer):
		return SyncProblemServer
	default:
		return SyncProblemUnreachable
	}
	return ""
}

// joinFromTransfer joins the account of a set-up code. A server out of reach
// now (Tailscale off) is asked again while the key is good.
func (s *Service) joinFromTransfer(ctx context.Context, in deviceSync, deviceName string) (joined bool, problem string) {
	k, err := parseJoinKey(in.Key)
	if err != nil {
		return false, SyncProblemServer
	}
	if _, _, _, err := s.syncIdentity(); err == nil { // another account, which the user gave up
		if err := s.LeaveSyncAccount(ctx); err != nil {
			return false, SyncProblemUnreachable
		}
	}
	if err = s.joinAccount(ctx, in.URL, k, deviceName); err == nil {
		s.hearAccount()
		return true, ""
	}
	if !errors.Is(err, ErrSyncAccountUnreachable) {
		return false, SyncProblemServer
	}
	bg, end, err := s.begin(context.Background(), 0)
	if err != nil {
		return false, SyncProblemUnreachable
	}
	go func() {
		defer end()
		for until := time.Now().Add(syncJoinPatience); time.Now().Before(until); {
			select {
			case <-time.After(syncJoinRetry):
			case <-bg.Done():
				return
			}
			if _, _, _, err := s.syncIdentity(); err == nil { // the user did it by hand
				return
			}
			if err := s.joinAccount(bg, in.URL, k, deviceName); !errors.Is(err, ErrSyncAccountUnreachable) {
				s.hearAccount()
				return
			}
		}
	}()
	return false, SyncProblemUnreachable
}

// syncJoinPatience is how long a set-up code's key is good (syncserver.EnrolTTL).
var syncJoinPatience, syncJoinRetry = 15 * time.Minute, 10 * time.Second

// SyncAccountNow exchanges what changed, now. With nothing new it is one small
// request.
func (s *Service) SyncAccountNow(ctx context.Context) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	return s.exchange(ctx, nil, true)
}

// ForgetSyncMailAccount has this device no longer offer to connect email
// (SyncAccount.ToConnect). The other devices keep it.
func (s *Service) ForgetSyncMailAccount(ctx context.Context, email string) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	a := &s.acct
	a.mu.Lock()
	if a.cfg == nil || a.cfg.Revoked {
		a.mu.Unlock()
		return ErrSyncAccountOff
	}
	c := *a.cfg
	if key := emailKey(email); !slices.Contains(c.Unwanted, key) {
		c.Unwanted = append(slices.Clone(c.Unwanted), key)
	}
	err = s.exec(ctx, syncConfigRow(&c))
	if err == nil {
		a.cfg = &c
	}
	a.mu.Unlock()
	if err == nil {
		s.bus.Publish(events.Event{Type: events.SyncAccountChanged})
	}
	return err
}

// ProgramDrafts is how many drafts a program wrote.
type ProgramDrafts struct {
	Program string // Draft.Program, "" for a program that gave no name
	Count   int
}

// ProgramDraftCounts counts the drafts that programs wrote (Draft.FromProgram),
// by the program's name, those with the most first. Drafts in the outbox do
// not count.
func (s *Service) ProgramDraftCounts(ctx context.Context) ([]ProgramDrafts, error) {
	rows, err := s.db.Query(ctx, `SELECT program, count(*) FROM drafts WHERE from_program = 1 AND `+s.accessScope(ctx).drafts("drafts")+`
		AND id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL) GROUP BY program ORDER BY count(*) DESC, program`)
	if err != nil {
		return nil, err
	}
	out := make([]ProgramDrafts, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, ProgramDrafts{Program: store.Str(r[0]), Count: int(store.Int(r[1]))})
	}
	return out, nil
}

// Times of the loop. Variables so tests can shorten them.
var (
	syncLookEvery = 10 * time.Minute        // should something have changed here without a word
	syncSettle    = 1500 * time.Millisecond // a change waits for the next keystroke this long
	syncSettled   = 4 * time.Second         // and no longer than this
	syncRetry     = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute}
)

// hearAccount has the loop look at all that is here, and ask the server, now.
func (s *Service) hearAccount() {
	select {
	case s.acct.hear <- struct{}{}:
	default:
	}
}

// syncRoundEvery is how often the mail accounts' syncs ask the Godwit account
// at most: an app syncs them all at once.
const syncRoundEvery = 10 * time.Second

// hearAccountAgain has the loop ask anew as the window comes to the front,
// when the last answer is some seconds old: the request that waits at the
// server may have died while the device slept, and nothing says so.
func (s *Service) hearAccountAgain() {
	a := &s.acct
	a.mu.Lock()
	old := a.cfg != nil && s.clk().Now().Round(0).Sub(a.round).Abs() > syncRoundEvery
	a.mu.Unlock()
	if old {
		s.hearAccount()
	}
}

// hearAccountSoon exchanges with the account beside an explicit sync, when the
// last time is some seconds ago. wait waits for it, a little.
func (s *Service) hearAccountSoon(ctx context.Context) (wait func()) {
	a := &s.acct
	a.mu.Lock()
	now := s.clk().Now().Round(0)
	due := s.opts.AutoSync && a.cfg != nil && !a.cfg.Revoked && now.Sub(a.round).Abs() > syncRoundEvery && now.Sub(a.asked).Abs() > syncRoundEvery
	if due {
		a.asked = now
	}
	a.mu.Unlock()
	if !due {
		return func() {}
	}
	ctx, end, err := s.begin(context.WithoutCancel(ctx), 0) // it may outlast the call, and not the Service
	if err != nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer end()
		_ = s.exchange(ctx, nil, true) // its problem is the account's to show
	}()
	return func() {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

// touchAccount tells the loop that a draft changed: the interface's own writes
// announce nothing.
func (s *Service) touchAccount() {
	select {
	case s.acct.wake <- struct{}{}:
	default:
	}
}

// startSyncAccount loads the account, and follows it while Godwit runs: what
// changes here goes up within seconds, and a request waits at the server for
// what changes there.
func (s *Service) startSyncAccount(ctx context.Context) {
	if err := s.loadSyncAccount(ctx); err != nil {
		slog.Warn("the Godwit account cannot be read", "err", err)
	}
	if !s.opts.AutoSync && !s.opts.Peer {
		return
	}
	lctx, cancel := context.WithCancel(context.Background())
	s.acct.stop, s.acct.done = cancel, make(chan struct{})
	ch, unsub := s.bus.Subscribe()
	go func() {
		defer close(s.acct.done)
		defer unsub()
		s.followAccount(lctx, ch)
	}()
}

func (s *Service) stopSyncAccount() {
	if s.acct.stop != nil {
		s.acct.stop()
		<-s.acct.done
	}
}

func (s *Service) followAccount(ctx context.Context, changes <-chan events.Event) {
	var (
		kinds   = map[*syncKind]bool{} // to look at
		all     = true
		ask     = true // the server too
		since   time.Time
		settle  = time.NewTimer(0)
		polled  chan error
		endPoll = func() {}
		fails   int
		device  string    // whose request waits at the server
		asked   time.Time // since when
		cut     int       // how many of them in a row ended at once, whatever the exchanges between them do
		often   = time.NewTicker(syncLookEvery)
	)
	defer settle.Stop()
	defer often.Stop()
	defer func() { endPoll() }()
	due := func(wait time.Duration) {
		if since.IsZero() {
			since = time.Now()
		}
		settle.Reset(max(0, min(wait, time.Until(since.Add(syncSettled)))))
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-changes:
			if !ok {
				return
			}
			n := len(kinds)
			for _, k := range syncKinds {
				if ev.Type == events.Dropped || slices.Contains(k.on, ev.Type) {
					kinds[k] = true
				}
			}
			if len(kinds) > n || n > 0 && ev.Type == events.DraftsChanged {
				wait := syncSettle
				if ev.Type == events.OutboxChanged { // the others stop at once
					wait = 0
				}
				due(wait)
			}
			if ev.Type == events.SyncFinished || ev.Type == events.FoldersChanged { // a view may have waited for a folder, a draft for the mail it answers
				if rows, err := s.db.Query(ctx, "SELECT 1 FROM sync_records WHERE applied = 0 AND gone = 0 AND kind = 'view' UNION ALL SELECT 1 FROM drafts d WHERE "+answerArrived+" LIMIT 1"); err == nil && len(rows.Values) > 0 {
					all = true
					due(syncSettle)
				}
			}
		case <-s.acct.wake:
			kinds[draftKind()] = true
			due(syncSettle)
		case <-s.acct.hear:
			endPoll() // it may be another account by now
			polled, all, ask = nil, true, true
			due(0)
		case <-often.C:
			all = true
			due(0)
		case err := <-polled:
			polled = nil
			switch {
			case err == nil:
				ask, cut = true, 0
				due(0)
			case ctx.Err() == nil:
				s.syncFailed(ctx, device, err)
				if time.Since(asked) > syncSettled {
					cut = 0
				}
				ask = true
				since = time.Time{}
				settle.Reset(syncRetry[min(cut, len(syncRetry)-1)])
				fails++
				cut++
			}
		case <-settle.C:
			since = time.Time{}
			if _, _, _, err := s.syncIdentity(); err != nil {
				clear(kinds)
				all, ask = true, true
				endPoll()
				continue
			}
			var look []*syncKind
			if !all {
				for k := range kinds {
					look = append(look, k)
				}
				if look == nil && ask { // only what the server has
					look = []*syncKind{draftKind()}
				}
			}
			clear(kinds)
			var err error
			if all || len(look) > 0 {
				err = s.exchange(ctx, look, ask)
			}
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				all, ask = true, true
				settle.Reset(syncRetry[min(fails, len(syncRetry)-1)])
				fails++
				continue
			}
			all, ask, fails = false, false, 0
		}
		if polled == nil && !ask && fails == 0 {
			if cfg, _, srv, err := s.syncIdentity(); err == nil {
				pctx, cancel := context.WithCancel(ctx)
				endPoll, device, asked = cancel, cfg.Device, time.Now()
				polled = make(chan error, 1)
				go func(out chan<- error) {
					defer cancel()
					for {
						fresh, err := srv.wait(pctx, cfg)
						if err != nil || fresh {
							out <- err
							return
						}
						s.heardFromAccount(pctx)
					}
				}(polled)
			}
		}
	}
}
