package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
)

// ErrGraphConsent: the account's sign-in did not consent to Microsoft Graph's
// mail access (Outlook sign-ins before 2026-11-11 did not). Signing in again
// asks for it; then the account can switch.
var ErrGraphConsent = errors.New("the account's sign-in does not allow Microsoft Graph: sign in again, then switch")

var errNoGraphSwitch = errors.New("only an Outlook account receiving over IMAP with OAuth can switch to Microsoft Graph")

// graphSlot is the provider's Microsoft Graph slot; its Protocol is "" when it has none.
var graphSlot = func(provider string) Server {
	p, _ := auth.ByID(provider)
	e := p.Entry(auth.Graph)
	return Server{Protocol: e.Protocol, Host: e.Host, Port: e.Port, Security: e.Security}
}

// SetGraphSlotForTest makes srv every provider's Graph slot until t ends. Tests only.
func SetGraphSlotForTest(t interface{ Cleanup(func()) }, srv Server) {
	prev := graphSlot
	graphSlot = func(string) Server { return srv }
	t.Cleanup(func() { graphSlot = prev })
}

// SwitchToGraph moves an Outlook account that receives over IMAP with OAuth
// to Microsoft Graph in place: its row, folders, messages, drafts and outbox
// stay. Its stored sign-in must allow Graph's Mail.ReadWrite and Mail.Send
// (ErrGraphConsent otherwise, and nothing changes). Each folder takes the
// Graph folder of its role or else its name; its messages keep their rows,
// shown where they were but at no server location, and the next round finds
// each by Message-ID (mailsync's Adopt); a queued move's source stays too, so
// the message shows where the server has it. Queued changes become conflicts,
// as when an account moves to another server; the outbox sends through Graph.
// A refused sign-in (reauth_required) clears. An account on Graph already is
// returned as it is.
func (s *Service) SwitchToGraph(ctx context.Context, id int64) (Account, error) {
	ctx, end, err := s.begin(ctx, id)
	if err != nil {
		return Account{}, err
	}
	defer end()
	acc, err := s.account(ctx, id)
	if err != nil {
		return Account{}, err
	}
	slot := graphSlot(acc.Provider)
	if acc.Receiving.Protocol == auth.Graph && slot.Protocol == auth.Graph { // switched already: a second click
		return acc, nil
	}
	if acc.Receiving.Auth != AuthOAuth || acc.Receiving.Protocol != auth.IMAP || slot.Protocol != auth.Graph {
		return Account{}, errNoGraphSwitch
	}
	cfg, err := oauthConfig(acc.Provider)
	if err != nil {
		return Account{}, err
	}
	// It reaches the provider's token endpoint and Graph now: audited first (ADR 0003).
	if err := s.auditAPI(ctx, "SwitchToGraph", id, cfg.TokenURL, graphURL(slot)); err != nil {
		return Account{}, err
	}
	g, err := s.graphSwitchGrant(ctx, acc)
	if err != nil {
		return Account{}, err
	}
	recv := newReceiver(slot, acc.Email, func(context.Context) (backend.Credentials, error) {
		return backend.Credentials{Username: acc.Username, Token: g.AccessToken}, nil
	})
	defer recv.Close()
	d, err := recv.Describe(ctx)
	if err != nil {
		return Account{}, fmt.Errorf("sign in to Microsoft Graph: %w", err)
	}
	var listed []backend.Folder
	// Only names no folder: the round lists the hierarchy and syncs none.
	if _, err := recv.Sync(ctx, backend.SyncRequest{Only: []backend.FolderRef{}}, func(p backend.Page) error {
		for _, c := range p.Changes {
			if u, ok := c.(backend.FolderUpdated); ok {
				listed = append(listed, u.Folder)
			}
		}
		return nil
	}); err != nil {
		return Account{}, fmt.Errorf("list Microsoft Graph folders: %w", err)
	}

	unlock, err := s.lockAccount(ctx, id) // no sync or download is using the IMAP locations meanwhile
	if err != nil {
		return Account{}, err
	}
	defer unlock()
	repoint, err := s.graphFolders(ctx, id, listed)
	if err != nil {
		return Account{}, err
	}
	// The queued moves end as conflicts: each one's unconfirmed destination
	// goes and the message shows where IMAP has it, as settle would, before the
	// IMAP refs go.
	stmts := append(repoint,
		sqlite.Statement{SQL: `DELETE FROM message_locations WHERE server_ref IS NULL
			AND folder_id IN (SELECT id FROM folders WHERE account_id = ?1 AND server_ref IS NOT NULL)
			AND EXISTS (SELECT 1 FROM message_locations c WHERE c.message_id = message_locations.message_id AND c.server_ref IS NOT NULL)`, Args: []any{id}},
		sqlite.Statement{SQL: `UPDATE message_locations SET shown = 1, entered_at = unixepoch() WHERE server_ref IS NOT NULL AND NOT shown
			AND message_id IN (SELECT id FROM messages WHERE account_id = ?1)
			AND NOT EXISTS (SELECT 1 FROM message_locations c WHERE c.message_id = message_locations.message_id AND c.shown)`, Args: []any{id}})
	stmts = append(stmts, forgetServer(id, "the account moved to Microsoft Graph, so a change queued for IMAP was not applied", "1")...)
	stmts = append(stmts, sqlite.Statement{SQL: `UPDATE accounts SET recv_protocol = ?, send_protocol = ?,
		recv_host = ?, recv_port = ?, recv_security = ?, recv_path = ?, send_host = ?, send_port = ?, send_security = ?,
		features = ?, receive_only = 0, status = 'ok', status_detail = '', smtp_reauth = 0 WHERE id = ?`,
		Args: []any{auth.Graph, auth.Graph, slot.Host, slot.Port, string(slot.Security), slot.Path, slot.Host, slot.Port, string(slot.Security),
			encodeFeatures(d), id}})
	// Under credMu, like credentialsUpdated: IMAP refusals still in flight are
	// stale and cannot undo the cleared status. The Graph token is the current one.
	s.tokMu.Lock()
	s.credMu.Lock()
	if _, err = s.db.Transaction(ctx, stmts); err == nil {
		s.newCredentials(id, &g)
	}
	s.credMu.Unlock()
	s.tokMu.Unlock()
	if err != nil {
		return Account{}, err
	}
	s.accountsChanged(id)
	s.bus.Publish(events.Event{Type: events.MessagesChanged, AccountID: id})
	s.redialWorker(id)
	return s.account(ctx, id)
}

