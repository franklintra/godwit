package agentmail

import (
	"fmt"
	"net/mail"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// ValidateAddress refuses anything that is not exactly one usable address.
// The display-name form (Alice Dupont <alice@example.com>) passes; the
// shapes a model plausibly writes by mistake do not: two addresses in one
// string, a space or a line break in the address, a bare local part, or a
// domain without a dot (single-label intranet hosts are never mailed here,
// and user@gmial-style typos are caught before they reach SMTP).
func ValidateAddress(addr string) error {
	if strings.TrimSpace(addr) == "" {
		return fmt.Errorf("not a valid email address: empty")
	}
	if strings.ContainsAny(addr, "\r\n") {
		return fmt.Errorf("not a valid email address (contains a line break): %q", addr)
	}
	list, err := mail.ParseAddressList(addr)
	if err != nil {
		return fmt.Errorf("not a valid email address: %q", addr)
	}
	if len(list) != 1 {
		return fmt.Errorf("not a valid email address: expected exactly one address, got %d in %q; pass several recipients as separate list items", len(list), addr)
	}
	a := list[0].Address
	if strings.ContainsFunc(a, unicode.IsSpace) {
		return fmt.Errorf("not a valid email address (contains a space): %q", addr)
	}
	at := strings.LastIndexByte(a, '@')
	if at <= 0 || at == len(a)-1 {
		return fmt.Errorf("not a valid email address: %q", addr)
	}
	if !strings.Contains(a[at+1:], ".") {
		return fmt.Errorf("not a valid email address (its domain has no dot): %q", addr)
	}
	return nil
}

var monthFR = [...]string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}

