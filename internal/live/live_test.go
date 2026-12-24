package live

import (
	"fmt"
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
	t.Cleanup(tt.Close)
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
	t.Cleanup(tt.Close)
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

// PageOn reads its key as a Page would be made, never as text is typed
// beside it, and is made anew only as the key changes.
func TestPageOnReadsItsKeyOnlyAsAPageIsMade(t *testing.T) {
	reads, made, draft, key := 0, 0, "", 0
	var field *ui.Signal[string]
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			field = Sig(&draft)
			ui.TextInput(field)
			PageOn(func() int { reads++; return key }, func(int) { made++ })
			ui.Button("same").OnClick(func() { Bump() })
			ui.Button("next").OnClick(func() { key++; Bump() })
		})
	}, 200, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	r := reads
	field.Set("x")
	tt.Frame()
	if draft != "x" {
		t.Fatalf("the text was lost: %q", draft)
	}
	if err := tt.Click("same"); err != nil {
		t.Fatal(err)
	}
	if reads != r+1 || made != 1 {
		t.Errorf("typing, then a Bump, read the key %d times and made it %d times, want 1 (the Bump's) and 1", reads-r, made)
	}
	if err := tt.Click("next"); err != nil {
		t.Fatal(err)
	}
	if made != 2 {
		t.Errorf("a new key made it %d times, want 2", made)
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
	t.Cleanup(tt.Close)
	tt.Frame()
	if err := tt.Click("close"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("closed"); !ok || open {
		t.Fatalf("open %v; the binding did not follow", open)
	}
}

// Functions posted into the window, as the app's are, Bump once in the
// next frame for all that ran before it: a burst of results makes a Page
// anew once.
func TestPostsInTheWindowBumpOncePerFrame(t *testing.T) {
	made, text := 0, ""
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		Page(func() { made++ })
		ui.Text(F(func() string { return text }))
	}, 200, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	post := Post(func(f func()) { c.Post(f) })
	for i := range 5 {
		post(func() { text = fmt.Sprint("r", i) })
	}
	tt.Frame()
	if made != 2 || !tt.HasText("r4") {
		t.Fatalf("five posts made the page %d times, want 2; texts %q", made, tt.Texts())
	}
	// A typed post after one that changed the shape still remakes it.
	post(func() { text = "shape" })
	post(func() { text = "typed"; Typed() })
	tt.Frame()
	if made != 3 || !tt.HasText("typed") {
		t.Fatalf("made %d times, want 3; texts %q", made, tt.Texts())
	}
	// Unchanged: no Bump at all.
	before := Rev()
	post(func() { Unchanged() })
	tt.Frame()
	if made != 3 || Rev() != before {
		t.Fatalf("an unchanged post made the page (%d) or bumped (%d → %d)", made, before, Rev())
	}
}

// No frame comes while the window is hidden, and MyGo frees what a remake
// drops only in one: posts then make nothing, however many run, and the
// frame drawn as the window shows makes the Page once, and what reads a
// Topic with it. (A Tester draws frames while hidden, so all run in one.)
func TestPostsInAHiddenWindowMakeNothingUntilItsFrame(t *testing.T) {
	made, status, n := 0, 0, 0
	topic := NewTopic()
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		Page(func() { made++; ui.Text(fmt.Sprint("n", n)) })
		ui.Dynamic(func() { topic.Get(); status++; ui.Text(fmt.Sprint("s", n)) })
	}, 200, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.SetWindowHidden(true)
	tt.Frame()
	made, status = 0, 0
	post := Post(func(f func()) { c.Post(f) })
	for range 500 {
		post(func() { n++ })
		post(func() { n++; topic.Bump(); Unchanged() })
	}
	c.Post(func() {
		if made != 0 || status != 0 {
			t.Errorf("hidden, 1000 posts made the page %d times and the topic's text %d times, want none", made, status)
		}
	})
	tt.Frame()
	tt.SetWindowHidden(false)
	tt.Frame()
	if made != 1 || status != 1 || !tt.HasText("n1000") || !tt.HasText("s1000") {
		t.Errorf("made the page %d times and the topic's text %d times, want once each; texts %q", made, status, tt.Texts())
	}
}

