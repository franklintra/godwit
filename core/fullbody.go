package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// A sync stores up to mail.MaxBodyBytes of a body, so that one message cannot
// make every round and search slow. The rest is read from the original when
// the user opens the message.
const (
	// MaxFullBodyBytes is the most LoadFullBody stores of each of a message's
	// text and HTML. Sanitizing and WebKit's layout each take some 0.1 to 1 s
	// a megabyte, and a newsletter this long is already as tall as the reader
	// shows (webui's maxBodyHeight).
	MaxFullBodyBytes = 5 << 20
	// maxFullBodyWire is the most a loaded body may take as the interface
	// reads it, in JSON: one Local API result over 16 MB is refused
	// (rpc.ErrTooLarge), and the message would then not open at all. JSON
	// writes each < and > as six bytes, so markup outgrows its size.
	maxFullBodyWire = 12 << 20
)

// fullBodyLimit is MaxFullBodyBytes; a variable so tests can lower it.
var fullBodyLimit = MaxFullBodyBytes

// Values of messages.body_truncated.
const (
	bodyWhole   = 0
	bodyCut     = 1 // the sync stored a part of the body, or none
	bodyTooLong = 2 // LoadFullBody read the original: past what the reader shows
)

// FullBody is what LoadFullBody did.
type FullBody struct {
	Whole                                bool // the stored body is all of it now; false: too long for the reader (FullBodyFile)
	RemoteImagesBlocked, TrackersBlocked int  // of the whole body, as Message has them
}

// LoadFullBody completes the stored body of a Truncated message from its
// original: the reader's own read then shows all of it, offline too. A body
// too long for that keeps its start and is not downloaded again.
func (s *Service) LoadFullBody(ctx context.Context, messageID int64) (FullBody, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return FullBody{}, err
	}
	defer end()
	if messageID, err = s.resolveID(ctx, messageID); err != nil {
		return FullBody{}, err
	}
	rows, err := s.db.Query(ctx, "SELECT m.body_truncated, m.thread_id, "+bodyText("m")+", "+bodyHTML("m")+" FROM messages m WHERE m.id = ?", messageID)
	if err != nil {
		return FullBody{}, err
	}
	if len(rows.Values) == 0 {
		return FullBody{}, fmt.Errorf("message %d not found", messageID)
	}
	r := rows.Values[0]
	switch store.Int(r[0]) {
	case bodyWhole: // another window loaded it
		m, err := s.readMessage(ctx, messageID, false, true)
		return FullBody{true, m.RemoteImagesBlocked, m.TrackersBlocked}, err
	case bodyTooLong:
		return FullBody{}, nil
	}
	p, err := s.originalBody(ctx, messageID, attachLimit, fullBodyLimit)
	if errors.Is(err, ErrTooLarge) { // its attachments make it too large to download unasked
		return FullBody{}, nil
	}
	if err != nil {
		return FullBody{}, err
	}
	text, htm := store.BodyString(r[2]), store.BodyString(r[3])
	if len(p.Text)+len(p.HTML) < len(text)+len(htm) {
		return FullBody{}, errors.New("the server returned only a part of the message")
	}
	out := FullBody{Whole: !p.Truncated}
	if out.Whole {
		// Remote images allowed: the longest the reader is given.
		safe, blocked, trackers := mail.SanitizeLazy(p.HTML, nil, true)
		wire, err := json.Marshal([]string{p.Text, safe})
		if err != nil {
			return FullBody{}, err
		}
		out = FullBody{len(wire) <= maxFullBodyWire, blocked, trackers}
	}
	state := bodyWhole
	if !out.Whole {
		out, state = FullBody{}, bodyTooLong
		p.Text, _ = mail.CutUTF8(p.Text, mail.MaxBodyBytes)
		p.HTML, _ = mail.CutUTF8(p.HTML, mail.MaxBodyBytes)
	}
	var htmlBody any
	if p.HTML != "" {
		htmlBody = p.HTML
	}
	if _, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: store.SetBody, Args: []any{p.Text, htmlBody, messageID}},
		{SQL: "UPDATE messages SET snippet = ?, body_truncated = ? WHERE id = ?", Args: []any{mail.Snippet(p.Text), state, messageID}},
	}); err != nil {
		return FullBody{}, err
	}
	s.bus.Publish(events.Event{Type: events.MessagesChanged, ThreadIDs: []int64{store.Int(r[1])}}) // the list's snippet
	return out, nil
}

