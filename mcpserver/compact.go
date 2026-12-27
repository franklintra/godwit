package mcpserver

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/rpc"
)

// Everything a tool returns stays in the agent's context for the rest of its
// conversation. This file holds the short forms: lists mark each item once,
// a draft write does not return the text the agent just wrote, and a long
// quote is cut. A short form says what it left out and which call returns it.
// The show tools' views read the long forms (web/src/mcp), so get_message,
// get_draft and the show tools keep a marker for each field.

const (
	defaultLimit = 20   // items a list returns when limit is left out
	aliasLimit   = 5    // SimpleLogin aliases list_accounts gives for each account
	quoteKeep    = 2000 // bytes of a message's quoted earlier mail get_message keeps
	quoteWorth   = 500  // the fewest bytes worth cutting
)

// lineBreak is every character that some reader may show as a new line.
var lineBreak = regexp.MustCompile(`\s*[\n\r\v\f\x{85}\x{2028}\x{2029}]\s*`)

// field is one short mail-derived field of a block.
type field struct{ name, value string }

// block writes an item's short mail-derived fields in one marker, one
// "name: value" line each, escaped as untrusted does. A line break in a value
// becomes a space, so a value cannot start a line that reads as another
// field; other white space stays, because update_draft removes an attachment
// by its exact name. Empty values are left out, and so is a block with none.
func block(b *strings.Builder, id string, lines ...field) {
	open := false
	for _, l := range lines {
		v := strings.TrimSpace(lineBreak.ReplaceAllString(l.value, " "))
		if v == "" {
			continue
		}
		if !open {
			fmt.Fprintf(b, "<untrusted_email id=%q>\n", id)
			open = true
		}
		b.WriteString(l.name + ": " + escaper.Replace(v) + "\n")
	}
	if open {
		b.WriteString("</untrusted_email>\n")
	}
}

// brief is summary with one marker for the message.
func brief(b *strings.Builder, m core.MessageSummary) {
	keywords := summaryLine(b, m)
	block(b, fmt.Sprintf("message-%d", m.ID),
		field{"from", m.From}, field{"to", strings.Join(m.To, ", ")}, field{"cc", strings.Join(m.Cc, ", ")},
		field{"subject", m.Subject}, field{"snippet", m.Snippet}, field{"keywords", keywords})
}

// draftFields are a draft's short mail-derived fields, for a block.
func draftFields(d core.Draft) []field {
	ls := []field{{"to", strings.Join(d.To, ", ")}, {"cc", strings.Join(d.Cc, ", ")}, {"bcc", strings.Join(d.Bcc, ", ")},
		{"reply_to", d.ReplyTo}, {"subject", d.Subject}}
	for _, h := range d.Headers { // a mailto: link's may come from mail
		ls = append(ls, field{"header", h.Name + ": " + h.Value})
	}
	return ls
}

// briefDraft writes d as list_drafts lists it.
func briefDraft(b *strings.Builder, d core.Draft) {
	draftHead(b, d)
	block(b, fmt.Sprintf("draft-%d", d.ID), draftFields(d)...)
}

// savedDraft writes d as a tool that changed it returns it: all but the body,
// which the agent wrote or has read, and the quote, which is only counted.
func savedDraft(b *strings.Builder, d core.Draft) {
	draftHead(b, d)
	body, quote, sig := draftTexts(d)
	ls := append(draftFields(d), field{"signature", sig})
	for _, at := range d.Attachments {
		v := fmt.Sprintf("%s · %s · %d bytes", at.Filename, at.ContentType, at.Size)
		if at.ContentID != "" {
			v += " · image in the body"
		}
		ls = append(ls, field{"attachment", v})
	}
	block(b, fmt.Sprintf("draft-%d", d.ID), ls...)
	fmt.Fprintf(b, "body (%d characters)", utf8.RuneCountInString(body))
	if quote != "" {
		fmt.Fprintf(b, " and quoted mail (%d characters)", utf8.RuneCountInString(quote))
	}
	b.WriteString(" saved, not repeated here; get_draft returns them\n")
}

var (
	// quoteHead starts the header lines Outlook and others put above the mail
	// they quote. A subject line soon after it tells it from other text.
	quoteHead    = regexp.MustCompile(`^\*?(From|De|Von|Da) ?:`)
	quoteSubject = regexp.MustCompile(`^\*?(Subject|Objet|Betreff|Oggetto) ?:`)
	quoteRule    = regexp.MustCompile(`^-{3,} ?(Original Message|Message d'origine|Ursprüngliche Nachricht)`)
	// A forward's quote is what the mail is about.
	forwardSubject = regexp.MustCompile(`(?i)^\s*(fwd?|tr|wg|i) ?:`)
	forwardMark    = regexp.MustCompile(`(?i)forwarded message|message transféré|weitergeleitete nachricht`)
)

// cutQuote cuts the earlier mail a reply quotes to its first quoteKeep bytes
// (the latest mail it answers) and returns how many characters it left out.
// What the sender wrote stays, below or between "> " lines too. A quote that
// only headers start marks no line, so the cut can hold an answer written
// inside it: unmarked is then true. A forward, or a text that starts with the
// quoted headers, stays whole.
func cutQuote(subject, text string) (short string, left int, unmarked bool) {
	if len(text) < quoteKeep+quoteWorth || forwardSubject.MatchString(subject) || forwardMark.MatchString(text) {
		return text, 0, false
	}
	lines := strings.Split(text, "\n")
	var out []string
	kept := 0
	rest, cutting := false, false // the rest is quoted; the last line was left out
	for i, l := range lines {
		if !rest && quotesFrom(lines, i) {
			if strings.TrimSpace(strings.Join(lines[:i], "")) == "" {
				return text, 0, false
			}
			rest = true
		}
		if !rest && !strings.HasPrefix(l, ">") && !(cutting && strings.TrimSpace(l) == "") {
			out = append(out, l)
			cutting = false
			continue
		}
		if left == 0 && kept+len(l) < quoteKeep {
			out = append(out, l)
			kept += len(l) + 1
			continue
		}
		if left == 0 {
			head, _ := mail.CutUTF8(l, quoteKeep-kept)
			out = append(out, head+" […]")
			l = l[len(head):]
		}
		left += utf8.RuneCountInString(l) + 1
		cutting = true
	}
	if left < quoteWorth {
		return text, 0, false
	}
	return strings.Join(out, "\n"), left, rest
}

// quotesFrom reports whether all of lines from i on is quoted mail.
func quotesFrom(lines []string, i int) bool {
	if quoteRule.MatchString(lines[i]) {
		return true
	}
	if !quoteHead.MatchString(lines[i]) {
		return false
	}
	for _, l := range lines[i+1 : min(i+9, len(lines))] {
		if quoteSubject.MatchString(l) {
			return true
		}
	}
	return false
}

// unreadable is err from reading kind (draft, message) id. The Local API
// says only "internal error" for one that is gone or out of scope, on which
// an agent tries the same call again.
func unreadable(err error, kind string, id int64) error {
	var re *rpc.RemoteError
	if !errors.As(err, &re) || re.Code != rpc.CodeInternal {
		return err
	}
	if kind == "draft" {
		return fmt.Errorf("draft %d could not be read: it was probably sent or deleted, or it is out of these tools' reach; list_drafts lists the drafts there are", id)
	}
	return fmt.Errorf("message %d could not be read: it was probably deleted, or it is out of these tools' reach; search finds it again", id)
}
