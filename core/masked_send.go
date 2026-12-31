package core

// A draft that hides the user's address (docs/adr/0073-masked-addresses.md).
// The user asks for it with one switch; which alias it leaves from follows
// from who it is for: the one their site already has, else a new one, made
// as the draft is sent. Until then the draft is marked in masked_drafts, so
// that no way of sending it can let the account's own address out.

import (
	"cmp"
	"context"
	"errors"
	netmail "net/mail"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/simplelogin"
	"github.com/godwit-email/godwit/core/store"
)

// ErrDraftMasked refuses a program (godwit mcp, a plugin, Wit) that would
// change who a masked draft is from, or send it: the user hid their address,
// and only they can show it again or approve an alias not chosen yet.
var ErrDraftMasked = errors.New("the draft hides the user's address: only the user can change its sender or send it")

// ErrMaskRecipient refuses to send a masked draft whose alias cannot be
// chosen: it has no valid recipient to choose it by.
var ErrMaskRecipient = errors.New("a masked draft needs a recipient")

// MaskChoice is the alias mail to someone would leave from.
type MaskChoice struct {
	// Site is the recipient's site by name, "" for a person at a free mail
	// provider with no alias yet.
	Site string
	// AliasID and Address are the alias the user has for them; 0 and "" when
	// sending makes a new one.
	AliasID int64
	Address string
	// AccountID is an account that can send from it: the one asked for when it can.
	AccountID int64
}

// MaskFor is the alias a masked mail from accountID to recipient ("Name
// <address>" or an address) leaves from: with own, among those accountID can
// send from, as a send chooses; else among all, as SetDraftMasked does. It
// asks nothing of SimpleLogin.
func (s *Service) MaskFor(ctx context.Context, accountID int64, recipient string, own bool) (MaskChoice, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return MaskChoice{}, err
	}
	defer end()
	a, err := netmail.ParseAddress(strings.TrimSpace(recipient))
	if err != nil {
		return MaskChoice{}, nil // still being typed
	}
	return s.maskFor(ctx, accountID, a.Address, own)
}

// maskFor chooses among the aliases that are on: the one addr is a reverse
// alias of, else one that already wrote to or heard from addr, else one of
// its site's. One accountID can send from comes first (with own, no other
// counts), then the one that sent or received last.
func (s *Service) maskFor(ctx context.Context, accountID int64, addr string, own bool) (MaskChoice, error) {
	addr = strings.ToLower(addr)
	domain := addrDomain(addr)
	out := MaskChoice{Site: siteName(siteOfDomain(domain))}
	on, domains, err := s.simpleLoginBoxDomains(ctx)
	if err != nil || !on {
		return out, err
	}
	all, err := s.simpleLoginAliases(ctx, "enabled != 0")
	if err != nil {
		return out, err
	}
	contacts, err := s.db.Query(ctx, "SELECT a.email, c.contact FROM simplelogin_contacts c JOIN simplelogin_aliases a ON a.id = c.alias_id")
	if err != nil {
		return out, err
	}
	wroteTo := map[string][]string{} // the domains an alias was used to write to
	for _, r := range contacts.Values {
		k := store.Str(r[0])
		wroteTo[k] = append(wroteTo[k], rootDomain(addrDomain(store.Str(r[1]))))
	}
	reverse, err := s.simpleLoginAliasOfReverse(ctx, []string{addr})
	if err != nil {
		return out, err
	}
	trust, args := slTrusted("f", domains)
	known, err := s.db.Query(ctx, `SELECT a.email FROM simplelogin_contacts c JOIN simplelogin_aliases a ON a.id = c.alias_id WHERE c.contact = ?
		UNION SELECT f.alias FROM simplelogin_mail f WHERE f.sender_email = ? AND `+trust, append([]any{addr, addr}, args...)...)
	if err != nil {
		return out, err
	}
	wrote := map[string]bool{}
	for _, v := range known.Values {
		wrote[store.Str(v[0])] = true
	}
	for _, a := range all { // made for this person, whose contact SimpleLogin then refused
		wrote[a.Email] = wrote[a.Email] || strings.EqualFold(strings.TrimSpace(a.Note), addr)
	}
	sites, err := s.maskedSites(ctx)
	if err != nil {
		return out, err
	}
	last := map[string]time.Time{}
	site := map[string]bool{}
	for _, x := range sites {
		for _, a := range x.Addresses {
			last[a.Address] = a.Last
			site[a.Address] = out.Site != "" && x.Name == out.Site && a.servesDomain(domain, wroteTo[a.Address])
		}
	}
	rank := func(a SimpleLoginAlias) int {
		n := 0
		if a.Email == reverse {
			n += 4
		}
		if slices.Contains(a.AccountIDs, accountID) {
			n += 2
		}
		if wrote[a.Email] {
			n++
		}
		return n
	}
	used := func(a SimpleLoginAlias) time.Time {
		if l := last[a.Email]; l.After(a.LastSentAt) {
			return l
		}
		return a.LastSentAt
	}
	var best *SimpleLoginAlias
	for i := range all {
		a := &all[i]
		if a.Email != reverse && !wrote[a.Email] && !site[a.Email] || len(a.AccountIDs) == 0 || own && !slices.Contains(a.AccountIDs, accountID) {
			continue
		}
		if best == nil || cmp.Or(rank(*a)-rank(*best), used(*a).Compare(used(*best))) > 0 {
			best = a
		}
	}
	if best == nil {
		return out, nil
	}
	out.AliasID, out.Address, out.AccountID = best.ID, best.Email, best.AccountIDs[0]
	if slices.Contains(best.AccountIDs, accountID) {
		out.AccountID = accountID
	}
	return out, nil
}

