package kit

import "github.com/egoist/mygo/ui"

// ScrollKeeper keeps where a scroll container shows its content as the page
// holding it is made anew (live.Page remakes every element in it, scroll
// containers too, which start at their top). The zero value keeps nothing
// yet.
type ScrollKeeper struct {
	key   any
	state *ui.ScrollState
}

// Track makes el, a scroll container (ScrollView), show its content where
// the container made before it for the same key did: a container made anew
// with its page starts where the one it replaces was scrolled to. Another
// key (any comparable value) starts at the top, as a different page does. UI
// thread only.
func (k *ScrollKeeper) Track(el ui.Element, key any) ui.Element {
	if k.state == nil || k.key != key {
		k.state, k.key = ui.NewScrollState(), key
	}
	return el.TrackScroll(k.state)
}

// Reset forgets where the container was scrolled to: the next one starts at
// its top, as a page opened again does.
func (k *ScrollKeeper) Reset() { k.state, k.key = nil, nil }
