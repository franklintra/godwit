package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/agentmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// The user's mail archive on their own server (msgvault behind godwit-archive),
// searched only when they ask (ADR 0075): it holds mail this device never had.

// ArchiveServer is where the archive answers.
type ArchiveServer struct {
	URL    string // https://…
	Key    string `json:",omitempty"` // write-only: the bearer key, kept in the keychain
	KeySet bool
}

// ArchiveQuery is a search of the archive. Text is searched by words and by
// meaning; the rest narrows it. Text or From is required.
type ArchiveQuery struct {
	Text           string    // of at most MaxArchiveText characters
	From           string    // an address
	Account        string    // one of the user's addresses, "" for all
	Since, Until   time.Time // the date from Since, before Until
	HasAttachments bool
	Offset         int
}

// ArchiveHit is one mail found.
type ArchiveHit struct {
	ID             int64 // the archive's
	Local          int64 // the same mail here (by Message-ID), 0 for none: open that one
	LocalThread    int64
	MessageID      string
	Account        string
	Subject        string
	From, FromName string
	Snippet        string
	Date           time.Time
	HasAttachments bool
}

// ArchivePage is a page of hits, best first. Meaning is false when the archive
// searched by words alone: its model was away or slow, or the query has no Text.
type ArchivePage struct {
	Hits    []ArchiveHit
	Next    int // the offset of the next page, 0 for none
	Meaning bool
}

// ArchivedMail is one mail of the archive, its HTML sanitized as a synced one's.
type ArchivedMail struct {
	ArchiveHit
	To, Cc      []string
	HTML, Text  string
	Attachments []ArchivedFile
	// RemoteImagesBlocked is the remote images left out of HTML: none loads.
	RemoteImagesBlocked int
	Truncated           bool // the body is only the start of a very long one
}

// ArchivedFile is an attachment of an ArchivedMail.
type ArchivedFile struct {
	ID, Name, ContentType string
	Size                  int64
}

// MaxArchiveText is the longest text SearchArchive takes: it travels in an
// address, which servers cut or refuse past a few kilobytes.
const MaxArchiveText = 500

// archivePageMax bounds a page; the archive's holds 25 hits.
const archivePageMax = 100

// archivedFilesKept is how many mails' attachments archiveState.files holds.
const archivedFilesKept = 16

// archiveHit and archiveMail are the archive's own JSON (docs/ios.md).
type archiveHit struct {
	ID          int64  `json:"id"`
	MessageID   string `json:"messageID"`
	Account     string `json:"account"`
	Subject     string `json:"subject"`
	From        string `json:"from"`
	FromName    string `json:"fromName"`
	Snippet     string `json:"snippet"`
	Date        string `json:"date"`
	Attachments bool   `json:"attachments"`
}

type archiveMail struct {
	archiveHit
	To    []string `json:"to"`
	Cc    []string `json:"cc"`
	HTML  string   `json:"html"`
	Text  string   `json:"text"`
	Files []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
		Size int64  `json:"size"`
	} `json:"files"`
	// What an answer needs and an archive may leave out: who asks to be
	// answered instead of From, and the thread's earlier Message-IDs.
	ReplyTo    []string `json:"replyTo"`
	References []string `json:"references"`
}

// archiveLine is s on one line, of at most max bytes: the archive's text is
// anyone's, and ends up in rows, headers and file names.
func archiveLine(s string, max int) string {
	return capBytes(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)), max)
}

