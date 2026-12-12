package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// GroupItem is one icon button of a ButtonGroup; Tip is its tooltip and label.
type GroupItem struct {
	Icon, Tip string
	OnClick   func()
	Disabled  bool
}

// ButtonGroup is ghost icon buttons side by side, unframed; GroupDivider
// parts groups. The icons are Foreground, not a lone icon button's Muted.
func ButtonGroup(items ...GroupItem) ui.Element {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	return ui.Row().Style(s.Gap(th.Space(0.5)), s.Align(s.Center)).Children(func() {
		for _, it := range items {
			b := IconButton(it.Icon, it.Tip, ButtonOpts{Variant: Ghost, Disabled: it.Disabled})
			if !it.Disabled {
				b.Style(s.TextColor(theme.Of().Foreground))
			}
			if it.OnClick != nil {
				b.OnClick(it.OnClick)
			}
		}
	})
}

// GroupDivider is the hairline between ButtonGroups in a toolbar.
func GroupDivider() ui.Element {
	c := ui.Current()
	return ui.Box().Style(s.Width(theme.Stroke), s.Height(ui.Untrack(c.Theme).Space(5)), s.NoShrink(true), s.Background(theme.Of().Border))
}
