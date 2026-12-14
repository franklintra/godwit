package core

import (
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

func TestQuoteSourceAccountAndScope(t *testing.T) {
	e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": logo(t, 1)})
	other := e.second(t)
	_, err := e.s.NewDraft(bg, other.acc.ID, "reply", id)
	require.Error(t, err)
	require.NoError(t, e.s.SetMCPScope(bg, MCPScope{Scoped: true, Accounts: []MCPScopeAccount{{AccountID: other.acc.ID, Whole: true}}}))
	_, err = e.s.NewDraft(WithExternalSource(bg, AuditMCP), e.acc.ID, "reply", id)
	require.Error(t, err)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM drafts"))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM draft_attachments"))
}

func TestQuoteSwitchReopenRemoveAndCoexist(t *testing.T) {
	image := logo(t, 1)
	e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": image})
	_, err := setSignature(t, e.s, e.acc.ID, `<img src="`+dataURL("image/png", logo(t, 2))+`">`)
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	quoteCID := d.Attachments[0].ContentID
	ordinary, err := e.s.AddAttachment(bg, d.ID, imageFile(t, "ordinary.png", logo(t, 3)), true)
	require.NoError(t, err)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	ed, q, sig := mail.SplitDraft(d.HTML)
	d.HTML = mail.JoinDraft(ed+`<img src="cid:`+ordinary.ContentID+`">`, q, sig)
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.Len(t, mail.CIDs(d.HTML), 3)
	other := e.second(t)
	_, err = setSignature(t, e.s, other.acc.ID, `<img src="`+dataURL("image/png", logo(t, 4))+`">`)
	require.NoError(t, err)
	d, err = e.s.SetDraftAccount(bg, d.ID, other.acc.ID, d.Revision)
	require.NoError(t, err)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	assert.Contains(t, mail.CIDs(d.HTML), quoteCID)
	assert.Contains(t, mail.CIDs(d.HTML), ordinary.ContentID)
	assert.Len(t, mail.CIDs(d.HTML), 3, "the new signature, quoted and ordinary images coexist")
	d, err = e.s.SetDraftAccount(bg, d.ID, e.acc.ID, d.Revision)
	require.NoError(t, err)
	require.NoError(t, e.s.RemoveAttachment(bg, d.ID, d.Attachments[0].ID))
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	assert.NotContains(t, mail.CIDs(d.HTML), quoteCID)
	assert.Contains(t, mail.CIDs(d.HTML), ordinary.ContentID)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	sent := e.smtp.Messages()
	require.Len(t, sent, 1)
	p, err := mail.Parse(sent[0].Data)
	require.NoError(t, err)
	assert.NotContains(t, mail.CIDs(p.HTML), quoteCID)
	require.Len(t, p.Attachments, 2)
	for _, a := range p.Attachments {
		assert.True(t, a.Inline)
		assert.NotEqual(t, quoteCID, a.ContentID)
	}
}

func TestQuoteInvalidAndOverBudgetImagesAreDropped(t *testing.T) {
	cases := map[string][]byte{"svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), "invalid": []byte("\x89PNG\r\n\x1a\nbroken"), "too large": make([]byte, quoteImageBytesMax+1)}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			requireQuoteDropsBad(t, `<img src="cid:x">`, data)
		})
	}
	t.Run("ambiguous", func(t *testing.T) {
		e, id := quotedFixture(t, `<img src="cid:x"><img src="cid:ok">`, map[string][]byte{"x": logo(t, 1), "ok": logo(t, 9)})
		_, err := e.s.db.Execute(bg, "UPDATE attachments SET content_id = '<x>' WHERE message_id = ?", id)
		require.NoError(t, err)
		d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
		require.NoError(t, err)
		assert.Empty(t, d.Attachments)
		assert.Empty(t, mail.CIDs(d.HTML))
	})
	t.Run("count", func(t *testing.T) {
		parts := map[string][]byte{}
		var html strings.Builder
		for i := 0; i < quoteImageCountMax+1; i++ {
			id := fmt.Sprintf("x%d", i)
			parts[id] = logo(t, uint8(i))
			fmt.Fprintf(&html, `<img src="cid:%s">`, id)
		}
		e, id := quotedFixture(t, html.String(), parts)
		d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
		require.NoError(t, err)
		assert.Len(t, d.Attachments, quoteImageCountMax)
		assert.Len(t, mail.CIDs(d.HTML), quoteImageCountMax, "images past the count are left out")
	})
	t.Run("total", func(t *testing.T) {
		parts := map[string][]byte{}
		var html strings.Builder
		for i := 0; i < 6; i++ {
			id := fmt.Sprintf("x%d", i)
			parts[id] = logo(t, uint8(i))
			fmt.Fprintf(&html, `<img src="cid:%s">`, id)
		}
		e, id := quotedFixture(t, html.String(), parts)
		big := withChunk(logo(t, 1), "tEXt", strings.Repeat("a", (quoteImagesTotalMax/6)+1))
		at := 8 + 12 + 13 + 8 + (quoteImagesTotalMax / 6) + 1 // withChunk leaves the CRC zero
		binary.BigEndian.PutUint32(big[at:], crc32.ChecksumIEEE(big[8+12+13+4:at]))
		path := filepath.Join(t.TempDir(), "large.png")
		require.NoError(t, os.WriteFile(path, big, 0600))
		_, err := e.s.db.Execute(bg, "UPDATE attachments SET cache_path = ?, size = ? WHERE message_id = ?", path, len(big), id)
		require.NoError(t, err)
		d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
		require.NoError(t, err)
		require.Len(t, d.Attachments, 1, "the same bytes are stored once")
		assert.Len(t, mail.CIDs(d.HTML), 5, "the image past the total is left out")
		assert.NotContains(t, d.HTML, "cid:x5")
	})
}

// The mcp role may reply but not download attachments: its reply copies only
// quoted images already on this device, where the user's own reply fetches them.
func TestQuoteMCPReplyDownloadsNothing(t *testing.T) {
	e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": logo(t, 1)})
	assert.Zero(t, e.count(t, "SELECT count(*) FROM attachments WHERE cache_path IS NOT NULL AND cache_path != ''"), "the fixture's image is not cached")
	d, err := e.s.NewDraft(WithExternalSource(bg, AuditMCP), e.acc.ID, "reply", id)
	require.NoError(t, err)
	assert.Empty(t, d.Attachments)
	assert.Empty(t, mail.CIDs(d.HTML))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM attachments WHERE cache_path IS NOT NULL AND cache_path != ''"), "nothing was downloaded")
	d, err = e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	assert.Len(t, d.Attachments, 1, "the user's own reply downloads and copies it")
	d, err = e.s.NewDraft(WithExternalSource(bg, AuditMCP), e.acc.ID, "reply", id)
	require.NoError(t, err)
	assert.Len(t, d.Attachments, 1, "once on this device, the mcp reply copies it too")
}
