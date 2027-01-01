package core

// What travels between the user's devices, and how each kind is put in place.
// The mappings are those of a set-up code (devicetransfer_payload.go). What
// another thing is named by is the name of its record, never a row's id.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

const (
	kindSignature = "signature"
	kindAccount   = "account"
	kindIdentity  = "identity"
	kindLabel     = "label"
	kindView      = "view"
	kindOrder     = "order"
	kindSetting   = "setting"
	kindSender    = "sender"
	kindServer    = "server"
	kindProfile   = "profile" // what the user told Wit about an account
	kindCopies    = "copies"  // the device that keeps an account's drafts on its mail server
	kindDraft     = "draft"
)

// syncKinds, in the order they are put in place.
var syncKinds []*syncKind

func init() { // a literal would refer to itself
	syncKinds = []*syncKind{
		{name: kindSignature, scope: scopeShared, on: []string{events.SignaturesChanged}, list: listSyncSignatures, put: putSyncSignatures},
		{name: kindAccount, scope: scopeShared, on: []string{events.AccountsChanged, events.SignaturesChanged}, list: listSyncAccounts, put: putSyncAccounts,
			away: func(*syncRound, *syncRow) bool { return true }}, // removed from this device, which the others keep
		{name: kindIdentity, scope: scopeShared, on: []string{events.IdentitiesChanged, events.SignaturesChanged, events.AccountsChanged}, list: listSyncIdentities, put: putSyncIdentities, away: accountAway},
		{name: kindLabel, scope: scopePrivate, on: []string{events.LabelsChanged}, list: listSyncLabels, put: putSyncLabels},
		{name: kindView, scope: scopePrivate, on: []string{events.LabelsChanged, events.AccountsChanged}, list: listSyncViews, put: putSyncViews},
		{name: kindOrder, scope: scopePrivate, on: []string{events.LabelsChanged, events.AccountsChanged}, list: listSyncOrders, put: putSyncOrders},
		{name: kindSetting, scope: scopePrivate, on: []string{events.SettingsChanged}, list: listSyncSettings, put: putSyncSettings},
		{name: kindSender, scope: scopePrivate, on: []string{events.SettingsChanged}, list: listSyncSenders, put: putSyncSenders},
		{name: kindServer, scope: scopePrivate, list: listSyncServers, put: putSyncServers},
		{name: kindProfile, scope: scopePrivate, on: []string{events.AccountsChanged}, list: listSyncProfiles, put: putSyncProfiles, away: accountAway},
		{name: kindCopies, scope: scopeShared, on: []string{events.AccountsChanged}, list: listSyncCopies, put: putSyncCopies, away: accountAway},
		{name: kindDraft, scope: scopeShared, on: []string{events.DraftsChanged, events.OutboxChanged, events.AccountsChanged}, list: listSyncDrafts, put: putSyncDrafts, away: accountAway, settle: settleSyncDraft},
	}
}

// syncKey is what data of a kind is known by (syncItem.key), for the kinds
// whose things have a row.
func syncKey(kind string, data json.RawMessage) string {
	switch kind {
	case kindSignature:
		return foldName(syncData[deviceSignature](data).Name)
	case kindAccount:
		return emailKey(syncData[syncMailAccount](data).Email)
	case kindIdentity:
		return syncData[syncIdentity](data).key()
	case kindLabel:
		return labelKey(syncData[deviceLabel](data))
	case kindView:
		return foldName(syncData[syncView](data).Name)
	}
	return ""
}

func foldName(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

func syncData[T any](raw json.RawMessage) (v T) { _ = json.Unmarshal(raw, &v); return v }

// syncThing is v as an item.
func syncThing(local int64, key string, v any) *syncItem {
	b, err := json.Marshal(v)
	return &syncItem{local: local, key: key, data: b, hash: syncHash(b), unsaid: err != nil}
}

// inAccount is what a thing says of the mail account it belongs to.
type inAccount struct {
	Account string `json:"account"`
}

// accountAway: the thing went with its mail account, which this device no
// longer has; the others keep both.
func accountAway(r *syncRound, row *syncRow) bool {
	if row.env == nil {
		return false
	}
	email := syncData[inAccount](row.env.Data).Account
	return email != "" && r.emails[emailKey(email)] == 0
}

// doubled gives two things of one key keys of their own.
func doubled(items []*syncItem) []*syncItem {
	n := map[string]int{}
	for _, it := range items {
		if n[it.key]++; n[it.key] > 1 {
			it.key += "#" + strconv.Itoa(n[it.key])
		}
	}
	return items
}

// each puts the changes in place one by one. One that this device cannot take
// waits, and does not stop the rest.
func each(changes []*syncChange, put func(*syncChange) (bool, error)) error {
	for _, ch := range changes {
		done, err := put(ch)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrClosed) {
			return err
		}
		if err != nil {
			slog.Warn("something of the Godwit account cannot be put in place", "kind", ch.row.kind, "err", err)
		}
		ch.done = done && err == nil
	}
	return nil
}

// anyDone is whether there is something to announce: what only waits must not
// wake the loop, which would look at it again, for ever.
func anyDone(changes []*syncChange) bool {
	return slices.ContainsFunc(changes, func(ch *syncChange) bool { return ch.done })
}

func (r *syncRound) exec(ctx context.Context, stmts ...sqlite.Statement) ([]sqlite.Result, error) {
	return r.s.db.Transaction(ctx, stmts)
}

// Signatures.

func listSyncSignatures(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	sigs, err := r.s.ListSignatures(ctx)
	if err != nil {
		return nil, err
	}
	var out []*syncItem
	for _, sig := range sigs {
		html, err := r.s.portableSignature(ctx, sig.HTML)
		if err != nil {
			return nil, err
		}
		out = append(out, syncThing(sig.ID, foldName(sig.Name), deviceSignature{Name: sig.Name, HTML: html}))
	}
	return doubled(out), nil
}

