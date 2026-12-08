// Package agentmail is what Godwit's agent mail tools (send_email,
// reply_to_email, forward_email; docs/adr/0063-agent-mail-tools.md) need
// beside core: a message and its attachments read from a msgvault archive,
// local or over ssh; the rules that turn that message into a reply or a
// forward (recipients, sending identity, quote, subject); and the Hermes
// follow-up ledger. It does not import core: core.Service applies what it
// decides to Godwit's drafts.
package agentmail

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
)

// Archive is a msgvault archive (github.com/wesm/msgvault): its database at
// DB on this computer or, when DB is "", the database on the ssh host Host,
// read through `msgvault-tool sqlite-ro` there. Nothing here writes to it.
type Archive struct {
	DB            string // the path of msgvault.db; "" when it is remote
	AttachmentDir string // its attachment store; "" is "attachments" beside DB
	Host          string // the ssh host that runs msgvault, when DB is ""
}

// ErrNoArchive: neither a database nor an ssh host is set.
var ErrNoArchive = errors.New("msgvault is not set up in Godwit: set its database or its ssh host under Settings › AI apps › Agent mail")

// Configured reports whether a is set up.
func (a Archive) Configured() bool { return a.DB != "" || a.Host != "" }

// Remote reports whether a is read over ssh.
func (a Archive) Remote() bool { return a.DB == "" && a.Host != "" }

// MsgvaultCommand is the local msgvault CLI, which exports an attachment its
// store packed (Attachments).
var MsgvaultCommand = "msgvault"

// conn is a read-only connection to the archive's database.
type conn interface {
	query(ctx context.Context, sql string, args ...any) ([][]any, error)
	close()
}

type local struct{ db *sqlite.DB }

func (l local) query(ctx context.Context, q string, args ...any) ([][]any, error) {
	r, err := l.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return r.Values, nil
}

func (l local) close() { l.db.Close() }

func (a Archive) open(ctx context.Context) (conn, error) {
	switch {
	case a.DB != "":
		if _, err := os.Stat(a.DB); err != nil {
			return nil, fmt.Errorf("msgvault database not found at %s", a.DB)
		}
		db, err := sqlite.Open(ctx, a.DB, sqlite.OpenOptions{ReadOnly: true})
		if err != nil {
			return nil, fmt.Errorf("msgvault database %s: %w", a.DB, err)
		}
		return local{db}, nil
	case a.Host != "":
		return dialRemote(ctx, a.Host)
	}
	return nil, ErrNoArchive
}

// Original is an archived message as a reply or a forward needs it.
type Original struct {
	MsgvaultID  int64
	RFC822ID    string // its Message-ID header, with the angle brackets msgvault keeps
	Subject     string
	SentAt      string // as msgvault stores it, such as 2026-08-14 15:47:36+00:00
	FromEmail   string
	FromName    string
	To, Cc      []string
	Body        string
	SourceEmail string // the address of the msgvault source (account) it came from
	// The raw In-Reply-To and References headers; "" when absent.
	InReplyTo, References string
	// The bare addresses of Reply-To, of Delivered-To and X-Original-To,
	// and of X-SimpleLogin-Envelope-To, in order and without repeats.
	ReplyTo, DeliveredTo, SLEnvelopeTo []string
	// BodyFromHTML: msgvault stored no text, so Body is the raw message's
	// HTML part turned into text.
	BodyFromHTML bool
}

// Lookup reads message id. Its body is msgvault's stored text, else the
// raw MIME's first non-empty text/plain part, else its text/html part as
// text (BodyFromHTML); a message with neither has an empty body.
func (a Archive) Lookup(ctx context.Context, id int64) (Original, error) {
	c, err := a.open(ctx)
	if err != nil {
		return Original{}, err
	}
	defer c.close()
	rows, err := c.query(ctx, `
		SELECT m.rfc822_message_id, COALESCE(m.subject, ''), COALESCE(CAST(m.sent_at AS TEXT), ''),
			s.source_type, s.identifier, COALESCE(p.email_address, ''), COALESCE(p.display_name, '')
		FROM messages m
		JOIN sources s ON m.source_id = s.id
		LEFT JOIN participants p ON m.sender_id = p.id
		WHERE m.id = ?`, id)
	if err != nil {
		return Original{}, err
	}
	if len(rows) == 0 {
		return Original{}, fmt.Errorf("no message with msgvault id %d", id)
	}
	r := rows[0]
	o := Original{MsgvaultID: id, RFC822ID: str(r[0]), Subject: str(r[1]), SentAt: str(r[2]), FromEmail: str(r[5]), FromName: str(r[6])}
	if o.RFC822ID == "" {
		return Original{}, fmt.Errorf("message %d has no RFC822 Message-ID stored (likely a chat or an iMessage, not an email)", id)
	}
	if o.SourceEmail, err = ParseSourceEmail(str(r[3]), str(r[4])); err != nil {
		return Original{}, err
	}
	body, err := c.query(ctx, "SELECT COALESCE(body_text, '') FROM message_bodies WHERE message_id = ?", id)
	if err != nil {
		return Original{}, err
	}
	if len(body) > 0 {
		o.Body = str(body[0][0])
	}
	recips, err := c.query(ctx, `
		SELECT mr.recipient_type, p.email_address
		FROM message_recipients mr JOIN participants p ON p.id = mr.participant_id
		WHERE mr.message_id = ?`, id)
	if err != nil {
		return Original{}, err
	}
	for _, rr := range recips {
		switch addr := str(rr[1]); {
		case addr == "":
		case str(rr[0]) == "to":
			o.To = append(o.To, addr)
		case str(rr[0]) == "cc":
			o.Cc = append(o.Cc, addr)
		}
	}
	raw, err := readRaw(ctx, c, id)
	if err != nil {
		return Original{}, err
	}
	if h := parseRaw(raw); h != nil {
		o.InReplyTo, o.References = h.inReplyTo, h.references
		o.ReplyTo, o.DeliveredTo, o.SLEnvelopeTo = h.replyTo, h.deliveredTo, h.slEnvelopeTo
		if strings.TrimSpace(o.Body) == "" {
			o.Body, o.BodyFromHTML = h.body, h.fromHTML
		}
	} else if strings.TrimSpace(o.Body) == "" {
		o.Body = ""
	}
	return o, nil
}

