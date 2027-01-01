package mail

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"slices"
	"strings"
	"time"
)

// Mail put away (ADR 0076) waits in one folder of its account, SnoozeFolder,
// with a state message there for each conversation: what it names and when it
// comes back. The user's devices share nothing but the mail server, so this
// is how each of them knows.

// SnoozeFolder is the name of that folder, the same on every device and in
// every language: a rename in another app makes it an ordinary folder.
const SnoozeFolder = "Godwit En attente"

// SnoozeHeader carries a SnoozeState on Godwit's own messages in SnoozeFolder.
const SnoozeHeader = "X-Godwit-Snooze"

// The kinds of a SnoozeState.
const (
	SnoozeWait  = "wait"  // mail waits until a time
	SnoozeClaim = "claim" // a device is bringing a mail back (backend.Claim)
)

// MaxSnoozeIDs is how many messages one state names: with more, a header
// field may pass what a server takes.
const MaxSnoozeIDs = 50

// maxSnoozeTime, the end of the year 9999, is the last time a state may name,
// and the highest Seq, which is a time too: JSON writes none after it, and
// adding one to it is safe.
const maxSnoozeTime = 253402300799

// snoozeID starts the Message-ID of Godwit's own messages, which tells them
// apart where a server drops the header.
const snoozeID = "godwit-snooze."

// SnoozeState is what a state message says. Of two that name the same message
// the newer counts: the higher Seq, then Created, then Token. Its fields
// never change meaning; a later version only adds some.
type SnoozeState struct {
	Version int      `json:"v"`
	Kind    string   `json:"kind"`
	Token   string   `json:"token"`             // names the state
	Seq     int64    `json:"seq,omitempty"`     // above that of the states it replaces, and no less than Created
	Until   int64    `json:"until,omitempty"`   // when the mail comes back, Unix seconds
	Created int64    `json:"created,omitempty"` // the writer's clock, Unix seconds
	IDs     []string `json:"ids,omitempty"`     // the Message-IDs of the mail, without angle brackets
}

// SnoozeToken makes a Token.
func SnoozeToken() string { return strings.ToLower(rand.Text()) }

// SnoozeMessageID is the Message-ID of st's message on email's account.
func SnoozeMessageID(email, token string) string {
	_, domain, ok := strings.Cut(email, "@")
	if !ok || domain == "" {
		domain = "godwit.invalid"
	}
	return snoozeID + token + "@" + domain
}

// BuildSnooze is st as a message of the account email. header are more
// header fields. The text is for the user who meets the message in another app.
func BuildSnooze(email string, st SnoozeState, header map[string]string, now time.Time) (raw []byte, messageID string, err error) {
	data, err := json.Marshal(st)
	if err != nil {
		return nil, "", err
	}
	code := base64.StdEncoding.EncodeToString(data)
	var lines []string
	for len(code) > 70 {
		lines, code = append(lines, code[:70]), code[70:]
	}
	lines = append(lines, code)
	messageID = SnoozeMessageID(email, st.Token)
	var b bytes.Buffer
	field := func(name, value string) { fmt.Fprintf(&b, "%s: %s\r\n", name, value) }
	field("Date", now.Format(time.RFC1123Z))
	field("From", "Godwit <"+email+">")
	field("To", "<"+email+">")
	field("Subject", mime.QEncoding.Encode("utf-8", snoozeSubject))
	field("Message-ID", "<"+messageID+">")
	field(SnoozeHeader, strings.Join(lines, "\r\n "))
	for k, v := range header {
		field(k, v)
	}
	field("Auto-Submitted", "auto-generated")
	field("MIME-Version", "1.0")
	field("Content-Type", "text/plain; charset=utf-8")
	field("Content-Transfer-Encoding", "quoted-printable")
	b.WriteString("\r\n")
	w := quotedprintable.NewWriter(&b)
	fmt.Fprintf(w, "%s\r\n\r\n%s\r\n%s\r\n%s\r\n", snoozeNote, snoozeBegin, strings.Join(lines, "\r\n"), snoozeEnd)
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return b.Bytes(), messageID, nil
}

