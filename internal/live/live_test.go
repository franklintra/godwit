package live

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestBindingsFollowBump(t *testing.T) {
	n, on, draft := 0, false, "a"
	var field *ui.Signal[string]
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.Text(F(func() string { return map[bool]string{true: "on", false: "off"}[on] }))
			Show(func() bool { return on }, func() { ui.Text("shown") })
			ui.Button("inc").OnClick(func() { n++; on = true; Bump() })
			field = Sig(&draft)
		})
	}, 200, 200)
	tt.Frame()
	if _, ok := tt.Find("off"); !ok {
		t.Fatal("binding did not show the state")
	}
	if err := tt.Click("inc"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("on"); !ok || n != 1 {
		t.Fatal("binding did not follow Bump")
	}
	if _, ok := tt.Find("shown"); !ok {
		t.Fatal("Show did not follow Bump")
	}
	// The field follows both ways.
	draft = "b"
	Bump()
	tt.Frame()
	if field.Peek() != "b" {
		t.Errorf("signal = %q after the state changed, want b", field.Peek())
	}
	field.Set("c")
	Sync() // as a handler does, before the watch runs
	if draft != "c" {
		t.Errorf("state = %q after Sync, want c", draft)
	}
	tt.Frame()
	if draft != "c" {
		t.Errorf("state = %q after the signal changed, want c", draft)
	}
}

func TestPageRemakesButNotWhenTyping(t *testing.T) {
	made, draft, on := 0, "", false
	var field *ui.Signal[string]
	tt := ui.NewTester(func() {
		Page(func() {
			made++
			field = Sig(&draft)
			ui.TextInput(field)
			ui.Button("toggle").OnClick(func() { on = !on; Bump() })
		})
	}, 200, 200)
	tt.Frame()
	if made != 1 {
		t.Fatalf("made %d times, want 1", made)
	}
	field.Set("x")
	tt.Frame()
	if made != 1 || draft != "x" {
		t.Errorf("typing remade the page (%d) or lost the text (%q)", made, draft)
	}
	if err := tt.Click("toggle"); err != nil {
		t.Fatal(err)
	}
	if made != 2 || !on {
		t.Errorf("a click made the page %d times, want 2", made)
	}
}

// A posted function that Typed is not Bumped after: its text reaches the
// bindings, and the Page stays.
func TestPostThatTypedKeepsThePage(t *testing.T) {
	made, text := 0, ""
	var queue []func()
	post := Post(func(f func()) { queue = append(queue, f) })
	tt := ui.NewTester(func() {
		Page(func() { made++ })
		ui.Text(F(func() string { return text }))
	}, 200, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	run := func() {
		for _, f := range queue {
			f()
		}
		queue = nil
		tt.Frame()
	}
	post(func() { text = "a"; Typed() })
	run()
	if made != 1 || !tt.HasText("a") {
		t.Fatalf("a typed post made the page %d times, texts %q", made, tt.Texts())
	}
	post(func() { text = "b" })
	run()
	if made != 2 || !tt.HasText("b") {
		t.Fatalf("a post made the page %d times, want 2; texts %q", made, tt.Texts())
	}
}

// A handler that Syncs before the signal's own watch runs still Bumps: the
// bindings of the field follow.
func TestSyncInHandlerStillBumps(t *testing.T) {
	open := true
	var sg *ui.Signal[bool]
	tt := ui.NewTester(func() {
		sg = Sig(&open)
		ui.Text(F(func() string { return map[bool]string{true: "open", false: "closed"}[open] }))
		ui.Button("close").OnClick(func() {
			sg.Set(false)
			Sync() // as a handler reading the field does
		})
	}, 200, 200)
	tt.Frame()
	if err := tt.Click("close"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("closed"); !ok || open {
		t.Fatalf("open %v; the binding did not follow", open)
	}
}
