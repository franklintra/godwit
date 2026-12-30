package mail

import (
	"regexp"
	"strings"
	"unicode"
)

// looseCode finds the codes the hints of signInCode miss, because a sender
// puts its name in the sentence ("Votre code de sécurité EA est : 887962"),
// words it its own way ("Here is the Steam Guard code you need to login:")
// or writes the code in another shape than six digits ("XTQXN", "5506",
// "ewya64"). It asks for more in return: the lines around the code must
// speak of a code and of signing in, and of nothing else that has codes (a
// promotion, a booking, a parcel). It runs only where signInCode found
// nothing. Codes that differ are left to the reader.
func looseCode(s string) string {
	if !codeSpoken.MatchString(s) {
		return ""
	}
	m := looseMail{s: s, codes: map[int]bool{}}
	offset := 0
	for line := range strings.SplitSeq(s, "\n") {
		if t := strings.TrimSpace(line); t != "" || offset == 0 { // the subject stays first, empty or not
			at := offset + strings.Index(line, t)
			m.lines = append(m.lines, codeLine{t, at})
		}
		offset += len(line) + 1
	}
	if m.lines[0].text == "" || otherCode.MatchString(m.lines[0].text) { // no subject, or a reply's
		return ""
	}
	for _, find := range []func(looseMail, int) string{looseMail.labelled, looseMail.alone} {
		code, conflict := "", false
		for i := range m.lines {
			if v := find(m, i); v != "" {
				conflict = conflict || code != "" && code != v
				code = v
			}
		}
		if conflict {
			return ""
		}
		if code != "" {
			return code
		}
	}
	return ""
}

// looseMail is a mail's text and its lines that say something, the subject
// first.
type looseMail struct {
	s     string
	lines []codeLine
	codes map[int]bool // the lines read so far that speak of a code, or not
}

// spoken: line i speaks of a code.
func (m looseMail) spoken(i int) bool {
	v, ok := m.codes[i]
	if !ok {
		v = codeSpoken.MatchString(m.lines[i].text)
		m.codes[i] = v
	}
	return v
}

type codeLine struct {
	text string
	at   int // where it starts in the mail's text
}

// anyCode is any wording for a code: a hint, or the bare word.
var anyCode = "(?:" + codeHint + "|" + words(func(l lexicon) string { return l.codeWords }) + ")"

var (
	codeSpoken    = ci(anyCode)
	ambiguousHint = ci(ambiguousHints)
	otherCode     = ci(words(func(l lexicon) string { return l.otherCode }))
	// labelledAfter: a code after a line's words for it and a colon or a
	// copula, the sender's words between them: "le code dans votre
	// application : NTKRC9". A sentence's end ends the words.
	labelledAfter = ci(anyCode + `(?:[^\n.!?:：]|\.\w){0,90}(?:[:：]|\s` + copulas + `)[\s"'「【\[(*]*` + codeToken)
	// labelledBefore: a code before the words for it: "462818 is your Vercel
	// log in code".
	labelledBefore = ci(codeToken + `\s*` + words(func(l lexicon) string { return l.codeBefore }) + `\s*(?:[^\n.!?:：]|\.\w){0,40}?` + anyCode)
)

// enteredCode: "Please enter 694258 when prompted", a code no word names.
var enteredCode = ci(words(func(l lexicon) string { return l.enter }) + `\s+([0-9]{3}[ -][0-9]{3}|[0-9]{6,8})\b`)

// labelled is the code that line i names.
func (m looseMail) labelled(i int) string {
	line := m.lines[i]
	if !m.spoken(i) {
		return m.entered(i)
	}
	end := line.at + len(line.text)
	if i+1 < len(m.lines) { // the code may open the next line: "… est le suivant :\n869249 Ce code est valable"
		end = m.lines[i+1].at + len(m.lines[i+1].text)
	}
	found := ""
	for _, re := range []*regexp.Regexp{labelledAfter, labelledBefore} {
		text := m.s[line.at:end]
		if re == labelledBefore {
			text = line.text
		}
		if !strings.ContainsAny(text, "0123456789-") {
			continue
		}
		loc := re.FindStringSubmatchIndex(text)
		if loc == nil || loc[0] > len(line.text) {
			continue
		}
		v := codeAt(m.s, line.at+loc[2], line.at+loc[3])
		if v == "" || !looseShape(v) || !strings.ContainsFunc(v, unicode.IsDigit) && !strings.Contains(v, "-") || !m.signsIn(i, v) {
			continue
		}
		if found != "" && found != v {
			return ""
		}
		found = v
	}
	return found
}