func putSyncSignatures(ctx context.Context, r *syncRound, changes []*syncChange) error {
	s := r.s
	s.sigMu.Lock()
	defer s.sigMu.Unlock()
	err := each(changes, func(ch *syncChange) (bool, error) {
		id := ch.row.local
		if ch.row.gone {
			_, err := r.exec(ctx, sqlite.Statement{SQL: "UPDATE accounts SET signature_id = NULL WHERE signature_id = ?", Args: []any{id}},
				sqlite.Statement{SQL: "DELETE FROM signatures WHERE id = ?", Args: []any{id}}, unusedSignatureImages)
			return true, err
		}
		in := syncData[deviceSignature](ch.row.env.Data)
		name, err := cleanSignatureName(in.Name)
		if err != nil {
			name = "Signature"
		}
		stmts := []sqlite.Statement{{SQL: "UPDATE signatures SET name = ? WHERE id = ?", Args: []any{name, id}}}
		if id == 0 {
			rows, err := s.db.Query(ctx, `SELECT max(COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'signatures'), 0), COALESCE((SELECT max(id) FROM signatures), 0)) + 1`)
			if err != nil {
				return false, err
			}
			id = store.Int(rows.Values[0][0])
			stmts = []sqlite.Statement{{SQL: "INSERT INTO signatures(id, name) VALUES (?, ?)", Args: []any{id, name}}}
		}
		w, err := s.signatureWrite(ctx, id, in.HTML)
		if err != nil {
			return false, err
		}
		if _, err := r.exec(ctx, append(stmts, w...)...); err != nil {
			return false, err
		}
		ch.row.local = id
		return true, nil
	})
	if anyDone(changes) {
		s.bus.Publish(events.Event{Type: events.SignaturesChanged})
	}
	return err
}

// Mail accounts, without their servers or how to sign in: those belong to the
// device, and a password never travels.

type syncMailAccount struct {
	Email         string `json:"email"`
	Name          string `json:"name,omitempty"`
	Alias         string `json:"alias,omitempty"`
	Provider      string `json:"provider,omitempty"`
	ReceiveOnly   bool   `json:"receive_only,omitempty"`
	Icon          string `json:"icon,omitempty"`
	IconImage     []byte `json:"icon_image,omitempty"`
	ComposeFormat string `json:"compose_format,omitempty"`
	Parent        string `json:"parent,omitempty"`
	Signature     string `json:"signature,omitempty"`
}

func listSyncAccounts(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	accs, err := r.s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	emails := map[int64]string{}
	for _, a := range accs {
		emails[a.ID] = a.Email
	}
	var out []*syncItem
	for _, a := range accs {
		if a.Kind == KindLocalArchive {
			continue
		}
		in := syncMailAccount{Email: a.Email, Name: a.Name, Alias: a.Alias, Provider: a.Provider, ReceiveOnly: a.ReceiveOnly, ComposeFormat: a.ComposeFormat, Parent: emails[a.ParentID]}
		if in.Signature, err = r.ref(ctx, kindSignature, a.SignatureID); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(a.Icon, "image:") {
			in.Icon = a.Icon
		} else if img, err := r.s.AccountIcon(ctx, a.ID); err == nil && len(img.Data) <= deviceIconMax {
			in.IconImage = img.Data
		}
		out = append(out, syncThing(a.ID, emailKey(a.Email), in))
	}
	return out, nil
}

// withParent is data, a mail account's, still under the one that row's record
// has it grouped with when that one is not connected here: this device cannot
// show the group, and nobody ended it.
func (r *syncRound) withParent(row *syncRow, data json.RawMessage) json.RawMessage {
	in := syncData[syncMailAccount](data)
	if row.env == nil || row.gone || in.Parent != "" {
		return data
	}
	in.Parent = syncData[syncMailAccount](row.env.Data).Parent
	if in.Parent == "" || r.emails[emailKey(in.Parent)] != 0 {
		return data
	}
	b, err := json.Marshal(in)
	if err != nil {
		return data
	}
	return b
}

func putSyncAccounts(ctx context.Context, r *syncRound, changes []*syncChange) error {
	s, moved := r.s, false
	err := each(changes, func(ch *syncChange) (bool, error) {
		id := ch.row.local
		if ch.row.gone { // no device has it any more; this one keeps its mail
			if id != 0 && s.opts.Peer {
				moved = true
				return true, s.exec(ctx, sqlite.Statement{SQL: "DELETE FROM accounts WHERE id = ?", Args: []any{id}})
			}
			return true, nil
		}
		in := syncData[syncMailAccount](ch.row.env.Data)
		if id == 0 {
			if !s.opts.Peer {
				return false, nil // ToConnect, until the user does
			}
			if _, err := s.db.Execute(ctx, `INSERT INTO accounts(email, name, provider, username, status, created_at, recv_protocol, send_protocol, receive_only, is_default, position)
				SELECT ?, '', ?, '', 'ok', ?, 'imap', 'smtp', ?, NOT EXISTS (SELECT 1 FROM accounts), (`+nextListPosition+`)`, in.Email, in.Provider, time.Now().Unix(), b2i(in.ReceiveOnly)); err != nil {
				return false, err
			}
			rows, err := s.db.Query(ctx, "SELECT id FROM accounts WHERE email = ?", in.Email)
			if err != nil || len(rows.Values) == 0 {
				return false, err
			}
			id = store.Int(rows.Values[0][0])
			ch.row.local, r.emails[emailKey(in.Email)] = id, id
		}
		sig, ok, err := r.local(ctx, kindSignature, in.Signature)
		if err != nil || !ok {
			return false, err
		}
		acc, err := s.account(ctx, id)
		if err != nil {
			return false, err
		}
		if !draftFormats[in.ComposeFormat] {
			in.ComposeFormat = ""
		}
		stmts := []sqlite.Statement{{SQL: "UPDATE accounts SET name = ?, alias = ?, compose_format = ?, signature_id = ? WHERE id = ?",
			Args: []any{in.Name, in.Alias, in.ComposeFormat, nullID(sig), id}}}
		if ct, err := accountIconType(in.IconImage); err == nil {
			if img, err := s.AccountIcon(ctx, id); err != nil || !bytes.Equal(img.Data, in.IconImage) {
				stmts = append(stmts, sqlite.Statement{SQL: "UPDATE accounts SET icon = ? WHERE id = ?", Args: []any{"image:" + strconv.FormatInt(time.Now().UnixNano(), 36), id}},
					sqlite.Statement{SQL: "INSERT OR REPLACE INTO account_icons(account_id, content_type, data) VALUES (?, ?, ?)", Args: []any{id, ct, in.IconImage}})
			}
		} else if validAccountIcon(in.Icon) && in.Icon != acc.Icon {
			stmts = append(stmts, sqlite.Statement{SQL: "UPDATE accounts SET icon = ? WHERE id = ?", Args: []any{in.Icon, id}},
				sqlite.Statement{SQL: "DELETE FROM account_icons WHERE account_id = ?", Args: []any{id}})
		}
		s.parentMu.Lock()
		defer s.parentMu.Unlock()
		if parent := r.emails[emailKey(in.Parent)]; parent != acc.ParentID && (parent != 0 || in.Parent == "") {
			if parent == 0 || s.checkParent(ctx, Account{ID: id}, parent) == nil {
				stmts = append(stmts, sqlite.Statement{SQL: "UPDATE accounts SET parent_id = ? WHERE id = ?", Args: []any{nullID(parent), id}})
			}
		}
		moved = true
		_, err = r.exec(ctx, stmts...)
		return true, err
	})
	if moved {
		s.accountsChanged(0)
	}
	return err
}

