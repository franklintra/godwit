package core

// Masked addresses (docs/adr/0073-masked-addresses.md): the user's
// SimpleLogin aliases (ADR 0053) and the Apple relay aliases their mail
// names (ADR 0058) as one list, by the site each was given to. Everything
// here but RenameSimpleLoginAlias reads stored data only.

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/simplelogin"
	"github.com/godwit-email/godwit/core/store"
	"golang.org/x/net/publicsuffix"
)

// MaskedAddress is an address that forwards to one of the user's accounts
// and hides it.
type MaskedAddress struct {
	// Provider is who forwards it: "simplelogin", or RelayApple.
	Provider string
	// AliasID is its SimpleLogin id, 0 for Apple's: Apple has no API, so
	// only the user can turn one off, in their Apple account.
	AliasID int64
	Address string // lower case
	// Label tells it from the site's other addresses: the user's note, else
	// the site's name, numbered when the site has several. It is never the
	// alias's Name, which the people written to see.
	Label string
	// Note is the note SimpleLogin keeps, which only the user sees.
	Note    string
	Enabled bool // Apple's are always true: Godwit cannot tell
	// Messages is the stored mail it forwarded; Last when the newest came.
	Messages int
	Last     time.Time
	// Senders are the domains that wrote to it, the one with most mail
	// first. More than one can mean that the site passed the address on.
	Senders   []string
	CreatedAt time.Time
}

// MaskedSite is a site and the masked addresses the user gave it.
type MaskedSite struct {
	Key       string // the site's name, lower case: "northdata"
	Name      string
	Addresses []MaskedAddress // oldest first
	Messages  int
	Last      time.Time
}

var usedOn = regexp.MustCompile(`(?i)^\s*used on\s+(\S+)\s*$`)

// personalDomains are more domains whose addresses belong to people:
// mail.Freemail's list serves the fraud checks and stays as it is.
var personalDomains = map[string]bool{
	"orange.fr": true, "wanadoo.fr": true, "free.fr": true, "sfr.fr": true, "laposte.net": true, "neuf.fr": true, "bbox.fr": true,
	"hotmail.fr": true, "outlook.fr": true, "live.fr": true, "gmx.fr": true, "bluewin.ch": true, "pm.me": true, "hey.com": true,
	"fastmail.com": true, "qq.com": true, "163.com": true, "126.com": true, "libero.it": true,
}

// siteOfDomain is the site a host or domain belongs to: "mail.shop.co.uk"
// is "shop". "" for a free mail provider's domain, which names no site.
func siteOfDomain(host string) string {
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), ".")
	root, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil || mail.Freemail(root) || personalDomains[root] {
		return ""
	}
	name, _, _ := strings.Cut(root, ".")
	return name
}

// aliasSite is the site a SimpleLogin alias was made for: the one its note
// names ("Used on shop.example", as SimpleLogin's browser extension and
// Godwit write it), else the prefix SimpleLogin's own suffix follows
// ("shop.word123@"), else the sender with most mail, else the whole prefix.
func aliasSite(address, note string, senders []string) string {
	if m := usedOn.FindStringSubmatch(note); m != nil {
		if site := siteOfDomain(m[1]); site != "" {
			return site
		}
	}
	local, _, _ := strings.Cut(address, "@")
	if i := strings.LastIndexByte(local, '.'); i > 0 {
		prefix := local[:i]
		if site := siteOfDomain(prefix); site != "" && strings.Contains(prefix, ".") {
			return site // the site's whole domain as the prefix: "kagi.com.word123@"
		}
		return prefix
	}
	return cmp.Or(senderSite(senders), local)
}

func senderSite(senders []string) string {
	for _, d := range senders {
		if site := siteOfDomain(d); site != "" {
			return site
		}
	}
	return ""
}

// siteName is key as the interface shows it.
func siteName(key string) string {
	r, n := utf8.DecodeRuneInString(key)
	if n == 0 {
		return key
	}
	return string(unicode.ToUpper(r)) + key[n:]
}

