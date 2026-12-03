package mail

import (
	"net/mail"
	"strings"
)

// Headers SimpleLogin adds to mail it forwards from an alias to a mailbox
// (simple-login/app, app/email/headers.py). X-SimpleLogin-Type is
// "Forward" on such mail and "Reply" on mail it relays from a mailbox to a
// contact; X-SimpleLogin-Envelope-To is the alias the mail was sent to,
// written even when the alias is in no To or Cc; X-SimpleLogin-Original-From
// is the sender as it was, present only when the user turned on "include
// original sender in email headers".
const (
	SimpleLoginTypeHeader         = "X-SimpleLogin-Type"
	SimpleLoginEnvelopeToHeader   = "X-SimpleLogin-Envelope-To"
	SimpleLoginOriginalFromHeader = "X-SimpleLogin-Original-From"
)

// simpleLoginForward fills p's SimpleLogin fields from the header of a mail
// SimpleLogin forwarded; mail it did not forward keeps them empty.
func (p *Parsed) simpleLoginForward(typ, envelopeTo, originalFrom string) {
	if !strings.EqualFold(strings.TrimSpace(typ), "Forward") {
		return
	}
	a, err := mail.ParseAddress(strings.TrimSpace(envelopeTo))
	if err != nil {
		return
	}
	p.SimpleLoginAlias = strings.ToLower(a.Address)
	if len(originalFrom) <= MaxListHeaderBytes {
		p.SimpleLoginOriginalFrom = strings.TrimSpace(originalFrom)
	}
}

// SimpleLoginSender is the real sender of a mail SimpleLogin forwarded,
// whose From is the sender's reverse alias: the X-SimpleLogin-Original-From
// header when the mail has one (SimpleLogin drops any the sender wrote and
// writes its own). Else only a name, from the reverse alias's display name
// by the user's sender format: "Name - local at domain" gives Name, any
// other the whole display name. With the "name only" format SimpleLogin
// copies the sender's own display name there, so an address in it is the
// sender's claim: addr stays "", and the reverse alias the address shown.
func SimpleLoginSender(from, originalFrom string) (name, addr string) {
	if originalFrom != "" {
		if a, err := mail.ParseAddress(originalFrom); err == nil {
			return strings.TrimSpace(a.Name), a.Address
		}
	}
	f, err := mail.ParseAddress(from)
	if err != nil {
		return "", ""
	}
	display := strings.TrimSpace(f.Name)
	if display == "" {
		return "", ""
	}
	if i := strings.LastIndex(display, " - "); i > 0 && atAddress(strings.TrimSpace(display[i+3:])) != "" {
		return strings.TrimSpace(display[:i]), ""
	}
	return display, ""
}

// AuthFailed reports whether the receiver's authentication results fail
// the From address from: a mail it did not really send.
func AuthFailed(from, authResults string) bool {
	return EvaluateSecurity(from, authResults).WarningKind == WarnAuthFailed
}

// atAddress is the address s spells as "local at domain" or
// "local(a)domain", "" when s is not one.
func atAddress(s string) string {
	var local, domain string
	if l, d, ok := strings.Cut(s, " at "); ok {
		local, domain = l, d
	} else if l, d, ok := strings.Cut(s, "(a)"); ok {
		local, domain = l, d
	} else {
		return ""
	}
	if strings.ContainsAny(local, " \t@") || strings.ContainsAny(domain, " \t@") || !strings.Contains(domain, ".") {
		return ""
	}
	a, err := mail.ParseAddress(local + "@" + domain)
	if err != nil {
		return ""
	}
	return a.Address
}