// Identities.

type syncIdentity struct {
	Account   string `json:"account"`
	Name      string `json:"name,omitempty"`
	Email     string `json:"email"`
	ReplyTo   string `json:"reply_to,omitempty"`
	Signature string `json:"signature,omitempty"`
	IsDefault bool   `json:"is_default,omitempty"`
	Mailbox   string `json:"mailbox,omitempty"`
}

func (i syncIdentity) key() string {
	return emailKey(i.Account) + "\n" + mail.AddrKey(i.Email) + "\n" + i.Name
}

func listSyncIdentities(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	ids, err := r.s.ListIdentities(ctx, 0)
	if err != nil {
		return nil, err
	}
	emails := map[int64]string{}
	for e, id := range r.emails {
		emails[id] = e
	}
	var out []*syncItem
	for _, i := range ids {
		in := syncIdentity{Account: emails[i.AccountID], Name: i.Name, Email: i.Email, ReplyTo: i.ReplyTo, IsDefault: i.IsDefault, Mailbox: i.Mailbox}
		if in.Signature, err = r.ref(ctx, kindSignature, i.SignatureID); err != nil {
			return nil, err
		}
		it := syncThing(i.ID, in.key(), in)
		it.unsaid = in.Account == ""
		out = append(out, it)
	}
	return out, nil
}

func putSyncIdentities(ctx context.Context, r *syncRound, changes []*syncChange) error {
	s := r.s
	s.identityMu.Lock()
	defer s.identityMu.Unlock()
	return each(changes, func(ch *syncChange) (bool, error) {
		id := ch.row.local
		if ch.row.gone {
			if id == 0 {
				return true, nil
			}
			cur, err := s.identity(ctx, id, 0)
			if errors.Is(err, ErrIdentityNotFound) {
				return true, nil
			} else if err != nil {
				return false, err
			}
			s.editMu.Lock()
			defer s.editMu.Unlock()
			return true, s.identityWrite(ctx, cur.AccountID, id, false, []sqlite.Statement{invalidateIdentityDrafts(id), {SQL: "DELETE FROM identities WHERE id = ?", Args: []any{id}}})
		}
		in := syncData[syncIdentity](ch.row.env.Data)
		account := r.emails[emailKey(in.Account)]
		sig, ok, err := r.local(ctx, kindSignature, in.Signature)
		if err != nil || !ok || account == 0 {
			return false, err
		}
		clean, err := s.cleanIdentity(ctx, IdentityInput{Name: in.Name, Email: in.Email, ReplyTo: in.ReplyTo, SignatureID: sig, IsDefault: in.IsDefault, Mailbox: in.Mailbox})
		if err != nil {
			return false, err
		}
		twin, err := r.identityTwin(ctx, account, id, clean, changes)
		if err != nil {
			return false, err
		}
		if twin != nil && !twin.leaves && twin.record != "" && twin.record < ch.row.id { // that one stays, on every device
			ch.dropped = true
			if id == 0 {
				return true, nil
			}
			stmts := twin.takes(id, twin.ID)
			if clean.IsDefault {
				stmts = append(stmts, sqlite.Statement{SQL: "UPDATE identities SET is_default = 1 WHERE id = ?", Args: []any{twin.ID}})
			}
			return true, s.identityWrite(ctx, account, twin.ID, clean.IsDefault, stmts)
		}
		stmt := sqlite.Statement{SQL: "UPDATE identities SET name = ?, email = ?, reply_to = ?, signature_id = ?, is_default = ?, mailbox = ? WHERE id = ?",
			Args: []any{clean.Name, clean.Email, clean.ReplyTo, nullID(sig), b2i(clean.IsDefault), clean.Mailbox, id}}
		if id == 0 {
			rows, err := s.db.Query(ctx, `SELECT max(COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'identities'), 0), COALESCE((SELECT max(id) FROM identities), 0)) + 1`)
			if err != nil {
				return false, err
			}
			id = store.Int(rows.Values[0][0])
			stmt = sqlite.Statement{SQL: "INSERT INTO identities(id, account_id, name, email, reply_to, signature_id, is_default, mailbox) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
				Args: []any{id, account, clean.Name, clean.Email, clean.ReplyTo, nullID(sig), b2i(clean.IsDefault), clean.Mailbox}}
		}
		stmts := []sqlite.Statement{stmt}
		if twin != nil { // no two rows may say the same, not even for a moment
			stmts = []sqlite.Statement{{SQL: "UPDATE identities SET name = name || ' ' || id WHERE id = ?", Args: []any{twin.ID}}, stmt}
			if !twin.leaves {
				stmts = append(stmts, twin.takes(twin.ID, id)...)
			}
		}
		if ch.row.local != 0 { // as UpdateIdentity: who approves a draft saw the address it had
			cur, err := s.identity(ctx, id, 0)
			if err != nil {
				return false, err
			}
			if cur.Email != clean.Email {
				s.editMu.Lock()
				defer s.editMu.Unlock()
				stmts = append(stmts, invalidateIdentityDrafts(id))
			}
		}
		if err := s.identityWrite(ctx, account, id, clean.IsDefault, stmts); err != nil {
			return false, err
		}
		if twin != nil && !twin.leaves {
			if o := putBefore(changes, twin.ID); o != nil {
				o.dropped = true
			}
		}
		ch.row.local = id
		return true, nil
	})
}

