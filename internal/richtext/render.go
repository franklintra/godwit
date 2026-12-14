package richtext

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
	"golang.org/x/image/colornames"
)

// RenderOptions are how Render draws a document. FontSize defaults to the
// body font size, Background (what the document is drawn on, for the
// contrast check) to the theme's. Images returns a loaded image or nil for
// a placeholder. OnLink gets the target of an activated link; the host
// shows it before opening it.
type RenderOptions struct {
	FontSize   float32
	Background style.Color
	Images     func(src string) *ui.Bitmap
	OnLink     func(url string)
}

const mono = theme.Mono

// Render draws d read-only.
func Render(d Doc, o RenderOptions) ui.Element {
	c := ui.Current()
	t := theme.Of()
	if o.FontSize == 0 {
		o.FontSize = t.BodyFontSize
	}
	if o.Background.A == 0 {
		o.Background = t.Background
	}
	r := &renderer{c: c, o: o, t: t}
	return ui.Column().Style(style.Gap(ui.Untrack(c.Theme).Space(2.5))).Children(func() {
		var levels []counter // the open lists, outermost first
		for _, b := range d.Blocks {
			if b.Kind != ListItem {
				levels = levels[:0]
			}
			switch b.Kind {
			case Heading:
				scale := theme.HeadingScale[min(max(b.Level, 1), 6)-1]
				r.text(b.Inlines, o.FontSize*scale, "").Style(style.FontWeight(style.Bold))
			case Quote:
				r.quote(max(b.Level, 1), b.Inlines)
			case ListItem:
				lv := max(b.Level, 1)
				levels = levels[:min(len(levels), lv)]
				for len(levels) < lv {
					levels = append(levels, counter{ordered: b.Ordered})
				}
				if l := &levels[lv-1]; l.ordered != b.Ordered {
					*l = counter{ordered: b.Ordered} // ul and ol switched: a new list
				}
				levels[lv-1].n++
				r.item(b, levels[lv-1].n)
			case Pre:
				ui.Box().Style(style.Background(t.Hover), style.Radius(t.Radius.Lg), style.Padding(c.Theme().Space(3))).Children(func() {
					r.text(b.Inlines, o.FontSize, mono)
				})
			case Rule:
				ui.Divider()
			case Table:
				r.table(b)
			case ImageBlock:
				r.image(b.Image)
			default:
				r.text(b.Inlines, o.FontSize, "")
			}
		}
	})
}

// counter numbers the items of a list level.
type counter struct {
	ordered bool
	n       int
}

type renderer struct {
	c *ui.Context
	o RenderOptions
	t theme.Tokens
}

func (r *renderer) text(ins []Inline, size float32, font string) ui.Element {
	runs := r.runs(ins, size, font == mono)
	e := ui.RichText(func() {
		for i, in := range ins {
			if in.Link == "" || !safeLink(in.Link) {
				ui.Spans(uiSpans(runs[i]))
				continue
			}
			// shortcut: a link is one run in its inline's look, without the
			// quarter-em gaps Autospace puts where CJK meets Latin inside it.
			l := ui.Link(in.Text, "").Style(r.look(in))
			if r.o.OnLink != nil {
				l.OnClick(func() { r.o.OnLink(in.Link) })
			}
		}
	}).Style(style.FontSize(size), style.LineHeight(theme.LineReading), style.TextColor(r.t.Foreground))
	if font != "" {
		e.Style(style.Font(font))
	}
	return e
}

// look is the attributes of in, but its color (color).
func (r *renderer) look(in Inline) style.Attr {
	var attrs []style.Attr
	if in.Italic {
		attrs = append(attrs, style.Italic(true))
	}
	if in.Strike {
		attrs = append(attrs, style.Strikethrough(true))
	}
	if in.Underline || in.Link != "" {
		attrs = append(attrs, style.Underline(true))
	}
	if in.Bold {
		attrs = append(attrs, style.FontWeight(theme.BoldWeight))
	}
	if in.Code {
		attrs = append(attrs, style.Font(mono), style.Background(r.t.Hover))
	}
	return style.Of(attrs...)
}

// color is in's own text color drawn on what it is drawn on (pre is a code
// block's text), unset when it has none or it would not read there.
func (r *renderer) color(in Inline, pre bool) style.Color {
	bg := r.o.Background
	if pre || in.Code {
		bg = r.t.Hover // what code is drawn on
	}
	if col := textColor(in.Color, bg); in.Link == "" && col != nil {
		return *col
	}
	return style.Color{}
}

// run is a span of an inline in its look.
type run struct {
	Span
	look  style.Attr
	Color style.Color // unset for the text's own
}

func uiSpans(runs []run) []ui.Span {
	out := make([]ui.Span, len(runs))
	for i, r := range runs {
		attrs := []style.Attr{r.look}
		if r.LetterSpacing != 0 {
			attrs = append(attrs, style.LetterSpacing(r.LetterSpacing))
		}
		if r.Color.IsSet() {
			attrs = append(attrs, style.TextColor(r.Color))
		}
		out[i] = ui.Span{Text: r.Text, Style: style.Of(attrs...)}
	}
	return out
}

// runs are the styled spans of each inline of a block drawn at size; pre
// is a code block's text.
func (r *renderer) runs(ins []Inline, size float32, pre bool) [][]run {
	out := make([][]run, len(ins))
	next := rune(-1) // the first rune after inline k
	for k := len(ins) - 1; k >= 0; k-- {
		in := ins[k]
		spans := autospace(in.Text, next, size)
		if first, _ := utf8.DecodeRuneInString(in.Text); in.Text != "" {
			next = first
		}
		look, col := r.look(in), r.color(in, pre)
		for _, sp := range spans {
			out[k] = append(out[k], run{Span: sp, look: look, Color: col})
		}
	}
	return out
}

