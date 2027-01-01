package mail

import (
	"slices"
	"strings"
	"unicode"

	"github.com/godwit-email/godwit/core/lang"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Languages returns the languages that a good part of a mail is in, the main
// one first (lang.Detect), from what its sender wrote (ownText). None: too
// short, or not clear.
func Languages(text, htmlBody string) []string { return lang.Detect(ownText(text, htmlBody)) }

// maxLanguageHTML is how much of an HTML body ownText reads: a newsletter's
// language shows long before, and parsing takes some 10 ms a megabyte.
const maxLanguageHTML = 256 << 10

// maxLanguageText is how much of a text ownText reads.
const maxLanguageText = 32 << 10

// ownText is what the sender of a mail wrote in it: no quoted mail, signature
// (after "-- " or a closing), legal notice, phone's own line, code or hidden text. A mail
// that is only a forward gives the forwarded text.
func ownText(text, htmlBody string) string {
	read := func(quotes bool) string { return text }
	if htmlBody != "" {
		if len(htmlBody) > maxLanguageHTML {
			htmlBody = htmlBody[:maxLanguageHTML]
		}
		doc, err := html.Parse(strings.NewReader(htmlBody))
		if err != nil {
			return ""
		}
		read = func(quotes bool) string {
			var b strings.Builder
			writtenText(&b, doc, quotes)
			return b.String()
		}
	}
	visible := start(read(false))
	own := plainOwn(beforeReply(visible), false)
	if !strings.ContainsFunc(own, unicode.IsLetter) { // the reply is below the quote
		own = plainOwn(withoutLeads(visible), false)
	}
	if strings.ContainsFunc(own, unicode.IsLetter) {
		return own
	}
	return plainOwn(start(read(true)), true)
}

// withoutLeads is text without the lines over its quotes ("On … wrote:").
func withoutLeads(text string) string {
	var b strings.Builder
	for line := range strings.Lines(text) {
		if !isReplyLead(strings.TrimSpace(line)) {
			b.WriteString(line)
		}
	}
	return b.String()
}

func isReplyLead(line string) bool {
	return len(line) < 500 && replyHeader.MatchString(simplified(line)) || moreLead(line)
}

func moreLead(line string) bool {
	return len(line) < 500 && strings.HasSuffix(line, ":") && replyLead.MatchString(line)
}

// start is the start of a text, which tells its language.
func start(text string) string {
	if len(text) > maxLanguageText {
		text = strings.ToValidUTF8(text[:maxLanguageText], "")
	}
	return text
}

// replyLead is the line over a quote that the lexicons do not know; it ends
// in a colon.
var replyLead = ci(`^.{0,200}\d.{0,200}(?:\bskrev\b|kirjoitti|napsal|napísal|írta\b|a scris|yazdı|έγραψε|написа|作成|작성|\bva escriure\b|đã viết).{0,120}:$`)

// legalWords are in the notices that companies put below mail. A notice has
// two or more of them, whatever its language.
var legalWords = []string{
	"confidential", "privileged", "intended recipient", "intended solely", "unauthorized", "unauthorised", "in error", "disclaimer",
	"vertraulich", "rechtlich geschützt", "irrtümlich", "unbefugt", "richtige adressat", "confidentiel", "destinataire", "par erreur", "non autorisée",
	"confidencial", "destinatari", "por error", "por engano", "por erro", "autorización", "autorização", "secreto profesional", "riservat", "per errore", "non autorizzat",
	"vertrouwelijk", "geadresseerde", "ten onrechte", "fortrolig", "ved en fejl", "ved en feil", "konfidentiell", "av misstag", "luottamuksellis",
	"poufn", "omyłkowo", "adresat", "důvěrn", "omylem", "bizalmas", "confidențial", "din eroare", "gizli", "yanlışlıkla",
	"конфиденциальн", "конфіденційн", "по ошибке", "помилково", "機密", "誤って", "机密", "保密",
}

// addedLeads start a line that a mail program adds, in lower case; addedWords
// are in the warning that a company puts on mail from outside.
var (
	addedLeads = []string{
		"sent from my", "sent from outlook", "sent from mail", "sent from yahoo", "get outlook for", "gesendet von", "gesendet mit", "von meinem", "outlook für",
		"envoyé de mon", "envoyé depuis", "envoyé à partir", "télécharger outlook", "enviado desde", "enviado do meu", "enviado da", "enviado a partir",
		"inviato da", "verzonden vanaf", "verzonden met", "verzonden vanuit", "skickat från", "sendt fra", "lähetetty", "wysłane z", "wysłano z", "odesláno z",
		"отправлено с", "отправлено из", "надіслано з",
	}
	addedWords = []string{
		"originated outside", "originated from outside", "external email", "external e-mail", "external sender", "externer absender", "externe e-mail", "expéditeur externe",
	}
)

// closings start the line that ends a mail, in lower case. What follows, a
// name, a position, a company, is often in another language than the mail.
var closings = []string{
	"best regards", "kind regards", "warm regards", "regards", "best wishes", "sincerely", "yours sincerely", "yours faithfully",
	"cordialement", "bien cordialement", "très cordialement", "bien à", "salutations", "meilleures salutations", "sincères salutations", "amicalement", "bien amicalement",
	"mit freundlich", "mit besten", "mit herzlich", "freundliche gr", "viele gr", "beste gr", "liebe gr", "herzliche gr", "gruß", "gruss", "mfg",
	"met vriendelijke", "vriendelijke gr", "hartelijke gr", "groet", "un saludo", "saludos", "atentamente", "un cordial saludo", "atenciosamente", "cumprimentos", "melhores cumprimentos", "com os melhores",
	"cordiali saluti", "distinti saluti", "saluti", "un cordiale saluto", "med vänlig", "vänliga häls", "vänlig häls", "med venlig", "venlig hilsen", "venlige hilsner", "med vennlig", "vennlig hilsen", "mvh", "hälsningar", "hilsen",
	"ystävällisin", "terveisin", "pozdrawiam", "z poważaniem", "z wyrazami", "s pozdravem", "s pozdravom", "üdvözlettel", "cu stimă", "saygılar", "с уважением", "з повагою",
}

// A closing and the lines under it are short; the next part of a mail in two
// languages has longer ones.
const (
	maxClosing   = 45 // bytes
	maxUnderLine = 70
	maxUnder     = 10 // lines
)

// legalNotice reports whether a paragraph is a legal notice.
func legalNotice(para string) bool {
	found := 0
	for _, w := range legalWords {
		if strings.Contains(para, w) {
			if found++; found > 1 {
				return true
			}
		}
	}
	return false
}

// added reports whether a program wrote the line, in lower case.
func added(line string) bool {
	line = strings.TrimLeftFunc(line, func(r rune) bool { return !unicode.IsLetter(r) })
	return len(line) < 100 && slices.ContainsFunc(addedLeads, func(l string) bool { return strings.HasPrefix(line, l) }) ||
		slices.ContainsFunc(addedWords, func(w string) bool { return strings.Contains(line, w) })
}

// plainOwn is text without its quoted lines, unless quotes, and without what
// stands around a mail's own words.
func plainOwn(text string, quotes bool) string {
	var out, para []string
	under := 0 // lines since the closing; 0: not below one
	flush := func() {
		if !legalNotice(strings.ToLower(strings.Join(para, " "))) {
			out = append(out, para...)
		}
		para = para[:0]
	}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if quotes {
			line = strings.TrimLeft(line, "> ")
		}
		if strings.HasPrefix(line, ">") {
			continue
		}
		if line == "" {
			flush()
			continue
		}
		// the signature, a quote or a sealed text: to the end
		if line == "--" && len(out)+len(para) > 0 || strings.HasPrefix(line, "-----BEGIN PGP MESSAGE") ||
			!quotes && moreLead(line) {
			break
		}
		low := strings.ToLower(line)
		if added(low) {
			continue
		}
		if len(line) < maxClosing && len(out)+len(para) > 0 && slices.ContainsFunc(closings, func(c string) bool { return strings.HasPrefix(low, c) }) {
			under = 1
			continue
		}
		if under > 0 {
			if under++; len(line) < maxUnderLine && under <= maxUnder {
				continue
			}
			under = 0
		}
		para = append(para, line)
	}
	flush()
	return strings.Join(out, "\n")
}