// Posts while every window is hidden reach whichever shows first; while
// another shows, a post in the hidden one reaches it at once.
func TestPostInAHiddenWindowReachesTheOneThatShows(t *testing.T) {
	text := ""
	var cs [2]*ui.Context
	var tts [2]*ui.Tester
	for i := range tts {
		tts[i] = ui.NewTester(func() {
			cs[i] = ui.Current()
			Page(func() { ui.Text(text) })
		}, 200, 200)
		t.Cleanup(tts[i].Close)
		tts[i].Frame()
	}
	post := Post(func(f func()) { cs[0].Post(f) })
	tts[0].SetWindowHidden(true)
	post(func() { text = "one hidden" })
	tts[0].Frame()
	tts[1].Frame()
	if !tts[1].HasText("one hidden") {
		t.Fatalf("the window that shows is stale: %q", tts[1].Texts())
	}
	tts[1].SetWindowHidden(true)
	before := Rev()
	post(func() { text = "both hidden" })
	cs[0].Post(func() { // before the frame a Tester draws all the same
		if Rev() != before {
			t.Error("a post Bumped while both windows were hidden")
		}
		tts[1].SetWindowHidden(false)
		tts[1].Frame()
		if Rev() != before+1 {
			t.Errorf("rev %d→%d in the frame of the window shown first, want one Bump", before, Rev())
		}
	})
	tts[0].Frame()
	tts[0].SetWindowHidden(false)
	tts[1].Frame()
	if Rev() != before+1 || !tts[0].HasText("both hidden") || !tts[1].HasText("both hidden") {
		t.Errorf("rev %d→%d, want one Bump; texts %q, %q", before, Rev(), tts[0].Texts(), tts[1].Texts())
	}
}

// A window hidden after a post asked for its frame, before that frame came,
// has it held until it shows: the posts that run meanwhile Bump with it.
func TestPostBumpsInAWindowHiddenBeforeItsFrame(t *testing.T) {
	var c *ui.Context
	text := ""
	tt := ui.NewTester(func() {
		c = ui.Current()
		Page(func() { ui.Text(text) })
	}, 200, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.SetWindowHidden(true)
	tt.Frame()
	soons[c] = &soonState{pending: true} // asked for a frame that never came
	before := Rev()
	Post(func(f func()) { c.Post(f) })(func() { text = "late" })
	tt.SetWindowHidden(false)
	tt.Frame()
	if Rev() != before+1 || !tt.HasText("late") {
		t.Fatalf("rev %d→%d, want one Bump; texts %q", before, Rev(), tt.Texts())
	}
}

// A posted function that calls Bump directly does not also schedule a
// bumpSoon on the next frame (no double Bump).
func TestPostThatBumpedDoesNotDoubleBump(t *testing.T) {
	made, text := 0, ""
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		Page(func() { made++ })
		ui.Text(F(func() string { return text }))
	}, 200, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	beforeRev, beforeMade := Rev(), made
	post := Post(func(f func()) { c.Post(f) })
	post(func() {
		text = "bumped"
		Bump()
	})
	tt.Frame()
	if Rev() != beforeRev+1 || made != beforeMade+1 || !tt.HasText("bumped") {
		t.Fatalf("rev %d→%d (want +1), made %d→%d (want +1), texts %q", beforeRev, Rev(), beforeMade, made, tt.Texts())
	}
}