// quote nests level bars around the text.
func (r *renderer) quote(level int, ins []Inline) {
	ui.Box().Style(style.BorderColor(r.t.Border), style.Padding(0, 0, 0, ui.Untrack(r.c.Theme).Space(3)), style.BorderWidth(0, 0, 0, theme.QuoteBar)).Children(func() {
		if level > 1 {
			r.quote(level-1, ins)
		} else {
			r.text(ins, r.o.FontSize, "").Style(style.TextColor(r.t.Muted))
		}
	})
}

func (r *renderer) item(b Block, n int) {
	marker := "•"
	if b.Ordered {
		marker = strconv.Itoa(n) + "."
	}
	indent := r.c.Theme().Space(5) * float32(max(b.Level, 1)-1)
	ui.Row().Style(style.Align(style.Start), style.Padding(0, 0, 0, indent)).Children(func() {
		ui.Text(marker).Style(style.FontSize(r.o.FontSize), style.LineHeight(theme.LineReading), style.TextColor(r.t.Muted), style.Width(r.c.Theme().Space(5)), style.NoShrink(true))
		r.text(b.Inlines, r.o.FontSize, "").Style(style.Grow(1))
	})
}

func (r *renderer) table(b Block) {
	cols := 0
	for _, row := range b.Rows {
		cols = max(cols, len(row))
	}
	if cols == 0 {
		return
	}
	ui.Box().Style(style.Columns(style.Repeat(cols, style.Fr(1))), style.BorderWidth(theme.Hairline), style.BorderColor(r.t.Border), style.Radius(r.t.Radius.Lg), style.Overflow(style.Clip)).Children(func() {
		for i, row := range b.Rows {
			for j := range cols {
				cell := ui.Box().Style(style.Padding(r.c.Theme().Space(2), r.c.Theme().Space(3), r.c.Theme().Space(2), r.c.Theme().Space(3)))
				if j >= len(row) {
					continue
				}
				cell.Children(func() {
					e := r.text(row[j].Inlines, r.o.FontSize, "")
					if i == 0 && b.Header {
						e.Style(style.FontWeight(style.Bold))
					}
				})
			}
		}
	})
}

func (r *renderer) image(im *Image) {
	var bm *ui.Bitmap
	if r.o.Images != nil {
		bm = r.o.Images(im.Src)
	}
	w, h := float32(im.Width), float32(im.Height)
	if bm != nil {
		e := ui.Image(bm).Fit(ui.ScaleDown)
		if w > 0 && h > 0 {
			e.Style(style.Width(w), style.Height(h))
		}
		if im.Alt != "" {
			e.Label(im.Alt)
		}
		return
	}
	if w <= 0 || h <= 0 {
		w, h = theme.ImagePlaceholder, theme.ImagePlaceholder
	}
	e := ui.Box().Style(style.Width(w), style.Height(h)).Style(style.BorderWidth(theme.Hairline), style.BorderColor(r.t.Border), style.Radius(r.t.Radius.Lg), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		ui.Icon(icons.Get("image-off")).Style(style.TextColor(r.t.Muted))
	})
	if im.Alt != "" {
		e.Label(im.Alt)
	}
}

// textColor parses a CSS color (hex, rgb(a), or a name) and returns it
// over bg when it contrasts with bg at least 3:1, else nil.
func textColor(css string, bg style.Color) *style.Color {
	col, ok := parseColor(strings.ToLower(strings.TrimSpace(css)))
	if !ok {
		return nil
	}
	col = col.Over(bg)
	col.A = 255
	if contrast(col, bg) < 3 {
		return nil
	}
	return &col
}

func parseColor(s string) (style.Color, bool) {
	if h, ok := strings.CutPrefix(s, "#"); ok {
		if len(h) == 3 {
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		}
		v, err := strconv.ParseUint(h, 16, 32)
		if len(h) != 6 || err != nil {
			return style.Color{}, false
		}
		return style.RGB(uint8(v>>16), uint8(v>>8), uint8(v)), true
	}
	if body, ok := strings.CutPrefix(s, "rgb"); ok {
		body = strings.TrimPrefix(body, "a")
		body, ok = strings.CutPrefix(body, "(")
		body, ok2 := strings.CutSuffix(body, ")")
		parts := strings.Split(body, ",")
		if !ok || !ok2 || len(parts) < 3 || len(parts) > 4 {
			return style.Color{}, false
		}
		var v [4]float64
		v[3] = 1
		for i, p := range parts {
			f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err != nil {
				return style.Color{}, false
			}
			v[i] = f
		}
		b := func(f float64) uint8 { return uint8(min(max(f, 0), 255)) }
		return style.RGBA(b(v[0]), b(v[1]), b(v[2]), float32(min(max(v[3], 0), 1))), true
	}
	if c, ok := colornames.Map[s]; ok {
		return style.RGBA(c.R, c.G, c.B, float32(c.A)/255), true
	}
	return style.Color{}, false
}

// contrast is the WCAG contrast ratio of two opaque colors.
func contrast(a, b style.Color) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func luminance(c style.Color) float64 {
	ch := func(v uint8) float64 {
		f := float64(v) / 255
		if f <= 0.04045 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
}
