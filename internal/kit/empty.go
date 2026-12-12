package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// EmptyOpts fill an Empty. Actions builds the buttons under the text.
type EmptyOpts struct {
	Icon, Title, Desc string
	Actions           func()
	Dashed            bool
}

// Empty is a centered empty state: an icon tile, a title, a description and
// actions; Dashed draws a dashed frame around it.
func Empty(o EmptyOpts) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	e := ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(th.Space(4)), s.Padding(th.Space(8), th.Space(6)))
	if o.Dashed {
		e.Style(s.Radius(t.Radius.Xl)).Style(s.BorderWidth(theme.Hairline), s.BorderColor(t.Border)).Style(s.BorderStyle(s.Dashed))
	}
	return e.Children(func() {
		if o.Icon != "" {
			Tile(theme.EmptyIcon, theme.EmptyIcon, ToneTint).Children(func() {
				ui.Icon(icons.Get(o.Icon)).Style(s.Width(theme.IconLg), s.Height(theme.IconLg)).Style(s.TextColor(t.Foreground))
			})
		}
		ui.Column().Style(s.Align(s.Center), s.Gap(th.Space(1)), s.MaxWidth(theme.EmptyDescMax)).Children(func() {
			Text(o.Title, t.Text.Base).Style(s.FontWeight(600), s.TextAlign(s.Center))
			if o.Desc != "" {
				Text(o.Desc, t.Text.Sm).Style(s.LineHeight(theme.LineProse), s.TextColor(t.Muted), s.TextAlign(s.Center))
			}
		})
		if o.Actions != nil {
			ui.Row().Style(s.Gap(th.Space(2)), s.Justify(s.Center)).Children(o.Actions)
		}
	})
}

// EmptyAction is a button for Empty's Actions, the default size.
func EmptyAction(label string, o ButtonOpts) ui.Element { return Button(label, o) }
