package agentmail

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Ported from mail-send-mcp's tests/test_send_email.py: the reply and
// forward rules, at the level of the plan core turns into a draft.

var accounts = []Account{
	{ID: 1, Name: "gmail", Addresses: []string{"franklin@gmail.com"}},
	{ID: 2, Name: "ETHZ", Addresses: []string{"franklin@ethz.ch"}},
}

func original(mod ...func(*Original)) Original {
	o := Original{
		MsgvaultID: 42, RFC822ID: "<rfc-id@example.com>", Subject: "Bonjour", SentAt: "2026-05-15 12:00:00",
		FromEmail: "alice@example.com", FromName: "Alice", To: []string{"franklin@gmail.com", "bob@example.com"},
		Cc: []string{"carol@example.com"}, Body: "Hello world\nLine 2", SourceEmail: "franklin@gmail.com",
	}
	for _, m := range mod {
		m(&o)
	}
	return o
}

func reply(t *testing.T, o Original, r ReplyRequest, accs []Account, sl SimpleLogin) Plan {
	t.Helper()
	if r.Lang == "" {
		r.Lang = "fr"
	}
	p, err := PlanReply(o, r, accs, sl)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func hasNote(p Plan, s string) bool {
	for _, n := range p.Notes {
		if strings.Contains(n, s) {
			return true
		}
	}
	return false
}

func TestReplyBasics(t *testing.T) {
	p := reply(t, original(), ReplyRequest{Body: "Salut Alice !", Quote: true, RespectReplyTo: true}, accounts, SimpleLogin{})
	if p.Subject != "Re: Bonjour" || !reflect.DeepEqual(p.To, []string{"alice@example.com"}) || p.Cc != nil {
		t.Fatalf("plan %+v", p)
	}
	if p.Body != "Salut Alice !" || p.References != "<rfc-id@example.com>" {
		t.Fatalf("body %q refs %q", p.Body, p.References)
	}
	for _, s := range []string{"Salut Alice !", "> Hello world", "> Line 2", "Le 15 mai 2026 à 12:00, Alice <alice@example.com> a écrit :"} {
		if !strings.Contains(p.Unthreaded, s) {
			t.Errorf("unthreaded body lacks %q:\n%s", s, p.Unthreaded)
		}
	}
	if p.From != "franklin@gmail.com" || p.FromSource != "addressed-to" {
		t.Errorf("from %q (%s)", p.From, p.FromSource)
	}
	en := reply(t, original(), ReplyRequest{Quote: true, Lang: "en"}, accounts, SimpleLogin{})
	if !strings.Contains(en.Unthreaded, "On May 15, 2026 at 12:00 PM, Alice <alice@example.com> wrote:") {
		t.Errorf("en attribution:\n%s", en.Unthreaded)
	}
	if noQuote := reply(t, original(), ReplyRequest{Body: "b"}, accounts, SimpleLogin{}); noQuote.Unthreaded != "b" {
		t.Errorf("unquoted %q", noQuote.Unthreaded)
	}
}

func TestReplySubjects(t *testing.T) {
	for in, want := range map[string]string{
		"Re: already prefixed": "Re: already prefixed", "Rép : Facture": "Rép : Facture", "Re : Facture": "Re : Facture",
		"AW: x": "AW: x", "TR: Facture": "Re: TR: Facture", "": "Re:",
	} {
		if got := ReplySubject(in); got != want {
			t.Errorf("ReplySubject(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"TR: Facture": "TR: Facture", "Fw: Facture": "Fw: Facture", "WG: Rechnung": "WG: Rechnung", "Bonjour": "Fwd: Bonjour", "": "Fwd:"} {
		if got := ForwardSubject(in); got != want {
			t.Errorf("ForwardSubject(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReferencesChain(t *testing.T) {
	p := reply(t, original(func(o *Original) { o.RFC822ID, o.References = "<parent@x.com>", "<root@x.com> <gp@x.com>" }), ReplyRequest{}, accounts, SimpleLogin{})
	if p.References != "<root@x.com> <gp@x.com> <parent@x.com>" {
		t.Errorf("chain %q", p.References)
	}
	if got := ReferencesChain("<a@x.com> <parent@x.com>", "<parent@x.com>"); got != "<a@x.com> <parent@x.com>" {
		t.Errorf("deduped chain %q", got)
	}
}

func TestReplyRecipients(t *testing.T) {
	all := reply(t, original(), ReplyRequest{Body: "b", ReplyAll: true}, accounts, SimpleLogin{})
	if !reflect.DeepEqual(all.To, []string{"alice@example.com"}) || !reflect.DeepEqual(all.Cc, []string{"bob@example.com", "carol@example.com"}) {
		t.Errorf("reply all %q %q", all.To, all.Cc)
	}
	extra := reply(t, original(), ReplyRequest{ReplyAll: true, Cc: []string{"extra@x.com"}, Bcc: []string{"fyi@x.com"}}, accounts, SimpleLogin{})
	if !reflect.DeepEqual(extra.Cc, []string{"extra@x.com", "bob@example.com", "carol@example.com"}) || !reflect.DeepEqual(extra.Bcc, []string{"fyi@x.com"}) {
		t.Errorf("extra %q %q", extra.Cc, extra.Bcc)
	}
	over := reply(t, original(), ReplyRequest{To: []string{"dimitri@x.com"}, Cc: []string{"laura@x.com", "tom@x.com"}}, accounts, SimpleLogin{})
	if !reflect.DeepEqual(over.To, []string{"dimitri@x.com"}) || !reflect.DeepEqual(over.Cc, []string{"laura@x.com", "tom@x.com"}) || over.Subject != "Re: Bonjour" {
		t.Errorf("override %+v", over)
	}
	if p := reply(t, original(), ReplyRequest{To: []string{"dimitri@x.com"}}, accounts, SimpleLogin{}); p.Cc != nil {
		t.Errorf("override without cc has cc %q", p.Cc)
	}
	if _, err := PlanReply(original(), ReplyRequest{To: []string{"d@x.com"}, ReplyAll: true}, accounts, SimpleLogin{}); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("to with reply_all: %v", err)
	}
	// Case never makes a duplicate, nor lets the user's own address back in.
	ci := reply(t, original(func(o *Original) {
		o.FromEmail, o.To, o.Cc = "Alice@Example.com", []string{"alice@example.com", "FRANKLIN@gmail.com"}, []string{"Bob@Example.com"}
	}), ReplyRequest{ReplyAll: true}, accounts, SimpleLogin{})
	if !reflect.DeepEqual(ci.To, []string{"Alice@Example.com"}) || !reflect.DeepEqual(ci.Cc, []string{"Bob@Example.com"}) {
		t.Errorf("case-insensitive reply all %q %q", ci.To, ci.Cc)
	}
}

func TestReplyTo(t *testing.T) {
	list := func(o *Original) { o.ReplyTo = []string{"list@lists.example.com"} }
	p := reply(t, original(list), ReplyRequest{RespectReplyTo: true}, accounts, SimpleLogin{})
	if !reflect.DeepEqual(p.To, []string{"list@lists.example.com"}) || !hasNote(p, "Reply-To") {
		t.Errorf("reply-to honoured: %+v", p)
	}
	if p := reply(t, original(list), ReplyRequest{}, accounts, SimpleLogin{}); !reflect.DeepEqual(p.To, []string{"alice@example.com"}) {
		t.Errorf("reply-to ignored: %q", p.To)
	}
	if p := reply(t, original(list), ReplyRequest{RespectReplyTo: true, To: []string{"dimitri@x.com"}}, accounts, SimpleLogin{}); !reflect.DeepEqual(p.To, []string{"dimitri@x.com"}) {
		t.Errorf("explicit to: %q", p.To)
	}
	same := func(o *Original) { o.ReplyTo = []string{"Alice@example.com"} }
	if p := reply(t, original(same), ReplyRequest{RespectReplyTo: true}, accounts, SimpleLogin{}); hasNote(p, "Reply-To") {
		t.Errorf("a note for a Reply-To that is the sender: %q", p.Notes)
	}
}

func TestReplyIdentity(t *testing.T) {
	p := reply(t, original(func(o *Original) { o.To = []string{"franklin@ethz.ch"} }), ReplyRequest{}, accounts, SimpleLogin{})
	if p.From != "franklin@ethz.ch" || p.FromSource != "addressed-to" {
		t.Errorf("addressed-to: %q %q", p.From, p.FromSource)
	}
	p = reply(t, original(func(o *Original) { o.To, o.Cc = []string{"x@y.example"}, []string{"FRANKLIN@ethz.ch"} }), ReplyRequest{}, accounts, SimpleLogin{})
	if p.From != "franklin@ethz.ch" || p.FromSource != "addressed-cc" {
		t.Errorf("addressed-cc: %q %q", p.From, p.FromSource)
	}
	p = reply(t, original(func(o *Original) {
		o.To, o.Cc, o.DeliveredTo, o.SourceEmail = []string{"z.hazy152@simplelogin.com"}, nil, []string{"franklin@ethz.ch"}, "nobody@unknown.test"
	}), ReplyRequest{}, accounts, SimpleLogin{})
	if p.From != "franklin@ethz.ch" || p.FromSource != "delivered-to" {
		t.Errorf("delivered-to: %q %q", p.From, p.FromSource)
	}
	p = reply(t, original(func(o *Original) { o.To, o.Cc = []string{"x@y.example"}, nil }), ReplyRequest{}, accounts, SimpleLogin{})
	if p.From != "franklin@gmail.com" || p.FromSource != "msgvault-source" {
		t.Errorf("msgvault-source: %q %q", p.From, p.FromSource)
	}
	p = reply(t, original(func(o *Original) {
		o.To, o.Cc, o.SourceEmail = []string{"someone@elsewhere.test"}, nil, "not-configured@nowhere.test"
	}), ReplyRequest{}, accounts, SimpleLogin{})
	if p.From != "" || !strings.HasPrefix(p.FromSource, "godwit-default") || !hasNote(p, "default account") {
		t.Errorf("default: %q %q %q", p.From, p.FromSource, p.Notes)
	}
	p = reply(t, original(), ReplyRequest{FromAccount: "ETHZ"}, accounts, SimpleLogin{})
	if p.From != "franklin@ethz.ch" || p.FromSource != "explicit" {
		t.Errorf("explicit: %q %q", p.From, p.FromSource)
	}
	if _, err := PlanReply(original(), ReplyRequest{FromAccount: "Nope"}, accounts, SimpleLogin{}); err == nil || !strings.Contains(err.Error(), "matches no Godwit account") || strings.Contains(err.Error(), "Nope") {
		t.Errorf("unknown from_account: %v", err)
	}
}

func TestResolveSender(t *testing.T) {
	accs := []Account{{Name: "velarihq.com", DisplayName: "Franklin", Addresses: []string{"franklin@velarihq.com", "admin@velarihq.com"}}}
	for in, want := range map[string]string{
		"admin@velarihq.com": "admin@velarihq.com", "ADMIN@velarihq.com": "admin@velarihq.com", "Admin <admin@velarihq.com>": "admin@velarihq.com",
		"velarihq.com": "franklin@velarihq.com", "VelariHQ.com": "franklin@velarihq.com", "franklin": "franklin@velarihq.com",
	} {
		if got, err := ResolveSender(in, accs); err != nil || got != want {
			t.Errorf("ResolveSender(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestAttributionTimes(t *testing.T) {
	defer func(l *time.Location) { time.Local = l }(time.Local)
	time.Local = time.FixedZone("CEST", 2*3600)
	at := func(sentAt string) string {
		return reply(t, original(func(o *Original) { o.SentAt = sentAt }), ReplyRequest{Body: "b", Quote: true}, accounts, SimpleLogin{}).Unthreaded
	}
	if s := at("2026-05-15 12:00:00+00:00"); !strings.Contains(s, "à 14:00") {
		t.Errorf("UTC not made local:\n%s", s)
	}
	if s := at("2026-05-15T12:00:00Z"); !strings.Contains(s, "à 14:00") {
		t.Errorf("Z not made local:\n%s", s)
	}
	if s := at("2026-05-15 12:00:00"); !strings.Contains(s, "à 12:00") {
		t.Errorf("naive time moved:\n%s", s)
	}
	if s := at("not-a-date"); !strings.Contains(s, "not-a-date") {
		t.Errorf("unparseable date lost:\n%s", s)
	}
	f, err := PlanForward(original(func(o *Original) { o.SentAt = "2026-05-15 12:00:00+00:00" }), ForwardRequest{To: []string{"x@y.com"}}, accounts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.Body, "Date: 2026-05-15 12:00:00+00:00") || !strings.Contains(f.Body, "Date: Fri, 15 May 2026 14:00:00 +0200") {
		t.Errorf("forward date:\n%s", f.Body)
	}
}

func TestHTMLFallbackNote(t *testing.T) {
	html := func(o *Original) { o.BodyFromHTML, o.Body = true, "converted text" }
	if p := reply(t, original(html), ReplyRequest{}, accounts, SimpleLogin{}); !hasNote(p, "HTML") {
		t.Errorf("reply notes %q", p.Notes)
	}
	if p, _ := PlanForward(original(html), ForwardRequest{To: []string{"x@y.com"}}, accounts); !hasNote(p, "HTML") {
		t.Errorf("forward notes %q", p.Notes)
	}
}

func TestForward(t *testing.T) {
	p, err := PlanForward(original(), ForwardRequest{Body: "FYI", To: []string{"x@y.com"}, Cc: []string{"z@y.com"}}, accounts)
	if err != nil {
		t.Fatal(err)
	}
	want := "FYI\n\n---------- Forwarded message ----------\nFrom: Alice <alice@example.com>\nDate: Fri, 15 May 2026 12:00:00\n" +
		"Subject: Bonjour\nTo: franklin@gmail.com, bob@example.com\nCc: carol@example.com\n\nHello world\nLine 2"
	if p.Subject != "Fwd: Bonjour" || p.Body != want || p.From != "franklin@gmail.com" || p.FromSource != "addressed-to" {
		t.Fatalf("forward %+v\nbody:\n%s", p, p.Body)
	}
	if _, err := PlanForward(original(), ForwardRequest{}, accounts); err == nil {
		t.Error("a forward to nobody")
	}
	if p, _ := PlanForward(original(), ForwardRequest{To: []string{"x@y.com"}, FromAccount: "ETHZ"}, accounts); p.From != "franklin@ethz.ch" || p.FromSource != "explicit" {
		t.Errorf("explicit forward from %q", p.From)
	}
}

// --- SimpleLogin ----------------------------------------------------------------

const (
	alias   = "northdata.shortcake881@simplelogin.com"
	reverse = "sales_at_northdata_de_nhuvj@simplelogin.co"
)

var slAccounts = []Account{
	{ID: 1, Name: "tranie.org", Addresses: []string{"franklin@tranie.org"}},
	{ID: 2, Name: "Velarihq admin", Addresses: []string{"admin@velarihq.com"}},
}

func aliasOriginal(mod ...func(*Original)) Original {
	o := original(func(o *Original) {
		o.FromEmail, o.ReplyTo, o.To, o.Cc = "sales@northdata.de", []string{reverse}, []string{alias}, nil
		o.SLEnvelopeTo, o.DeliveredTo, o.SourceEmail = []string{alias}, []string{"franklin@tranie.org"}, "franklin@tranie.org"
	})
	for _, m := range mod {
		m(&o)
	}
	return o
}

func aliases(a ...Alias) SimpleLogin {
	return SimpleLogin{Aliases: func() (map[string]Alias, error) {
		m := map[string]Alias{}
		for _, x := range a {
			m[strings.ToLower(x.Email)] = x
		}
		return m, nil
	}}
}

var enabled = Alias{Email: alias, Enabled: true, Mailboxes: []string{"admin@velarihq.com"}}

func TestReplyViaAlias(t *testing.T) {
	p := reply(t, aliasOriginal(), ReplyRequest{RespectReplyTo: true}, slAccounts, aliases(enabled))
	if p.From != "admin@velarihq.com" || p.ViaAlias != alias || !strings.HasPrefix(p.FromSource, "simplelogin-alias-mailbox") || !hasNote(p, alias) {
		t.Fatalf("via alias %+v", p)
	}
	if !reflect.DeepEqual(p.To, []string{reverse}) {
		t.Errorf("not to the reverse alias: %q", p.To)
	}
	// A reverse-alias Reply-To is hint enough when the header was stripped.
	p = reply(t, aliasOriginal(func(o *Original) { o.SLEnvelopeTo = nil }), ReplyRequest{RespectReplyTo: true}, slAccounts, aliases(enabled))
	if p.ViaAlias != alias || p.From != "admin@velarihq.com" {
		t.Errorf("no header: %+v", p)
	}
}

func TestOrdinaryReplyNeverReadsAliases(t *testing.T) {
	sl := SimpleLogin{Aliases: func() (map[string]Alias, error) { t.Fatal("aliases read for ordinary mail"); return nil, nil }}
	if p := reply(t, original(), ReplyRequest{RespectReplyTo: true}, accounts, sl); p.ViaAlias != "" {
		t.Errorf("via %q", p.ViaAlias)
	}
}

func TestReplyAliasFallbacks(t *testing.T) {
	off := SimpleLogin{Aliases: func() (map[string]Alias, error) { return nil, ErrAliasesOff }}
	p := reply(t, aliasOriginal(), ReplyRequest{}, slAccounts, off)
	if p.From != "franklin@tranie.org" || p.ViaAlias != "" || !hasNote(p, "SimpleLogin is off") {
		t.Errorf("off: %+v", p)
	}
	failing := SimpleLogin{Aliases: func() (map[string]Alias, error) { return nil, errors.New("could not reach SimpleLogin") }}
	if p := reply(t, aliasOriginal(), ReplyRequest{}, slAccounts, failing); p.From != "franklin@tranie.org" || !hasNote(p, "lookup failed") {
		t.Errorf("failing: %+v", p)
	}
	disabled := enabled
	disabled.Enabled = false
	if p := reply(t, aliasOriginal(), ReplyRequest{}, slAccounts, aliases(disabled)); p.From != "admin@velarihq.com" || !hasNote(p, "DISABLED") {
		t.Errorf("disabled: %+v", p)
	}
	elsewhere := enabled
	elsewhere.Mailboxes = []string{"elsewhere@example.com"}
	if p := reply(t, aliasOriginal(), ReplyRequest{}, slAccounts, aliases(elsewhere)); p.From != "franklin@tranie.org" || !hasNote(p, "elsewhere@example.com") {
		t.Errorf("mailbox not in Godwit: %+v", p)
	}
	p = reply(t, aliasOriginal(), ReplyRequest{FromAccount: "franklin@tranie.org"}, slAccounts, aliases(enabled))
	if p.From != "franklin@tranie.org" || p.FromSource != "explicit" || !hasNote(p, "will be refused") {
		t.Errorf("wrong mailbox: %+v", p)
	}
	if p := reply(t, aliasOriginal(), ReplyRequest{FromAccount: "admin@velarihq.com"}, slAccounts, aliases(enabled)); p.From != "admin@velarihq.com" || hasNote(p, "refused") {
		t.Errorf("right mailbox: %+v", p)
	}
	// The first mailbox Godwit has wins, in SimpleLogin's order.
	two := enabled
	two.Mailboxes = []string{"elsewhere@example.com", "Franklin@tranie.org", "admin@velarihq.com"}
	if p := reply(t, aliasOriginal(), ReplyRequest{}, slAccounts, aliases(two)); p.From != "franklin@tranie.org" {
		t.Errorf("mailbox order: %q", p.From)
	}
}

func TestIsReverseAlias(t *testing.T) {
	for _, a := range []string{"x@simplelogin.co", "x@SimpleLogin.io", "x@slmail.me", "x@aleeas.com", "x@sl.example.org", "x@mine.example"} {
		if !IsReverseAlias(a, "sl.example.org", map[string]bool{"mine.example": true}) {
			t.Errorf("%s is a reverse alias", a)
		}
	}
	for _, a := range []string{"x@example.com", "x@simplelogin.com", "not-an-address", ""} {
		if IsReverseAlias(a, "", nil) {
			t.Errorf("%s is not a reverse alias", a)
		}
	}
}

// --- addresses, names, sources ------------------------------------------------

func TestValidateAddress(t *testing.T) {
	for _, bad := range []string{"a b@c.com", "a@c.com, d@e.com", "a,b@c.com", "a\n@c.com", "not-an-email", "missing@tld", "@nolocal.com", "", "  "} {
		if err := ValidateAddress(bad); err == nil || !strings.HasPrefix(err.Error(), "not a valid email address") {
			t.Errorf("ValidateAddress(%q) = %v", bad, err)
		}
	}
	for _, good := range []string{"alice@example.com", "Alice Dupont <alice@example.com>", "ALICE@EXAMPLE.COM", "a.b+tag@sub.example.co.uk"} {
		if err := ValidateAddress(good); err != nil {
			t.Errorf("ValidateAddress(%q) = %v", good, err)
		}
	}
}

func TestParseSourceEmail(t *testing.T) {
	for _, c := range [][3]string{
		{"gmail", "franklin@gmail.com", "franklin@gmail.com"},
		{"apple-mail", "ftranie@ethz.ch", "ftranie@ethz.ch"},
		{"imap", "imap+starttls://franklin@tranie.org@127.0.0.1:1143", "franklin@tranie.org"},
		{"imap", "imaps://me@example.com@imap.example.com", "me@example.com"},
	} {
		if got, err := ParseSourceEmail(c[0], c[1]); err != nil || got != c[2] {
			t.Errorf("ParseSourceEmail(%q, %q) = %q, %v", c[0], c[1], got, err)
		}
	}
	for _, c := range [][2]string{{"imap", "imap://host:993"}, {"apple_messages", "+15551234567"}} {
		if _, err := ParseSourceEmail(c[0], c[1]); err == nil {
			t.Errorf("ParseSourceEmail(%q, %q) passed", c[0], c[1])
		}
	}
}

func TestHTMLToText(t *testing.T) {
	lines := func(s string) []string {
		var out []string
		for _, l := range strings.Split(HTMLToText(s), "\n") {
			if strings.TrimSpace(l) != "" {
				out = append(out, l)
			}
		}
		return out
	}
	if got := HTMLToText(`<html><head><title>ignored</title><style>body{color:red}</style></head><body><script>var x = 1 < 2;</script><p>visible</p></body></html>`); got != "visible" {
		t.Errorf("drops: %q", got)
	}
	if got := lines("<div>one</div><p>two</p><br>three<ul><li>a</li><li>b</li></ul>"); !reflect.DeepEqual(got, []string{"one", "two", "three", "a", "b"}) {
		t.Errorf("blocks: %q", got)
	}
	if got := lines("<table><tr><td>r1</td></tr><tr><td>r2</td></tr></table><h1>title</h1>"); !reflect.DeepEqual(got, []string{"r1", "r2", "title"}) {
		t.Errorf("rows: %q", got)
	}
	if got := HTMLToText("<p>Caf&eacute; &amp; th&#233; &lt;tag&gt;</p>"); got != "Café & thé <tag>" {
		t.Errorf("entities: %q", got)
	}
	if got := HTMLToText("<p>a</p><br><br><br><br><br><p>b   </p>"); got != "a\n\nb" {
		t.Errorf("blank runs: %q", got)
	}
	if got := HTMLToText("<p>one\n   two\tthree</p>"); got != "one two three" {
		t.Errorf("source spaces: %q", got)
	}
	for _, h := range []string{"<p>unclosed paragraph", "<div><span>mismatched</div></span>", "<a href=unquoted attr>link</a>", "<!-- comment only -->",
		"<p>a</p><![CDATA[weird]]>", "<<>><p>double angle</p>", `<img src="x.png" alt="pic"><br/>trailing`, "<style>unclosed style <p>swallowed", "plain text, no tags at all", ""} {
		HTMLToText(h) // never panics
	}
	if got := HTMLToText("<table width=600 <tr><td class=hero>Hello <b>there</b></td></tr><p>Unsubscribe <a href='#'>here</a>"); !strings.Contains(got, "there") {
		t.Errorf("marketing: %q", got)
	}
}

// --- follow-ups (tests/test_followups.py) -------------------------------------------

func TestFollowupSession(t *testing.T) {
	if ValidSession(" 20260514_101112_abc:1.x-y ") != "20260514_101112_abc:1.x-y" {
		t.Error("a valid session refused")
	}
	for _, bad := range []string{"", "a b", "a\nb", "a/b", "x;rm -rf", strings.Repeat("a", 129), "é"} {
		if ValidSession(bad) != "" {
			t.Errorf("ValidSession(%q) passed", bad)
		}
	}
	a, b := NewToken(), NewToken()
	if len(a) != 16 || a == b || strings.Trim(a, "0123456789abcdef") != "" {
		t.Errorf("tokens %q %q", a, b)
	}
}

func TestFollowupLedger(t *testing.T) {
	defer func(f func() time.Time) { now = f }(now)
	now = func() time.Time { return time.Date(2026, 5, 14, 10, 11, 12, 0, time.FixedZone("CEST", 2*3600)) }
	path := filepath.Join(t.TempDir(), "state", "ledger.jsonl")
	if _, err := Record(path, LedgerEntry{Token: "0011223344556677", Session: "s1", Tool: "send_email", Status: "draft_opened",
		To: []string{"a@b.com"}, Subject: "Réunion <demain> & co"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Record(path, LedgerEntry{Token: "8899aabbccddeeff", Session: "s2", Tool: "reply_to_email", Status: "sent", From: "me@x.com",
		To: []string{"a@b.com", "c@d.com"}, Cc: []string{"e@f.com"}, Subject: "Re: x", ReplyToMsgvaultID: 42, OriginalRFC822ID: "<rfc@x>"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"ts": "2026-05-14T08:11:12+00:00", "token": "0011223344556677", "session": "s1", "tool": "send_email", "status": "draft_opened", "from": null, "to": ["a@b.com"], "cc": [], "subject": "Réunion <demain> & co", "reply_to_msgvault_id": null, "original_rfc822_id": null}
{"ts": "2026-05-14T08:11:12+00:00", "token": "8899aabbccddeeff", "session": "s2", "tool": "reply_to_email", "status": "sent", "from": "me@x.com", "to": ["a@b.com", "c@d.com"], "cc": ["e@f.com"], "subject": "Re: x", "reply_to_msgvault_id": 42, "original_rfc822_id": "<rfc@x>"}
`
	if string(b) != want {
		t.Fatalf("ledger\n%s\nwant\n%s", b, want)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
	}
	home, _ := os.UserHomeDir()
	if got := LedgerPath(""); got != filepath.Join(home, ".local/state/hermes-followups/ledger.jsonl") {
		t.Errorf("default ledger %s", got)
	}
}
