package core

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func quotedFixture(t *testing.T, html string, parts map[string][]byte) (*sendEnv, int64) {
	t.Helper()
	e := newSendEnv(t, false)
	var raw strings.Builder
	raw.WriteString("From: a@example.org\r\nTo: alice@example.com\r\nMessage-ID: <image-fixture@example.org>\r\nSubject: X\r\nMIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=b\r\n\r\n--b\r\nContent-Type: text/html\r\n\r\n" + html + "\r\n")
	for id, data := range parts {
		fmt.Fprintf(&raw, "--b\r\nContent-Type: image/png\r\nContent-ID: <%s>\r\nContent-Disposition: inline; filename=x.png\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n", id, base64.StdEncoding.EncodeToString(data))
	}
	raw.WriteString("--b--\r\n")
	e.put(t, "INBOX", raw.String())
	e.sync(t)
	return e, e.idOf(t, "image-fixture@example.org")
}

func TestQuoteOversizedHTMLWithImageQuotesWithoutImages(t *testing.T) {
	e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": logo(t, 1)})
	_, err := e.s.db.Execute(bg, "UPDATE messages SET body_html = ? WHERE id = ?", strings.Repeat("x", 2<<20)+`<img src="cid:x">`, id)
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	assert.Empty(t, d.Attachments)
	assert.Empty(t, mail.CIDs(d.HTML))
	assert.Contains(t, d.HTML, "xxxx", "the text is still quoted")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM draft_attachments"))
	entries, err := os.ReadDir(filepath.Join(e.dir, "drafts"))
	if !os.IsNotExist(err) {
		require.NoError(t, err)
		assert.Empty(t, entries)
	}
}

func TestQuoteOversizedPixelsIsDropped(t *testing.T) {
	image := logo(t, 1)
	binary.BigEndian.PutUint32(image[16:20], 100000)
	binary.BigEndian.PutUint32(image[20:24], 100000)
	binary.BigEndian.PutUint32(image[29:33], crc32.ChecksumIEEE(image[12:29]))
	requireQuoteDropsBad(t, `<img src="cid:x">`, image)
}

func TestQuoteDuplicateReferencesAndSharedBytes(t *testing.T) {
	image := logo(t, 1)
	e, id := quotedFixture(t, `<img src="cid:a"><img src="cid:a"><img src="cid:b">`, map[string][]byte{"a": image, "b": image})
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	ids := mail.CIDs(d.HTML)
	require.Len(t, ids, 3)
	assert.Equal(t, ids[0], ids[1])
	assert.Equal(t, ids[0], ids[2])
	require.Len(t, d.Attachments, 1)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	sent := e.smtp.Messages()
	require.Len(t, sent, 1)
	p, err := mail.Parse(sent[0].Data)
	require.NoError(t, err)
	require.Len(t, p.Attachments, 1)
	assert.True(t, p.Attachments[0].Inline)
	assert.Equal(t, image, p.Attachments[0].Data)
}
