package kit

import (
	"image/color"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

func near(got color.RGBA, want s.Color) bool {
	w := want.SRGB()
	return max(diff(got.R, w.R), diff(got.G, w.G), diff(got.B, w.B)) <= 3
}

// TestKitLabelChipLooks: by hand a filled tint, by the model only an edge, in
// both appearances; both 20 high and the same size.
func TestKitLabelChipLooks(t *testing.T) {
	for _, dark := range []bool{false, true} {
		tt := ui.NewTester(themed(func() {
			t := theme.Of()
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(20), s.Align(s.Start), s.Background(t.Background)).Children(func() {
				ui.Box().Label("manual").Children(func() { LabelChip(LabelChipOpts{Text: "验证码", Icon: "shield-keyhole", Color: t.Label("red")}) })
				ui.Box().Label("auto").Children(func() {
					LabelChip(LabelChipOpts{Text: "验证码", Icon: "shield-keyhole", Color: t.Label("red"), Auto: true})
				})
			})
		}), 300, 200)
		tt.SetDark(dark)
		tt.Frame()
		tok := theme.Light()
		if dark {
			tok = theme.Dark()
		}
		red := tok.Label("red")
		m, ok1 := tt.Find("manual")
		a, ok2 := tt.Find("auto")
		if !ok1 || !ok2 {
			t.Fatalf("chips not found in %q", tt.Texts())
		}
		if m.H != 20 || a.H != 20 || m.W != a.W {
			t.Errorf("dark=%v: manual %vx%v, auto %vx%v, want both 20 high and as wide", dark, m.W, m.H, a.W, a.H)
		}
		img := tt.Image()
		mid := func(r ui.Rect) int { return int(r.Y + r.H/2) }
		if got := img.RGBAAt(int(m.X)+3, mid(m)); !near(got, red.Fill) {
			t.Errorf("dark=%v: manual inside %v, want the fill %v", dark, got, red.Fill.SRGB())
		}
		if got := img.RGBAAt(int(a.X)+3, mid(a)); !near(got, tok.Background) {
			t.Errorf("dark=%v: auto inside %v, want the background", dark, got)
		}
		if got := img.RGBAAt(int(a.X+a.W/2), int(a.Y)); !near(got, red.Edge) {
			t.Errorf("dark=%v: auto edge %v, want %v", dark, got, red.Edge.SRGB())
		}
		if got := img.RGBAAt(int(m.X+m.W/2), int(m.Y)); !near(got, red.Fill) {
			t.Errorf("dark=%v: manual edge %v, want the fill", dark, got)
		}
	}
}

func TestKitLabelChipRemove(t *testing.T) {
	removed := 0
	tt := ui.NewTester(themed(func() {
		LabelChip(LabelChipOpts{Text: "验证码", Icon: "shield-keyhole", Color: theme.Of().Label("red"), Auto: true, Tip: "由模型标记",
			Menu: func(m *ui.Menu) { m.Item("菜单项") }, OnRemove: func() { removed++ }, RemoveLabel: "去掉标签「验证码」"})
	}), 300, 200)
	r, _ := tt.Find("验证码")
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Advance(900 * time.Millisecond)
	if !tt.HasText("由模型标记") {
		t.Errorf("no tip on hover: %q", tt.Texts())
	}
	if err := tt.Click("去掉标签「验证码」"); err != nil {
		t.Fatal(err)
	}
	if removed != 1 || tt.Menu() != nil {
		t.Errorf("removed %d, menu %q, want 1 and none", removed, tt.Menu())
	}
}

func TestKitLabelChipMenu(t *testing.T) {
	tt := ui.NewTester(themed(func() {
		LabelChip(LabelChipOpts{Text: "账单", Icon: "bill", Color: theme.Of().Label("amber"), Menu: func(m *ui.Menu) { m.Item("菜单项") }})
	}), 300, 200)
	if err := tt.Click("账单"); err != nil {
		t.Fatal(err)
	}
	if got := tt.Menu(); len(got) != 1 || got[0] != "菜单项" {
		t.Errorf("menu %q", got)
	}
	plain := ui.NewTester(themed(func() {
		LabelChip(LabelChipOpts{Text: "账单", Icon: "bill", Color: theme.Of().Label("amber")})
	}), 300, 200)
	plain.Key(0, ui.KeyTab)
	plain.Frame()
	if plain.Focused("账单") {
		t.Error("a chip with no Menu takes focus")
	}
}

func TestKitLabelChipDisplay(t *testing.T) {
	tt := ui.NewTester(themed(func() {
		ui.Column().Style(s.Align(s.Start)).Children(func() {
			ui.Box().Label("both").Children(func() {
				LabelChip(LabelChipOpts{Text: "账单", Icon: "bill", Display: "both", Color: theme.Of().Label("amber")})
			})
			ui.Box().Label("icon").Children(func() {
				LabelChip(LabelChipOpts{Text: "账单", Icon: "bill", Display: "icon", Color: theme.Of().Label("amber"), Tip: "由模型标记"})
			})
			ui.Box().Label("text").Children(func() {
				LabelChip(LabelChipOpts{Text: "账单", Icon: "bill", Display: "text", Color: theme.Of().Label("amber")})
			})
		})
	}), 300, 200)
	tt.Frame()
	both, _ := tt.Find("both")
	icon, _ := tt.Find("icon")
	text, _ := tt.Find("text")
	if icon.W >= both.W {
		t.Errorf("icon width %v >= both width %v", icon.W, both.W)
	}
	if text.W >= both.W {
		t.Errorf("text width %v >= both width %v", text.W, both.W)
	}
	// Hovering over icon-only chip shows the name plus tip
	tt.MoveTo(ui.Point{X: icon.X + icon.W/2, Y: icon.Y + icon.H/2})
	tt.Advance(900 * time.Millisecond)
	if !tt.HasText("账单 · 由模型标记") {
		t.Errorf("expected combined tooltip on icon-only chip, got %q", tt.Texts())
	}
}

// TestKitLabelChipIconOnly: an icon-only chip is named for screen readers and
// tips its name on hover; one with no icon falls back to its name.
func TestKitLabelChipIconOnly(t *testing.T) {
	tt := ui.NewTester(themed(func() {
		ui.Column().Style(s.Align(s.Start), s.Gap(20)).Children(func() {
			LabelChip(LabelChipOpts{Text: "账单", Icon: "bill", Display: "icon", Color: theme.Of().Label("amber")})
			LabelChip(LabelChipOpts{Text: "旅行", Display: "icon", Color: theme.Of().Label("amber")})
		})
	}), 300, 200)
	tt.Frame()
	if !tt.HasText("旅行") {
		t.Errorf("a chip with no icon hides its name: %q", tt.Texts())
	}
	r, ok := tt.Find("账单")
	if !ok {
		t.Fatalf("an icon-only chip has no accessible name: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Advance(900 * time.Millisecond)
	// the chip's label and the tip
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), "账单"); n != 2 {
		t.Errorf("no name tip on hover: %q", tt.Texts())
	}
}
