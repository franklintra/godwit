package kit

import (
	"regexp"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// TemplateToken is a token a TemplateField offers: stored as {ID}, shown as Label.
type TemplateToken struct{ ID, Label string }

// TemplateOpts name a TemplateField and what it offers.
type TemplateOpts struct {
	Label        string          // the field's name, for its input
	Tokens       []TemplateToken // the tokens, in the order their buttons show
	Insert       string          // the heading before the token buttons
	Remove       func(label string) string
	Placeholder  string
	Error        func() string // in place of Preview; the box turns red; followed
	Preview      func() string // what the value gives, as an example; followed
	PreviewLabel string        // before Preview, as 示例
}

// TemplateField edits value, a template of literal text and {id} tokens
// (a 命名模板): tokens show as chips that a button takes out, then an
// input for the text after them; the buttons below add a token at the end,
// and Backspace in the empty input takes out the last one. Text between
// tokens stays as typed. An {id} not in Tokens is text.
func TemplateField(value *ui.Signal[string], o TemplateOpts) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	errText, preview := o.Error, o.Preview
	if errText == nil {
		errText = func() string { return "" }
	}
	if preview == nil {
		preview = func() string { return "" }
	}
	// split is v's tokens, and the text after the last one, which the input edits.
	split := func(v string) (segs []templateSeg, tail string) {
		segs = parseTemplate(v, o.Tokens)
		if n := len(segs); n > 0 && segs[n-1].id == "" {
			tail, segs = segs[n-1].text, segs[:n-1]
		}
		return segs, tail
	}
	_, t0 := split(value.Peek())
	tail := ui.NewSignal(t0)
	ui.Watch(func() string { _, tl := split(value.Get()); return tl }, func(tl, _ string) { tail.Set(tl) })
	label := func(id string) string {
		i := slices.IndexFunc(o.Tokens, func(k TemplateToken) bool { return k.ID == id })
		return o.Tokens[i].Label
	}
	invalid := func() bool { return errText() != "" }
	return ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(1.5))).Children(func() {
		// A line of tokens is 24 high, so one line (with the border) makes the box an Input's 32.
		box := ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Align(style.Center), style.Gap(th.Space(1)), style.MinHeight(th.Space(8)), style.Padding(th.Space(1)-theme.Stroke, th.Space(2)))
		inputFrame(box, InputOpts{Flat: true}).Style(style.When(invalid, style.BorderColor(t.Danger)))
		box.Children(func() {
			ui.DynamicOn(func() string { h, _ := split(value.Get()); return formatTemplate(h) }, func(head string) {
				segs := parseTemplate(head, o.Tokens)
				for i, sg := range segs {
					if sg.id == "" {
						Text(sg.text, t.Text.Xs).Style(style.Font(theme.Mono))
						continue
					}
					l := label(sg.id)
					ui.Row().Style(style.Height(th.Space(6)), style.Align(style.Center), style.Gap(th.Space(0.5)), style.Padding(0, th.Space(1), 0, th.Space(2)), style.Radius(t.Radius.Sm), style.Background(tint(t, 1))).Children(func() {
						Text(l, t.Text.Xs).Style(style.TextColor(t.Foreground))
						IconButton("x", o.Remove(l), ButtonOpts{Variant: Ghost, Size: SizeMini}).
							OnClick(func() { value.Set(formatTemplate(slices.Delete(slices.Clone(segs), i, i+1)) + tail.Peek()) })
					})
				}
			})
			ph := func() string {
				if h, _ := split(value.Get()); len(h) == 0 {
					return o.Placeholder
				}
				return ""
			}
			in := ui.TextInputBase(tail).Placeholder(ph).
				OnTextKey(func(k ui.TextKey) bool {
					segs, _ := split(value.Peek())
					if k.Key != ui.KeyBackspace || k.Mods != 0 || k.Text() != "" || len(segs) == 0 {
						return false
					}
					value.Set(formatTemplate(segs[:len(segs)-1]))
					return true
				})
			in.OnChange(func() {
				segs, _ := split(value.Peek())
				value.Set(formatTemplate(segs) + tail.Peek())
			})
			in.Label(o.Label).FocusRing(false).Style(style.Grow(1), style.MinWidth(th.Space(16)), style.Height(th.Space(6)), style.Font(theme.Mono), style.FontSize(t.Text.Xs))
		})
		ui.Row().Style(style.Wrap(true), style.Align(style.Center), style.Gap(th.Space(1))).Children(func() {
			Text(o.Insert, t.Text.Xs).Style(style.TextColor(t.Muted))
			for _, k := range o.Tokens {
				Button(k.Label, ButtonOpts{Variant: Outline, Size: SizeSm, Icon: "plus"}).
					OnClick(func() { value.Set(value.Peek() + "{" + k.ID + "}") })
			}
		})
		ui.Show(invalid, func() {
			Text(errText, t.Text.Xs).Style(style.TextColor(t.Danger))
		}, func() {
			ui.Show(func() bool { return preview() != "" }, func() {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(1.5))).Children(func() {
					if o.PreviewLabel != "" {
						Text(o.PreviewLabel, t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
					}
					ui.Text(preview).Style(style.FontSize(t.Text.Xs), style.TextColor(t.Muted), style.Font(theme.Mono), style.SingleLine(true), style.Shrink(1))
				})
			})
		})
	})
}

// templateSeg is a token (id) or literal text.
type templateSeg struct{ id, text string }

var templateToken = regexp.MustCompile(`\{([a-z]+)\}`)

func parseTemplate(v string, tokens []TemplateToken) []templateSeg {
	var out []templateSeg
	text := func(s string) {
		if s == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].id == "" {
			out[n-1].text += s
			return
		}
		out = append(out, templateSeg{text: s})
	}
	last := 0
	for _, m := range templateToken.FindAllStringSubmatchIndex(v, -1) {
		id := v[m[2]:m[3]]
		if !slices.ContainsFunc(tokens, func(k TemplateToken) bool { return k.ID == id }) {
			continue
		}
		text(v[last:m[0]])
		out = append(out, templateSeg{id: id})
		last = m[1]
	}
	text(v[last:])
	return out
}

func formatTemplate(segs []templateSeg) string {
	var b strings.Builder
	for _, s := range segs {
		if s.id != "" {
			b.WriteString("{" + s.id + "}")
		} else {
			b.WriteString(s.text)
		}
	}
	return b.String()
}
