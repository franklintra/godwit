package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// Elevate gives e the shadow sh, each layer in the ink: dark in either
// appearance, as shadcn's black shadows are.
func Elevate(e ui.Element, sh theme.Elevation) ui.Element { return e.Style(Shadow(sh)) }

// Shadow is the attribute of the shadow sh, as Elevate gives it, then more:
// an element has one list of shadows, which a later Shadow replaces.
func Shadow(sh theme.Elevation, more ...s.BoxShadow) s.Attr {
	ink := theme.Of().ShadowInk()
	out := make([]s.BoxShadow, 0, len(sh)+len(more))
	for _, l := range sh {
		out = append(out, s.BoxShadow{Y: l.Y, Blur: l.Blur, Spread: l.Spread, Color: ink.Alpha(l.Alpha)})
	}
	return s.Shadow(append(out, more...))
}
