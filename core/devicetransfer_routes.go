package core

// How the user's other devices reach an account that only this computer does
// (DeviceRoute), and the relay that tells a phone about new mail (PushRelay).
// Both are set here and handed over by a device transfer (ADR 0074).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/store"
	"github.com/zalando/go-keyring"
)

// apply is ea as r's devices sign in to it.
func (r *DeviceRoute) apply(ea ExportedAccount) ExportedAccount {
	to := func(e ExportedServer, sv Server) ExportedServer { // the protocol and the sign-in stay the account's
		e.Host, e.Port, e.Security, e.Path = sv.Host, sv.Port, sv.Security, sv.Path
		return e
	}
	ea.Receiving = to(ea.Receiving, r.Receiving)
	if sendsViaReceiving(ea.Receiving.Protocol) {
		ea.Sending = ea.Receiving
	} else {
		ea.Sending = to(ea.Sending, r.Sending)
	}
	if r.Username != "" {
		ea.Username, ea.SendUsername = r.Username, ""
	}
	if r.PasswordSet {
		ea.SendUsername = "" // the account's own went with its own password
	}
	ea.SendUsername = cmp.Or(r.SendUsername, ea.SendUsername)
	return ea
}

// deviceRoutes are the stored routes by account.
func (s *Service) deviceRoutes(ctx context.Context) (map[int64]*DeviceRoute, error) {
	rows, err := s.db.Query(ctx, `SELECT account_id, recv_host, recv_port, recv_security, recv_path, send_host, send_port, send_security,
		username, send_username, password_set FROM device_routes`)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*DeviceRoute, len(rows.Values))
	for _, r := range rows.Values {
		out[store.Int(r[0])] = &DeviceRoute{AccountID: store.Int(r[0]),
			Receiving: Server{Host: store.Str(r[1]), Port: int(store.Int(r[2])), Security: Security(store.Str(r[3])), Path: store.Str(r[4])},
			Sending:   Server{Host: store.Str(r[5]), Port: int(store.Int(r[6])), Security: Security(store.Str(r[7]))},
			Username:  store.Str(r[8]), SendUsername: store.Str(r[9]), PasswordSet: store.Int(r[10]) != 0}
	}
	return out, nil
}

// DeviceRoutes are the routes the user set.
func (s *Service) DeviceRoutes(ctx context.Context) ([]DeviceRoute, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	routes, err := s.deviceRoutes(ctx)
	if err != nil {
		return nil, err
	}
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := []DeviceRoute{}
	for _, acc := range accs { // in the user's order
		if r := routes[acc.ID]; r != nil {
			r.Receiving.Protocol, r.Receiving.Auth = acc.Receiving.Protocol, acc.Receiving.Auth
			r.Sending.Protocol, r.Sending.Auth = acc.Sending.Protocol, acc.Sending.Auth
			out = append(out, *r)
		}
	}
	return out, nil
}

// ErrDeviceRoute refuses a route no other device could use: a server on this
// computer, one without TLS, or an account that signs in with OAuth.
var ErrDeviceRoute = errors.New("a route needs a server that other devices reach, with TLS")

