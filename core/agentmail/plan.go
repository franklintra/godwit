package agentmail

import (
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
)

// Account is a Godwit account as the agent mail tools name it: Name is its
// alias in Godwit (else its address), Addresses every address it can send
// as, its own first and then its identities'.
type Account struct {
	ID          int64
	Name        string
	DisplayName string // the From name, also accepted as a from_account
	Addresses   []string
	Default     bool
	ReceiveOnly bool
}

// ResolveSender is the address from names: one of the accounts' addresses
// (an exact address wins, so an identity is never taken for its account's
// own address), else the first address of the account so named. The error
// lists what is available but never repeats from, which may name an
// account the caller cannot see.
func ResolveSender(from string, accounts []Account) (string, error) {
	want := strings.ToLower(strings.TrimSpace(from))
	if a, err := mail.ParseAddress(from); err == nil {
		want = strings.ToLower(a.Address)
	}
	for _, acc := range accounts {
		for _, addr := range acc.Addresses {
			if strings.ToLower(addr) == want {
				return addr, nil
			}
		}
	}
	name := strings.ToLower(strings.TrimSpace(from))
	for _, acc := range accounts {
		if name == strings.ToLower(acc.Name) || acc.DisplayName != "" && name == strings.ToLower(acc.DisplayName) {
			if len(acc.Addresses) == 0 {
				return "", fmt.Errorf("account %s has no email address", acc.Name)
			}
			return acc.Addresses[0], nil
		}
	}
	var avail []string
	for _, a := range accounts {
		avail = append(avail, fmt.Sprintf("%s (%s)", a.Name, strings.Join(a.Addresses, ", ")))
	}
	return "", fmt.Errorf("from_account matches no Godwit account; available: %s", strings.Join(avail, ", "))
}

// own maps each of the accounts' addresses, lower case, to it as configured.
func own(accounts []Account) map[string]string {
	m := map[string]string{}
	for _, a := range accounts {
		for _, addr := range a.Addresses {
			if _, ok := m[strings.ToLower(addr)]; !ok {
				m[strings.ToLower(addr)] = addr
			}
		}
	}
	return m
}

// DeriveIdentity is the user's address a reply or a forward of o goes from,
// and why (from_source): the one it was addressed to (To, then Cc), then
// the one it was delivered to (Delivered-To, X-Original-To: alias mail,
// whose To is an alias Godwit never heard of), then msgvault's source
// account. "" when none is the user's, for Godwit's default account.
func DeriveIdentity(o Original, accounts []Account) (addr, reason string) {
	mine := own(accounts)
	for _, f := range []struct {
		l      []string
		reason string
	}{{o.To, "addressed-to"}, {o.Cc, "addressed-cc"}, {o.DeliveredTo, "delivered-to"}} {
		for _, c := range f.l {
			if a, ok := mine[strings.ToLower(c)]; ok && c != "" {
				return a, f.reason
			}
		}
	}
	if src := strings.TrimSpace(o.SourceEmail); src != "" {
		if a, ok := mine[strings.ToLower(src)]; ok {
			return a, "msgvault-source"
		}
		return "", "godwit-default (msgvault source not in Godwit)"
	}
	return "", "godwit-default"
}

// Alias is a SimpleLogin alias as Godwit's SimpleLogin cache holds it;
// Mailboxes in SimpleLogin's order (the first is its primary).
type Alias struct {
	Email     string
	Enabled   bool
	Mailboxes []string
}

// ErrAliasesOff: Godwit's SimpleLogin integration is off, so the aliases
// are unknown.
var ErrAliasesOff = errors.New("SimpleLogin is off in Godwit")

// Aliases gives the user's aliases by lower-case address, read when a reply
// needs them.
type Aliases func() (map[string]Alias, error)

// reverseAliasDomains are SimpleLogin's own domains for reverse aliases
// (the addresses mail to a contact goes to).
var reverseAliasDomains = map[string]bool{"simplelogin.co": true, "simplelogin.io": true, "slmail.me": true, "aleeas.com": true}

// IsReverseAlias reports whether addr looks like a SimpleLogin reverse
// alias: at one of SimpleLogin's domains, at one of domains (those Godwit
// saw the user's reverse aliases at), or at the user's own instance host.
func IsReverseAlias(addr, host string, domains map[string]bool) bool {
	_, d, ok := strings.Cut(strings.ToLower(strings.TrimSpace(addr)), "@")
	if !ok || d == "" {
		return false
	}
	if reverseAliasDomains[d] || domains[d] {
		return true
	}
	host = strings.ToLower(host)
	return host != "" && (d == host || strings.HasSuffix(host, "."+d))
}

