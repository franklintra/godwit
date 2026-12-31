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
// <address>" or an address) leaves from. It asks nothing of SimpleLogin.
func (s *Service) MaskFor(ctx context.Context, accountID int64, recipient string) (MaskChoice, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return MaskChoice{}, err
	}
	defer end()
	a, err := netmail.ParseAddress(strings.TrimSpace(recipient))
	if err != nil {
		return MaskChoice{}, nil // still being typed
	}
	return s.maskFor(ctx, accountID, a.Address, false)
}

// maskFor chooses among the aliases that are on: one that already wrote to
// or heard from addr, else one of its site's. The one that sent or received
// last wins, and one accountID can send from comes first; with only, no
// other counts.
func (s *Service) maskFor(ctx context.Context, accountID int64, addr string, only bool) (MaskChoice, error) {
	addr = strings.ToLower(addr)
	key := siteOfDomain(addrDomain(addr))
	out := MaskChoice{Site: siteName(key)}
	r, err := s.simpleLoginRow(ctx)
	if err != nil || !r.Enabled {
		return out, err
	}
	all, err := s.simpleLoginAliases(ctx, "enabled != 0")
	if err != nil {
		return out, err
	}
	known, err := s.db.Query(ctx, `SELECT a.email FROM simplelogin_contacts c JOIN simplelogin_aliases a ON a.id = c.alias_id WHERE c.contact = ?
		UNION SELECT f.alias FROM simplelogin_mail f WHERE f.sender_email = ? AND NOT `+slAuthFailed("f"), addr, addr)
	if err != nil {
		return out, err
	}
	wrote := map[string]bool{}
	for _, v := range known.Values {
		wrote[store.Str(v[0])] = true
	}
	site := map[string]bool{}
	last := map[string]time.Time{}
	if key != "" {
		sites, err := s.maskedSites(ctx)
		if err != nil {
			return out, err
		}
		for _, x := range sites {
			for _, a := range x.Addresses {
				last[a.Address] = a.Last
				if x.Key == key {
					site[a.Address] = true
				}
			}
		}
	}
	rank := func(a SimpleLoginAlias) int {
		n := 0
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
		if !wrote[a.Email] && !site[a.Email] || len(a.AccountIDs) == 0 || only && !slices.Contains(a.AccountIDs, accountID) {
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

// SetDraftMasked hides the user's address in the draft, or (on false) sends
// it from its account's own address again. On, the draft leaves from the
// alias MaskFor gives for its first recipient, moving to an account that can
// send from it; with none, the draft is Masked and sending it makes one,
// for which SimpleLogin must know the draft's account (ErrSimpleLoginMailbox).
// Nothing is asked of SimpleLogin here. The revision grows; revision must be
// the stored one (ErrStaleDraft).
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
	if !on {
		return s.setDraftFrom(ctx, draftID, d.AccountID, 0, revision, nil)
	}
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return Draft{}, err
	}
	if !r.Enabled {
		return Draft{}, ErrSimpleLoginOff
	}
	if to := firstRecipient(d); to != "" {
		c, err := s.maskFor(ctx, d.AccountID, to, false)
		if err != nil {
			return Draft{}, err
		}
		if c.AliasID != 0 {
			return s.SetDraftFromSimpleLoginAlias(ctx, draftID, c.AccountID, c.AliasID, revision)
		}
	}
	if _, err := s.maskMailbox(ctx, d.AccountID); err != nil {
		return Draft{}, err
	}
	if d, err = s.setDraftFrom(ctx, draftID, d.AccountID, 0, revision, nil); err != nil {
		return Draft{}, err
	}
	res, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "UPDATE drafts SET updated_at = ?, revision = revision + 1 WHERE id = ? AND revision = ?", Args: []any{time.Now().Unix(), draftID, d.Revision}},
		{SQL: "INSERT OR REPLACE INTO masked_drafts(draft_id) SELECT ? WHERE changes() > 0", Args: []any{draftID}},
	})
	if err != nil {
		return Draft{}, err
	}
	if res[0].Changes == 0 {
		return Draft{}, ErrStaleDraft
	}
	return s.GetDraft(ctx, draftID)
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