// firstRecipient is the address a masked draft's alias is chosen by.
func firstRecipient(d Draft) string {
	for _, l := range [][]string{d.To, d.Cc, d.Bcc} {
		for _, raw := range l {
			if a, err := netmail.ParseAddress(raw); err == nil {
				return a.Address
			}
		}
	}
	return ""
}

// draftMask is the row of masked_drafts: recipient is who the draft's alias
// was chosen for ("" none yet), account and identity the sender it had, which
// comes back when the user stops hiding it.
type draftMask struct {
	recipient         string
	account, identity int64
}

func (s *Service) draftMask(ctx context.Context, draftID int64) (draftMask, bool, error) {
	rows, err := s.db.Query(ctx, "SELECT recipient, account_id, identity_id FROM masked_drafts WHERE draft_id = ?", draftID)
	if err != nil || len(rows.Values) == 0 {
		return draftMask{}, false, err
	}
	r := rows.Values[0]
	return draftMask{recipient: store.Str(r[0]), account: store.Int(r[1]), identity: store.Int(r[2])}, true, nil
}

// maskStmt gives the draft, brought to revision by the statements before it,
// the mark m, or takes it away (nil). It is in the transaction that changes
// the sender: the draft is never on its account's address without it.
func maskStmt(draftID, revision int64, m *draftMask) sqlite.Statement {
	const here = "EXISTS (SELECT 1 FROM drafts WHERE id = ? AND revision = ?)"
	if m == nil {
		return sqlite.Statement{SQL: "DELETE FROM masked_drafts WHERE draft_id = ? AND " + here, Args: []any{draftID, draftID, revision}}
	}
	return sqlite.Statement{SQL: "INSERT OR REPLACE INTO masked_drafts(draft_id, recipient, account_id, identity_id) SELECT ?, ?, ?, ? WHERE " + here,
		Args: []any{draftID, m.recipient, m.account, m.identity, draftID, revision}}
}