// maskedMail adds up, by address, the believed mail q selects: rows of
// address, sender, how many and the newest's date.
func (s *Service) maskedMail(ctx context.Context, q string, args ...any) (map[string]*MaskedAddress, error) {
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	out := map[string]*MaskedAddress{}
	senders := map[string]map[string]int{}
	for _, r := range rows.Values {
		k := store.Str(r[0])
		a := out[k]
		if a == nil {
			a = &MaskedAddress{Address: k}
			out[k], senders[k] = a, map[string]int{}
		}
		n := int(store.Int(r[2]))
		a.Messages += n
		if at := time.Unix(store.Int(r[3]), 0); at.After(a.Last) {
			a.Last = at
		}
		if d := addrDomain(store.Str(r[1])); d != "" {
			if root, err := publicsuffix.EffectiveTLDPlusOne(d); err == nil {
				d = root
			}
			senders[k][d] += n
		}
	}
	for k, a := range out {
		for d := range senders[k] {
			a.Senders = append(a.Senders, d)
		}
		slices.SortFunc(a.Senders, func(x, y string) int {
			return cmp.Or(senders[k][y]-senders[k][x], strings.Compare(x, y))
		})
	}
	return out, nil
}

// MaskedSites are the user's masked addresses by site, the site with the
// newest mail first and those with none last, by name. SimpleLogin's are
// every cached alias while the integration is on; Apple's are those that
// verified mail names.
func (s *Service) MaskedSites(ctx context.Context) ([]MaskedSite, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	return s.maskedSites(ctx)
}

func (s *Service) maskedSites(ctx context.Context) ([]MaskedSite, error) {
	sites := map[string]*MaskedSite{}
	add := func(key string, a MaskedAddress) {
		if sites[key] == nil {
			sites[key] = &MaskedSite{Key: key, Name: siteName(key)}
		}
		sites[key].Addresses = append(sites[key].Addresses, a)
	}
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return nil, err
	}
	if r.Enabled {
		domains, err := s.simpleLoginDomains(ctx)
		if err != nil {
			return nil, err
		}
		list := make([]string, 0, len(domains))
		for d := range domains {
			list = append(list, d)
		}
		trust, args := slTrusted("f", list)
		got, err := s.maskedMail(ctx, `SELECT f.alias, f.sender_email, count(*), max(m.date) FROM simplelogin_mail f JOIN messages m ON m.id = f.message_id
			WHERE `+trust+" AND "+notPurgedCond+" GROUP BY f.alias, f.sender_email", args...)
		if err != nil {
			return nil, err
		}
		aliases, err := s.simpleLoginAliases(ctx, "1")
		if err != nil {
			return nil, err
		}
		for _, al := range aliases {
			a := MaskedAddress{Address: al.Email}
			if g := got[al.Email]; g != nil {
				a = *g
			}
			a.Provider, a.AliasID, a.Note, a.Enabled, a.CreatedAt = "simplelogin", al.ID, al.Note, al.Enabled, al.CreatedAt
			add(aliasSite(al.Email, al.Note, a.Senders), a)
		}
	}
	apple, err := s.maskedMail(ctx, `SELECT r.alias, r.sender_email, count(*), max(m.date) FROM apple_relay_mail r JOIN messages m ON m.id = r.message_id
		WHERE r.verified != 0 AND r.alias != '' AND `+notPurgedCond+" GROUP BY r.alias, r.sender_email")
	if err != nil {
		return nil, err
	}
	for _, a := range apple {
		a.Provider, a.Enabled = RelayApple, true
		local, _, _ := strings.Cut(a.Address, "@")
		add(cmp.Or(senderSite(a.Senders), local), *a)
	}
	out := make([]MaskedSite, 0, len(sites))
	for _, site := range sites {
		slices.SortFunc(site.Addresses, func(x, y MaskedAddress) int {
			return cmp.Or(x.CreatedAt.Compare(y.CreatedAt), strings.Compare(x.Address, y.Address))
		})
		for i := range site.Addresses {
			a := &site.Addresses[i]
			a.Label = maskedLabel(*site, i)
			site.Messages += a.Messages
			if a.Last.After(site.Last) {
				site.Last = a.Last
			}
		}
		out = append(out, *site)
	}
	slices.SortFunc(out, func(x, y MaskedSite) int {
		return cmp.Or(y.Last.Compare(x.Last), strings.Compare(x.Key, y.Key))
	})
	return out, nil
}

