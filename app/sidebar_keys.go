package app

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
)

// Sidebar arrow keys. ← in the mail list moves the keyboard focus to the
// sidebar row of the view shown; there ↓ and ↑ open the view of the row
// below or above at once, as Mail does, and → gives the focus back to the
// list. The rows that open a view are the stops, in the order the sidebar
// shows them: a folded group's rows are not built, so they are skipped.

// sideKeys is the mail page's state of the sidebar arrow keys.
type sideKeys struct {
	stops, next []core.View // the last full build's stops; this build's so far
	first       ui.Element  // this build's first stop, if hasFirst
	hasFirst    bool
	focusSide   bool // give the focus to the row of the view shown
	focusList   bool // give the focus back to the mail list
}

// sideBegin starts a sidebar build: the stops collected by the last one
// are the order the arrows step through.
func (p *mailPage) sideBegin() {
	p.side.stops, p.side.next, p.side.hasFirst = p.side.next, p.side.stops[:0], false
}

// sideEnd ends a sidebar build: a focus request whose view has no row (in
// a folded group, or a search) lands on the first stop.
func (p *mailPage) sideEnd() {
	if p.side.focusSide && p.side.hasFirst {
		p.side.first.Focus()
	}
	p.side.focusSide = false
}

// sideStop makes item, which opens v, a stop of the sidebar arrow keys.
func (p *mailPage) sideStop(item ui.Element, v core.View) {
	p.side.next = append(p.side.next, v)
	if !p.side.hasFirst {
		p.side.first, p.side.hasFirst = item, true
	}
	if p.side.focusSide && p.viewShown(v) {
		item.Focus()
		p.side.focusSide = false
	}
	down, up, right := item.Shortcut(0, ui.KeyDown), item.Shortcut(0, ui.KeyUp), item.Shortcut(0, ui.KeyRight)
	switch {
	case down || up:
		step := 1
		if up {
			step = -1
		}
		if next, ok := sideStep(p.side.stops, v, step); ok {
			p.a.navigate(Route{Page: PageMail, View: next})
		}
		p.side.focusSide = true
	case right:
		p.side.focusList = true
	}
}

// sideStep is the stop step rows away from v in stops; none past either end.
func sideStep(stops []core.View, v core.View, step int) (core.View, bool) {
	i := slices.Index(stops, v)
	if i < 0 || i+step < 0 || i+step >= len(stops) {
		return core.View{}, false
	}
	return stops[i+step], true
}

// listKeys handles the sidebar arrow keys on the mail list's side: ← moves
// the focus to the sidebar, and a → from there brings it back. Call it after
// building the list.
func (p *mailPage) listKeys(c *ui.Context, list *ui.ListState) {
	if list.Shortcut(c, 0, ui.KeyLeft) {
		p.side.focusSide = true
	}
	if p.side.focusList && list.Focus(c) {
		p.side.focusList = false
	}
}
