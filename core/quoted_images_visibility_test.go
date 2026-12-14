package core

import (
	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestQuotedImageEffectiveVisibility(t *testing.T) {
	for _, tc := range []struct {
		name, html string
		shown      bool
	}{
		{"matched inline hidden", `<style>img{color:red}</style><img style="visibility:hidden" src="cid:x">`, false},
		{"stylesheet hidden", `<style>.secret{visibility:hidden}</style><img class="secret" src="cid:x">`, false},
		{"invalid display fallback", `<img style="display:none;display:nonsense" src="cid:x">`, false},
		{"invalid visibility fallback", `<img style="visibility:hidden;visibility:nonsense" src="cid:x">`, false},
		{"invalid important visibility", `<style>img{visibility:hidden}</style><img style="visibility:nonsense!important" src="cid:x">`, false},
		{"invalid important display", `<img style="display:none;display:nonsense!important" src="cid:x">`, false},
		{"display override", `<img style="display:none;display:block" src="cid:x">`, true},
		{"display important", `<img style="display:none!important;display:block" src="cid:x">`, false},
		{"visibility override", `<img style="visibility:hidden;visibility:visible" src="cid:x">`, true},
		{"inherited visibility", `<div style="visibility:hidden"><img src="cid:x"></div>`, false},
		{"reverted visibility inherits", `<div style="visibility:hidden"><img style="visibility:revert" src="cid:x"></div>`, false},
		{"child visible", `<div style="visibility:hidden"><img style="visibility:visible" src="cid:x"></div>`, true},
		{"parent display none", `<div style="display:none"><img style="display:block;visibility:visible" src="cid:x"></div>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, id := quotedFixture(t, tc.html, map[string][]byte{"x": logo(t, 1)})
			d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
			require.NoError(t, err)
			want := 0
			if tc.shown {
				want = 1
			}
			require.Len(t, d.Attachments, want, "draft attachments must follow effective visibility")
			require.Len(t, mail.CIDs(d.HTML), want)
			require.NoError(t, e.s.Send(bg, d.ID))
			e.clock.Advance(UndoSendWindow)
			e.sync(t)
			sent := e.smtp.Messages()
			require.Len(t, sent, 1)
			parsed, err := mail.Parse(sent[0].Data)
			require.NoError(t, err)
			require.Len(t, parsed.Attachments, want, "hidden bytes must not leave in sent MIME")
		})
	}
}
