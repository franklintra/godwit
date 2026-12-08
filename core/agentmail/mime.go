package agentmail

import (
	"bufio"
	"bytes"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"

	gmail "github.com/godwit-email/godwit/core/mail"
	"golang.org/x/net/html"
)

// rawInfo is what a reply needs from a message's raw MIME beyond what
// msgvault's tables hold.
type rawInfo struct {
	inReplyTo, references              string
	replyTo, deliveredTo, slEnvelopeTo []string
	body                               string
	fromHTML                           bool
}

// parseRaw reads raw's headers and body text; nil when raw is nil or has
// no header block at all.
func parseRaw(raw []byte) *rawInfo {
	if len(raw) == 0 {
		return nil
	}
	h, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(raw))).ReadMIMEHeader()
	if err != nil && len(h) == 0 {
		return nil
	}
	info := &rawInfo{
		inReplyTo:    first(h, "In-Reply-To"),
		references:   first(h, "References"),
		replyTo:      headerAddresses(h, "Reply-To"),
		deliveredTo:  headerAddresses(h, "Delivered-To", "X-Original-To"),
		slEnvelopeTo: headerAddresses(h, "X-SimpleLogin-Envelope-To"),
	}
	info.body, info.fromHTML = bodyFromRaw(raw)
	return info
}

func first(h textproto.MIMEHeader, name string) string {
	v := h.Values(name)
	if len(v) == 0 {
		return ""
	}
	return strings.TrimSpace(v[0])
}

var (
	angled = regexp.MustCompile(`<([^<>\s]+@[^<>\s]+)>`)
	wordRE = regexp.MustCompile(`[^\s,;<>"']+@[^\s,;<>"']+`)
)

// headerAddresses are the bare addresses of the headers names, every field
// of each in order, without repeats; none when they are absent. A value
// net/mail refuses (a broken encoded word, a stray quote) still yields the
// addresses it holds.
func headerAddresses(h textproto.MIMEHeader, names ...string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(a string) {
		if a = strings.TrimSpace(a); a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	for _, name := range names {
		for _, v := range h.Values(name) {
			if l, err := mail.ParseAddressList(v); err == nil {
				for _, a := range l {
					add(a.Address)
				}
				continue
			}
			if m := angled.FindAllStringSubmatch(v, -1); len(m) > 0 {
				for _, x := range m {
					add(x[1])
				}
				continue
			}
			for _, w := range wordRE.FindAllString(v, -1) {
				add(w)
			}
		}
	}
	return out
}

// bodyFromRaw is the message's text: its non-empty text/plain body, else
// its text/html body as text (fromHTML), else a text part it attached
// (Apple Mail sends a one-line body as ATT00001.txt), plain before HTML;
// "" when it has none (an invitation, a PDF on its own).
func bodyFromRaw(raw []byte) (text string, fromHTML bool) {
	p, err := gmail.Parse(raw)
	if err != nil {
		return "", false
	}
	if strings.TrimSpace(p.Text) != "" {
		return p.Text, false
	}
	if t := HTMLToText(p.HTML); strings.TrimSpace(t) != "" {
		return t, true
	}
	for _, kind := range []string{"text/plain", "text/html"} {
		for _, a := range p.Attachments {
			if strings.ToLower(a.ContentType) != kind || strings.TrimSpace(string(a.Data)) == "" {
				continue
			}
			s := string(gmail.ValidText(a.Data, a.Charset, kind == "text/html"))
			if kind == "text/plain" {
				return s, false
			}
			if t := HTMLToText(s); strings.TrimSpace(t) != "" {
				return t, true
			}
		}
	}
	return "", false
}

var (
	dropTags  = map[string]bool{"script": true, "style": true, "head": true, "title": true}
	breakTags = map[string]bool{"p": true, "div": true, "tr": true, "li": true, "br": true, "table": true, "ul": true, "ol": true,
		"dl": true, "dt": true, "dd": true, "blockquote": true, "pre": true, "section": true, "article": true, "header": true,
		"footer": true, "hr": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true}
	inlineSpace = regexp.MustCompile(`[ \t\r\n\f\v]+`)
	blankRun    = regexp.MustCompile(`\n{3,}`)
)

// HTMLToText flattens HTML into text good enough to quote under "> ": a
// line break at each block, entities decoded, scripts, styles and the head
// dropped, runs of spaces collapsed and at most one blank line in a row. It
// never fails, whatever the markup.
func HTMLToText(src string) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	drop := 0
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			lines := strings.Split(b.String(), "\n")
			for i, l := range lines {
				lines[i] = strings.TrimRight(l, " \t\r\f\v")
			}
			return strings.TrimSpace(blankRun.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch {
			case dropTags[tag] && tt == html.StartTagToken:
				drop++
			case dropTags[tag] && tt == html.EndTagToken:
				drop = max(0, drop-1)
			case breakTags[tag]:
				b.WriteByte('\n')
			}
		case html.TextToken:
			if drop == 0 {
				b.WriteString(inlineSpace.ReplaceAllString(string(z.Text()), " "))
			}
		}
	}
}