// graphSwitchGrant trades acc's refresh token for a Graph token with
// Mail.ReadWrite and Mail.Send, under the refresh lock, as accessToken: a
// rotated refresh token is saved. A grant without them, or a refusal, is
// ErrGraphConsent.
func (s *Service) graphSwitchGrant(ctx context.Context, acc Account) (auth.Grant, error) {
	sem := s.refreshLock(acc.ID)
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return auth.Grant{}, ctx.Err()
	}
	s.credMu.Lock()
	ver := s.credVer[acc.ID]
	s.credMu.Unlock()
	rt, cfg, err := s.refreshCredentials(ctx, acc, ver)
	if err != nil {
		return auth.Grant{}, err
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	g, err := graphAccountGrant(rctx, cfg, rt)
	cancel()
	if errors.Is(err, backend.ErrAuthFailed) || errors.Is(err, errNoGraphRead) {
		return auth.Grant{}, fmt.Errorf("%w: %w", ErrGraphConsent, err)
	}
	if err != nil {
		return auth.Grant{}, err
	}
	if err := s.saveRotated(ctx, acc.ID, g); err != nil {
		return auth.Grant{}, err
	}
	return g, nil
}

// graphFolders re-points the account's server folders at the listed Graph
// folders: each takes the one of its role, or else of its name (its path with
// / between levels, in any case). Graph lists its folders by id, so a folder
// left without one is gone at the next round, as on any server.
func (s *Service) graphFolders(ctx context.Context, id int64, listed []backend.Folder) ([]sqlite.Statement, error) {
	r, err := s.db.Query(ctx, "SELECT id, name, delim, role FROM folders WHERE account_id = ? AND server_ref IS NOT NULL ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	taken := map[backend.FolderRef]bool{}
	pick := func(match func(backend.Folder) bool) backend.FolderRef {
		for _, f := range listed {
			if !taken[f.Ref] && match(f) {
				taken[f.Ref] = true
				return f.Ref
			}
		}
		return ""
	}
	var stmts []sqlite.Statement
	var byName [][]any
	for _, v := range r.Values {
		if role := backend.Role(store.Str(v[3])); role != "" {
			if ref := pick(func(f backend.Folder) bool { return f.Role == role }); ref != "" {
				stmts = append(stmts, sqlite.Statement{SQL: "UPDATE folders SET server_ref = ? WHERE id = ?", Args: []any{string(ref), v[0]}})
				continue
			}
		}
		byName = append(byName, v) // after every role: a name never takes a role's folder
	}
	for _, v := range byName {
		name := store.Str(v[1])
		if d := store.Str(v[2]); d != "" && d != "/" {
			name = strings.ReplaceAll(name, d, "/")
		}
		if ref := pick(func(f backend.Folder) bool { return strings.EqualFold(f.Name, name) }); ref != "" {
			stmts = append(stmts, sqlite.Statement{SQL: "UPDATE folders SET server_ref = ? WHERE id = ?", Args: []any{string(ref), v[0]}})
		}
	}
	return stmts, nil
}