// identityTwin is an identity here with in's name and address, which an
// account has once: two devices each gave them to another one.
type identityTwin struct {
	Identity
	record string // "" for one that no record tells of yet
	leaves bool   // it gets another name, or goes, with the same changes
}

// identityTwin finds the twin of identity id, nil for none.
func (r *syncRound) identityTwin(ctx context.Context, account, id int64, in IdentityInput, changes []*syncChange) (*identityTwin, error) {
	l, err := r.s.ListIdentities(ctx, account)
	if err != nil {
		return nil, err
	}
	for _, i := range l {
		if i.ID == id || i.Name != in.Name || mail.AddrKey(i.Email) != mail.AddrKey(in.Email) {
			continue
		}
		leaves := slices.ContainsFunc(changes, func(o *syncChange) bool {
			if o.done || o.row.local != i.ID {
				return false
			}
			next := syncData[syncIdentity](o.row.env.Data)
			return o.row.gone || next.Name != i.Name || mail.AddrKey(next.Email) != mail.AddrKey(i.Email)
		})
		record, err := r.ref(ctx, kindIdentity, i.ID)
		return &identityTwin{i, record, leaves}, err
	}
	return nil, nil
}

// takes gives the drafts of one of the two to the other, which stays.
func (*identityTwin) takes(from, to int64) []sqlite.Statement {
	return []sqlite.Statement{{SQL: "UPDATE drafts SET identity_id = ? WHERE identity_id = ?", Args: []any{to, from}}, {SQL: "DELETE FROM identities WHERE id = ?", Args: []any{from}}}
}

// Labels.

// labelKey is what a label is known by: its slug where that is the same on
// every device, else its name.
func labelKey(l deviceLabel) string {
	if l.Slug != "" {
		return "slug\n" + l.Slug
	}
	return foldName(l.Name)
}

