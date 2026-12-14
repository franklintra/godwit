package core

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func quoteGIF(t *testing.T, frames int) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White}
	g := &gif.GIF{}
	for i := 0; i < frames; i++ {
		p := image.NewPaletted(image.Rect(0, 0, 1, 1), pal)
		p.Pix[0] = uint8(i % 2)
		g.Image = append(g.Image, p)
		g.Delay = append(g.Delay, 1)
	}
	var b bytes.Buffer
	require.NoError(t, gif.EncodeAll(&b, g))
	return b.Bytes()
}

func TestQuotedImageGIFValidation(t *testing.T) {
	valid := quoteGIF(t, 2)
	t.Run("valid animated", func(t *testing.T) {
		e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": valid})
		d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
		require.NoError(t, err)
		require.Len(t, d.Attachments, 1)
		require.NoError(t, e.s.Send(bg, d.ID))
		e.clock.Advance(UndoSendWindow)
		e.sync(t)
		sent := e.smtp.Messages()
		require.Len(t, sent, 1)
		p, err := mail.Parse(sent[0].Data)
		require.NoError(t, err)
		require.Len(t, p.Attachments, 1)
		decoded, err := gif.DecodeAll(bytes.NewReader(p.Attachments[0].Data))
		require.NoError(t, err)
		assert.Len(t, decoded.Image, 2)
	})
	oversized := quoteGIF(t, 3)
	// Dimensions are in the logical screen and each image descriptor.
	binary.LittleEndian.PutUint16(oversized[6:8], 6000)
	binary.LittleEndian.PutUint16(oversized[8:10], 6000)
	at := 0
	for i := 0; i < 3; i++ {
		n := bytes.IndexByte(oversized[at:], 0x2c)
		require.GreaterOrEqual(t, n, 0)
		at += n
		binary.LittleEndian.PutUint16(oversized[at+5:at+7], 6000)
		binary.LittleEndian.PutUint16(oversized[at+7:at+9], 6000)
		at += 10
	}
	for name, data := range map[string][]byte{"truncated": valid[:len(valid)-1], "frames": quoteGIF(t, 51), "aggregate pixels": oversized} {
		t.Run(name, func(t *testing.T) {
			requireQuoteDropsBad(t, `<img src="cid:x">`, data)
		})
	}
}

func TestQuotedImageCorruptPNGIsDropped(t *testing.T) {
	p := logo(t, 1)
	pos := bytes.Index(p, []byte("IDAT"))
	require.Greater(t, pos, 0)
	p[pos+4] ^= 0xff
	requireQuoteDropsBad(t, `<img src="cid:x">`, p)
}

func TestQuotedImageJPEGWebPValidation(t *testing.T) {
	var jpg bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil))
	webp, err := base64.StdEncoding.DecodeString("UklGRjwAAABXRUJQVlA4IDAAAADQAQCdASoBAAEAAgA0JaACdLoB+AADsAD+8MQL/yC5YXXI1/8gP+QH/ID/+PIAAAA=")
	require.NoError(t, err)
	for name, data := range map[string][]byte{"jpeg": jpg.Bytes(), "webp": webp} {
		t.Run(name, func(t *testing.T) {
			e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": data})
			d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
			require.NoError(t, err)
			require.Len(t, d.Attachments, 1)
		})
		t.Run(name+" corrupt", func(t *testing.T) {
			requireQuoteDropsBad(t, `<img src="cid:x">`, append([]byte(nil), data[:len(data)-10]...))
		})
	}
}

func TestQuotedImageReopenWithoutSource(t *testing.T) {
	image := logo(t, 1)
	e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": image})
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	require.Len(t, d.Attachments, 1)
	cid := d.Attachments[0].ContentID
	_, err = e.s.db.Execute(bg, "DELETE FROM messages WHERE id = ?", id)
	require.NoError(t, err)
	e.reopen(t)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	assert.Contains(t, mail.CIDs(d.HTML), cid)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	sent := e.smtp.Messages()
	require.Len(t, sent, 1)
	p, err := mail.Parse(sent[0].Data)
	require.NoError(t, err)
	require.Len(t, p.Attachments, 1)
	assert.Equal(t, image, p.Attachments[0].Data)
	assert.Equal(t, cid, p.Attachments[0].ContentID)
}