// SimpleLogin is what a reply needs to know of the user's SimpleLogin.
type SimpleLogin struct {
	Aliases Aliases
	Host    string          // the instance's host, such as app.simplelogin.io
	Domains map[string]bool // more reverse-alias domains
}

func (sl SimpleLogin) looksLike(o Original) bool {
	if len(o.SLEnvelopeTo) > 0 {
		return true
	}
	for _, a := range append(slices.Clone(o.ReplyTo), o.FromEmail) {
		if a != "" && IsReverseAlias(a, sl.Host, sl.Domains) {
			return true
		}
	}
	return false
}

// aliasFor is the alias o came through, if any. It reads the aliases only
// for mail that looks forwarded by SimpleLogin, so an ordinary reply never
// does; it never fails: what the user should know lands in notes.
func (sl SimpleLogin) aliasFor(o Original, notes *[]string) *Alias {
	if sl.Aliases == nil || !sl.looksLike(o) {
		return nil
	}
	m, err := sl.Aliases()
	switch {
	case errors.Is(err, ErrAliasesOff):
		*notes = append(*notes, "This message came through a SimpleLogin alias, but SimpleLogin is off in Godwit, so the sending identity was guessed from headers.")
		return nil
	case err != nil:
		*notes = append(*notes, fmt.Sprintf("SimpleLogin lookup failed (%v); the sending identity was guessed from headers instead.", err))
		return nil
	}
	for _, l := range [][]string{o.SLEnvelopeTo, o.To, o.Cc, o.DeliveredTo} {
		for _, c := range l {
			if a, ok := m[strings.ToLower(strings.TrimSpace(c))]; ok {
				if !a.Enabled {
					*notes = append(*notes, fmt.Sprintf("SimpleLogin alias %s is DISABLED: SimpleLogin will refuse to relay this reply. Turn it on before sending.", a.Email))
				}
				return &a
			}
		}
	}
	return nil
}

// identityFromAlias is the first of the alias's mailboxes that is one of
// the user's addresses: SimpleLogin relays a reply only from a mailbox of
// that alias, so this beats every header rule (Delivered-To goes stale when
// the alias moves to another mailbox).
func identityFromAlias(a Alias, accounts []Account, notes *[]string) (addr, reason string, ok bool) {
	mine := own(accounts)
	for _, mb := range a.Mailboxes {
		if addr, found := mine[strings.ToLower(mb)]; found {
			*notes = append(*notes, fmt.Sprintf("Reply goes out as SimpleLogin alias %s: sent from %s, which SimpleLogin rewrites to the alias.", a.Email, addr))
			return addr, "simplelogin-alias-mailbox (" + a.Email + ")", true
		}
	}
	mbs := strings.Join(a.Mailboxes, ", ")
	if mbs == "" {
		mbs = "(no mailbox)"
	}
	*notes = append(*notes, fmt.Sprintf("SimpleLogin alias %s forwards to %s, none of which is a Godwit account or identity: SimpleLogin will refuse a reply from any other address. Add that mailbox to Godwit, or reply from SimpleLogin's dashboard.", a.Email, mbs))
	return "", "", false
}

// ReplyRequest is what reply_to_email was asked.
type ReplyRequest struct {
	Body string
	// To set (non-nil) replaces the recipients, Cc then taken as it is;
	// nil replies to the original's Reply-To or sender.
	To, Cc, Bcc    []string
	ReplyAll       bool
	Quote          bool
	RespectReplyTo bool
	FromAccount    string
	Lang           string
}

// Plan is a reply or a forward as it is to be drafted.
type Plan struct {
	To, Cc, Bcc []string
	Subject     string
	// Body is what the draft says: for a reply, the user's text (Godwit
	// quotes the original itself when it has it); for a forward, the text
	// and the forwarded block.
	Body string
	// Unthreaded is a reply's body when Godwit does not have the original:
	// the user's text and the original quoted from msgvault.
	Unthreaded string
	From       string // "" for Godwit's default account
	FromSource string
	ViaAlias   string
	References string // a reply's References header
	Notes      []string
}