// readRaw is the message's stored raw MIME, read and inflated once; nil
// when there is none, it is not MIME, or it does not inflate.
func readRaw(ctx context.Context, c conn, id int64) ([]byte, error) {
	rows, err := c.query(ctx, "SELECT raw_data, raw_format, compression FROM message_raw WHERE message_id = ?", id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	data, format, compression := blob(rows[0][0]), str(rows[0][1]), str(rows[0][2])
	if format != "mime" || len(data) == 0 {
		return nil, nil
	}
	if compression != "zlib" {
		return data, nil
	}
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, nil
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	if err != nil {
		return nil, nil
	}
	return out, nil
}

// FindByMessageID is the msgvault id of the newest message whose Message-ID
// is rfc822ID (with or without its angle brackets); 0 when there is none.
func (a Archive) FindByMessageID(ctx context.Context, rfc822ID string) (int64, error) {
	id := strings.Trim(strings.TrimSpace(rfc822ID), "<>")
	if id == "" {
		return 0, nil
	}
	c, err := a.open(ctx)
	if err != nil {
		return 0, err
	}
	defer c.close()
	rows, err := c.query(ctx, "SELECT id FROM messages WHERE rfc822_message_id IN (?, ?) ORDER BY id DESC LIMIT 1", "<"+id+">", id)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return num(rows[0][0]), nil
}

// Attachments copies the message's attachments into a new directory under
// the system's temporary one, each with its original name made safe
// (SafeAttachmentName) and unique, and returns their paths in the
// message's order; cleanup removes the directory. A file the local store
// holds is linked; one it packed is exported with the msgvault CLI; a
// remote one is streamed over ssh (msgvault-cli export-attachment HASH -o -).
// A recorded attachment that cannot be read is an error: a draft without a
// file it was asked to carry would mislead.
func (a Archive) Attachments(ctx context.Context, id int64) (paths []string, cleanup func(), err error) {
	cleanup = func() {}
	c, err := a.open(ctx)
	if err != nil {
		return nil, cleanup, err
	}
	rows, err := c.query(ctx, `
		SELECT COALESCE(filename, ''), storage_path, COALESCE(content_hash, '')
		FROM attachments WHERE message_id = ? ORDER BY id`, id)
	c.close()
	if err != nil || len(rows) == 0 {
		return nil, cleanup, err
	}
	dir, err := os.MkdirTemp("", fmt.Sprintf("godwit-msgvault-%d-", id))
	if err != nil {
		return nil, cleanup, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	paths, err = a.export(ctx, id, rows, dir)
	if err != nil {
		cleanup()
		return nil, func() {}, err
	}
	return paths, cleanup, nil
}

func (a Archive) export(ctx context.Context, id int64, rows [][]any, dir string) ([]string, error) {
	store := a.AttachmentDir
	if store == "" && a.DB != "" {
		store = filepath.Join(filepath.Dir(a.DB), "attachments")
	}
	allocated := map[string]bool{}
	var paths []string
	for _, r := range rows {
		name := UniqueName(SafeAttachmentName(str(r[0])), allocated)
		storage, hash := str(r[1]), str(r[2])
		dst := filepath.Join(dir, name)
		if !a.Remote() {
			src := filepath.Join(store, storage)
			if st, err := os.Stat(src); err == nil && st.Mode().IsRegular() {
				abs, err := filepath.Abs(src)
				if err != nil {
					return nil, err
				}
				if err := os.Symlink(abs, dst); err != nil {
					return nil, err
				}
				paths = append(paths, dst)
				continue
			}
		}
		if hash == "" {
			return nil, fmt.Errorf("attachment %q of msgvault message %d has no recoverable content hash", name, id)
		}
		var detail string
		var err error
		if a.Remote() {
			detail, err = a.exportRemote(ctx, hash, dst)
		} else {
			detail, err = a.exportLocal(ctx, hash, dst)
		}
		if err != nil {
			os.Remove(dst)
			return nil, fmt.Errorf("could not launch msgvault to export attachment %q from message %d: %w", name, id, err)
		}
		if st, serr := os.Stat(dst); detail != "" || serr != nil || !st.Mode().IsRegular() {
			os.Remove(dst)
			return nil, fmt.Errorf("could not export attachment %q from msgvault message %d: %s", name, id, cmpOr(detail, "unknown msgvault error"))
		}
		paths = append(paths, dst)
	}
	return paths, nil
}

// exportLocal runs the local CLI; detail is its error output when it fails.
func (a Archive) exportLocal(ctx context.Context, hash, dst string) (detail string, err error) {
	cmd := exec.CommandContext(ctx, MsgvaultCommand, "--home", filepath.Dir(a.DB), "--local", "export-attachment", hash, "--output", dst)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return "", err
		}
		return cmpOr(strings.TrimSpace(out.String()), exit.Error()), nil
	}
	return "", nil
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// str, num and blob read a column as the local driver (string, int64,
// float64, []byte, nil) or the remote JSON (string, json.Number, []byte,
// nil) gives it.
func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	}
	return ""
}

func num(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

func blob(v any) []byte {
	switch x := v.(type) {
	case []byte:
		return x
	case string:
		return []byte(x)
	}
	return nil
}
