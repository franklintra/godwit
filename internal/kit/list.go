package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// List is ui.List with the selected rows in the sidebar's selected gray and
// the foreground, not mygo's accent (the primary, near-black), and its hover
// tint under a hovered row. The chosen rows keep that gray whether or not the
// list has the keyboard focus (KeepAccent): an unfocused list otherwise paints
// them in the theme's SurfacePressed, which is Godwit's border color. A
// window not drawn as active keeps it too, not mygo's muddy faded accent.
func List[T any, K comparable, V ui.ListValue[T]](items V, key func(T) K, row func(item T, r ui.ListRow)) *ui.ListElement[T, K] {
	t := theme.Of()
	return ui.List(items, key, row).KeepAccent().SelectionColor(tint(t, 1.75)).SelectionTextColor(t.Foreground).
		RowStyle(s.Hover(s.Background(tint(t, 1))))
}

// ReorderList is ui.List as is, for rows the user drags into order
// (Reorder) and chooses none of: the line where dragged rows go is drawn
// in the accent.
func ReorderList[T any, K comparable, V ui.ListValue[T]](items V, key func(T) K, row func(item T, r ui.ListRow)) *ui.ListElement[T, K] {
	return ui.List(items, key, row)
}