// A window hidden after scheduling a bumpSoon cannot stall a second visible
// window's bumpSoon; when the second window bumps, it clears the first's
// pending flag so unhiding the first does not double-bump.
func TestMultiWindowBumpSoonDoesNotStall(t *testing.T) {
	var c1, c2 *ui.Context
	text := ""
	tt1 := ui.NewTester(func() {
		c1 = ui.Current()
		Page(func() {})
		ui.Text(F(func() string { return text }))
	}, 200, 200)
	t.Cleanup(tt1.Close)
	tt1.Frame()
	tt2 := ui.NewTester(func() {
		c2 = ui.Current()
		Page(func() {})
		ui.Text(F(func() string { return text }))
	}, 200, 200)
	t.Cleanup(tt2.Close)
	tt2.Frame()
	// Window 1 hides while its pending bumpSoon waits for a frame the host holds.
	tt1.SetWindowHidden(true)
	tt1.Frame()
	st1 := &soonState{pending: true}
	soons[c1] = st1
	t.Cleanup(func() { delete(soons, c1) })
	// Window 2 is visible and receives a post.
	beforeRev := Rev()
	post2 := Post(func(f func()) { c2.Post(f) })
	post2(func() { text = "from-w2" })
	tt2.Frame()
	if Rev() != beforeRev+1 || !tt2.HasText("from-w2") {
		t.Fatalf("window 2 stayed stale: rev %d→%d, texts %q", beforeRev, Rev(), tt2.Texts())
	}
	if st1.pending {
		t.Fatal("window 1's pending flag was not cleared by window 2's Bump")
	}
	// Unhiding window 1 and running its frame does not double-bump.
	tt1.SetWindowHidden(false)
	tt1.Frame()
	if Rev() != beforeRev+1 || !tt1.HasText("from-w2") {
		t.Fatalf("unhiding window 1 double-bumped or missed update: rev %d→%d, texts %q", beforeRev, Rev(), tt1.Texts())
	}
}

// A function that Bumps itself makes nothing in a hidden window either: only
// a frame frees what a remake drops. Input in a covered window still shows
// what it changed, as a frame follows it.
func TestBumpInAHiddenWindowWaitsForAFrame(t *testing.T) {
	made, n := 0, 0
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		Page(func() { made++ })
		ui.Button("add").OnClick(func() { defer Bump(); n++ })
		ui.Text(F(func() string { return fmt.Sprint("n", n) }))
	}, 200, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.SetWindowHidden(true)
	tt.Frame()
	before, seen := made, 0
	for range 50 {
		c.Post(func() { n++; Bump(); seen = made })
	}
	tt.Frame()
	if seen != before {
		t.Errorf("50 Bumps in a hidden window made the page %d times before its frame, want 0", seen-before)
	}
	if err := tt.Click("add"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("n51") {
		t.Errorf("after input in a covered window, texts %q, want n51", tt.Texts())
	}
	tt.SetWindowHidden(false)
	tt.Frame()
	if made > before+3 || !tt.HasText("n51") {
		t.Errorf("shown again, made the page %d times, texts %q", made-before, tt.Texts())
	}
}

// A part of the page that went (a banner, a dialog) must not make Bump
// forget the window, whose other bindings last.
func TestBumpInAHiddenWindowWaitsAfterAPartWent(t *testing.T) {
	made, n, part := 0, 0, true
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		Page(func() { made++ })
		Show(func() bool { return part }, func() { Page(func() { ui.Text("part") }) })
		ui.Text(F(func() string { return fmt.Sprint("n", n) }))
	}, 200, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	c.Post(func() { part = false; Bump() })
	tt.Frame()
	if tt.HasText("part") {
		t.Fatal("the part still shows")
	}
	tt.SetWindowHidden(true)
	tt.Frame()
	before, seen := made, 0
	post := Post(c.Post)
	for range 50 {
		c.Post(func() { n++; Bump(); seen = made })
		post(func() { n++ })
	}
	c.Post(func() { seen = made })
	tt.Frame()
	if seen != before {
		t.Errorf("100 Bumps in a hidden window made the page %d times before its frame, want 0", seen-before)
	}
	tt.SetWindowHidden(false)
	tt.Frame()
	if !tt.HasText("n100") {
		t.Errorf("shown again, texts %q, want n100", tt.Texts())
	}
}
