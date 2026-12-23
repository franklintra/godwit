package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func htmlMail(id, body string) string {
	return "Message-ID: <" + id + ">\r\nFrom: bob@example.com\r\nTo: alice@example.com\r\nSubject: long\r\nDate: " + day +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + body + "\r\n"
}

func rows(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "<p>row %d</p>\r\n", i)
	}
	return b.String()
}

// The sync stores the start of a long body; LoadFullBody stores the rest,
// sanitized as any body is when read, found by search, and read offline.
func TestLoadFullBodyCompletesCutBody(t *testing.T) {
	setFor(t, &mailsync.PartFetchBytes, 4096)
	e := newSyncEnv(t)
	e.put(t, "INBOX", htmlMail("big@x", rows(2000)+`<script>alert(1)</script><p onclick="x()">pelican</p><img src="https://t.example/a.png" width="300" height="200">`))
	e.sync(t)
	id := e.idOf(t, "big@x")
	m, err := e.s.GetMessageLazyImages(bg, id, false)
	require.NoError(t, err)
	require.True(t, m.Truncated)
	require.NotContains(t, m.HTML, "pelican")

	got, err := e.s.LoadFullBody(bg, id)
	require.NoError(t, err)
	assert.Equal(t, FullBody{Whole: true, RemoteImagesBlocked: 1}, got)
	e.im.Stop()
	m, err = e.s.GetMessageLazyImages(bg, id, false)
	require.NoError(t, err)
	assert.False(t, m.Truncated)
	assert.Contains(t, m.HTML, "row 0<")
	assert.Contains(t, m.HTML, "row 1999<")
	assert.Contains(t, m.HTML, "<p>pelican</p>")
	assert.NotContains(t, m.HTML, "alert(1)")
	assert.Equal(t, 1, m.RemoteImagesBlocked)
	assert.Contains(t, m.Text, "pelican")
	found, err := e.s.Search(bg, e.acc.ID, "pelican", 10)
	require.NoError(t, err)
	assert.Len(t, found, 1)

	again, err := e.s.LoadFullBody(bg, id) // offline: nothing to download
	require.NoError(t, err)
	assert.Equal(t, got, again)
}

// A sync whose server left the text out stored no body at all, as cut.
func TestLoadFullBodyGetsMissingBody(t *testing.T) {
	e := newSyncEnv(t)
	e.put(t, "INBOX", htmlMail("gone@x", "<p>here after all</p>"))
	e.sync(t)
	id := e.idOf(t, "gone@x")
	_, err := e.s.db.Execute(bg, "UPDATE message_bodies SET body_text = '', body_html = NULL WHERE message_id = ?", id)
	require.NoError(t, err)
	_, err = e.s.db.Execute(bg, "UPDATE messages SET body_truncated = 1, snippet = '' WHERE id = ?", id)
	require.NoError(t, err)

	got, err := e.s.LoadFullBody(bg, id)
	require.NoError(t, err)
	assert.True(t, got.Whole)
	m, err := e.s.GetMessage(bg, id, false)
	require.NoError(t, err)
	assert.False(t, m.Truncated)
	assert.Contains(t, m.HTML, "here after all")
	assert.Equal(t, "here after all", m.Snippet)
}

// Past the reader's limit the start stays and later opens download nothing;
// FullBodyFile still has all of it, sanitized.
func TestLoadFullBodyTooLong(t *testing.T) {
	setFor(t, &mailsync.PartFetchBytes, 4096)
	setFor(t, &fullBodyLimit, 8192)
	e := newSyncEnv(t)
	e.put(t, "INBOX", htmlMail("huge@x", rows(2000)+`<script>alert(1)</script>`))
	e.sync(t)
	id := e.idOf(t, "huge@x")
	got, err := e.s.LoadFullBody(bg, id)
	require.NoError(t, err)
	assert.Equal(t, FullBody{}, got)
	m, err := e.s.GetMessageLazyImages(bg, id, false)
	require.NoError(t, err)
	assert.True(t, m.Truncated)
	assert.Contains(t, m.HTML, "row 0<")
	before := e.im.BytesSent()
	got, err = e.s.LoadFullBody(bg, id)
	require.NoError(t, err)
	assert.Equal(t, FullBody{}, got)
	assert.Equal(t, before, e.im.BytesSent(), "downloaded again")

	path, err := e.s.FullBodyFile(bg, id)
	require.NoError(t, err)
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(body), "row 1999<")
	assert.NotContains(t, string(body), "alert(1)")
}

// Markup JSON would write past what one Local API result holds stays cut, so
// that the message still opens.
func TestLoadFullBodyKeepsWithinLocalAPI(t *testing.T) {
	setFor(t, &mailsync.PartFetchBytes, 4096)
	e := newSyncEnv(t)
	e.put(t, "INBOX", htmlMail("dense@x", strings.Repeat("<b>x</b>\r\n", 500_000)))
	e.sync(t)
	got, err := e.s.LoadFullBody(bg, e.idOf(t, "dense@x"))
	require.NoError(t, err)
	assert.False(t, got.Whole)
}

// Without its server the start stays, to be completed later.
func TestLoadFullBodyOffline(t *testing.T) {
	setFor(t, &mailsync.PartFetchBytes, 4096)
	e := newSyncEnv(t)
	e.put(t, "INBOX", htmlMail("big@x", rows(2000)))
	e.sync(t)
	id := e.idOf(t, "big@x")
	e.im.Stop()
	_, err := e.s.LoadFullBody(bg, id)
	require.Error(t, err)
	m, err := e.s.GetMessageLazyImages(bg, id, false)
	require.NoError(t, err)
	assert.True(t, m.Truncated)
	assert.Contains(t, m.HTML, "row 0<")
	e.im.Restart()
	got, err := e.s.LoadFullBody(bg, id)
	require.NoError(t, err)
	assert.True(t, got.Whole)
}

// A local archive's body past the sync's limit comes from its original file.
func TestLoadFullBodyArchive(t *testing.T) {
	e := newSyncEnv(t)
	acc, err := e.s.AddLocalArchive(bg, "old")
	require.NoError(t, err)
	folders, err := e.s.ListFolders(bg, acc.ID)
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "big.eml")
	words := strings.Repeat(strings.Repeat("word ", 15)+"\r\n", mail.MaxBodyBytes/70) + "the end"
	require.NoError(t, os.WriteFile(p, []byte("From: bob@example.com\r\nSubject: Big\r\nMessage-ID: <arch@x>\r\nDate: "+day+"\r\nContent-Type: text/plain\r\n\r\n"+words), 0o600))
	_, err = e.s.ImportEML(bg, acc.ID, folders[0].ID, []string{p})
	require.NoError(t, err)
	id := store.Int(e.rows(t, "SELECT id FROM messages WHERE message_id = 'arch@x'")[0][0])
	m, err := e.s.GetMessage(bg, id, false)
	require.NoError(t, err)
	require.True(t, m.Truncated)
	got, err := e.s.LoadFullBody(bg, id)
	require.NoError(t, err)
	require.True(t, got.Whole)
	m, err = e.s.GetMessage(bg, id, false)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(m.Text, "the end"))
	_, err = os.Stat(e.s.archivePath(acc.ID, store.Str(e.rows(t, "SELECT content_hash FROM messages WHERE id = ?", id)[0][0])))
	assert.NoError(t, err, "the original stays")
}