// parseSentAt reads msgvault's sent_at (2026-08-17 11:22:31+00:00, with a
// T or a Z too). One with an offset is turned into local time: formatting
// it as stored shifted every attribution line by the local offset. One
// without is left as it is.
func parseSentAt(s string) (time.Time, bool) {
	raw := strings.TrimSpace(strings.Replace(s, "T", " ", 1))
	if strings.HasSuffix(raw, "Z") {
		raw = strings.TrimSuffix(raw, "Z") + "+00:00"
	}
	for _, layout := range []string{"2006-01-02 15:04:05-07:00", "2006-01-02 15:04:05-0700", "2006-01-02 15:04-07:00"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.In(time.Local), true
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// AttributionDate is sent_at for a quote's attribution line, in lang ("fr":
// 15 mai 2026 à 12:00; otherwise English: May 15, 2026 at 12:00 PM); as
// stored when it does not parse.
func AttributionDate(sentAt, lang string) string {
	t, ok := parseSentAt(sentAt)
	if !ok {
		return sentAt
	}
	if lang == "fr" {
		return fmt.Sprintf("%d %s %d à %s", t.Day(), monthFR[t.Month()-1], t.Year(), t.Format("15:04"))
	}
	return t.Format("Jan 2, 2006 at 3:04 PM")
}

// ForwardDate is sent_at for a forwarded block's Date line, in local time
// (Fri, 15 May 2026 14:00:00 +0200; no offset when it had none).
func ForwardDate(sentAt string) string {
	t, ok := parseSentAt(sentAt)
	switch {
	case !ok:
		return sentAt
	case hasOffset(sentAt):
		return t.Format("Mon, 02 Jan 2006 15:04:05 -0700")
	}
	return t.Format("Mon, 02 Jan 2006 15:04:05")
}

func hasOffset(s string) bool {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "Z") {
		return true
	}
	i := strings.LastIndexAny(s, "+-")
	return i > 10 // past the date's own dashes
}

// QuoteBody is the original as a "> " quote under an attribution line, as
// a mail client writes it: "Le 15 mai 2026 à 12:00, Alice <a@x> a écrit :"
// or "On May 15, 2026 at 12:00 PM, Alice <a@x> wrote:".
func QuoteBody(sentAt, fromName, fromEmail, body, lang string) string {
	who := strings.TrimSpace(fromName)
	if who == "" {
		who = fromEmail
	}
	date := ""
	if sentAt != "" {
		date = AttributionDate(sentAt, lang)
	}
	addr := ""
	if fromEmail != "" {
		addr = " <" + fromEmail + ">"
	}
	var attribution string
	switch {
	case lang == "fr" && date != "":
		attribution = fmt.Sprintf("Le %s, %s%s a écrit :", date, who, addr)
	case lang == "fr":
		attribution = who + addr + " a écrit :"
	case date != "":
		attribution = fmt.Sprintf("On %s, %s%s wrote:", date, who, addr)
	default:
		attribution = who + addr + " wrote:"
	}
	var q []string
	for _, line := range splitLines(body) {
		q = append(q, "> "+line)
	}
	return strings.TrimRight(attribution+"\n"+strings.Join(q, "\n"), " \t\r\n")
}

// splitLines splits as Python's str.splitlines: no empty last line for a
// trailing break.
func splitLines(s string) []string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// ReferencesChain is a reply's References header (RFC 5322 §3.6.4): the
// parent's References, then the parent's Message-ID, without repeats.
func ReferencesChain(parentRefs, parentID string) string {
	var chain []string
	seen := map[string]bool{}
	for _, r := range strings.Fields(parentRefs) {
		if !seen[r] {
			seen[r] = true
			chain = append(chain, r)
		}
	}
	if parentID != "" && !seen[parentID] {
		chain = append(chain, parentID)
	}
	return strings.Join(chain, " ")
}

// The subject prefixes a reply or a forward does not stack a second one
// on: French clients write "TR:" for forwards and "Rép :" for replies,
// German ones "AW:" and "WG:".
var (
	replyPrefixes   = []string{"re:", "re :", "rép:", "rép :", "rep:", "rep :", "aw:", "antw:"}
	forwardPrefixes = []string{"fwd:", "fwd :", "fw:", "fw :", "tr:", "tr :", "wg:"}
)

func hasPrefix(subject string, prefixes []string) bool {
	s := strings.ToLower(strings.TrimSpace(subject))
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// ReplySubject is subject with "Re: " before it, unless it has a reply prefix.
func ReplySubject(subject string) string {
	switch {
	case hasPrefix(subject, replyPrefixes):
		return subject
	case subject == "":
		return "Re:"
	}
	return "Re: " + subject
}

// ForwardSubject is subject with "Fwd: " before it, unless it has a forward prefix.
func ForwardSubject(subject string) string {
	switch {
	case hasPrefix(subject, forwardPrefixes):
		return subject
	case subject == "":
		return "Fwd:"
	}
	return "Fwd: " + subject
}

// ForwardBlock is the original as a forwarded block: a header line, From,
// Date, Subject, To and Cc, then its body.
func ForwardBlock(o Original) string {
	lines := []string{
		"---------- Forwarded message ----------",
		strings.TrimSpace(fmt.Sprintf("From: %s <%s>", o.FromName, o.FromEmail)),
		"Date: " + ForwardDate(o.SentAt),
		"Subject: " + o.Subject,
	}
	if len(o.To) > 0 {
		lines = append(lines, "To: "+strings.Join(o.To, ", "))
	}
	if len(o.Cc) > 0 {
		lines = append(lines, "Cc: "+strings.Join(o.Cc, ", "))
	}
	return strings.Join(append(lines, "", o.Body), "\n")
}

// SafeAttachmentName flattens a sender's file name into one safe path
// component: control characters and / \ : become _, and an empty name, "."
// or ".." becomes "attachment".
func SafeAttachmentName(name string) string {
	s := strings.Map(func(r rune) rune {
		if r < ' ' || r == '/' || r == '\\' || r == ':' {
			return '_'
		}
		return r
	}, name)
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." {
		return "attachment"
	}
	return s
}

// UniqueName is name, or "stem (n).ext" with the first n not allocated yet,
// recorded in allocated: a message may carry a.pdf, "a (1).pdf" and a.pdf.
func UniqueName(name string, allocated map[string]bool) string {
	if !allocated[name] {
		allocated[name] = true
		return name
	}
	ext := filepath.Ext(name)
	if ext == name {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for n := 1; ; n++ {
		if c := fmt.Sprintf("%s (%d)%s", stem, n, ext); !allocated[c] {
			allocated[c] = true
			return c
		}
	}
}

// ParseSourceEmail is the account address of a msgvault source: its
// identifier for gmail and apple-mail, the user of an imap URL
// (imap+starttls://franklin@tranie.org@127.0.0.1:1143). Other sources
// (chats) are not mail.
func ParseSourceEmail(sourceType, identifier string) (string, error) {
	switch sourceType {
	case "gmail", "apple-mail":
		return identifier, nil
	case "imap":
		s := identifier
		if _, after, ok := strings.Cut(s, "://"); ok {
			s = after
		}
		if i := strings.LastIndexByte(s, ':'); i >= 0 {
			s = s[:i]
		}
		if i := strings.LastIndexByte(s, '@'); i > 0 && strings.Contains(s[:i], "@") {
			return s[:i], nil
		}
		return "", fmt.Errorf("could not read an email address from the IMAP source %q", identifier)
	}
	return "", fmt.Errorf("source type %q is not an email source; reply and forward need gmail, imap or apple-mail", sourceType)
}