func listSyncLabels(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	rows, err := r.s.db.Query(ctx, "SELECT id, slug, name, description, color, icon, builtin FROM labels ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	var out []*syncItem
	for _, v := range rows.Values {
		l := deviceLabel{Slug: store.Str(v[1]), Name: store.Str(v[2]), Description: store.Str(v[3]), Color: store.Str(v[4]), Icon: store.Str(v[5]), Builtin: store.Int(v[6]) != 0}
		if !sharedSlug(l.Slug) {
			l.Slug = ""
		}
		it := syncThing(store.Int(v[0]), labelKey(l), l)
		it.seed = l.Builtin
		out = append(out, it)
	}
	return doubled(out), nil
}

func putSyncLabels(ctx context.Context, r *syncRound, changes []*syncChange) error {
	s := r.s
	s.labelsMu.Lock()
	defer s.labelsMu.Unlock()
	err := each(changes, func(ch *syncChange) (bool, error) {
		id := ch.row.local
		if ch.row.gone {
			if id == 0 {
				return true, nil
			}
			if err := s.pushLabelKeyword(ctx, nil, id, false); err != nil { // as DeleteLabel
				return false, err
			}
			return true, s.exec(ctx, sqlite.Statement{SQL: "DELETE FROM labels WHERE id = ?", Args: []any{id}})
		}
		in := syncData[deviceLabel](ch.row.env.Data)
		clean, err := s.cleanLabel(ctx, LabelInput{Name: in.Name, Description: in.Description, Color: in.Color, Icon: in.Icon}, id)
		if errors.Is(err, ErrLabelExists) {
			// Two labels got one name on two devices. The one whose record's
			// id is later steps aside, and the others are told its new name.
			if clean, err = r.labelAside(ctx, ch, clean, changes); err != nil {
				return false, err
			}
		}
		if err != nil {
			return false, err
		}
		args := []any{clean.Name, clean.Description, clean.Color, clean.Icon}
		if id != 0 {
			return true, s.exec(ctx, sqlite.Statement{SQL: "UPDATE labels SET name = ?, description = ?, color = ?, icon = ? WHERE id = ?", Args: append(args, id)})
		}
		slug := in.Slug
		if slug == "" || !sharedSlug(slug) {
			slug = "tmp-" + ch.row.id
		}
		res, err := r.exec(ctx, sqlite.Statement{SQL: `INSERT INTO labels(slug, name, description, color, icon, builtin, position)
			VALUES (?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position) + 1, 0) FROM labels))`, Args: append(append([]any{slug}, args...), b2i(in.Builtin))},
			sqlite.Statement{SQL: "UPDATE labels SET slug = 'u' || id WHERE id = last_insert_rowid() AND slug LIKE 'tmp-%'"})
		if err != nil {
			return false, err
		}
		ch.row.local = res[0].LastInsertID
		return true, nil
	})
	if anyDone(changes) {
		s.bus.Publish(events.Event{Type: events.LabelsChanged})
	}
	return err
}

// labelAside makes room for in, whose name another label here has. One that
// gets another name with the same changes is in nobody's way.
func (r *syncRound) labelAside(ctx context.Context, ch *syncChange, in LabelInput, changes []*syncChange) (LabelInput, error) {
	s := r.s
	rows, err := s.db.Query(ctx, `SELECT l.id, l.name, COALESCE(r.id, ''), l.description, l.color, l.icon FROM labels l LEFT JOIN sync_records r ON r.kind = 'label' AND r.local_id = l.id WHERE l.id != ?`, ch.row.local)
	if err != nil {
		return LabelInput{}, err
	}
	rows.Values = slices.DeleteFunc(rows.Values, func(v []any) bool {
		return !strings.EqualFold(strings.TrimSpace(store.Str(v[1])), in.Name) || slices.ContainsFunc(changes, func(o *syncChange) bool {
			return !o.done && o.row.local == store.Int(v[0]) && (o.row.gone || !strings.EqualFold(strings.TrimSpace(syncData[deviceLabel](o.row.env.Data).Name), in.Name))
		})
	})
	if len(rows.Values) == 0 {
		return in, nil
	}
	for _, v := range rows.Values {
		if store.Str(v[2]) < ch.row.id {
			continue
		}
		other, err := s.labelBeside(ctx, LabelInput{Name: store.Str(v[1]), Description: store.Str(v[3]), Color: store.Str(v[4]), Icon: store.Str(v[5])}, store.Int(v[0]))
		if err != nil {
			return LabelInput{}, err
		}
		if err := s.exec(ctx, sqlite.Statement{SQL: "UPDATE labels SET name = ? WHERE id = ?", Args: []any{other.Name, v[0]}}); err != nil {
			return LabelInput{}, err
		}
		if o := putBefore(changes, store.Int(v[0])); o != nil {
			o.aside = true
		}
		return in, nil
	}
	ch.aside = true
	return s.labelBeside(ctx, in, ch.row.local)
}

// putBefore is the change that put row id in place just now, nil for none.
func putBefore(changes []*syncChange, id int64) *syncChange {
	i := slices.IndexFunc(changes, func(o *syncChange) bool { return o.done && o.row.local == id })
	if i < 0 {
		return nil
	}
	return changes[i]
}

// labelBeside is in with a number after its name, the first that is free. A
// name that has one gets the next.
func (s *Service) labelBeside(ctx context.Context, in LabelInput, self int64) (out LabelInput, err error) {
	words, number, _ := strings.CutLast(strings.TrimSpace(in.Name), " ")
	first, _ := strconv.Atoi(number)
	if first < 2 || first > 99 || words == "" {
		words, first = strings.TrimSpace(in.Name), 1
	}
	name := []rune(words)
	for n := first + 1; n < first+100; n++ {
		in.Name = string(name[:min(len(name), MaxLabelName-4)]) + " " + strconv.Itoa(n)
		if out, err = s.cleanLabel(ctx, in, self); !errors.Is(err, ErrLabelExists) {
			break
		}
	}
	return out, err
}

// seedGone tells the account, as its first device starts it, which of the
// labels and views that Godwit makes the user deleted. Without that, the next
// device would bring them back.
func (r *syncRound) seedGone(ctx context.Context) error {
	st, err := r.s.loadSettings(ctx)
	if err != nil {
		return err
	}
	lang := cmp.Or(st.UILanguage, r.s.opts.SystemLanguage)
	var save []sqlite.Statement
	add := func(kind, key string) error {
		id := r.keys[scopePrivate].id(kind, key)
		if r.keys[scopePrivate] == nil || slices.ContainsFunc(r.items[kind], func(it *syncItem) bool { return it.key == key }) {
			return nil
		}
		if old, err := r.row(ctx, scopePrivate, id); old != nil || err != nil {
			return err
		}
		row := &syncRow{scope: scopePrivate, id: id, kind: kind, name: key, applied: true, seen: syncOther, changed: syncGone, changedAt: r.now()}
		r.rows[kind] = append(r.rows[kind], row)
		save = append(save, row.save())
		return nil
	}
	if r.keys[scopePrivate] == nil {
		return nil
	}
	for _, p := range presetLabels {
		if err := add(kindLabel, "slug\n"+p.slug); err != nil {
			return err
		}
	}
	if err := add(kindView, foldName(textToHandle.For(lang))); err != nil {
		return err
	}
	return r.write(ctx, save)
}

// Views. The document names accounts, folders and labels by their place in the
// lists beside it, counted from 1.

type syncView struct {
	Name     string         `json:"name"`
	Icon     string         `json:"icon"`
	Doc      SavedViewDoc   `json:"doc"`
	Accounts []string       `json:"accounts,omitempty"`
	Folders  []deviceFolder `json:"folders,omitempty"` // AccountID is a place in Accounts
	Labels   []string       `json:"labels,omitempty"`
}

func place[T any](list *[]T, v T, same func(T) bool) int64 {
	i := slices.IndexFunc(*list, same)
	if i < 0 {
		*list, i = append(*list, v), len(*list)
	}
	return int64(i) + 1
}

func listSyncViews(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	views, err := r.s.savedViews(ctx, "")
	if err != nil {
		return nil, err
	}
	emails := map[int64]string{}
	for e, id := range r.emails {
		emails[id] = e
	}
	st, err := r.s.loadSettings(ctx)
	if err != nil {
		return nil, err
	}
	seed := textToHandle.For(cmp.Or(st.UILanguage, r.s.opts.SystemLanguage))
	told, err := r.s.syncRows(ctx, "kind = ? AND local_id != 0 AND (version > 0 OR pushes > 0)", kindView)
	if err != nil {
		return nil, err
	}
	var out []*syncItem
	for _, v := range views {
		in := syncView{Name: v.Name, Icon: v.Icon}
		// A label that was deleted leaves its slug in the view. That alone is no
		// change of the view, which another device may have changed meanwhile.
		gone := false
		var failed error
		account := func(id int64) (int64, bool) {
			email, ok := emails[id]
			return place(&in.Accounts, email, func(e string) bool { return e == email }), ok
		}
		doc, ok := mapViewDoc(v.Doc, account, func(id int64) (int64, bool) {
			rows, err := r.s.db.Query(ctx, "SELECT account_id, server_ref, name, role, delim FROM folders WHERE id = ?", id)
			if err != nil || len(rows.Values) == 0 {
				failed = errors.Join(failed, err)
				return 0, false
			}
			f := rows.Values[0]
			a, ok := account(store.Int(f[0]))
			folder := deviceFolder{AccountID: a, Ref: store.Str(f[1]), Name: store.Str(f[2]), Role: store.Str(f[3]), Delim: store.Str(f[4])}
			return place(&in.Folders, folder, func(o deviceFolder) bool { return o == folder }), ok
		}, func(slug string) (string, bool) {
			rows, err := r.s.db.Query(ctx, "SELECT r.id FROM labels l JOIN sync_records r ON r.kind = 'label' AND r.local_id = l.id WHERE l.slug = ?", slug)
			ref := ""
			if failed = errors.Join(failed, err); err == nil && len(rows.Values) > 0 {
				ref = store.Str(rows.Values[0][0])
			} else {
				gone = true
			}
			return strconv.FormatInt(place(&in.Labels, ref, func(l string) bool { return l == ref }), 10), true
		})
		if failed != nil {
			return nil, failed
		}
		in.Doc = doc
		it := syncThing(v.ID, foldName(v.Name), in)
		it.unsaid = !ok || gone && slices.ContainsFunc(told, func(row *syncRow) bool {
			return row.local == v.ID && !row.dirty() && row.env != nil && !row.gone && syncThing(0, "", r.withoutGone(ctx, syncData[syncView](row.env.Data))).hash == it.hash
		})
		it.seed = v.Name == seed && v.Revision == 1
		out = append(out, it)
	}
	return doubled(out), nil
}

// withoutGone is in as this device would say it, were there no label that it
// does not have.
func (r *syncRound) withoutGone(ctx context.Context, in syncView) syncView {
	out := syncView{Name: in.Name, Icon: in.Icon}
	account := func(n int64) (int64, bool) {
		if n < 1 || int(n) > len(in.Accounts) {
			return 0, false
		}
		email := in.Accounts[n-1]
		return place(&out.Accounts, email, func(e string) bool { return e == email }), true
	}
	out.Doc, _ = mapViewDoc(in.Doc, account, func(n int64) (int64, bool) {
		if n < 1 || int(n) > len(in.Folders) {
			return 0, false
		}
		f := in.Folders[n-1]
		f.AccountID, _ = account(f.AccountID)
		return place(&out.Folders, f, func(o deviceFolder) bool { return o == f }), true
	}, func(v string) (string, bool) {
		n, _ := strconv.Atoi(v)
		if n < 1 || n > len(in.Labels) {
			return "", false
		}
		ref := in.Labels[n-1]
		if id, here, err := r.local(ctx, kindLabel, ref); err != nil || !here || id == 0 {
			ref = ""
		}
		return strconv.FormatInt(place(&out.Labels, ref, func(l string) bool { return l == ref }), 10), true
	})
	return out
}

// goneLabel stands in a view for a label that was deleted: no label has this
// slug. Only a view of another device's may name it (goneLabelKey).
const goneLabel = "gone"

type goneLabelKey struct{}

func putSyncViews(ctx context.Context, r *syncRound, changes []*syncChange) error {
	s := r.s
	at := func(n, have int) (int, bool) { return n - 1, n >= 1 && n <= have }
	err := each(changes, func(ch *syncChange) (bool, error) {
		id := ch.row.local
		if ch.row.gone {
			return true, s.exec(ctx, sqlite.Statement{SQL: "DELETE FROM saved_views WHERE id = ?", Args: []any{id}})
		}
		in := syncData[syncView](ch.row.env.Data)
		var failed error
		account := func(n int64) (int64, bool) {
			i, ok := at(int(n), len(in.Accounts))
			if !ok {
				return 0, false
			}
			id := r.emails[emailKey(in.Accounts[i])]
			return id, id != 0
		}
		doc, ok := mapViewDoc(in.Doc, account, func(n int64) (int64, bool) {
			i, ok := at(int(n), len(in.Folders))
			if !ok {
				return 0, false
			}
			f := in.Folders[i]
			aid, ok := account(f.AccountID)
			if !ok {
				return 0, false
			}
			id, err := s.deviceFolderHere(ctx, aid, f)
			failed = errors.Join(failed, err)
			return id, id != 0
		}, func(n string) (string, bool) {
			num, _ := strconv.Atoi(n)
			i, ok := at(num, len(in.Labels))
			if !ok {
				return "", false
			}
			if in.Labels[i] == "" {
				return goneLabel, true
			}
			rows, err := s.db.Query(ctx, "SELECT l.slug, r.gone FROM sync_records r LEFT JOIN labels l ON l.id = r.local_id WHERE r.kind = 'label' AND r.id = ?", in.Labels[i])
			failed = errors.Join(failed, err)
			switch {
			case err != nil || len(rows.Values) == 0:
				return "", false // not here yet
			case rows.Values[0][0] != nil:
				return store.Str(rows.Values[0][0]), true
			}
			return goneLabel, store.Int(rows.Values[0][1]) != 0
		})
		if failed != nil || !ok {
			return false, failed // it would show nothing, or something else
		}
		if err := s.validSavedView(context.WithValue(ctx, goneLabelKey{}, true), in.Name, in.Icon, doc); err != nil {
			return false, err
		}
		doc.Version = SavedViewVersion
		b, err := json.Marshal(doc)
		if err != nil {
			return false, err
		}
		if id != 0 {
			return true, s.exec(ctx, sqlite.Statement{SQL: "UPDATE saved_views SET name = ?, icon = ?, doc = ?, revision = revision + 1 WHERE id = ?", Args: []any{in.Name, in.Icon, string(b), id}})
		}
		res, err := s.db.Execute(ctx, `INSERT INTO saved_views(name, icon, doc, position) VALUES (?, ?, ?, (SELECT COALESCE(max(position), 0) + 1 FROM saved_views))`, in.Name, in.Icon, string(b))
		if err != nil {
			return false, err
		}
		ch.row.local = res.LastInsertID
		return true, nil
	})
	if anyDone(changes) {
		s.publishView()
	}
	return err
}

// Orders: of the labels and the views, and which mail account is the default.

const orderDefault = "default"

var orderTables = []struct{ name, kind, table string }{{"labels", kindLabel, "labels"}, {"views", kindView, "saved_views"}}

func listSyncOrders(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	var out []*syncItem
	for _, o := range orderTables {
		rows, err := r.s.db.Query(ctx, "SELECT r.id FROM "+o.table+" t JOIN sync_records r ON r.kind = ? AND r.local_id = t.id ORDER BY t.position, t.id", o.kind)
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, v := range rows.Values {
			ids = append(ids, store.Str(v[0]))
		}
		// One that waits for its account or folder keeps its place.
		agreed, err := r.s.syncRows(ctx, "kind = ? AND name = ? AND applied = 1 AND gone = 0 AND version > 0", kindOrder, o.name)
		if err != nil {
			return nil, err
		}
		if len(agreed) > 0 {
			waits, err := r.s.syncRows(ctx, "kind = ? AND local_id = 0 AND applied = 0 AND gone = 0", o.kind)
			if err != nil {
				return nil, err
			}
			list := syncData[[]string](agreed[0].env.Data)
			for i, id := range list {
				if slices.ContainsFunc(waits, func(w *syncRow) bool { return w.id == id }) {
					at := 0
					if i > 0 {
						at = slices.Index(ids, list[i-1]) + 1
					}
					ids = slices.Insert(ids, at, id)
				}
			}
		}
		if len(ids) > 0 {
			out = append(out, syncThing(0, o.name, ids))
		}
	}
	rows, err := r.s.db.Query(ctx, "SELECT email FROM accounts WHERE is_default = 1 AND kind != ?", KindLocalArchive)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) > 0 {
		out = append(out, syncThing(0, orderDefault, emailKey(store.Str(rows.Values[0][0]))))
	}
	return out, nil
}