// SetDeviceRoute sets r's account's route; one with no host removes it. The
// route is not tried: this computer may not reach it. The servers' protocols
// and sign-ins are the account's. A route no other device could use is
// ErrDeviceRoute.
func (s *Service) SetDeviceRoute(ctx context.Context, r DeviceRoute) error {
	ctx, end, err := s.begin(ctx, r.AccountID)
	if err != nil {
		return err
	}
	defer end()
	acc, err := s.account(ctx, r.AccountID)
	if err != nil {
		return err
	}
	if acc.Kind == KindLocalArchive {
		return ErrLocalArchive
	}
	s.devices.routeMu.Lock()
	defer s.devices.routeMu.Unlock()
	routes, err := s.deviceRoutes(ctx)
	if err != nil {
		return err
	}
	var stored DeviceRoute
	if p := routes[acc.ID]; p != nil {
		stored = *p
	}
	user := s.routeUser(acc.ID)
	r.Receiving.Host, r.Sending.Host = strings.TrimSpace(r.Receiving.Host), strings.TrimSpace(r.Sending.Host)
	r.Username, r.SendUsername = strings.TrimSpace(r.Username), strings.TrimSpace(r.SendUsername)
	if r.Receiving.Host == "" {
		if err := s.exec(ctx, sqlite.Statement{SQL: "DELETE FROM device_routes WHERE account_id = ?", Args: []any{acc.ID}}); err != nil {
			return err
		}
		return deleteSecret(user)
	}
	if acc.AuthType == AuthOAuth {
		return fmt.Errorf("%w: the account signs in with OAuth", ErrDeviceRoute)
	}
	if sendsViaReceiving(acc.Receiving.Protocol) {
		r.Sending = Server{}
	}
	keep := r.Password == "" && r.PasswordSet && stored.PasswordSet
	r.PasswordSet = r.Password != "" || keep
	ea, _, err := cleanExportedAccount(r.apply(exportedAccount(acc)))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeviceRoute, err)
	}
	for _, sv := range []ExportedServer{ea.Receiving, ea.Sending} {
		if deviceLoopback(sv.Host) || sv.Security == SecurityNone {
			return ErrDeviceRoute
		}
	}
	// The password goes there later, from another device (ADR 0003).
	if err := s.auditAPI(ctx, "SetDeviceRoute", acc.ID, ea.Receiving.Host, ea.Sending.Host); err != nil {
		return err
	}
	row := sqlite.Statement{SQL: `INSERT OR REPLACE INTO device_routes(account_id, recv_host, recv_port, recv_security, recv_path,
		send_host, send_port, send_security, username, send_username, password_set) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		Args: []any{acc.ID, r.Receiving.Host, r.Receiving.Port, string(r.Receiving.Security), r.Receiving.Path,
			r.Sending.Host, r.Sending.Port, string(r.Sending.Security), r.Username, r.SendUsername, b2i(r.PasswordSet)}}
	return s.writeSecret(user, r.Password, keep, func() error { return s.exec(ctx, row) })
}

// writeSecret puts secret in the keychain as user, or with "" deletes the one
// there unless keep, and runs write, the row that goes with it. When either
// fails the keychain is as it was.
func (s *Service) writeSecret(user, secret string, keep bool, write func() error) error {
	if keep {
		return write()
	}
	prev, err := keychainGet(user)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	had := err == nil
	if secret != "" {
		err = keychainSet(user, secret)
	} else {
		err = deleteSecret(user)
	}
	if err != nil {
		return fmt.Errorf("save the password to keychain: %w", err)
	}
	if err := write(); err != nil {
		if had {
			return errors.Join(err, keychainSet(user, prev))
		}
		return errors.Join(err, deleteSecret(user))
	}
	return nil
}

// deleteSecret deletes user's keychain entry; a missing one is fine.
func deleteSecret(user string) error {
	if err := keychainDelete(user); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}

// ErrPushRelay is a push relay whose address is not an https URL, or that
// has no key.
var ErrPushRelay = errors.New("the push relay needs an https address and a key")

// pushRelayUser is the keychain entry of the push relay's key.
func (s *Service) pushRelayUser() string { return s.installID + "/push-relay" }

func (s *Service) pushRelay(ctx context.Context) (PushRelay, error) {
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = 'push_relay'")
	if err != nil || len(rows.Values) == 0 {
		return PushRelay{}, err
	}
	var row struct{ URL string }
	if err := json.Unmarshal([]byte(store.Str(rows.Values[0][0])), &row); err != nil {
		return PushRelay{}, fmt.Errorf("push relay settings: %w", err)
	}
	key, err := keychainGet(s.pushRelayUser())
	if errors.Is(err, keyring.ErrNotFound) {
		return PushRelay{}, nil // useless without its key: as if there were none
	}
	if err != nil {
		return PushRelay{}, err
	}
	return PushRelay{URL: row.URL, Key: key}, nil
}

// PushRelay is the relay this device knows, zero for none.
func (s *Service) PushRelay(ctx context.Context) (PushRelay, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return PushRelay{}, err
	}
	defer end()
	return s.pushRelay(ctx)
}

// SetPushRelay saves the relay, its key in the keychain; a zero one forgets
// it. An address that is not https, or no key, is ErrPushRelay.
func (s *Service) SetPushRelay(ctx context.Context, r PushRelay) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	if r == (PushRelay{}) {
		s.devices.routeMu.Lock()
		defer s.devices.routeMu.Unlock()
		if err := s.exec(ctx, sqlite.Statement{SQL: "DELETE FROM settings WHERE key = 'push_relay'"}); err != nil {
			return err
		}
		err := deleteSecret(s.pushRelayUser())
		if err == nil { // or an exchange that cannot would wake the next
			s.hearAccount()
		}
		return err
	}
	if r, err = cleanPushRelay(r); err != nil {
		return err
	}
	if err := s.auditAPI(ctx, "SetPushRelay", 0, r.URL); err != nil {
		return err
	}
	return s.savePushRelay(ctx, r)
}

func cleanPushRelay(r PushRelay) (PushRelay, error) {
	r.URL, r.Key = strings.TrimRight(strings.TrimSpace(r.URL), "/"), strings.TrimSpace(r.Key)
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		r.Key == "" || strings.ContainsAny(r.Key, " \t\r\n") {
		return PushRelay{}, ErrPushRelay
	}
	return r, nil
}

func (s *Service) savePushRelay(ctx context.Context, r PushRelay) error {
	r, err := cleanPushRelay(r)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(struct{ URL string }{r.URL})
	s.devices.routeMu.Lock()
	defer s.devices.routeMu.Unlock()
	err = s.writeSecret(s.pushRelayUser(), r.Key, false, func() error {
		return s.exec(ctx, sqlite.Statement{SQL: `INSERT INTO settings(key, value) VALUES ('push_relay', ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{string(b)}})
	})
	if err == nil {
		s.hearAccount()
	}
	return err
}
