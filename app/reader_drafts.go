package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/richtext"
	"github.com/godwit-email/godwit/internal/theme"
)

// programReply is a reply a program drafted for the open thread (ADR 0043):
// the reply bar names it, and 查看 opens it in the compose window, where the
// user checks it all and sends it as any draft.
type programReply struct {
	id      int64
	preview string // its first words
}

// newProgramReply is the newest of a thread's program drafts (core.Thread.Drafts).
func newProgramReply(ds []core.Draft) programReply {
	if len(ds) == 0 {
		return programReply{}
	}
	d := ds[len(ds)-1]
	return programReply{d.ID, strings.Join(strings.Fields(richtext.FromComposeHTML(d.HTML).PlainText()), " ")}
}

// programReplyRow heads the reply bar while a program's reply waits.
func (r *reader) programReplyRow() {
	c := ui.Current()
	pr := r.programReply
	if pr.id == 0 {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Block(ui.Row(), kit.ToneInfo).Style(s.Align(s.Center)).Style(s.Gap(th.Space(2))).Style(s.Padding(th.Space(1), th.Space(1), th.Space(1), th.Space(3))).Children(func() {
		ui.Icon(icons.Get("square-pen")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm))
		kit.Text(i18n.Tf("reader.program_reply", pr.preview), t.Text.Sm).Style(s.SingleLine(true)).Style(s.Grow(1)).Style(s.Shrink(1))
		kit.Button(i18n.T("reader.program_reply_open"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneInfo}).Style(s.NoShrink(true)).
			OnClick(func() { defer live.Bump(); r.p.a.OpenDraft(pr.id) })
	})
}
