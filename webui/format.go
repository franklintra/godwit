package webui

import (
	"context"

	"github.com/egoist/mygo"
)

// Format carries a command of the Format menu to the compose page whose
// body editor has the keys: one of FormatCommands, which the page runs as
// its toolbar's button or key does.
var Format = mygo.NewEvent[string]("format")

// FormatCommands are the commands Format carries, the toolbar's: link is
// ⌘K's, Wit's rewrite on a selection when Wit offers it, else the link.
var FormatCommands = []string{"bold", "italic", "underline", "strikethrough", "link", "ul", "ol", "blockquote"}

// Editing tells native whether the calling window's body editor has the
// focus: the Format menu acts only there, so its keys stay the fields'
// elsewhere.
func (p *ComposePage) Editing(ctx context.Context, on bool) error {
	win, ok := p.d.WinOf(ctx)
	if !ok {
		return ErrNoDraft
	}
	if p.d.Editing != nil {
		p.d.Editing(win, on)
	}
	return nil
}