func archiveLines(l []string) []string {
	out := []string{}
	for _, s := range l {
		if s = archiveLine(s, 1000); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (h archiveHit) hit() ArchiveHit {
	date, _ := time.Parse(time.RFC3339, h.Date) // none is the zero time
	return ArchiveHit{ID: h.ID, MessageID: archiveLine(h.MessageID, 1000), Account: archiveLine(h.Account, 320), Subject: archiveLine(h.Subject, 1000),
		From: archiveLine(h.From, 320), FromName: archiveLine(h.FromName, 320), Snippet: archiveLine(h.Snippet, 1000), Date: date, HasAttachments: h.Attachments}
}

func (m archiveMail) files() []ArchivedFile {
	out := []ArchivedFile{}
	for _, f := range m.Files {
		if f.ID == "" || f.ID == "." || f.ID == ".." || len(f.ID) > 500 { // it names a path of the archive's
			continue
		}
		ct := archiveLine(f.Type, 200)
		name := AttachmentName(archiveLine(f.Name, 4000), ct)
		if ext := filepath.Ext(name); len(name) > maxNameBytes && len(ext) <= 20 { // file systems cap names near 255 bytes
			name = capBytes(strings.TrimSuffix(name, ext), maxNameBytes-len(ext)) + ext
		}
		out = append(out, ArchivedFile{ID: f.ID, Name: capBytes(name, maxNameBytes), ContentType: ct, Size: max(f.Size, 0)})
	}
	return out
}

// askArchive is the archive for a call the user made, its audit row written
// before anything leaves: the row names the host, never what is searched.
func (s *Service) askArchive(ctx context.Context, action string) (ArchiveServer, error) {
	a, err := s.archiveServer(ctx)
	if err != nil {
		return a, err
	}
	if !a.KeySet {
		return a, ErrArchiveOff
	}
	return a, s.auditAPI(ctx, action, 0, a.URL)
}

// SearchArchive asks the archive. Only the user's own request may call it:
// what they search leaves this device, for their server. An error says why
// it did not answer: ErrArchiveOff, ErrArchiveQuery (neither words nor a
// sender, or too long), ErrArchiveUnreachable, ErrArchiveTimeout (reached, but
// too slow), ErrArchiveKey, ErrArchiveUnavailable or ErrArchiveAnswer.
func (s *Service) SearchArchive(ctx context.Context, q ArchiveQuery) (ArchivePage, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return ArchivePage{}, err
	}
	defer end()
	text, from := strings.TrimSpace(q.Text), strings.TrimSpace(q.From)
	if text == "" && from == "" || utf8.RuneCountInString(text) > MaxArchiveText || q.Offset < 0 {
		return ArchivePage{}, ErrArchiveQuery
	}
	a, err := s.askArchive(ctx, "SearchArchive")
	if err != nil {
		return ArchivePage{}, err
	}
	v := url.Values{}
	set := func(k, val string) {
		if val != "" {
			v.Set(k, val)
		}
	}
	set("q", text)
	set("from", from)
	set("account", strings.TrimSpace(q.Account))
	// The archive filters by whole days of its own: it is asked for the days
	// around, and what is outside the times asked for is left out below.
	if !q.Since.IsZero() {
		set("after", q.Since.UTC().Format(time.DateOnly))
	}
	if !q.Until.IsZero() {
		set("before", q.Until.UTC().AddDate(0, 0, 1).Format(time.DateOnly))
	}
	if q.HasAttachments {
		v.Set("attachments", "1")
	}
	if q.Offset > 0 {
		v.Set("offset", strconv.Itoa(q.Offset))
	}
	var page struct {
		Hits    []archiveHit `json:"hits"`
		Next    int          `json:"next"`
		Meaning bool         `json:"meaning"`
	}
	if err := s.archiveJSON(ctx, a, "/v1/search", v, archiveTimeout, archivePageBytes, &page); err != nil {
		switch {
		case errors.Is(err, ErrArchiveGone):
			err = ErrArchiveAnswer
		case errors.Is(err, errArchiveRefused): // no letter or digit in it, or too long once in an address
			err = ErrArchiveQuery
		}
		return ArchivePage{}, err
	}
	out := ArchivePage{Hits: []ArchiveHit{}, Meaning: page.Meaning}
	if page.Next > q.Offset { // else the pages would not end
		out.Next = page.Next
	}
	for _, h := range page.Hits[:min(len(page.Hits), archivePageMax)] {
		hit := h.hit()
		if hit.ID <= 0 || !q.Since.IsZero() && hit.Date.Before(q.Since) || !q.Until.IsZero() && !hit.Date.Before(q.Until) {
			continue
		}
		out.Hits = append(out.Hits, hit)
	}
	return out, s.markLocal(ctx, out.Hits)
}

// markLocal fills in Local and LocalThread of the hits this device holds, in
// one query. The sender must match too: a Message-ID is the sender's choice,
// so another person's mail can carry the same one. The copy in the hit's
// account goes first.
func (s *Service) markLocal(ctx context.Context, hits []ArchiveHit) error {
	var ids []string
	for _, h := range hits {
		if id := NormalizeMessageID(h.MessageID); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.db.Query(ctx, `SELECT m.message_id, m.from_addr, a.email, m.id, m.thread_id FROM messages m JOIN accounts a ON a.id = m.account_id
		WHERE m.account_id IN (SELECT id FROM accounts) AND m.message_id IN (SELECT value FROM json_each(?)) AND `+notPurgedCond+` AND `+
		s.accessScope(ctx).messages("m")+` ORDER BY m.id`, encodeList(ids))
	if err != nil {
		return err
	}
	for i := range hits {
		h := &hits[i]
		id, from, account := NormalizeMessageID(h.MessageID), mail.AddrKey(h.From), mail.AddrKey(h.Account)
		if id == "" || from == "" {
			continue
		}
		for _, r := range rows.Values {
			if store.Str(r[0]) != id || mail.AddrKey(store.Str(r[1])) != from {
				continue
			}
			if own := mail.AddrKey(store.Str(r[2])) == account; h.Local == 0 || own {
				h.Local, h.LocalThread = store.Int(r[3]), store.Int(r[4])
				if own {
					break
				}
			}
		}
	}
	return nil
}

// readArchived reads mail id of archive a, and remembers its attachments.
func (s *Service) readArchived(ctx context.Context, a ArchiveServer, id int64) (archiveMail, error) {
	if id <= 0 {
		return archiveMail{}, ErrArchiveGone
	}
	var m archiveMail
	if err := s.archiveJSON(ctx, a, "/v1/mail/"+strconv.FormatInt(id, 10), nil, archiveTimeout, archiveMailBytes, &m); err != nil {
		return archiveMail{}, err
	}
	if m.ID != id {
		return archiveMail{}, ErrArchiveAnswer
	}
	s.arch.mu.Lock()
	defer s.arch.mu.Unlock()
	if s.arch.files == nil || len(s.arch.files) >= archivedFilesKept {
		s.arch.files = map[int64][]ArchivedFile{}
	}
	s.arch.files[id] = m.files()
	return m, nil
}

// GetArchivedMail reads one mail of the archive. Nothing of it is stored
// here. Its HTML is sanitized as a synced mail's, with every remote image
// left out. An image inside the mail is left out too: the archive has it
// only as an attachment. ErrArchiveGone: the archive no longer has the mail;
// the other errors are SearchArchive's.
func (s *Service) GetArchivedMail(ctx context.Context, id int64) (ArchivedMail, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return ArchivedMail{}, err
	}
	defer end()
	a, err := s.askArchive(ctx, "GetArchivedMail")
	if err != nil {
		return ArchivedMail{}, err
	}
	m, err := s.readArchived(ctx, a, id)
	if err != nil {
		return ArchivedMail{}, err
	}
	hits := []ArchiveHit{m.hit()}
	if err := s.markLocal(ctx, hits); err != nil {
		return ArchivedMail{}, err
	}
	out := ArchivedMail{ArchiveHit: hits[0], To: archiveLines(m.To), Cc: archiveLines(m.Cc), Attachments: m.files()}
	html, cutHTML := mail.CutUTF8(m.HTML, mail.MaxBodyBytes) // as a sync stores them
	text, cutText := mail.CutUTF8(m.Text, mail.MaxBodyBytes)
	out.Text, out.Truncated = text, cutHTML || cutText && html == ""
	if html != "" {
		out.HTML, out.RemoteImagesBlocked, _ = mail.Sanitize(mail.WithoutCIDImages(html), nil, false)
	}
	return out, nil
}

// ArchivedAttachment downloads an attachment into the cache and returns its
// path, where the file has its own name. ErrTooLarge: it is over
// MaxDownloadBytes; the other errors are GetArchivedMail's.
func (s *Service) ArchivedAttachment(ctx context.Context, id int64, file string) (string, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return "", err
	}
	defer end()
	a, err := s.askArchive(ctx, "ArchivedAttachment")
	if err != nil {
		return "", err
	}
	f, err := s.archivedFile(ctx, a, id, file)
	if err != nil {
		return "", err
	}
	return s.fetchArchived(ctx, a, id, f, downloadLimit)
}