// entered is the code line i tells to enter without a word for it.
func (m looseMail) entered(i int) string {
	line := m.lines[i]
	if i == 0 || !strings.ContainsAny(line.text, "0123456789") {
		return ""
	}
	loc := enteredCode.FindStringSubmatchIndex(line.text)
	if loc == nil {
		return ""
	}
	v := codeAt(m.s, line.at+loc[2], line.at+loc[3])
	if v == "" || !m.signsIn(i, v) {
		return ""
	}
	return v
}

// alone is the code that is all line i says, near a line that speaks of it.
func (m looseMail) alone(i int) string {
	if i == 0 {
		return ""
	}
	line := m.lines[i]
	text := strings.TrimRight(line.text, ".")
	v, ok := aloneShape(text)
	if !ok || !m.signsIn(i, v) {
		return ""
	}
	if strings.ContainsFunc(v, unicode.IsDigit) || strings.Contains(v, "-") {
		return v
	}
	// Letters alone are a word more often than a code: the line above, or the
	// subject, must hand it over, and the mail not write it as a word.
	if !m.spoken(i-1) && !strings.Contains(m.lines[0].text, v) {
		return ""
	}
	for _, f := range strings.FieldsFunc(m.s, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if f != v && strings.EqualFold(f, v) {
			return ""
		}
	}
	return v
}

// aloneShape reads a whole line as a code: digits (482913, 482 913,
// 4 8 2 9 1 3), letters and digits (28K6B, ewya64), groups with a dash
// (G7H-E6E, JFK-ATT) or five to eight capitals (XTQXN).
func aloneShape(s string) (string, bool) {
	if loneToken.MatchString(s) {
		v := codeAt(s, 0, len(s))
		if v == "" { // capitals that codeAt wants six of
			v = s
		}
		capitals := v == strings.ToUpper(v)
		if !strings.ContainsFunc(v, unicode.IsDigit) && (!capitals || len(v) < 5 || len(v) > 8) {
			return "", false
		}
		return v, looseShape(v)
	}
	v, ok := codeShaped(s)
	return v, ok && looseShape(v)
}

var loneToken = regexp.MustCompile(`^(?:[A-Z0-9]{2,5}-[A-Z0-9]{3,6}|[A-Za-z0-9]{4,10})$`)
var yearLike = regexp.MustCompile(`^(?:19|20)[0-9]{2}$`)

// looseShape: not a number that other things have, a year or a long one (a
// company's or a customer's number).
func looseShape(v string) bool {
	digits := strings.Trim(v, "0123456789") == ""
	return !digits || len(v) <= 8 && !yearLike.MatchString(v)
}

// signsIn: around line i, the mail speaks of a code and of signing in, and
// of no other code.
func (m looseMail) signsIn(i int, code string) bool {
	subject := m.lines[0].text
	spoken, signs := false, m.about(0)
	for j := max(0, i-3); j < min(len(m.lines), i+3); j++ {
		text := m.lines[j].text
		if j > 0 && otherCode.MatchString(text) {
			return false
		}
		if m.spoken(j) {
			spoken = spoken || j > 0 || i == 0
			signs = signs || codeEnter.MatchString(text)
		}
		signs = signs || m.about(j) || m.spoken(j) && otpShaped(code) && ambiguousHint.MatchString(text)
	}
	if strings.Contains(subject, code) { // "Code de confirmation Acme : G7H-E6E"
		spoken = true
		signs = signs || ambiguousHint.MatchString(subject) && (strings.Contains(code, "-") || strings.Trim(code, "0123456789") == "")
	}
	return spoken && signs
}

// about: line i is about signing in.
func (m looseMail) about(i int) bool {
	return signInContext.MatchString(m.lines[i].text) || strongHint.MatchString(m.lines[i].text)
}
