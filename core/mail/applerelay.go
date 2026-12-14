package mail

import (
	"cmp"
	"net/mail"
	"regexp"
	"strings"

	"github.com/emersion/go-msgauth/authres"
)

// Apple's private email relay (docs/adr/0058-apple-private-relay.md): "Sign
// in with Apple" addresses at privaterelay.appleid.com and iCloud's "Hide My
// Email" aliases forward to the user's real address. A forwarded mail comes
// From a relay address of Apple's that stands for the sender, its local part
// the sender's address spelled out, as in
// no-reply_at_shop_example_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com, and
// is signed by privaterelay.appleid.com. Mail the forwarding address sends to
// that relay address reaches the sender from the alias. Apple publishes no
// list of a user's aliases.

// AppleRelayDomain is the domain Apple's relay addresses are at.
const AppleRelayDomain = "privaterelay.appleid.com"

// appleRelaySuffix ends the local part of a relay address that stands for a
// sender: an id of the alias, then one of the sender.
var appleRelaySuffix = regexp.MustCompile(`_[a-z0-9]{6,16}_[0-9a-f]{6,12}$`)

// appleAliasDomains are the domains a relay alias of the user's can be at:
// "Sign in with Apple" addresses and "Hide My Email" ones.
var appleAliasDomains = map[string]bool{AppleRelayDomain: true, "icloud.com": true, "me.com": true, "mac.com": true}

// IsAppleRelay reports whether addr is at Apple's relay domain.
func IsAppleRelay(addr string) bool {
	return keyDomain(AddrKey(addr)) == AppleRelayDomain
}

// AppleRelaySender is the address a relay address of Apple's stands for,
// lower case: "no-reply_at_shop_example_<ids>@privaterelay.appleid.com" is
// "no-reply@shop.example". It is "" for any other address, a user's own
// alias at the relay domain among them.
func AppleRelaySender(addr string) string {
	k := AddrKey(addr)
	at := strings.LastIndexByte(k, '@')
	if at <= 0 || k[at+1:] != AppleRelayDomain {
		return ""
	}
	local := k[:at]
	if !appleRelaySuffix.MatchString(local) {
		return ""
	}
	local = appleRelaySuffix.ReplaceAllString(local, "")
	i := strings.LastIndex(local, "_at_")
	if i <= 0 || i+4 >= len(local) {
		return ""
	}
	domain := strings.ReplaceAll(local[i+4:], "_", ".")
	if !strings.Contains(domain, ".") || strings.Contains(domain, "..") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return ""
	}
	a, err := mail.ParseAddress(local[:i] + "@" + domain)
	if err != nil {
		return ""
	}
	return strings.ToLower(a.Address)
}

// IsAppleRelayReverse reports whether addr is a relay address that stands
// for a sender: mail to it reaches the sender only from the address the
// alias forwards to.
func IsAppleRelayReverse(addr string) bool { return AppleRelaySender(addr) != "" }

// AppleRelayVerified reports whether the receiver's authentication results
// (ReceiverAuthenticationResults) show that Apple's relay sent the mail from
// from: From is a relay address standing for a sender, a DKIM signature of
// privaterelay.appleid.com or DMARC for it passed, and neither DMARC nor
// DKIM for it failed. Anyone can write such a From; only Apple can sign for
// its domain. The sender's display name plays no part: a relayed mail keeps
// the name its sender wrote, a brand's included.
func AppleRelayVerified(from, authResults string) bool {
	if !IsAppleRelayReverse(from) || authResults == "" {
		return false
	}
	id, results, err := parseSecurityAuthenticationResults(authResults)
	if err != nil || strings.TrimSpace(id) == "" {
		return false
	}
	pass := false
	for _, res := range results {
		switch r := res.(type) {
		case *authres.DKIMResult:
			d := strings.ToLower(cmp.Or(r.Domain, strings.TrimPrefix(r.Identifier, "@")))
			if at := strings.LastIndexByte(d, '@'); at >= 0 {
				d = d[at+1:]
			}
			if d != AppleRelayDomain {
				continue
			}
			switch r.Value {
			case authres.ResultPass:
				pass = true
			case authres.ResultFail:
				return false
			}
		case *authres.DMARCResult:
			if strings.ToLower(strings.TrimSpace(r.From)) != AppleRelayDomain {
				continue
			}
			switch r.Value {
			case authres.ResultPass:
				pass = true
			case authres.ResultFail:
				return false
			}
		}
	}
	return pass
}

// AppleRelayAlias is the user's relay alias a mail Apple forwarded from from
// was sent to: the first address of to, then cc, at a relay alias domain
// that is no relay address standing for a sender. "" when none is: the mail
// may have reached the forwarding address through an alias it does not
// name.
func AppleRelayAlias(from string, to, cc []string) string {
	f := AddrKey(from)
	for _, l := range [][]string{to, cc} {
		for _, a := range l {
			k := AddrKey(a)
			if k == "" || k == f || !appleAliasDomains[keyDomain(k)] || IsAppleRelayReverse(k) {
				continue
			}
			if _, err := mail.ParseAddress(k); err == nil {
				return k
			}
		}
	}
	return ""
}

// keyDomain is the domain of an address key (AddrKey), "" for none.
func keyDomain(k string) string {
	if at := strings.LastIndexByte(k, '@'); at >= 0 {
		return k[at+1:]
	}
	return ""
}