// archivedFile is attachment file of mail id, read from the archive again
// unless the mail was just read.
func (s *Service) archivedFile(ctx context.Context, a ArchiveServer, id int64, file string) (ArchivedFile, error) {
	s.arch.mu.Lock()
	files, ok := s.arch.files[id]
	s.arch.mu.Unlock()
	if !ok {
		m, err := s.readArchived(ctx, a, id)
		if err != nil {
			return ArchivedFile{}, err
		}
		files = m.files()
	}
	i := slices.IndexFunc(files, func(f ArchivedFile) bool { return f.ID == file })
	if i < 0 {
		return ArchivedFile{}, ErrArchiveGone
	}
	return files[i], nil
}

// archivedPath is where file f of mail id is in the cache, once downloaded.
func (s *Service) archivedPath(id int64, f ArchivedFile) (string, error) {
	sum := sha256.Sum256([]byte(f.ID))
	return filepath.Abs(filepath.Join(s.archivedDir(), strconv.FormatInt(id, 10)+"-"+hex.EncodeToString(sum[:8]), f.Name))
}

// fetchArchived is f's file in the cache, downloaded unless it is there. It
// streams, so memory does not grow with the file, and stops past limit bytes
// whatever size the archive said.
func (s *Service) fetchArchived(ctx context.Context, a ArchiveServer, id int64, f ArchivedFile, limit int64) (string, error) {
	if f.Size > limit {
		return "", ErrTooLarge
	}
	path, err := s.archivedPath(id, f)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
		if st.Size() > limit {
			return "", ErrTooLarge
		}
		now := time.Now()
		_ = os.Chtimes(path, now, now) // used: trimArchived removes the oldest first
		return path, nil
	}
	call := ctx
	ctx, cancel := context.WithTimeout(ctx, archiveFileTimeout)
	defer cancel()
	res, err := s.archiveGet(ctx, a, "/v1/mail/"+strconv.FormatInt(id, 10)+"/files/"+url.PathEscape(f.ID), nil)
	if err != nil {
		return "", err
	}
	body := conn.StallBody(res.Body, archiveFileStall, cancel)
	defer body.Close()
	if res.ContentLength > limit {
		return "", ErrTooLarge
	}
	tmp, err := store.CreateTemp(dir)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(tmp, io.LimitReader(body, limit+1))
	switch {
	case call.Err() != nil:
		err = call.Err()
	case err != nil:
		err = archiveNetErr(err, true)
	case n > limit:
		err = ErrTooLarge
	default:
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp.Name())
		os.Remove(dir) // unless another download put its file there
		return "", err
	}
	s.cacheMu.Lock()
	err = store.CommitTemp(tmp.Name(), path)
	s.cacheMu.Unlock()
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	_ = markFromInternet(path) // best effort, as SaveAttachmentCopy
	return path, s.evict(call, cacheLimit)
}