func putSyncOrders(ctx context.Context, r *syncRound, changes []*syncChange) error {
	return each(changes, func(ch *syncChange) (bool, error) {
		if ch.row.gone {
			return true, nil
		}
		if ch.row.name == orderDefault {
			id := r.emails[emailKey(syncData[string](ch.row.env.Data))]
			if id == 0 {
				return false, nil
			}
			_, err := r.exec(ctx, sqlite.Statement{SQL: "UPDATE accounts SET is_default = (id = ?)", Args: []any{id}})
			r.s.accountsChanged(0)
			return true, err
		}
		for _, o := range orderTables {
			if o.name != ch.row.name {
				continue
			}
			list := syncData[[]string](ch.row.env.Data)
			rows, err := r.s.db.Query(ctx, "SELECT t.id, r.id FROM "+o.table+" t LEFT JOIN sync_records r ON r.kind = ? AND r.local_id = t.id ORDER BY t.position, t.id", o.kind)
			if err != nil {
				return false, err
			}
			slices.SortStableFunc(rows.Values, func(a, b []any) int {
				i, j := slices.Index(list, store.Str(a[1])), slices.Index(list, store.Str(b[1]))
				if i < 0 || j < 0 { // one the list does not know goes last
					return cmp.Compare(b2i(i < 0), b2i(j < 0))
				}
				return i - j
			})
			var stmts []sqlite.Statement
			for i, v := range rows.Values {
				stmts = append(stmts, sqlite.Statement{SQL: "UPDATE " + o.table + " SET position = ? WHERE id = ?", Args: []any{i, v[0]}})
				if id := store.Str(v[1]); id != "" && !slices.Contains(list, id) {
					ch.aside = true // the others are to put it in the same place
				}
			}
			if len(stmts) > 0 {
				_, err = r.exec(ctx, stmts...)
				r.s.publishView()
			}
			return true, err
		}
		return false, nil
	})
}