// SetDraftMasked hides the user's address in the draft, or (on false) sends
// it from where it was sent before. On, the draft moves to an account that
// can send from the alias its first recipient's site has; with none,
// SimpleLogin must know the draft's account (ErrSimpleLoginMailbox) and
// sending makes one. The draft stays Masked: a send chooses again when its
// first recipient changed. A draft an alias hides already stays as it is.
// Nothing is asked of SimpleLogin here. The revision grows by one; revision
// must be the stored one (ErrStaleDraft).
func (s *Service) SetDraftMasked(ctx context.Context, draftID int64, on bool, revision int64) (Draft, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return Draft{}, err
	}
	defer end()
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return Draft{}, err
	}
	if d.Revision != revision {
		return Draft{}, ErrStaleDraft
	}
	m, masked, err := s.draftMask(ctx, draftID)
	if err != nil {
		return Draft{}, err
	}
	if !on {
		if !masked || m.account == 0 {
			return s.setDraftFrom(ctx, draftID, d.AccountID, 0, revision, nil)
		}
		back, err := s.setDraftFrom(ctx, draftID, m.account, m.identity, revision, nil)
		if errors.Is(err, ErrIdentityNotFound) || errors.Is(err, ErrAccountNotFound) { // removed since
			return s.setDraftFrom(ctx, draftID, d.AccountID, 0, revision, nil)
		}
		return back, err
	}
	if !masked {
		if d.SimpleLoginAlias != "" || d.AppleRelay {
			return d, nil
		}
		m = draftMask{account: d.AccountID, identity: d.IdentityID}
	}
	if on, _, err := s.simpleLoginBoxDomains(ctx); err != nil || !on {
		return Draft{}, cmp.Or(err, ErrSimpleLoginOff)
	}
	from := &draftSender{accountID: d.AccountID, mask: &m}
	m.recipient = ""
	if to := firstRecipient(d); to != "" {
		c, err := s.maskFor(ctx, d.AccountID, to, false)
		if err != nil {
			return Draft{}, err
		}
		if c.AliasID != 0 && c.AccountID != d.AccountID {
			acc, err := s.account(ctx, c.AccountID)
			if err != nil {
				return Draft{}, err
			}
			if acc.ReceiveOnly { // it cannot send: an alias of the draft's own account will do
				c = MaskChoice{}
			}
		}
		if c.AliasID != 0 {
			from.accountID, from.alias, m.recipient = c.AccountID, c.Address, strings.ToLower(to)
		}
	}
	if from.alias == "" {
		if _, err := s.maskMailbox(ctx, d.AccountID); err != nil {
			return Draft{}, err
		}
	}
	return s.sendDraftFrom(ctx, draftID, revision, from)
}

// maskMailbox is the SimpleLogin mailbox a new alias of accountID forwards to.
func (s *Service) maskMailbox(ctx context.Context, accountID int64) (int64, error) {
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return 0, err
	}
	mbs, err := s.simpleLoginMailboxes(ctx)
	if err != nil {
		return 0, err
	}
	for _, m := range mbs {
		if m.Verified && mail.AddrKey(m.Email) == mail.AddrKey(acc.Email) {
			return m.ID, nil
		}
	}
	return 0, ErrSimpleLoginMailbox
}

// chooseMask binds the masked draft, about to be sent at revision rev (any,
// if rev < 0), to the alias it leaves from: the one chosen already for its
// first recipient, else the one they have, else a new one. One at a time, so
// that two sends to a new site share its alias. The new alias's note names
// the site: the next mail there, and a send tried again, find it. The
// revision stays, and so does the mark: what the user asked has not changed.
func (s *Service) chooseMask(ctx context.Context, draftID, rev int64) error {
	s.sl.maskMu.Lock()
	defer s.sl.maskMu.Unlock()
	d, err := s.GetDraft(ctx, draftID) // another send may have settled it meanwhile
	if err != nil {
		return err
	}
	if rev >= 0 && d.Revision != rev {
		return errSendChanged
	}
	m, masked, err := s.draftMask(ctx, draftID)
	if err != nil || !masked {
		return err
	}
	if err := s.checkWritable(ctx, draftID); err != nil {
		return err
	}
	if err := s.expandDraft(ctx, &d); err != nil {
		return err
	}
	to := strings.ToLower(firstRecipient(d))
	if to == "" {
		return ErrMaskRecipient
	}
	if _, err := recipients(d); err != nil { // refused later: no alias for nothing
		return err
	}
	if d.SimpleLoginAlias != "" && m.recipient == to {
		kept, err := s.simpleLoginAliases(ctx, "email = ? AND enabled != 0", d.SimpleLoginAlias)
		if err != nil {
			return err
		}
		if len(kept) > 0 && slices.Contains(kept[0].AccountIDs, d.AccountID) {
			return nil
		} // turned off or deleted since: choose again
	}
	choice, err := s.maskFor(ctx, d.AccountID, to, true)
	if err != nil {
		return err
	}
	if choice.AliasID == 0 {
		if choice, err = s.makeMask(ctx, d, to); err != nil {
			return err
		}
	}
	res, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: `UPDATE masked_drafts SET recipient = ? WHERE draft_id = ? AND EXISTS (SELECT 1 FROM drafts WHERE id = ? AND revision = ?)`,
			Args: []any{to, draftID, draftID, d.Revision}},
		{SQL: "INSERT OR REPLACE INTO simplelogin_drafts(draft_id, alias) SELECT ?, ? WHERE changes() > 0", Args: []any{draftID, choice.Address}},
	})
	if err != nil {
		return err
	}
	if res[0].Changes == 0 {
		return errSendChanged
	}
	return nil
}