// AnswerArchived makes a draft that answers an archived mail: mode is
// "reply", "reply_all" or "forward", as NewDraft's. It is NewDraft's own
// draft, from the address the mail was sent to, else the default account's.
// A forward takes the attachments along. When this device holds the mail,
// it is that one that is answered.
func (s *Service) AnswerArchived(ctx context.Context, id int64, mode string) (Draft, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return Draft{}, err
	}
	defer end()
	if mode == "new" || !draftModes[mode] {
		return Draft{}, errors.New("unknown answer mode " + strconv.Quote(mode))
	}
	a, err := s.askArchive(ctx, "AnswerArchived")
	if err != nil {
		return Draft{}, err
	}
	m, err := s.readArchived(ctx, a, id)
	if err != nil {
		return Draft{}, err
	}
	hits := []ArchiveHit{m.hit()}
	if err := s.markLocal(ctx, hits); err != nil {
		return Draft{}, err
	}
	hit := hits[0]
	if hit.Local != 0 {
		src, err := s.GetMessageText(ctx, hit.Local)
		if err != nil {
			return Draft{}, err
		}
		return s.NewDraft(ctx, src.AccountID, mode, hit.Local)
	}
	account, err := s.archivedAccount(ctx, hit, m, mode)
	if err != nil {
		return Draft{}, err
	}
	var files []fetchedAttachment
	if mode == "forward" { // before the draft: one that fails leaves none half made
		var paths []string
		for _, f := range m.files() {
			path, err := s.archivedPath(id, f)
			if err != nil {
				return Draft{}, err
			}
			paths = append(paths, path)
		}
		// Each download trims the cache, which must not take the files before it.
		defer s.holdArchived(paths)()
		for _, f := range m.files() {
			path, err := s.fetchArchived(ctx, a, id, f, attachLimit)
			if err != nil {
				return Draft{}, err
			}
			files = append(files, fetchedAttachment{filename: f.Name, contentType: cmp.Or(f.ContentType, "application/octet-stream"), path: path})
		}
	}
	html, _ := mail.CutUTF8(m.HTML, mail.MaxBodyBytes)
	text, _ := mail.CutUTF8(m.Text, mail.MaxBodyBytes)
	orig := &mail.Parsed{MessageID: NormalizeMessageID(hit.MessageID), Subject: hit.Subject, From: mail.FormatAddress(hit.FromName, hit.From),
		ReplyTo: strings.Join(archiveLines(m.ReplyTo), ", "), To: archiveLines(m.To), Cc: archiveLines(m.Cc), Date: hit.Date.Local(),
		HTML: mail.WithoutCIDImages(html), Text: text}
	for _, r := range m.References {
		if r = NormalizeMessageID(r); validMessageID(r) {
			orig.References = append(orig.References, r)
		}
	}
	return s.newDraft(ctx, account, mode, 0, orig, files)
}

