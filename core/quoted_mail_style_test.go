package core

import (
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A mail styled by a <style> sheet keeps its formatting in the quote of a
// reply and a forward, through saving and sending; its remote and unsafe
// styles still do not.
func TestQuotedMailKeepsStylesheetFormatting(t *testing.T) {
	for _, mode := range []string{"reply", "forward"} {
		t.Run(mode, func(t *testing.T) {
			e := newSendEnv(t, false)
			e.put(t, "INBOX", "From: Shop <shop@example.org>\r\nTo: alice@example.com\r\nDate: "+day+"\r\nMessage-ID: <styled@example.org>\r\nSubject: Styled\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n"+
				`<html><head><style>.heading{font-size:28px;color:#123456}.bg{background:url(https://tracker.example/p.png);position:fixed}</style></head><body><p class="heading bg">Styled heading</p><p>Plain</p></body></html>`+"\r\n")
			e.sync(t)
			d, err := e.s.NewDraft(bg, e.acc.ID, mode, e.idOf(t, "styled@example.org"))
			require.NoError(t, err)
			if mode == "forward" {
				d.To = []string{"recipient@example.org"}
			}
			d, err = e.s.SaveDraft(bg, d)
			require.NoError(t, err)
			require.NoError(t, e.s.Send(bg, d.ID))
			e.clock.Advance(UndoSendWindow)
			e.sync(t)
			sent := e.smtp.Messages()
			require.Len(t, sent, 1)
			p, err := mail.Parse(sent[0].Data)
			require.NoError(t, err)
			html := strings.Join(strings.Fields(p.HTML), "")
			assert.Contains(t, html, "font-size:28px")
			assert.Contains(t, html, "color:#123456")
			assert.NotContains(t, html, "tracker.example")
			assert.NotContains(t, html, "position")
		})
	}
}
