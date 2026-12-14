package core

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Synthetic, local-only capture: no customer mail, real addresses, or tracking URLs.
func TestQuotedMailFidelityCapture(t *testing.T) {
	type snapshot struct {
		Stage        string
		Mode         string
		TextPresent  bool
		HeadingStyle bool
		RemoteSource bool
		InlineSource bool
		Attachments  int
		To, Cc       []string
	}
	dir := os.Getenv("GODWIT_CAPTURE_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	require.NoError(t, os.MkdirAll(dir, 0700))
	var report []snapshot
	capture := func(mode, stage, html string, attachments int, to, cc []string) {
		compact := strings.Join(strings.Fields(html), "")
		report = append(report, snapshot{Stage: stage, Mode: mode,
			TextPresent:  strings.Contains(html, "Example receipt") && strings.Contains(html, "Total: $12.34"),
			HeadingStyle: strings.Contains(compact, "color:#123456") && strings.Contains(compact, "font-size:28px"),
			RemoteSource: strings.Contains(html, `src="https://example.org/logo.png"`),
			InlineSource: strings.Contains(html, `src="cid:`), Attachments: attachments, To: to, Cc: cc})
	}
	for _, mode := range []string{"reply", "reply_all", "forward"} {
		t.Run(mode, func(t *testing.T) {
			e := newSendEnv(t, false)
			raw := "From: Shop <shop@example.org>\r\nTo: alice@example.com, carol@example.org\r\nCc: dan@example.org\r\nDate: " + day + "\r\nMessage-ID: <synthetic-receipt@example.org>\r\nSubject: Example receipt\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=outer\r\n\r\n--outer\r\nContent-Type: multipart/related; boundary=inner\r\n\r\n--inner\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
				`<html><head><style>.receipt{width:600px;background:#ffffff}.heading{font-size:28px;color:#123456}</style></head><body><table class="receipt"><tr><td><p class="heading">Example receipt</p><img src="https://example.org/logo.png" width="160" height="40"><img src="cid:receipt-logo" width="160" height="40"><p>Total: $12.34</p></td></tr></table></body></html>` +
				"\r\n--inner\r\nContent-Type: image/png\r\nContent-ID: <receipt-logo>\r\nContent-Disposition: inline; filename=logo.png\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==\r\n--inner--\r\n--outer\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Disposition: attachment; filename=note.txt\r\n\r\nSynthetic attachment\r\n--outer--\r\n"
			orig, err := mail.Parse([]byte(raw))
			require.NoError(t, err)
			capture(mode, "original", orig.HTML, len(orig.Attachments), orig.To, orig.Cc)
			require.NoError(t, os.WriteFile(filepath.Join(dir, mode+"-original.eml"), []byte(raw), 0600))
			e.put(t, "INBOX", raw)
			e.sync(t)
			d, err := e.s.NewDraft(bg, e.acc.ID, mode, e.idOf(t, "synthetic-receipt@example.org"))
			require.NoError(t, err)
			capture(mode, "new_draft", d.HTML, len(d.Attachments), d.To, d.Cc)
			require.NoError(t, os.WriteFile(filepath.Join(dir, mode+"-new-draft.html"), []byte(d.HTML), 0600))
			if mode == "forward" {
				d.To = []string{"recipient@example.org"}
			}
			editable, quote, sig := mail.SplitDraft(d.HTML)
			d.HTML = mail.JoinDraft("<p>My response.</p>"+editable, quote, sig)
			d, err = e.s.SaveDraft(bg, d)
			require.NoError(t, err)
			capture(mode, "saved_draft", d.HTML, len(d.Attachments), d.To, d.Cc)
			require.NoError(t, os.WriteFile(filepath.Join(dir, mode+"-saved-draft.html"), []byte(d.HTML), 0600))
			require.NoError(t, e.s.Send(bg, d.ID))
			e.clock.Advance(UndoSendWindow)
			e.sync(t)
			sent := e.smtp.Messages()
			require.Len(t, sent, 1)
			p, err := mail.Parse(sent[0].Data)
			require.NoError(t, err)
			capture(mode, "sent_mime", p.HTML, len(p.Attachments), p.To, p.Cc)
			require.NoError(t, os.WriteFile(filepath.Join(dir, mode+"-sent.eml"), sent[0].Data, 0600))
			assert.Contains(t, p.HTML, "My response.")
			assert.Contains(t, p.HTML, "Example receipt")
			assert.Contains(t, p.Text, "Total: $12.34")
			wantImage, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
			require.NoError(t, err)
			var images, files []mail.Attachment
			for _, a := range p.Attachments {
				if a.Inline {
					images = append(images, a)
				} else {
					files = append(files, a)
				}
			}
			if assert.Len(t, images, 1, "only referenced image is sent as related") {
				assert.Contains(t, p.HTML, "cid:"+images[0].ContentID)
				assert.Equal(t, wantImage, images[0].Data)
				assert.Equal(t, "image/png", images[0].ContentType)
			}
			if mode == "forward" {
				assert.Len(t, files, 1)
			} else {
				assert.Empty(t, files)
			}
			// Fidelity requirements: these go red before the fix, after all stages are captured.
			last := report[len(report)-1]
			assert.True(t, last.HeadingStyle, "safe heading styles lost")
			assert.True(t, last.InlineSource, "quoted inline image lost")
		})
	}
	data, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "summary.json"), data, 0600))
	t.Logf("captured synthetic reply/reply_all/forward stages in %s", dir)
}