// makeMask makes the alias mail to the address to leaves from.
func (s *Service) makeMask(ctx context.Context, d Draft, to string) (MaskChoice, error) {
	mailbox, err := s.maskMailbox(ctx, d.AccountID)
	if err != nil {
		return MaskChoice{}, err
	}
	local, domain, _ := strings.Cut(to, "@")
	host, note, prefix := domain, "Used on "+domain, siteOfDomain(domain)
	if prefix == "" { // a person: the free mail provider's name would say nothing
		host, note, prefix = "", to, local
	}
	al, err := s.newMask(ctx, "CreateSimpleLoginAlias", d.ID, host, simplelogin.CustomAlias{Prefix: aliasPrefix(prefix), MailboxIDs: []int64{mailbox}, Note: note})
	if err != nil {
		return MaskChoice{}, err
	}
	return MaskChoice{AliasID: al.ID, Address: al.Email, AccountID: d.AccountID}, nil
}

// newMask makes alias in SimpleLogin, for host ("" none), and caches it. With
// no SignedSuffix it ends with one Godwit picks. Audited as method for
// draftID (0 none), with the instance's host.
func (s *Service) newMask(ctx context.Context, method string, draftID int64, host string, alias simplelogin.CustomAlias) (SimpleLoginAlias, error) {
	c, r, err := s.simpleLoginOn(ctx)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if err := s.auditAPI(ctx, method, draftID, simpleLoginHost(r.BaseURL)); err != nil {
		return SimpleLoginAlias{}, err
	}
	if alias.SignedSuffix == "" {
		o, err := c.Options(ctx, host)
		if err != nil {
			return SimpleLoginAlias{}, simpleLoginErr(err)
		}
		if len(o.Suffixes) == 0 {
			return SimpleLoginAlias{}, errors.New("SimpleLogin offers no suffix for a new alias")
		}
		// One of SimpleLogin's own domains: the user's own would say whose alias it is.
		alias.SignedSuffix = o.Suffixes[max(0, slices.IndexFunc(o.Suffixes, func(x simplelogin.Suffix) bool { return !x.Custom }))].SignedSuffix
	}
	a, err := c.CreateCustom(ctx, alias, host)
	if err != nil {
		return SimpleLoginAlias{}, simpleLoginErr(err)
	}
	return s.cacheSimpleLoginAlias(ctx, a)
}

// MaskedAddressInput is a new masked address. Site is the web address or the
// name it is given to; the rest is what the user chose, each optional.
type MaskedAddressInput struct {
	Site string
	// Prefix is what the address starts with ("": MaskedPrefix of Site), and
	// SignedSuffix one of SimpleLoginAliasOptions' suffixes, its domain with
	// it ("": one of SimpleLogin's own).
	Prefix, SignedSuffix string
	// MailboxID is the SimpleLogin mailbox it forwards to (0: the default).
	MailboxID int64
}

