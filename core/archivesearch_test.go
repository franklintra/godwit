package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/archivetest"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const archiveKey = "archive-key-0123456789"

// oldMail is archived mail n of 2014, from bob to alice.
func oldMail(n int, mod ...func(*archivetest.Mail)) archivetest.Mail {
	m := archivetest.Mail{ID: int64(n), MessageID: fmt.Sprintf("<old-%d@example.com>", n), Account: "alice@example.com", From: "bob@example.com", FromName: "Bob Martin",
		To: []string{"Alice <alice@example.com>", "carol@example.com"}, Cc: []string{"dave@example.com"}, Subject: fmt.Sprintf("Devis toiture %d", n),
		Text: "Bonjour, voici le devis.", Date: time.Date(2014, 3, 1, 12, 0, 0, 0, time.UTC).AddDate(0, 0, n)}
	for _, f := range mod {
		f(&m)
	}
	return m
}

func setArchive(t *testing.T, s *Service, mails ...archivetest.Mail) *archivetest.Server {
	t.Helper()
	a := archivetest.Start(t, archiveKey, mails...)
	require.NoError(t, s.SetArchiveServer(bg, ArchiveServer{URL: a.URL, Key: a.Key}))
	return a
}

func hitIDs(p ArchivePage) []int64 {
	out := []int64{}
	for _, h := range p.Hits {
		out = append(out, h.ID)
	}
	return out
}