// unmaskStmt drops the draft's mark once a From choice brought it to revision.
func unmaskStmt(draftID, revision int64) sqlite.Statement {
	return sqlite.Statement{SQL: "DELETE FROM masked_drafts WHERE draft_id = ? AND EXISTS (SELECT 1 FROM drafts WHERE id = ? AND revision = ?)",
		Args: []any{draftID, draftID, revision}}
}

// chooseMask binds the masked draft d, about to be sent, to the alias it
// leaves from, made in SimpleLogin when its recipient has none the account
// can send from. The new alias's note names the site, so that the next mail
// there, and a send tried again, find it. The revision stays: what the user
// asked to send has not changed.
func (s *Service) chooseMask(ctx context.Context, d Draft) error {
	to := firstRecipient(d)
	if to == "" {
		return ErrMaskRecipient
	}
	choice, err := s.maskFor(ctx, d.AccountID, to, true)
	if err != nil {
		return err
	}
	if choice.AliasID == 0 {
		if choice, err = s.makeMask(ctx, d, strings.ToLower(to)); err != nil {
			return err
		}
	}
	_, err = s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "INSERT OR REPLACE INTO simplelogin_drafts(draft_id, alias) SELECT draft_id, ? FROM masked_drafts WHERE draft_id = ?", Args: []any{choice.Address, d.ID}},
		{SQL: "DELETE FROM masked_drafts WHERE draft_id = ?", Args: []any{d.ID}},
	})
	return err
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
	al, err := s.newMask(ctx, d.ID, mailbox, prefix, host, note)
	if err != nil {
		return MaskChoice{}, err
	}
	return MaskChoice{AliasID: al.ID, Address: al.Email, AccountID: d.AccountID}, nil
}

// newMask makes an alias in SimpleLogin that starts with prefix, for host
// ("" none), and caches it. Audited with the instance's host, for draftID (0 none).
func (s *Service) newMask(ctx context.Context, draftID, mailbox int64, prefix, host, note string) (SimpleLoginAlias, error) {
	c, r, err := s.simpleLoginOn(ctx)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if err := s.auditAPI(ctx, "CreateSimpleLoginAlias", draftID, simpleLoginHost(r.BaseURL)); err != nil {
		return SimpleLoginAlias{}, err
	}
	o, err := c.Options(ctx, host)
	if err != nil {
		return SimpleLoginAlias{}, simpleLoginErr(err)
	}
	if len(o.Suffixes) == 0 {
		return SimpleLoginAlias{}, errors.New("SimpleLogin offers no suffix for a new alias")
	}
	a, err := c.CreateCustom(ctx, simplelogin.CustomAlias{Prefix: aliasPrefix(prefix), SignedSuffix: o.Suffixes[0].SignedSuffix,
		MailboxIDs: []int64{mailbox}, Note: note}, host)
	if err != nil {
		return SimpleLoginAlias{}, simpleLoginErr(err)
	}
	return s.cacheSimpleLoginAlias(ctx, a)
}

// CreateMaskedAddress makes an alias to give to site, a web address or a
// name, forwarding to SimpleLogin's default mailbox, and caches it. Over the
// Local API it is audited with the instance's host.
func (s *Service) CreateMaskedAddress(ctx context.Context, site string) (SimpleLoginAlias, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	defer end()
	host := strings.ToLower(strings.TrimSpace(site))
	if _, rest, ok := strings.Cut(host, "://"); ok {
		host = rest
	}
	host, _, _ = strings.Cut(host, "/")
	if host == "" {
		return SimpleLoginAlias{}, errors.New("a masked address needs a site")
	}
	prefix, note := host, "Used on "+host
	if name := siteOfDomain(host); name != "" && strings.Contains(host, ".") {
		prefix = name
	} else {
		host, note = "", strings.TrimSpace(site)
	}
	mbs, err := s.simpleLoginMailboxes(ctx)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if len(mbs) == 0 { // the default comes first
		return SimpleLoginAlias{}, ErrSimpleLoginOff
	}
	return s.newMask(ctx, 0, mbs[0].ID, prefix, host, note)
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