// archivedAccount is the account that answers an archived mail, chosen as an
// agent's reply from the archive is (archiveReply).
func (s *Service) archivedAccount(ctx context.Context, hit ArchiveHit, m archiveMail, mode string) (int64, error) {
	bare := func(l []string) []string {
		out := []string{}
		for _, a := range archiveLines(l) {
			out = append(out, mail.AddrKey(a))
		}
		return out
	}
	o := agentmail.Original{RFC822ID: hit.MessageID, FromEmail: hit.From, FromName: hit.FromName, To: bare(m.To), Cc: bare(m.Cc), ReplyTo: bare(m.ReplyTo), SourceEmail: hit.Account}
	accs, err := s.agentAccounts(ctx)
	if err != nil {
		return 0, err
	}
	from := ""
	if mode == "forward" {
		from, _ = agentmail.DeriveIdentity(o, accs)
	} else {
		p, err := agentmail.PlanReply(o, agentmail.ReplyRequest{RespectReplyTo: true}, accs, s.simpleLogin(ctx))
		if err != nil {
			return 0, err
		}
		from = p.From
	}
	if from != "" {
		if account, _, err := s.sendAs(ctx, from); err == nil {
			return account, nil
		} // an address that only receives: the default account answers
	}
	acc, err := s.draftAccount(ctx, 0)
	return acc.ID, err
}

// validMessageID reports whether id can stand in a header.
func validMessageID(id string) bool {
	return len(id) <= 900 && strings.Contains(id, "@") && !strings.ContainsFunc(id, func(r rune) bool { return r <= ' ' || r > '~' || r == '<' || r == '>' })
}