// MaskedPrefix is what a masked address given to site starts with unless
// the user says otherwise, "" while site names nothing.
func MaskedPrefix(site string) string {
	host, name := maskedHost(site)
	if name = cmp.Or(name, host); name == "" {
		return ""
	}
	return aliasPrefix(name)
}

// MaskedPrefix is what a new masked address given to site starts with unless
// the user says otherwise, "" while site names nothing: an interface that runs
// apart from core shows it as the site is typed. It asks nothing of SimpleLogin.
func (s *Service) MaskedPrefix(_ context.Context, site string) (string, error) {
	return MaskedPrefix(site), nil
}

// maskedHost is the host site names, as typed or in a web address, and the
// name of its site, "" when it is a plain name.
func maskedHost(site string) (host, name string) {
	host = strings.ToLower(strings.TrimSpace(site))
	if _, rest, ok := strings.Cut(host, "://"); ok {
		host = rest
	}
	host, _, _ = strings.Cut(host, "/")
	if strings.Contains(host, ".") {
		name = siteOfDomain(host)
	}
	return host, name
}

// CreateMaskedAddress makes an alias to give to in.Site and caches it. Over
// the Local API it is audited with the instance's host.
func (s *Service) CreateMaskedAddress(ctx context.Context, in MaskedAddressInput) (SimpleLoginAlias, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	defer end()
	host, name := maskedHost(in.Site)
	if host == "" {
		return SimpleLoginAlias{}, errors.New("a masked address needs a site")
	}
	note := "Used on " + host
	if name == "" {
		host, note = "", strings.TrimSpace(in.Site)
	}
	// The user's own prefix goes as typed: SimpleLogin refuses one it cannot
	// take, where dropping letters would make an address they did not read.
	prefix := cmp.Or(strings.ToLower(strings.TrimSpace(in.Prefix)), MaskedPrefix(in.Site))
	mbs, err := s.simpleLoginMailboxes(ctx)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if len(mbs) == 0 {
		return SimpleLoginAlias{}, ErrSimpleLoginOff
	}
	mailbox := cmp.Or(in.MailboxID, mbs[0].ID) // the default comes first
	if !slices.ContainsFunc(mbs, func(m SimpleLoginMailbox) bool { return m.ID == mailbox }) {
		return SimpleLoginAlias{}, ErrSimpleLoginMailbox
	}
	return s.newMask(ctx, "CreateMaskedAddress", 0, host, simplelogin.CustomAlias{Prefix: prefix, SignedSuffix: in.SignedSuffix,
		MailboxIDs: []int64{mailbox}, Note: note})
}

// aliasPrefix is name with only what SimpleLogin takes in a prefix.
func aliasPrefix(name string) string {
	out := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, strings.ToLower(name))
	return cmp.Or(out[:min(len(out), 40)], "mail")
}

// copiedSenderStmts give the draft the statement before them inserted the
// alias and the mark of d, which it copies. The alias is chosen again as the
// copy is sent.
func copiedSenderStmts(d Draft) []sqlite.Statement {
	var out []sqlite.Statement
	if d.copyOf != 0 { // and the archived mail it answers (AnswerArchived)
		out = append(out, sqlite.Statement{SQL: `INSERT INTO archived_drafts(draft_id, message_id, refs)
			SELECT (SELECT max(id) FROM drafts), message_id, refs FROM archived_drafts WHERE draft_id = ?`, Args: []any{d.copyOf}})
	}
	if d.Masked {
		out = append(out, sqlite.Statement{SQL: `INSERT INTO masked_drafts(draft_id, account_id, identity_id) SELECT max(d.id),
			COALESCE((SELECT account_id FROM masked_drafts WHERE draft_id = ?), ?), COALESCE((SELECT identity_id FROM masked_drafts WHERE draft_id = ?), ?) FROM drafts d`,
			Args: []any{d.copyOf, d.AccountID, d.copyOf, d.IdentityID}})
	}
	if d.SimpleLoginAlias != "" {
		out = append(out, sqlite.Statement{SQL: "INSERT INTO simplelogin_drafts(draft_id, alias) SELECT max(id), ? FROM drafts", Args: []any{d.SimpleLoginAlias}})
	}
	return out
}