// PlanReply is the reply to o that r asks for, from one of accounts.
func PlanReply(o Original, r ReplyRequest, accounts []Account, sl SimpleLogin) (Plan, error) {
	if r.To != nil && r.ReplyAll {
		return Plan{}, errors.New("give either to or reply_all, not both; with to, give cc too")
	}
	p := Plan{Bcc: r.Bcc}
	var replyTo []string
	for _, a := range o.ReplyTo {
		if a != "" {
			replyTo = append(replyTo, a)
		}
	}
	if r.To != nil {
		p.To, p.Cc = slices.Clone(r.To), slices.Clone(r.Cc)
	} else {
		switch {
		case r.RespectReplyTo && len(replyTo) > 0:
			p.To = slices.Clone(replyTo)
			if o.FromEmail != "" && !slices.ContainsFunc(replyTo, func(a string) bool { return strings.EqualFold(a, o.FromEmail) }) {
				p.Notes = append(p.Notes, fmt.Sprintf("Recipient taken from the original's Reply-To (%s) rather than From (%s).", strings.Join(replyTo, ", "), o.FromEmail))
			}
		case o.FromEmail != "":
			p.To = []string{o.FromEmail}
		}
		p.Cc = slices.Clone(r.Cc)
		if r.ReplyAll {
			// Compared in lower case: Alice@Example.com in To must not
			// come back as alice@example.com in Cc.
			excluded := map[string]bool{}
			for k := range own(accounts) {
				excluded[k] = true
			}
			if o.SourceEmail != "" {
				excluded[strings.ToLower(o.SourceEmail)] = true
			}
			for _, a := range p.To {
				excluded[strings.ToLower(a)] = true
			}
			have := map[string]bool{}
			for _, c := range p.Cc {
				have[strings.ToLower(c)] = true
			}
			for _, e := range append(slices.Clone(o.To), o.Cc...) {
				low := strings.ToLower(e)
				if e == "" || excluded[low] || have[low] {
					continue
				}
				p.Cc = append(p.Cc, e)
				have[low] = true
			}
		}
	}
	p.Subject = ReplySubject(o.Subject)
	if o.BodyFromHTML {
		p.Notes = append(p.Notes, "The original had no plain-text part; the quoted body was converted from HTML and may read roughly.")
	}
	p.Body, p.Unthreaded = r.Body, r.Body
	if r.Quote {
		quoted := QuoteBody(o.SentAt, o.FromName, o.FromEmail, o.Body, r.Lang)
		p.Unthreaded = quoted
		if r.Body != "" {
			p.Unthreaded = r.Body + "\n\n" + quoted
		}
	}
	alias := sl.aliasFor(o, &p.Notes)
	if alias != nil {
		p.ViaAlias = alias.Email
	}
	switch {
	case r.FromAccount != "":
		from, err := ResolveSender(r.FromAccount, accounts)
		if err != nil {
			return Plan{}, err
		}
		p.From, p.FromSource = from, "explicit"
		if alias != nil && !slices.ContainsFunc(alias.Mailboxes, func(m string) bool { return strings.EqualFold(m, from) }) {
			mbs := slices.Clone(alias.Mailboxes)
			for i := range mbs {
				mbs[i] = strings.ToLower(mbs[i])
			}
			slices.Sort(mbs)
			list := strings.Join(mbs, ", ")
			if list == "" {
				list = "none"
			}
			p.Notes = append(p.Notes, fmt.Sprintf("from_account resolved to %s, which is not a mailbox of alias %s (%s). SimpleLogin only relays a reply sent from the alias's own mailbox, so this one will be refused and the recipient will get nothing.", from, alias.Email, list))
		}
	default:
		var ok bool
		if alias != nil {
			p.From, p.FromSource, ok = identityFromAlias(*alias, accounts, &p.Notes)
		}
		if !ok {
			p.From, p.FromSource = DeriveIdentity(o, accounts)
			if p.From == "" {
				p.Notes = append(p.Notes, fmt.Sprintf("No Godwit account matched this message (%s); Godwit's default account will be used. Pass from_account to choose.", p.FromSource))
			}
		}
	}
	p.References = ReferencesChain(o.References, o.RFC822ID)
	return p, nil
}

// ForwardRequest is what forward_email was asked.
type ForwardRequest struct {
	Body        string
	To, Cc, Bcc []string
	FromAccount string
}

// PlanForward is the forward of o that r asks for, from one of accounts.
func PlanForward(o Original, r ForwardRequest, accounts []Account) (Plan, error) {
	if len(r.To) == 0 {
		return Plan{}, errors.New("to must hold at least one recipient")
	}
	p := Plan{To: r.To, Cc: r.Cc, Bcc: r.Bcc, Subject: ForwardSubject(o.Subject)}
	if o.BodyFromHTML {
		p.Notes = append(p.Notes, "The original had no plain-text part; the forwarded body was converted from HTML and may read roughly.")
	}
	p.Body = ForwardBlock(o)
	if r.Body != "" {
		p.Body = r.Body + "\n\n" + p.Body
	}
	if r.FromAccount != "" {
		from, err := ResolveSender(r.FromAccount, accounts)
		if err != nil {
			return Plan{}, err
		}
		p.From, p.FromSource = from, "explicit"
		return p, nil
	}
	p.From, p.FromSource = DeriveIdentity(o, accounts)
	if p.From == "" {
		p.Notes = append(p.Notes, fmt.Sprintf("No Godwit account matched this message (%s); Godwit's default account will be used. Pass from_account to choose.", p.FromSource))
	}
	return p, nil
}
