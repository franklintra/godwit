package kit

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/live"
)

// Tokens come in from the buttons, text is typed after them, and Backspace
// in the empty input takes out the last token; the value keeps the ids.
func TestTemplateField(t *testing.T) {
	value := "{date} "
	opts := TemplateOpts{Label: "Naming", Insert: "Insert", Remove: func(l string) string { return "Remove " + l },
		Tokens: []TemplateToken{{ID: "date", Label: "Date"}, {ID: "subject", Label: "Subject"}, {ID: "from", Label: "Sender"}}}
	tt := ui.NewTester(themed(func() {
		o := opts
		o.Preview = func() string { return "~/Mail/2026-11-03" }
		TemplateField(live.Sig(&value), o)
	}), 480, 200)
	if !tt.HasText("Date") || tt.HasText("{date}") {
		t.Fatalf("the date token is not a chip: %q", tt.Texts())
	}
	if err := tt.Click("Subject"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if value != "{date} {subject}" {
		t.Fatalf("after inserting: %q", value)
	}
	if err := tt.Click("Naming"); err != nil {
		t.Fatal(err)
	}
	tt.Type("/x")
	tt.Frame()
	if value != "{date} {subject}/x" {
		t.Fatalf("after typing: %q", value)
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Key(0, ui.KeyBackspace)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if value != "{date} " {
		t.Fatalf("after Backspace: %q", value)
	}
	if err := tt.Click("Remove Date"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if value != " " {
		t.Fatalf("after removing: %q", value)
	}
}

func TestParseTemplate(t *testing.T) {
	toks := []TemplateToken{{ID: "date"}, {ID: "subject"}}
	got := parseTemplate("{date} {nope}/{subject}", toks)
	want := []templateSeg{{id: "date"}, {text: " {nope}/"}, {id: "subject"}}
	if len(got) != len(want) {
		t.Fatalf("parse = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("parse = %+v, want %+v", got, want)
		}
	}
	if s := formatTemplate(got); s != "{date} {nope}/{subject}" {
		t.Fatalf("format = %q", s)
	}
}

// The field is as high as an Input while its tokens fit one line, and the
// tokens sit in its middle, level with the text input.
func TestTemplateFieldHeight(t *testing.T) {
	value := "{date} {subject}"
	var gap float32 // the field's column gap
	tt := ui.NewTester(themed(func() {
		c := ui.Current()
		gap = c.Theme().Space(1.5)
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(10), style.Gap(10)).Children(func() {
			Input(live.Sig(new(string)), InputOpts{Flat: true}).Label("plain")
			TemplateField(live.Sig(&value), TemplateOpts{Label: "Naming", Insert: "Insert", Remove: func(l string) string { return "Remove " + l },
				Tokens: []TemplateToken{{ID: "date", Label: "Date"}, {ID: "subject", Label: "Subject"}, {ID: "from", Label: "Sender"}}})
		})
	}), 480, 240)
	plain, _ := tt.Find("plain")
	insert, _ := tt.Find("Sender") // a button in the row under the field
	top := plain.Y + plain.H + 10
	field := ui.Rect{Y: top, H: insert.Y - gap - top}
	chip, _ := tt.Find("Remove Date")
	input, _ := tt.Find("Naming")
	if field.H != plain.H {
		t.Errorf("field is %v high, an Input %v", field.H, plain.H)
	}
	mid := field.Y + field.H/2
	for name, r := range map[string]ui.Rect{"token": chip, "input": input} {
		if d := r.Y + r.H/2 - mid; d > 0.5 || d < -0.5 {
			t.Errorf("%s's middle is %v off the field's", name, d)
		}
	}
}
