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
// header when the mail has one, else what SimpleLogin wrote in the reverse
// alias's display name by the user's sender format: "Name - local at
// domain", "Name - local(a)domain", "local at domain", "local(a)domain" or
// just "Name". addr is "" when the display name names no address (the
// format with the name alone, or none); name is "" when it names none. The
// result is only what SimpleLogin claims: a reader shows it only for mail
// whose From is a reverse alias of the user's SimpleLogin.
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
	if a := atAddress(display); a != "" {
		return "", a
	}
	if i := strings.LastIndex(display, " - "); i >= 0 {
		if a := atAddress(strings.TrimSpace(display[i+3:])); a != "" {
			return strings.TrimSpace(display[:i]), a
		}
	}
	return display, ""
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