// maskedLabel is MaskedAddress.Label of site's address i.
func maskedLabel(site MaskedSite, i int) string {
	note, _, _ := strings.Cut(strings.TrimSpace(site.Addresses[i].Note), "\n")
	if note = strings.Trim(note, " /\r\t"); note != "" && !usedOn.MatchString(note) {
		return note
	}
	if len(site.Addresses) == 1 {
		return site.Name
	}
	return site.Name + " " + strconv.Itoa(i+1)
}

// MaskedMail is a page of the mail that came to the masked addresses,
// newest first, wherever it is filed. cursor "" starts; NextCursor is ""
// past the last page.
func (s *Service) MaskedMail(ctx context.Context, addresses []string, cursor string, limit int) (MessagePage, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return MessagePage{}, err
	}
	defer end()
	var page MessagePage
	_, domains, err := s.simpleLoginBoxDomains(ctx)
	if err != nil {
		return page, err
	}
	keys := make([]string, 0, len(addresses))
	for _, a := range addresses {
		keys = append(keys, mail.AddrKey(a))
	}
	list := encodeList(keys)
	trust, targs := slTrusted("f", domains)
	c := `m.id IN (SELECT f.message_id FROM simplelogin_mail f WHERE f.alias IN (SELECT value FROM json_each(?)) AND ` + trust + `
		UNION SELECT r.message_id FROM apple_relay_mail r WHERE r.verified != 0 AND r.alias IN (SELECT value FROM json_each(?))) AND ` + notPurgedCond
	args := append(append([]any{list}, targs...), list)
	if cursor != "" {
		d, id, err := decodeCursor(cursor)
		if err != nil {
			return page, err
		}
		c += " AND (m.date < ? OR (m.date = ? AND m.id < ?))"
		args = append(args, d, d, id)
	}
	limit = clampLimit(limit)
	rows, err := s.db.Query(ctx, "SELECT "+msgCols+" FROM messages m WHERE "+c+" ORDER BY m.date DESC, m.id DESC LIMIT ?", append(args, limit+1)...)
	if err != nil {
		return page, err
	}
	for _, r := range rows.Values[:min(len(rows.Values), limit)] {
		page.Items = append(page.Items, scanSummary(r))
	}
	if len(rows.Values) > limit {
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(last.Date.Unix(), last.ID)
	}
	if err := s.fillFromNames(ctx, page.Items); err != nil {
		return MessagePage{}, err
	}
	return page, nil
}

// simpleLoginBoxDomains is whether the integration is on and the domains a
// believed forward comes from, whatever the mailbox mode.
func (s *Service) simpleLoginBoxDomains(ctx context.Context) (bool, []string, error) {
	r, err := s.simpleLoginRow(ctx)
	if err != nil || !r.Enabled {
		return false, nil, err
	}
	d, err := s.simpleLoginDomains(ctx)
	if err != nil {
		return false, nil, err
	}
	out := make([]string, 0, len(d))
	for k := range d {
		out = append(out, k)
	}
	return true, out, nil
}

// MaxAliasNote is the longest note RenameSimpleLoginAlias takes, in characters.
const MaxAliasNote = 200

// RenameSimpleLoginAlias sets the alias's note in SimpleLogin, which names
// it in Godwit, and caches it. The note is the user's alone: the alias's
// Name, which the people written to see, stays. Over the Local API it is
// audited with the instance's host.
func (s *Service) RenameSimpleLoginAlias(ctx context.Context, aliasID int64, note string) (SimpleLoginAlias, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	defer end()
	note = strings.TrimSpace(note)
	if r := []rune(note); len(r) > MaxAliasNote {
		note = string(r[:MaxAliasNote])
	}
	c, r, err := s.simpleLoginOn(ctx)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if _, err := s.simpleLoginAlias(ctx, "id = ?", aliasID); err != nil {
		return SimpleLoginAlias{}, err
	}
	if err := s.auditAPI(ctx, "RenameSimpleLoginAlias", aliasID, simpleLoginHost(r.BaseURL)); err != nil {
		return SimpleLoginAlias{}, err
	}
	if err := c.Update(ctx, aliasID, simplelogin.AliasPatch{Note: &note}); err != nil {
		return SimpleLoginAlias{}, simpleLoginErr(err)
	}
	a, err := c.Alias(ctx, aliasID)
	if err != nil {
		return SimpleLoginAlias{}, simpleLoginErr(err)
	}
	return s.cacheSimpleLoginAlias(ctx, a)
}