// Settings, each on its own.

// syncSettingNames are the settings that every device shares: a set-up code's
// (deviceSettingNames), without those that a device has for itself. Whether
// one rings, what it keeps on its disk and whether it translates unasked is
// not the others' matter.
var syncSettingNames = slices.DeleteFunc(slices.Clone(deviceSettingNames), func(n string) bool {
	return n == "NotifyNewMail" || n == "NotifyPreview" || n == "ImageRetentionDays" || n == "TranslateMode"
})

func listSyncSettings(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	st, err := r.s.storedSettings(ctx)
	if err != nil {
		return nil, err
	}
	all, err := settingsMap(st)
	if err != nil {
		return nil, err
	}
	var out []*syncItem
	for _, n := range syncSettingNames {
		out = append(out, syncThing(0, n, all[n]))
	}
	return out, nil
}

// putSyncSettings saves them together, or one by one when together they are
// refused: another build may have a value this one does not know.
func putSyncSettings(ctx context.Context, r *syncRound, changes []*syncChange) error {
	// Of a copy: the exchange goes on with its own, where a newer build's setting stays.
	changes = slices.DeleteFunc(slices.Clone(changes), func(ch *syncChange) bool { return ch.row.gone || !slices.Contains(syncSettingNames, ch.row.name) })
	save := func(changes []*syncChange) (bool, error) {
		p := devicePayload{Settings: map[string]json.RawMessage{}}
		for _, ch := range changes {
			p.Settings[ch.row.name] = ch.row.env.Data
		}
		_, next, err := r.s.deviceSettings(ctx, p)
		if err != nil {
			return false, err
		}
		_, err = r.s.SetSettings(ctx, next)
		return err == nil, err
	}
	if ok, _ := save(changes); ok {
		for _, ch := range changes {
			ch.done = true
		}
		return nil
	}
	return each(changes, func(ch *syncChange) (bool, error) { return save([]*syncChange{ch}) })
}

// Trusted and blocked senders, each on its own: two devices may each add one.

var senderLists = map[string]string{"trusted": trustedSenders, "blocked": blockedSenders}

func listSyncSenders(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	var out []*syncItem
	for what, key := range senderLists {
		l, err := r.s.readList(ctx, key)
		if err != nil {
			return nil, err
		}
		for _, addr := range l {
			out = append(out, syncThing(0, what+"\n"+addr, true))
		}
	}
	return out, nil
}