// FullBodyFile writes message's whole body, sanitized and without remote
// images, to a new file (0600) as HTML and returns its path, for the
// interface's 在浏览器中查看: it takes a body too long for LoadFullBody, up to
// MaxMessageBytes, which would not fit one Local API response. The caller
// removes the file once read, as RawMessageFile's.
func (s *Service) FullBodyFile(ctx context.Context, messageID int64) (string, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return "", err
	}
	defer end()
	m, err := s.readMessage(ctx, messageID, false, false)
	if err != nil {
		return "", err
	}
	if m.Truncated {
		p, err := s.originalBody(ctx, m.ID, downloadLimit, int(attachLimit))
		if err != nil {
			return "", err
		}
		if p.Truncated {
			return "", ErrTooLarge
		}
		inline := map[string]mail.Attachment{}
		if err := s.InlineImages(ctx, m.ID, func(cid string, a mail.Attachment) { inline[cid] = a }); err != nil {
			return "", err
		}
		m.Text = p.Text
		m.HTML, _, _ = mail.Sanitize(p.HTML, inline, false)
	}
	body := m.HTML
	if body == "" {
		body = "<pre>" + html.EscapeString(m.Text) + "</pre>"
	}
	return s.outFile([]byte(body), "*.html")
}

// originalBody reads up to limit bytes of each of the text and HTML of
// message's original, streamed through a file: at most download bytes of it.
func (s *Service) originalBody(ctx context.Context, messageID, download int64, limit int) (*mail.Parsed, error) {
	path, temp, err := s.originalFile(ctx, messageID, download)
	if err != nil {
		return nil, err
	}
	if temp {
		defer os.Remove(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return mail.ParseBody(f, limit)
}

// originalFile is a file with message's original: a local archive's own, or
// (temp) one downloaded for the caller to remove.
func (s *Service) originalFile(ctx context.Context, messageID, limit int64) (path string, temp bool, err error) {
	rows, err := s.db.Query(ctx, "SELECT account_id, content_hash FROM messages WHERE id = ?", messageID)
	if err != nil {
		return "", false, err
	}
	if len(rows.Values) == 0 {
		return "", false, fmt.Errorf("message %d not found", messageID)
	}
	account := store.Int(rows.Values[0][0])
	if err := s.bind(ctx, account); err != nil {
		return "", false, err
	}
	if hash := store.Str(rows.Values[0][1]); hash != "" {
		return s.archivePath(account, hash), false, nil
	}
	unlock, err := s.lockAccount(ctx, account)
	if err != nil {
		return "", false, err
	}
	defer unlock()
	// Read under the lock: a sync may have moved or deleted it meanwhile.
	at, size, err := s.serverOriginal(ctx, messageID)
	if err != nil {
		return "", false, err
	}
	if size > limit {
		return "", false, ErrTooLarge
	}
	recv, release, err := s.dialDownload(ctx, account)
	if err != nil {
		return "", false, err
	}
	defer release()
	limit = partLimit(recv, limit)
	if size > limit {
		return "", false, ErrTooLarge
	}
	path, _, err = fetchPartFile(ctx, recv, attRow{accountID: account, at: at}, s.cacheDir(account), limit)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return path, true, err
}

// serverOriginal is where message's original is on its server, and its size.
func (s *Service) serverOriginal(ctx context.Context, messageID int64) (backend.Location, int64, error) {
	rows, err := s.db.Query(ctx, rawMessageSQL, messageID)
	if err != nil {
		return backend.Location{}, 0, err
	}
	if len(rows.Values) == 0 {
		return backend.Location{}, 0, fmt.Errorf("message %d not found", messageID)
	}
	r := rows.Values[0]
	if store.Str(r[1]) == "" || r[2] == nil {
		return backend.Location{}, 0, ErrNotOnServerYet
	}
	return location(r[1], r[2]), store.Int(r[3]), nil
}
