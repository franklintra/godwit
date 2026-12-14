package webui

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/imagefetch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComposeQuoteImageLoadSave(t *testing.T) {
	f := newFixture(t)
	d := f.replyDraft(t)
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewGray(image.Rect(0, 0, 2, 2))))
	p := filepath.Join(t.TempDir(), "image.png")
	require.NoError(t, os.WriteFile(p, b.Bytes(), 0600))
	a, err := f.e.Svc.AddAttachment(t.Context(), d.ID, p, true)
	require.NoError(t, err)
	d = f.stored(t, d.ID)
	ed, _, sig := mail.SplitDraft(d.HTML)
	q := `<blockquote data-godwit="quote"><p style="color:red">quoted</p><a href="https://example.org/">link</a><img src="https://tracker.example/pixel"><script>alert(1)</script><img src="cid:` + a.ContentID + `"></blockquote>`
	d.HTML = mail.JoinDraft(ed, q, sig)
	d, err = f.e.Svc.SaveDraft(t.Context(), d)
	require.NoError(t, err)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	assert.Contains(t, st.Images, a.ContentID)
	raw, err := json.Marshal(st)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(raw, &payload))
	preview, ok := payload["quoteHtml"].(string)
	require.True(t, ok, "quote preview must retain HTML, not just text")
	assert.Contains(t, preview, "data:image/png;base64,")
	assert.NotContains(t, preview, "cid:")
	assert.Contains(t, preview, "color: red")
	assert.NotContains(t, preview, "<script")
	assert.NotContains(t, preview, "tracker.example")
	assert.NotContains(t, preview, " href=")
	assert.Contains(t, preview, `data-href="https://example.org/"`)
	_, err = f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>edited</p>", Revision: st.Revision})
	require.NoError(t, err)
	assert.Contains(t, f.stored(t, d.ID).HTML, "cid:"+a.ContentID)
}

// One stored image referenced thousands of times is expanded within the image
// budget only, before the sanitizer (whose output is bounded either way) sees it.
func TestQuoteShownBoundsRepeatedImages(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 300, 300))
	_, err := rand.Read(img.Pix) // noise does not compress: a ~90 KB PNG
	require.NoError(t, err)
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, img))
	url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
	quote := strings.Repeat(`<img src="cid:x">`, 2000)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	shown := quoteShown(quote, map[string]string{"x": url})
	runtime.ReadMemStats(&after)
	assert.Equal(t, imagefetch.MaxImages, strings.Count(shown, "data:image/png"))
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(1<<30), "unbounded, the 2000 data URLs allocate ~4 GB")
}