// writtenText writes the text a reader sees below n, blocks apart; the quoted
// mail only with quotes.
func writtenText(b *strings.Builder, n *html.Node, quotes bool) bool {
	if n.Type == html.TextNode {
		b.WriteString(strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == '\t' {
				return ' '
			}
			return r
		}, StripInvisible(n.Data)))
		return true
	}
	switch n.DataAtom {
	case atom.Head, atom.Style, atom.Script, atom.Template, atom.Textarea, atom.Svg, atom.Code, atom.Pre, atom.Kbd, atom.Samp:
		if n.DataAtom != atom.Pre || n.FirstChild == nil || n.FirstChild.DataAtom == atom.Code || !plainPre(n) {
			return true
		}
		for line := range strings.Lines(allText(n)) { // a plain mail shown as HTML
			b.WriteString(line)
		}
		b.WriteString("\n\n")
		return true
	case atom.Br:
		b.WriteByte('\n')
		return true
	case atom.Blockquote:
		if !quotes {
			return true
		}
	}
	for _, a := range n.Attr {
		switch a.Key {
		case "id":
			if !quotes && (a.Val == "divRplyFwdMsg" || a.Val == "appendonsend") { // Outlook: the old mail follows
				return false
			}
			if a.Val == "Signature" || a.Val == "ms-outlook-mobile-signature" {
				return true
			}
		case "class":
			for c := range strings.FieldsSeq(a.Val) {
				switch c {
				case "gmail_quote", "yahoo_quoted", "protonmail_quote":
					if !quotes {
						return true
					}
				case "gmail_signature", "moz-signature", "protonmail_signature_block":
					return true
				}
			}
		case "style":
			if s := strings.ToLower(strings.ReplaceAll(a.Val, " ", "")); strings.Contains(s, "display:none") || strings.Contains(s, "visibility:hidden") {
				return true
			}
		}
	}
	block := textBlock(n)
	if block {
		b.WriteString("\n\n")
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if !writtenText(b, c, quotes) {
			return false
		}
	}
	if block {
		b.WriteString("\n\n")
	}
	return true
}

// plainPre reports whether a <pre> is a whole plain mail (some clients send
// one so) and not a piece of code: it is all the body has.
func plainPre(n *html.Node) bool {
	for p := n; p != nil && p.DataAtom != atom.Body; p = p.Parent {
		for _, next := range []func(*html.Node) *html.Node{func(x *html.Node) *html.Node { return x.NextSibling }, func(x *html.Node) *html.Node { return x.PrevSibling }} {
			for s := next(p); s != nil; s = next(s) {
				if strings.TrimSpace(allText(s)) != "" {
					return false
				}
			}
		}
	}
	return true
}

func allText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(allText(c))
	}
	return b.String()
}

func textBlock(n *html.Node) bool {
	switch n.DataAtom {
	case atom.P, atom.Div, atom.Ul, atom.Ol, atom.Li, atom.Table, atom.Tr, atom.Td, atom.Th, atom.Blockquote, atom.Hr, atom.Center,
		atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Dl, atom.Dt, atom.Dd:
		return true
	}
	return false
}