func TestSetArchiveServer(t *testing.T) {
	s := newSyncEnv(t).s
	a := archivetest.Start(t, archiveKey)
	for _, bad := range []ArchiveServer{{URL: "http://archive.example", Key: "k"}, {URL: a.URL}, {Key: "k"}, {URL: "https://u:p@archive.example", Key: "k"},
		{URL: "https://archive.example?a=b", Key: "k"}, {URL: "https://archive.example#x", Key: "k"}, {URL: "ftp://127.0.0.1", Key: "k"}, {URL: a.URL, Key: "a\nb"}} {
		assert.ErrorIs(t, s.SetArchiveServer(bg, bad), ErrArchiveServer, bad.URL)
	}
	assert.Empty(t, a.Requests(), "nothing was asked")

	assert.ErrorIs(t, s.SetArchiveServer(bg, ArchiveServer{URL: a.URL, Key: "wrong-key-0123456789"}), ErrArchiveKey)
	assert.ErrorIs(t, s.SetArchiveServer(bg, ArchiveServer{URL: "http://127.0.0.1:1", Key: archiveKey}), ErrArchiveUnreachable)
	for name, h := range map[string]http.HandlerFunc{
		"not found": http.NotFound,
		"a page":    func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") },
		"not ok":    func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"ok":false}`) },
	} {
		a.Answer(h)
		assert.ErrorIs(t, s.SetArchiveServer(bg, ArchiveServer{URL: a.URL, Key: a.Key}), ErrArchiveAnswer, name)
	}
	a.Answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	assert.ErrorIs(t, s.SetArchiveServer(bg, ArchiveServer{URL: a.URL, Key: a.Key}), ErrArchiveUnavailable)
	a.Answer(nil)
	got, err := s.GetArchiveServer(bg)
	require.NoError(t, err)
	assert.Zero(t, got, "what does not answer is not saved")
	_, err = s.SearchArchive(bg, ArchiveQuery{Text: "devis"})
	assert.ErrorIs(t, err, ErrArchiveOff)

	require.NoError(t, s.SetArchiveServer(bg, ArchiveServer{URL: " " + a.URL + "/ ", Key: " " + a.Key + "\n"}))
	got, err = s.GetArchiveServer(bg)
	require.NoError(t, err)
	assert.Equal(t, ArchiveServer{URL: a.URL, KeySet: true}, got, "the key is never returned")
	row, err := s.db.Query(bg, "SELECT value FROM settings WHERE key = 'archive_server'")
	require.NoError(t, err)
	assert.NotContains(t, store.Str(row.Values[0][0]), a.Key)
	assert.NotContains(t, s.Redact("x "+a.Key), a.Key)

	// The saved key serves its own address, and no other.
	require.NoError(t, s.SetArchiveServer(bg, ArchiveServer{URL: a.URL, KeySet: true}))
	other := archivetest.Start(t, archiveKey)
	assert.ErrorIs(t, s.SetArchiveServer(bg, ArchiveServer{URL: other.URL, KeySet: true}), ErrArchiveServer)
	assert.Empty(t, other.Requests())

	require.NoError(t, s.SetArchiveServer(bg, ArchiveServer{}))
	got, err = s.GetArchiveServer(bg)
	require.NoError(t, err)
	assert.Zero(t, got)
	assert.Empty(t, secretOf(t, s.archiveUser()))
}

func TestSearchArchive(t *testing.T) {
	s := newSyncEnv(t).s
	var mails []archivetest.Mail
	for i := 1; i <= 60; i++ {
		mails = append(mails, oldMail(i))
	}
	mails = append(mails, oldMail(100, func(m *archivetest.Mail) {
		m.Subject, m.Text, m.Means, m.From, m.Account = "Couvreur", "Le chantier", "toiture", "eve@example.com", "work@example.com"
		m.Files = []archivetest.File{{ID: "1", Name: "plan.pdf"}}
	}))
	a := setArchive(t, s, mails...)

	p, err := s.SearchArchive(bg, ArchiveQuery{Text: " toiture "})
	require.NoError(t, err)
	assert.Len(t, p.Hits, 25)
	assert.Equal(t, 25, p.Next)
	assert.True(t, p.Meaning)
	assert.Equal(t, ArchiveHit{ID: 60, MessageID: "<old-60@example.com>", Account: "alice@example.com", Subject: "Devis toiture 60", From: "bob@example.com", FromName: "Bob Martin",
		Snippet: "Bonjour, voici le devis.", Date: time.Date(2014, 4, 30, 12, 0, 0, 0, time.UTC)}, p.Hits[0])
	seen := map[int64]bool{}
	for n := 0; ; n++ {
		require.Less(t, n, 5)
		for _, id := range hitIDs(p) {
			assert.False(t, seen[id])
			seen[id] = true
		}
		if p.Next == 0 {
			break
		}
		p, err = s.SearchArchive(bg, ArchiveQuery{Text: "toiture", Offset: p.Next})
		require.NoError(t, err)
	}
	assert.Len(t, seen, 61, "with the one found by meaning")

	a.WordsOnly(true)
	p, err = s.SearchArchive(bg, ArchiveQuery{Text: "toiture", From: "eve@example.com"})
	require.NoError(t, err)
	assert.False(t, p.Meaning)
	assert.Empty(t, p.Hits)
	a.WordsOnly(false)

	for name, q := range map[string]ArchiveQuery{"sender": {From: "eve@example.com"}, "account": {Text: "toiture", Account: "work@example.com"}, "attachments": {Text: "toiture", HasAttachments: true}} {
		p, err = s.SearchArchive(bg, q)
		require.NoError(t, err)
		assert.Equal(t, []int64{100}, hitIDs(p), name)
	}
	// Times, not the archive's days, bound the hits.
	at := func(d, h int) time.Time { return time.Date(2014, 3, d, h, 0, 0, 0, time.FixedZone("", 3600)) }
	p, err = s.SearchArchive(bg, ArchiveQuery{Text: "devis", Since: at(5, 14), Until: at(8, 13)}) // 13:00Z on the 5th to 12:00Z on the 8th
	require.NoError(t, err)
	assert.Equal(t, []int64{6, 5}, hitIDs(p))
	last := a.Requests()[len(a.Requests())-1]
	assert.Equal(t, url.Values{"q": {"devis"}, "after": {"2014-03-05"}, "before": {"2014-03-09"}}, last.Query)
	assert.Equal(t, "Bearer "+archiveKey, last.Auth)

	n := len(a.Requests())
	for _, bad := range []ArchiveQuery{{}, {Text: "  ", Account: "alice@example.com"}, {Text: strings.Repeat("é", MaxArchiveText+1)}, {Text: "x", Offset: -1}} {
		_, err = s.SearchArchive(bg, bad)
		assert.ErrorIs(t, err, ErrArchiveQuery)
	}
	assert.Len(t, a.Requests(), n)
}

// What goes wrong says which way, and never what was searched.
func TestArchiveErrors(t *testing.T) {
	s := newSyncEnv(t).s
	a := setArchive(t, s, oldMail(1))
	other := archivetest.Start(t, archiveKey, oldMail(1))
	setFor(t, &archivePageBytes, 1000)
	setFor(t, &archiveMailBytes, 1000)
	const secret = "motsecret"
	status := func(n int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(n) }
	}
	write := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }
	}
	for name, c := range map[string]struct {
		h            http.HandlerFunc
		search, mail error
	}{
		"key":         {status(401), ErrArchiveKey, ErrArchiveKey},
		"gone":        {status(404), ErrArchiveAnswer, ErrArchiveGone},
		"bad request": {status(400), ErrArchiveQuery, ErrArchiveAnswer},
		"unavailable": {status(503), ErrArchiveUnavailable, ErrArchiveUnavailable},
		"broken":      {status(500), ErrArchiveAnswer, ErrArchiveAnswer},
		"redirect":    {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL+r.URL.Path, 302) }, ErrArchiveAnswer, ErrArchiveAnswer},
		"not json":    {write("<html>" + secret), ErrArchiveAnswer, ErrArchiveAnswer},
		"a list":      {write("[]"), ErrArchiveAnswer, ErrArchiveAnswer},
		"oversized":   {write(`{"hits":[],"id":1,"text":"` + strings.Repeat("x", 2000) + `"}`), ErrArchiveAnswer, ErrArchiveAnswer},
		"cut": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "500")
			_, _ = io.WriteString(w, `{"hits":[`)
		}, ErrArchiveUnreachable, ErrArchiveUnreachable},
	} {
		a.Answer(c.h)
		_, err := s.SearchArchive(bg, ArchiveQuery{Text: secret})
		assert.ErrorIs(t, err, c.search, name)
		assert.NotContains(t, fmt.Sprint(err), secret, name)
		_, err = s.GetArchivedMail(bg, 1)
		assert.ErrorIs(t, err, c.mail, name)
	}
	assert.Empty(t, other.Requests(), "no redirect is followed")

	// Reached and too slow, before its answer or in the middle of it, or stopped by the user.
	a.Answer(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	setFor(t, &archiveTimeout, 20*time.Millisecond)
	_, err := s.SearchArchive(bg, ArchiveQuery{Text: secret})
	assert.ErrorIs(t, err, ErrArchiveTimeout)
	assert.NotErrorIs(t, err, ErrArchiveUnreachable)
	assert.NotContains(t, err.Error(), secret)
	a.Answer(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"hits":[`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	_, err = s.GetArchivedMail(bg, 1)
	assert.ErrorIs(t, err, ErrArchiveTimeout)
	archiveTimeout = time.Minute
	ctx, cancel := context.WithCancel(bg)
	time.AfterFunc(20*time.Millisecond, cancel)
	_, err = s.SearchArchive(ctx, ArchiveQuery{Text: secret})
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrArchiveUnreachable)
	assert.NotErrorIs(t, err, ErrArchiveTimeout)
	a.Answer(nil)
	_, err = s.GetArchivedMail(bg, 99)
	assert.ErrorIs(t, err, ErrArchiveGone)

	// The archive gone from the network.
	require.NoError(t, s.saveArchiveServer(bg, ArchiveServer{URL: "http://127.0.0.1:1", Key: archiveKey}))
	_, err = s.SearchArchive(bg, ArchiveQuery{Text: secret})
	assert.ErrorIs(t, err, ErrArchiveUnreachable)
	assert.NotContains(t, err.Error(), secret)

	// No connection in all that time is out of reach too, not slow.
	deaf, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer deaf.Close()
	require.NoError(t, s.saveArchiveServer(bg, ArchiveServer{URL: "https://" + deaf.Addr().String(), Key: archiveKey}))
	archiveTimeout = 50 * time.Millisecond
	_, err = s.SearchArchive(bg, ArchiveQuery{Text: secret})
	assert.ErrorIs(t, err, ErrArchiveUnreachable)
	assert.NotErrorIs(t, err, ErrArchiveTimeout)
}

// The client waits longer than the archive takes at most (docs/ios.md), for
// the whole answer and for its first byte.
func TestArchiveWaitsForTheServersBudget(t *testing.T) {
	assert.Equal(t, 35*time.Second, archiveTimeout)
	s := newSyncEnv(t).s
	assert.GreaterOrEqual(t, s.archiveClient().Transport.(*http.Transport).ResponseHeaderTimeout, archiveTimeout)
}

// A page that would never end, ids and text made to break something.
func TestSearchArchiveHostilePage(t *testing.T) {
	s := newSyncEnv(t).s
	a := setArchive(t, s)
	hits := []string{`{"id":0,"subject":"no id"}`, `{"id":-4}`, `{"id":7,"subject":"a\r\nBcc: x@evil.example\u0000","fromName":"` + strings.Repeat("é", 500) + `","date":"yesterday"}`}
	for i := range 200 {
		hits = append(hits, fmt.Sprintf(`{"id":%d}`, i+10))
	}
	a.Answer(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"hits":[`+strings.Join(hits, ",")+`],"next":25,"meaning":true,"extra":{"a":1}}`)
	})
	p, err := s.SearchArchive(bg, ArchiveQuery{Text: "x", Offset: 25})
	require.NoError(t, err)
	assert.Zero(t, p.Next, "a page that leads to itself is the last")
	assert.Len(t, p.Hits, archivePageMax-2)
	h := p.Hits[0]
	assert.Equal(t, "a  Bcc: x@evil.example", h.Subject)
	assert.LessOrEqual(t, len(h.FromName), 320)
	assert.True(t, h.Date.IsZero())
}

func TestSearchArchiveMarksLocalMail(t *testing.T) {
	e := newSyncEnv(t)
	e2 := e.second(t)
	day := "Mon, 05 Oct 2026 09:00:00 +0000"
	e.put(t, "INBOX", eml("old-1@example.com", "Bob <BOB@example.com>", "alice@example.com", "Devis", day, "x"))
	e2.put(t, "INBOX", eml("old-1@example.com", "bob@example.com", "alice@example.com", "Devis", day, "x"))
	e.put(t, "INBOX", eml("old-2@example.com", "mallory@evil.example", "alice@example.com", "Not that one", day, "x"))
	e.sync(t)
	e2.sync(t)
	setArchive(t, e.s, oldMail(1), oldMail(2), oldMail(3), oldMail(4, func(m *archivetest.Mail) { m.MessageID = "" }), oldMail(5, func(m *archivetest.Mail) {
		m.MessageID, m.Account = "<old-1@example.com>", strings.ToUpper(e2.acc.Email)
	}))
	p, err := e.s.SearchArchive(bg, ArchiveQuery{Text: "devis"})
	require.NoError(t, err)
	of := func(acc Account) []int64 {
		r := e.rows(t, "SELECT id, thread_id FROM messages WHERE account_id = ? AND message_id = 'old-1@example.com'", acc.ID)
		return []int64{store.Int(r[0][0]), store.Int(r[0][1])}
	}
	want := map[int64][]int64{1: of(e.acc), 2: {0, 0}, 3: {0, 0}, 4: {0, 0}, 5: of(e2.acc)}
	for _, h := range p.Hits {
		assert.Equal(t, want[h.ID], []int64{h.Local, h.LocalThread}, "hit %d", h.ID)
	}
	m, err := e.s.GetArchivedMail(bg, 1)
	require.NoError(t, err)
	assert.Equal(t, want[1][0], m.Local)
}

func TestGetArchivedMail(t *testing.T) {
	s := newSyncEnv(t).s
	setArchive(t, s, oldMail(1, func(m *archivetest.Mail) {
		m.HTML = `<html><head><style>.a{color:red}</style></head><body><p onclick="x()">Bonjour <a href="https://example.com/a">lien</a><a href="javascript:x()">non</a></p>` +
			`<script>alert(1)</script><img src="https://t.example/p.gif" width="1" height="1"><img src="https://img.example/a.jpg" alt="photo"><img src="cid:logo@x" width="600"><iframe src="https://x.example"></iframe></body></html>`
		m.Files = []archivetest.File{{ID: "7", Name: "../../etc/pass\u202egpj.exe", Type: "application/pdf", Data: []byte("x"), Says: -5}, {ID: "..", Name: "b"}, {ID: "8", Type: "application/pdf"},
			{ID: "9", Name: strings.Repeat("é", 400) + ".pdf"}}
	}), oldMail(2))
	m, err := s.GetArchivedMail(bg, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"Alice <alice@example.com>", "carol@example.com"}, m.To)
	assert.Equal(t, []string{"dave@example.com"}, m.Cc)
	assert.Equal(t, 1, m.RemoteImagesBlocked)
	for _, no := range []string{"script", "onclick", "javascript", "iframe", "t.example", "img.example", "cid:", `width="600"`} {
		assert.NotContains(t, m.HTML, no)
	}
	assert.Contains(t, m.HTML, `data-href="https://example.com/a"`)
	assert.Contains(t, m.HTML, `alt="photo"`)
	require.Len(t, m.Attachments, 3)
	assert.Equal(t, ArchivedFile{ID: "7", Name: "_.._etc_pass_gpj.exe", ContentType: "application/pdf"}, m.Attachments[0])
	assert.Equal(t, "attachment.pdf", m.Attachments[1].Name)
	assert.LessOrEqual(t, len(m.Attachments[2].Name), maxNameBytes)
	assert.True(t, strings.HasSuffix(m.Attachments[2].Name, ".pdf"))
	assert.Zero(t, s.archiveCount(t, "messages"), "nothing is stored")

	m, err = s.GetArchivedMail(bg, 2)
	require.NoError(t, err)
	assert.Equal(t, []any{"", "Bonjour, voici le devis.", []ArchivedFile{}}, []any{m.HTML, m.Text, m.Attachments})
}

func (s *Service) archiveCount(t *testing.T, table string) int64 {
	t.Helper()
	r, err := s.db.Query(bg, "SELECT count(*) FROM "+table)
	require.NoError(t, err)
	return store.Int(r.Values[0][0])
}

func TestArchivedAttachment(t *testing.T) {
	s := newSyncEnv(t).s
	a := setArchive(t, s, oldMail(1, func(m *archivetest.Mail) {
		m.Files = []archivetest.File{{ID: "a/b?c", Name: "../devis.pdf", Data: []byte("%PDF devis")}, {ID: "big", Name: "big.bin", Data: make([]byte, 200)}, {ID: "liar", Name: "liar.bin", Data: make([]byte, 200), Says: 3},
			{ID: "mid", Name: "mid.bin", Data: make([]byte, 60)}}
	}))
	files := func() int {
		n := 0
		for _, r := range a.Requests() {
			if strings.Contains(r.Path, "/files/") {
				n++
			}
		}
		return n
	}
	path, err := s.ArchivedAttachment(bg, 1, "a/b?c")
	require.NoError(t, err)
	assert.Equal(t, "_devis.pdf", filepath.Base(path))
	rel, err := filepath.Rel(s.dataDir, path)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(rel, filepath.Join("cache", "archive")+string(filepath.Separator)), rel)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "%PDF devis", string(data))
	again, err := s.ArchivedAttachment(bg, 1, "a/b?c")
	require.NoError(t, err)
	assert.Equal(t, path, again)
	assert.Equal(t, 1, files(), "the second time it is in the cache")
	_, err = s.ArchivedAttachment(bg, 1, "none")
	assert.ErrorIs(t, err, ErrArchiveGone)

	setFor(t, &downloadLimit, 100)
	for _, id := range []string{"big", "liar"} {
		_, err = s.ArchivedAttachment(bg, 1, id)
		assert.ErrorIs(t, err, ErrTooLarge, id)
	}
	left, err := filepath.Glob(filepath.Join(s.archivedDir(), "*", "*"))
	require.NoError(t, err)
	assert.Equal(t, []string{path}, left, "no part of a refused file stays")

	// It counts in the cache's budget, the oldest going first.
	setFor(t, &cacheLimit, 65)
	mid, err := s.ArchivedAttachment(bg, 1, "mid")
	require.NoError(t, err)
	assert.FileExists(t, mid)
	assert.NoFileExists(t, path)

	// A start keeps none.
	next, err := New(bg, Options{DataDir: s.dataDir})
	require.NoError(t, err)
	require.NoError(t, next.Close())
	assert.NoDirExists(t, s.archivedDir())

	// A download that stops coming.
	setFor(t, &archiveFileTimeout, 30*time.Millisecond)
	a.Answer(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	_, err = s.ArchivedAttachment(bg, 1, "a/b?c")
	assert.ErrorIs(t, err, ErrArchiveTimeout)

	require.NoError(t, s.SetArchiveServer(bg, ArchiveServer{}))
	assert.NoDirExists(t, s.archivedDir(), "forgotten with the archive")
}

func TestAnswerArchived(t *testing.T) {
	e := newSendEnv(t, false)
	work := e.addAccount(t, "work@example.com")
	setArchive(t, e.s,
		oldMail(1, func(m *archivetest.Mail) {
			m.HTML, m.References = `<p>Bonjour <b>Alice</b></p><img src="cid:x@y"><blockquote data-godwit="signature">x</blockquote>`, []string{"<root@example.com>", "bad id", "<a\r\nBcc:x@y>"}
			m.Files = []archivetest.File{{ID: "1", Name: "devis.pdf", Type: "application/pdf", Data: []byte("%PDF devis")}}
		}),
		oldMail(2, func(m *archivetest.Mail) {
			m.To, m.Cc = []string{"list@example.com"}, []string{"Work@example.com"}
			m.ReplyTo = []string{"list@example.com"}
		}),
		oldMail(3, func(m *archivetest.Mail) {
			m.To, m.Cc, m.Account = []string{"alias@elsewhere.example"}, nil, "work@example.com"
		}),
		oldMail(4, func(m *archivetest.Mail) {
			m.To, m.Cc, m.Account = []string{"alias@elsewhere.example"}, nil, "gone@example.com"
		}),
		oldMail(5, func(m *archivetest.Mail) {
			m.From, m.FromName, m.To, m.Cc = "alice@example.com", "Alice", []string{"bob@example.com"}, nil
		}))

	d, err := e.s.AnswerArchived(bg, 1, "reply_all")
	require.NoError(t, err)
	assert.Equal(t, []any{e.acc.ID, "reply_all", int64(0), "Re: Devis toiture 1"}, []any{d.AccountID, d.Mode, d.SourceMessageID, d.Subject})
	assert.Equal(t, []string{"Bob Martin <bob@example.com>"}, d.To)
	assert.Equal(t, []string{"carol@example.com", "dave@example.com"}, d.Cc)
	assert.Contains(t, d.HTML, `<blockquote data-godwit="quote"`)
	assert.Contains(t, d.HTML, "Bonjour <b>Alice</b>")
	assert.Equal(t, 1, strings.Count(d.HTML, `data-godwit="signature"`), "the mail's own markers are content")
	assert.NotContains(t, d.HTML, "cid:")
	assert.Empty(t, d.Attachments)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	require.Len(t, e.smtp.Messages(), 1)
	raw := strings.ReplaceAll(string(e.smtp.Messages()[0].Data), "\r\n ", " ")
	assert.Contains(t, raw, "\r\nIn-Reply-To: <old-1@example.com>\r\n")
	assert.Contains(t, raw, "\r\nReferences: <root@example.com> <old-1@example.com>\r\n")
	assert.NotContains(t, raw, "\r\nBcc")

	for id, want := range map[int64]struct {
		account int64
		to      []string
	}{2: {work.ID, []string{"list@example.com"}}, 3: {work.ID, []string{"Bob Martin <bob@example.com>"}}, 4: {e.acc.ID, []string{"Bob Martin <bob@example.com>"}}, 5: {e.acc.ID, []string{"bob@example.com"}}} {
		d, err := e.s.AnswerArchived(bg, id, "reply")
		require.NoError(t, err)
		assert.Equal(t, want.account, d.AccountID, "mail %d", id)
		assert.Equal(t, want.to, d.To, "mail %d", id)
		assert.Empty(t, d.Cc)
	}

	f, err := e.s.AnswerArchived(bg, 1, "forward")
	require.NoError(t, err)
	assert.Empty(t, f.To)
	require.Len(t, f.Attachments, 1)
	assert.Equal(t, "devis.pdf", f.Attachments[0].Filename)

	n := e.count(t, "SELECT count(*) FROM drafts")
	setFor(t, &attachLimit, 5)
	_, err = e.s.AnswerArchived(bg, 1, "forward")
	assert.ErrorIs(t, err, ErrTooLarge)
	for _, mode := range []string{"new", "x"} {
		_, err = e.s.AnswerArchived(bg, 1, mode)
		assert.Error(t, err)
	}
	_, err = e.s.AnswerArchived(bg, 99, "reply")
	assert.ErrorIs(t, err, ErrArchiveGone)
	assert.Equal(t, n, e.count(t, "SELECT count(*) FROM drafts"), "a failed answer leaves no draft")
}

// A cache that is full keeps the files of a forward until the draft has them.
func TestForwardArchivedWithAFullCache(t *testing.T) {
	s := newSendEnv(t, false).s
	var files []archivetest.File
	for _, n := range []string{"a", "b", "c"} {
		files = append(files, archivetest.File{ID: n, Name: n + ".pdf", Type: "application/pdf", Data: []byte(strings.Repeat(n, 50))})
	}
	setArchive(t, s, oldMail(1, func(m *archivetest.Mail) { m.Files = files }), oldMail(2, func(m *archivetest.Mail) { m.Files = files[:1] }))
	setFor(t, &cacheLimit, 10)
	d, err := s.AnswerArchived(bg, 1, "forward")
	require.NoError(t, err)
	require.Len(t, d.Attachments, 3)
	assert.Empty(t, s.arch.held)
	_, err = s.ArchivedAttachment(bg, 2, "a")
	require.NoError(t, err)
	left, err := filepath.Glob(filepath.Join(s.archivedDir(), "*", "*"))
	require.NoError(t, err)
	assert.Len(t, left, 1, "then they go as any other")
}

// A mail that is here too is answered as the one here: the draft knows it.
func TestAnswerArchivedLocalMail(t *testing.T) {
	e := newSyncEnv(t)
	e.put(t, "INBOX", eml("old-1@example.com", "bob@example.com", "alice@example.com", "Devis", "Mon, 05 Oct 2026 09:00:00 +0000", "le texte d'ici"))
	e.sync(t)
	setArchive(t, e.s, oldMail(1))
	d, err := e.s.AnswerArchived(bg, 1, "reply")
	require.NoError(t, err)
	assert.NotZero(t, d.SourceMessageID)
	assert.Contains(t, d.HTML, "le texte d")
}

// Each call of the interface leaves a row with the host, and only that.
func TestArchiveAudit(t *testing.T) {
	e := newSyncEnv(t)
	ui := WithUISession(bg, e.s)
	a := archivetest.Start(t, archiveKey, oldMail(1, func(m *archivetest.Mail) { m.Files = []archivetest.File{{ID: "f", Name: "a.txt", Data: []byte("x")}} }))
	require.NoError(t, e.s.SetArchiveServer(ui, ArchiveServer{URL: a.URL, Key: a.Key}))
	_, err := e.s.SearchArchive(ui, ArchiveQuery{Text: "toiture", From: "bob@example.com"})
	require.NoError(t, err)
	_, err = e.s.GetArchivedMail(ui, 1)
	require.NoError(t, err)
	_, err = e.s.ArchivedAttachment(ui, 1, "f")
	require.NoError(t, err)
	_, err = e.s.AnswerArchived(ui, 1, "reply")
	require.NoError(t, err)
	rows, err := e.s.db.Query(bg, "SELECT * FROM audit_log ORDER BY id")
	require.NoError(t, err)
	all := fmt.Sprint(rows.Values)
	host := strings.TrimPrefix(a.URL, "http://")
	for _, call := range []string{"SetArchiveServer", "SearchArchive", "GetArchivedMail", "ArchivedAttachment", "AnswerArchived"} {
		r := e.rows(t, "SELECT source, destination FROM audit_log WHERE tool = ?", call)
		require.Len(t, r, 1, call)
		assert.Equal(t, AuditUI, store.Str(r[0][0]))
		assert.Contains(t, host, store.Str(r[0][1]))
		assert.NotEmpty(t, store.Str(r[0][1]))
	}
	for _, no := range []string{"toiture", "bob@", archiveKey} {
		assert.NotContains(t, all, no)
	}
	// Without a row nothing leaves.
	n := len(a.Requests())
	_, err = e.s.db.Execute(bg, "DROP TABLE audit_log")
	require.NoError(t, err)
	_, err = e.s.SearchArchive(ui, ArchiveQuery{Text: "toiture"})
	assert.Error(t, err)
	assert.Len(t, a.Requests(), n)
}

// The archive on the user's Tailscale network is asked direct whatever the
// proxy; nothing else there is.
func TestArchiveProxy(t *testing.T) {
	s := newSyncEnv(t).s
	st, err := s.GetSettings(bg)
	require.NoError(t, err)
	st.ProxyMode, st.ProxyURL = ProxyCustom, "http://proxy.example:8080"
	_, err = s.SetSettings(bg, st)
	require.NoError(t, err)
	proxied := func(host string) bool {
		u, err := s.archiveClient().Transport.(*http.Transport).Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: host}})
		require.NoError(t, err)
		return u != nil
	}
	for host, want := range map[string]bool{"vps.tail1234.ts.net:18451": false, "VPS.tail1234.ts.net": false, "100.90.1.2:443": false, "[fd7a:115c:a1e0::1]:443": false, "127.0.0.1:1": false,
		"archive.example": true, "ts.net.example": true, "192.0.2.1": true} {
		assert.Equal(t, want, proxied(host), host)
	}
	require.NoError(t, s.saveArchiveServer(bg, ArchiveServer{URL: "https://vps.tail1234.ts.net:18451", Key: archiveKey}))
	assert.NotNil(t, s.Proxy(&url.URL{Scheme: "https", Host: "tracker.tail9999.ts.net"}), "an image in a mail still goes through the proxy")
}

func TestDeviceTransferArchive(t *testing.T) {
	e := newDeviceEnv(t)
	phone := e.phone.s
	key := func(s *Service) ArchiveServer {
		a, err := s.archiveServer(bg)
		require.NoError(t, err)
		return a
	}
	const secret = "Zx9-archive-secret"
	require.NoError(t, phone.saveArchiveServer(bg, ArchiveServer{URL: "https://old.example", Key: "old-key-0123456789"}))
	for _, k := range []string{secret, "rotated-0123456789"} { // another archive, then another key of the same
		require.NoError(t, e.s.saveArchiveServer(bg, ArchiveServer{URL: "https://vps.tail1234.ts.net:18451", Key: k}))
		before := key(phone)
		p, err := phone.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPhone")
		require.NoError(t, err)
		assert.Equal(t, []string{"vps.tail1234.ts.net:18451", urlHost(before.URL)}, []string{p.ArchiveHost, p.ArchiveReplaces})
		assert.NotContains(t, fmt.Sprintf("%+v", p), k)
		assert.Equal(t, before, key(phone), "nothing changes before the user accepts")
		_, err = phone.ApplyDeviceTransfer(bg, p.ID, nil)
		require.NoError(t, err)
		assert.Equal(t, key(e.s), key(phone))
	}
	p, _ := e.setUp(t)
	assert.Empty(t, p.ArchiveHost, "it has this one already")
	require.NoError(t, e.s.SetArchiveServer(bg, ArchiveServer{}))
	e.setUp(t)
	assert.Equal(t, "https://vps.tail1234.ts.net:18451", key(phone).URL, "a computer without an archive takes none away")

	bad := devicePayload{Archive: &deviceArchive{URL: "http://archive.example", Key: secret}}
	_, err := phone.fitDevicePayload(bg, &bad)
	assert.ErrorIs(t, err, ErrDeviceTransferVersion)

	// When its key cannot be saved, the archive is as it was.
	was := key(phone)
	set := keyringSet
	t.Cleanup(func() { keyringSet = set })
	keyringSet = func(service, user, v string) error {
		if v == secret {
			return errors.New("the keychain is locked")
		}
		return set(service, user, v)
	}
	phone.devices.received = &receivedTransfer{id: "x", payload: devicePayload{Archive: &deviceArchive{URL: "https://new.example", Key: secret}}, stop: func() bool { return true }}
	_, err = phone.ApplyDeviceTransfer(bg, "x", nil)
	assert.ErrorIs(t, err, ErrKeychainUnavailable)
	keyringSet = set
	assert.Equal(t, was, key(phone))
}

// An archive on the computer itself is of no use to the phone.
func TestDeviceTransferLeavesALoopbackArchive(t *testing.T) {
	s := newSyncEnv(t).s
	setArchive(t, s)
	p, _, err := s.gatherDevicePayload(bg)
	require.NoError(t, err)
	assert.Nil(t, p.Archive)
}
