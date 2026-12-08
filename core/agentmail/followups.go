package agentmail

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Follow-ups let a reply wake the Hermes session that wrote a mail. The
// session id never leaves this computer: the mail carries a random token
// in FollowupHeader, and only the local ledger maps that token back to the
// session (a header travels to the recipient, who can read it, so a session
// id there would tell them an agent wrote the mail, and when).
//
// The link travels two ways, because neither is enough alone: the header
// is exact, but a provider may strip it from the stored Sent copy; the
// ledger line records the token, the session, who the mail went to and,
// for a reply, which msgvault message it answers, so the watcher
// (mail-followups-watch.py) still finds the thread. The ledger's format is
// mail-send-mcp's, line for line.

// FollowupHeader carries a mail's follow-up token.
const FollowupHeader = "X-Ref-Token"

// DefaultLedger is the ledger the Hermes watcher reads.
const DefaultLedger = "~/.local/state/hermes-followups/ledger.jsonl"

var sessionRE = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// ValidSession is session trimmed, or "" when it is not a well-formed
// Hermes session id.
func ValidSession(session string) string {
	s := strings.TrimSpace(session)
	if !sessionRE.MatchString(s) {
		return ""
	}
	return s
}

// NewToken is an opaque per-mail token: 64 random bits say nothing of the
// sender.
func NewToken() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// LedgerPath is path with a leading ~ expanded; DefaultLedger when "".
func LedgerPath(path string) string {
	if path == "" {
		path = DefaultLedger
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[1:])
		}
	}
	return path
}

// LedgerEntry is one ledger line. From is "" for none (JSON null);
// ReplyToMsgvaultID 0 and OriginalRFC822ID "" are null too.
type LedgerEntry struct {
	Token, Session, Tool, Status string
	From                         string
	To, Cc                       []string
	Subject                      string
	ReplyToMsgvaultID            int64
	OriginalRFC822ID             string
}

// now is the clock (a variable for tests).
var now = time.Now

// Record appends e to the ledger at path (LedgerPath) as one JSON line, its
// keys in the watcher's order and laid out as Python's json.dumps writes
// them. One short write in append mode is atomic enough for the single
// watcher that reads it.
func Record(path string, e LedgerEntry) (string, error) {
	path = LedgerPath(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, err
	}
	nullable := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	list := func(l []string) []string {
		if l == nil {
			return []string{}
		}
		return l
	}
	var id any
	if e.ReplyToMsgvaultID != 0 {
		id = e.ReplyToMsgvaultID
	}
	fields := []struct {
		k string
		v any
	}{
		{"ts", now().UTC().Format("2006-01-02T15:04:05") + "+00:00"},
		{"token", e.Token},
		{"session", e.Session},
		{"tool", e.Tool},
		{"status", e.Status},
		{"from", nullable(e.From)},
		{"to", list(e.To)},
		{"cc", list(e.Cc)},
		{"subject", e.Subject},
		{"reply_to_msgvault_id", id},
		{"original_rfc822_id", nullable(e.OriginalRFC822ID)},
	}
	var line bytes.Buffer
	line.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			line.WriteString(", ")
		}
		k, _ := pyJSON(f.k)
		v, err := pyJSON(f.v)
		if err != nil {
			return path, err
		}
		line.Write(k)
		line.WriteString(": ")
		line.Write(v)
	}
	line.WriteString("}\n")
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return path, err
	}
	if _, err := fh.Write(line.Bytes()); err != nil {
		fh.Close()
		return path, err
	}
	return path, fh.Close()
}

// pyJSON is v as Python's json.dumps(ensure_ascii=False) writes it: no
// HTML escaping, ", " between list items.
func pyJSON(v any) ([]byte, error) {
	if l, ok := v.([]string); ok {
		var b bytes.Buffer
		b.WriteByte('[')
		for i, s := range l {
			if i > 0 {
				b.WriteString(", ")
			}
			x, err := pyJSON(s)
			if err != nil {
				return nil, err
			}
			b.Write(x)
		}
		b.WriteByte(']')
		return b.Bytes(), nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// ValidPath reports whether p can be a msgvault database or ledger setting:
// "" (the default) or a full path, ~/ allowed, on one line.
func ValidPath(p string) bool {
	return p == "" || (strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~/")) && !strings.ContainsAny(p, "\x00\r\n")
}