// The body is snoozeNote, then what the header says between two lines. Subject
// and body are part of the format: a device takes a message with any others
// for mail.
const (
	snoozeSubject = "Godwit : mise en attente"
	snoozeNote    = "Godwit utilise ce message pour faire revenir un mail à l'heure choisie.\r\n" +
		"Ne le supprimez pas : le mail reviendrait tout de suite dans la boîte de réception."
	snoozeBegin = "-----BEGIN GODWIT-----"
	snoozeEnd   = "-----END GODWIT-----"
)

// BuildSnoozeClaim is the message of a backend.Claim to bring the mail
// messageID back: its Message-ID is the same on every device.
func BuildSnoozeClaim(email, messageID string, header map[string]string, now time.Time) (raw []byte, id string, err error) {
	sum := sha256.Sum256([]byte(messageID))
	return BuildSnooze(email, SnoozeState{Version: 1, Kind: SnoozeClaim, Token: "claim." + hex.EncodeToString(sum[:16])}, header, now)
}

// DeliveryHeaders are the header fields that mail servers add to a message they
// deliver, and that no sender can keep them from adding: the first two are
// required of them (RFC 5321, 4.4). A message a mail app stores itself has none.
var DeliveryHeaders = []string{"Received", "Return-Path", "Delivered-To", "Authentication-Results", "DKIM-Signature"}

// ParseSnooze reads the state of p, one of Godwit's own messages. ok is false
// for any other mail, above all for one that a stranger wrote to look like a
// state: everything in a message is the sender's to write but what its
// delivery adds, so p must carry no trace of a delivery. And it must say
// nothing else than a state does, no more text, no file: whoever removes it
// removes no mail. The Message-ID and the sender prove nothing, and only have
// to agree with the rest. The body is what counts, since a server may drop the
// header; a header that says something else is not Godwit's.
func ParseSnooze(p *Parsed) (st SnoozeState, ok bool) {
	if p.Delivered || p.Truncated || p.HTML != "" || len(p.Attachments) > 0 || p.Subject != snoozeSubject || !strings.HasPrefix(p.MessageID, snoozeID) {
		return SnoozeState{}, false
	}
	note, rest, _ := strings.Cut(p.Text, snoozeBegin)
	code, after, closed := strings.Cut(rest, snoozeEnd)
	words := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if !closed || words(note) != words(snoozeNote) || words(after) != "" {
		return SnoozeState{}, false
	}
	if st, ok = decodeSnooze(code); !ok {
		return SnoozeState{}, false
	}
	from, err := ParseAddress(p.From)
	if err != nil || p.MessageID != SnoozeMessageID(from.Address, st.Token) {
		return SnoozeState{}, false
	}
	if head, ok := decodeSnooze(p.Snooze); ok && !head.equal(st) {
		return SnoozeState{}, false
	}
	return st, true
}

func (st SnoozeState) equal(o SnoozeState) bool {
	return st.Kind == o.Kind && st.Token == o.Token && st.Seq == o.Seq && st.Until == o.Until && st.Created == o.Created && slices.Equal(st.IDs, o.IDs)
}

func decodeSnooze(code string) (st SnoozeState, ok bool) {
	code = strings.Join(strings.Fields(code), "")
	data, err := base64.StdEncoding.DecodeString(code)
	if err != nil || json.Unmarshal(data, &st) != nil || st.Version < 1 || !isSnoozeToken(st.Token) || len(st.IDs) > 10*MaxSnoozeIDs {
		return SnoozeState{}, false
	}
	for _, t := range []int64{st.Seq, st.Until, st.Created} {
		if t < 0 || t > maxSnoozeTime {
			return SnoozeState{}, false
		}
	}
	return st, true
}

func isSnoozeToken(s string) bool {
	return s != "" && len(s) <= 100 && !strings.ContainsFunc(s, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' })
}