func putSyncSenders(ctx context.Context, r *syncRound, changes []*syncChange) error {
	for what, key := range senderLists {
		mine := slices.DeleteFunc(slices.Clone(changes), func(ch *syncChange) bool { return !strings.HasPrefix(ch.row.name, what+"\n") })
		if len(mine) == 0 {
			continue
		}
		if err := r.s.editSenders(ctx, key, func(l []string) ([]string, error) {
			for _, ch := range mine {
				addr := strings.TrimPrefix(ch.row.name, what+"\n")
				l = slices.DeleteFunc(l, func(a string) bool { return a == addr })
				if ch.done = ch.row.gone || len(l) < maxTrustedSenders; ch.done && !ch.row.gone {
					l = append(l, addr)
				}
			}
			return l, nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// Servers: the user's own, with the keys they take. They are in the private
// scope alone, and never a mail account's.

type syncOwnServer struct {
	URL string `json:"url"`
	Key string `json:"key"`
}

// syncServers are the servers that travel, by name.
var syncServers = []struct {
	name   string
	get    func(context.Context, *Service) (syncOwnServer, error)
	set    func(context.Context, *Service, syncOwnServer) error
	forget func(context.Context, *Service) error
}{
	{"push", func(ctx context.Context, s *Service) (syncOwnServer, error) {
		p, err := s.pushRelay(ctx)
		return syncOwnServer(p), err
	}, func(ctx context.Context, s *Service, v syncOwnServer) error {
		return s.savePushRelay(ctx, PushRelay(v))
	}, func(ctx context.Context, s *Service) error { return s.SetPushRelay(ctx, PushRelay{}) }},
	{"archive", func(ctx context.Context, s *Service) (syncOwnServer, error) {
		a, err := s.archiveServer(ctx)
		return syncOwnServer{a.URL, a.Key}, err
	}, func(ctx context.Context, s *Service, v syncOwnServer) error {
		return s.saveArchiveServer(ctx, ArchiveServer{URL: v.URL, Key: v.Key})
	}, func(ctx context.Context, s *Service) error { return s.forgetArchive(ctx) }},
	// Its models are each device's choice.
	{"wit", func(ctx context.Context, s *Service) (syncOwnServer, error) {
		w, _, err := s.witServer(ctx)
		return syncOwnServer{w.URL, w.Key}, err
	}, func(ctx context.Context, s *Service, v syncOwnServer) error {
		return s.takeWitServer(ctx, v)
	}, func(ctx context.Context, s *Service) error { return s.setWitServer(ctx, WitServer{}) }},
}

func listSyncServers(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	var out []*syncItem
	for _, v := range syncServers {
		have, err := v.get(ctx, r.s)
		if err != nil {
			return nil, err
		}
		if have.Key != "" {
			it := syncThing(0, v.name, have)
			it.unsaid = deviceLoopback(hostOnly(urlHost(have.URL))) // this computer's own: the others keep theirs
			out = append(out, it)
		}
	}
	return out, nil
}

func putSyncServers(ctx context.Context, r *syncRound, changes []*syncChange) error {
	return each(changes, func(ch *syncChange) (bool, error) {
		for _, v := range syncServers {
			if v.name != ch.row.name {
				continue
			}
			if ch.row.gone {
				return true, v.forget(ctx, r.s)
			}
			in := syncData[syncOwnServer](ch.row.env.Data)
			keychainValues.Add(in.Key)
			return true, v.set(ctx, r.s, in)
		}
		return false, nil
	})
}

// Profiles: what Wit knows of the user as each account's sender.

func listSyncProfiles(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	type profile struct {
		inAccount
		Text string `json:"text"`
	}
	accs, err := r.s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var out []*syncItem
	for _, a := range accs {
		if a.Kind != KindLocalArchive && a.AIInstructions != "" {
			out = append(out, syncThing(0, emailKey(a.Email), profile{inAccount{emailKey(a.Email)}, a.AIInstructions}))
		}
	}
	return out, nil
}

func putSyncProfiles(ctx context.Context, r *syncRound, changes []*syncChange) error {
	return each(changes, func(ch *syncChange) (bool, error) {
		id := r.emails[ch.row.name]
		if id == 0 {
			return ch.row.gone, nil
		}
		in := syncData[struct{ Text string }](ch.row.env.Data)
		_, err := r.s.execAccount(ctx, id, "UPDATE accounts SET ai_instructions = ? WHERE id = ?", in.Text, id)
		return true, err
	})
}

// deviceFolderHere is the folder of account aid that f names, 0 for none.
func (s *Service) deviceFolderHere(ctx context.Context, aid int64, f deviceFolder) (int64, error) {
	where, arg := "server_ref = ?", f.Ref
	if f.Ref == "" {
		where, arg = "server_ref IS NULL AND name = ?", f.Name
	}
	rows, err := s.db.Query(ctx, "SELECT id FROM folders WHERE account_id = ? AND "+where, aid, arg)
	if err != nil || len(rows.Values) == 0 {
		return 0, err
	}
	return store.Int(rows.Values[0][0]), nil
}

// hostOnly is host without its port.
func hostOnly(host string) string {
	if i := strings.LastIndexByte(host, ':'); i > 0 && !strings.HasSuffix(host, "]") {
		host = host[:i]
	}
	return strings.Trim(host, "[]")
}

// Who keeps an account's drafts on its mail server (ADR 0050): one device, so
// that each draft has one copy there. The first to ask gets it. A computer
// takes it over from a phone, which sleeps, and anyone from a device that left.

func listSyncCopies(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	if r.s.opts.Peer {
		return nil, nil
	}
	accs, err := r.s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := r.s.syncRows(ctx, "kind = ?", kindCopies)
	if err != nil {
		return nil, err
	}
	var out []*syncItem
	for _, a := range accs {
		email, owner := emailKey(a.Email), ""
		for _, row := range rows {
			if row.name == email && row.env != nil && !row.gone {
				owner = syncData[syncCopies](row.env.Data).Device
			}
		}
		if !a.ServerDrafts && owner == r.me() {
			owner = "" // for another to take
		}
		if a.ServerDrafts && owner != r.me() {
			i := slices.IndexFunc(r.cfg.Roster, func(d syncPeer) bool { return d.ID == owner })
			if i < 0 || !onPhone && phoneKind(r.cfg.Roster[i].Kind) {
				owner = r.me()
			}
		}
		if owner != "" {
			out = append(out, syncThing(0, email, syncCopies{email, owner}))
		}
	}
	return out, nil
}

type syncCopies struct {
	Account string `json:"account"`
	Device  string `json:"device"`
}

// putSyncCopies has nothing to do: ownsCopies reads the record.
func putSyncCopies(_ context.Context, _ *syncRound, changes []*syncChange) error {
	return each(changes, func(*syncChange) (bool, error) { return true, nil })
}

// copiesOwner is the device that keeps the drafts of the mail account email on
// its mail server, "" while nobody said, and this device ("" without a Godwit
// account).
func (s *Service) copiesOwner(ctx context.Context, email string) (owner, me string, err error) {
	cfg, _, _, err := s.syncIdentity()
	if errors.Is(err, ErrSyncAccountOff) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	// base: the server has it, so no other device was told the same.
	rows, err := s.syncRows(ctx, "kind = ? AND name = ? AND gone = 0 AND base > 0", kindCopies, emailKey(email))
	if err != nil || len(rows) == 0 || rows[0].env == nil {
		return "", cfg.Device, err
	}
	return syncData[syncCopies](rows[0].env.Data).Device, cfg.Device, nil
}
