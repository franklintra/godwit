package kit

import (
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// toastScene is a window with a content panel, a bar along its foot with
// an input centered in it (toasts keep to the corner all the same), and
// toasts.
type toastScene struct {
	toasts []ui.Toast
	added  int
}

func (s *toastScene) view() {
	c := ui.Current()
	for ; s.added < len(s.toasts); s.added++ {
		c.AddToast(s.toasts[s.added])
	}
	panel := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill))
	panel.Children(func() {
		ui.Box().Style(style.Grow(1))
		ui.Column().Style(style.Width(style.Fill), style.Height(60), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Box().Style(style.Width(300), style.Height(36))
		})
	})
	ToastAnchor(panel)
	ToastHost("Close")
}

// toastEdges is where the toast ends: its right and bottom edges, as its
// close button is 8 in from them.
func toastEdges(t *testing.T, tt *ui.Tester) (right, bottom float32) {
	t.Helper()
	btn, ok := tt.Find("Close")
	if !ok {
		t.Fatalf("no close button in %q", tt.Texts())
	}
	return btn.X + btn.W + 8, btn.Y + btn.H + 8
}

// settle plays the frames a toast needs to come in and find its place: the
// host places it by where the page was the frame before.
func settle(tt *ui.Tester) {
	tt.Frame()
	tt.Frame()
	tt.Advance(2 * theme.MotionBase)
}

func closeable(title string) ui.Toast { return ui.Toast{ID: title, Title: title, Timeout: -1} }

// opened counts the toasts showing their content, by their close buttons: a
// folded one still names itself (its title) for assistive technology.
func opened(tt *ui.Tester) int {
	n := 0
	for _, s := range tt.Texts() {
		if s == "Close" {
			n++
		}
	}
	return n
}

func TestToastPlacement(t *testing.T) {
	cases := []struct {
		name                string
		w, h                float32
		wantRight, wantBott float32
	}{
		{"panel corner", 800, 600, 800 - 16, 600 - 16},
		{"wide window", 1600, 700, 1600 - 16, 700 - 16},
	}
	for _, tc := range cases {
		s := &toastScene{toasts: []ui.Toast{closeable("Saved")}}
		tt := ui.NewTester(themed(s.view), tc.w, tc.h)
		settle(tt)
		right, bottom := toastEdges(t, tt)
		if !within(right, tc.wantRight) || !within(bottom, tc.wantBott) {
			t.Errorf("%s: toast ends at (%v, %v), want (%v, %v)", tc.name, right, bottom, tc.wantRight, tc.wantBott)
		}
	}
}

func TestToastWidth(t *testing.T) {
	s := &toastScene{toasts: []ui.Toast{closeable("Saved")}}
	tt := ui.NewTester(themed(s.view), 800, 600)
	settle(tt)
	toast, _ := tt.Find("Saved") // the toast, which its title names
	right, _ := toastEdges(t, tt)
	if w := right - toast.X; w < theme.ToastWidth-1.5 || w > theme.ToastWidth+1.5 {
		t.Errorf("toast is %v wide, want %d", w, theme.ToastWidth)
	}
}

// TestToastStack: three toasts sit behind one another showing the newest
// alone; the pointer over them spreads them out, the oldest on top, and
// leaving folds them again.
func TestToastStack(t *testing.T) {
	s := &toastScene{toasts: []ui.Toast{closeable("old"), closeable("mid"), closeable("new")}}
	tt := ui.NewTester(themed(s.view), 800, 600)
	settle(tt)
	if opened(tt) != 1 || !tt.HasExactText("new") {
		t.Fatalf("collapsed stack shows %q, want the newest alone", tt.Texts())
	}
	front, _ := tt.Find("new")
	tt.MoveTo(ui.Point{X: front.X + front.W/2, Y: front.Y + front.H/2})
	tt.Advance(2 * theme.MotionBase)
	old, ok1 := tt.Find("old")
	mid, ok2 := tt.Find("mid")
	newest, ok3 := tt.Find("new")
	if !ok1 || !ok2 || !ok3 || opened(tt) != 3 || !(old.Y < mid.Y && mid.Y < newest.Y) {
		t.Fatalf("hovered stack shows %q at %v %v %v, want all three, the oldest on top", tt.Texts(), old, mid, newest)
	}
	tt.MoveTo(ui.Point{X: old.X, Y: (old.Y+mid.Y)/2 + old.H/2}) // in the gap between two toasts
	tt.Advance(2 * theme.MotionBase)
	if opened(tt) != 3 {
		t.Fatalf("stack folded with the pointer in its gap: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: 5, Y: 5})
	tt.Advance(2 * theme.MotionBase)
	if opened(tt) != 1 {
		t.Errorf("stack still open after the pointer left: %q", tt.Texts())
	}
}

// TestToastStackKeyboard: the focus coming into the stack spreads it, Escape
// folds it (closing no toast) and Enter spreads it again.
func TestToastStackKeyboard(t *testing.T) {
	s := &toastScene{toasts: []ui.Toast{closeable("old"), closeable("new")}}
	tt := ui.NewTester(themed(s.view), 800, 600)
	settle(tt)
	tt.Key(0, ui.KeyTab)
	tt.Advance(2 * theme.MotionBase)
	if opened(tt) != 2 {
		t.Fatalf("Tab into the stack left it folded: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(2 * theme.MotionBase)
	if opened(tt) != 1 || !tt.HasText("new") {
		t.Errorf("Escape left %q, want the stack folded and the newest toast open", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Advance(2 * theme.MotionBase)
	if opened(tt) != 2 {
		t.Errorf("Enter left the stack folded: %q", tt.Texts())
	}
}

// TestToastKeepsPageLive: a toast is not modal, so web views under it stay
// live rather than stills (WebView).
func TestToastKeepsPageLive(t *testing.T) {
	s := &toastScene{toasts: []ui.Toast{closeable("Saved")}}
	var ctx *ui.Context
	tt := ui.NewTester(themed(func() { ctx = ui.Current(); s.view() }), 800, 600)
	settle(tt)
	if !tt.HasText("Saved") {
		t.Fatalf("no toast: %q", tt.Texts())
	}
	if frostedOf(ctx).Peek() != 0 {
		t.Error("a toast froze the page's web views")
	}
}

// TestToastActionDeadline: the action goes at its deadline with no input,
// while the toast, held by the pointer, stays past its own time.
func TestToastActionDeadline(t *testing.T) {
	acted := 0
	s := &toastScene{toasts: []ui.Toast{{ID: "gone", Title: "Archived", Action: "Undo", OnAction: func() { acted++ }}}}
	tt := ui.NewTester(themed(func() {
		c := ui.Current()
		ToastClock(c.Now)
		ToastDeadline("gone", c.Now().Add(2*time.Second))
		s.view()
	}), 800, 600)
	t.Cleanup(func() { ToastClock(time.Now) })
	settle(tt)
	title, _ := tt.Find("Archived")
	tt.MoveTo(title.Center())
	tt.Advance(time.Second)
	if !tt.HasText("Undo") {
		t.Fatalf("no action before its deadline: %q", tt.Texts())
	}
	tt.Advance(5 * time.Second)
	if tt.HasText("Undo") || !tt.HasText("Archived") {
		t.Errorf("after the deadline, hovered: %q, want the toast without its action", tt.Texts())
	}
	if acted != 0 {
		t.Errorf("action ran %d times unasked", acted)
	}
}

func TestToastActionRunsOnce(t *testing.T) {
	acted := 0
	s := &toastScene{toasts: []ui.Toast{{ID: "once", Title: "Archived", Action: "Undo", OnAction: func() { acted++ }}}}
	tt := ui.NewTester(themed(s.view), 800, 600)
	settle(tt)
	if err := tt.Click("Undo"); err != nil {
		t.Fatal(err)
	}
	_ = tt.Click("Undo")
	if acted != 1 {
		t.Errorf("action ran %d times, want 1", acted)
	}
}

func TestToastCloseButton(t *testing.T) {
	s := &toastScene{toasts: []ui.Toast{{ID: "timed", Title: "Timed"}}}
	tt := ui.NewTester(themed(s.view), 800, 600)
	tt.Frame()
	if tt.HasText("Close") {
		t.Errorf("a toast that goes by itself has a close button: %q", tt.Texts())
	}
	s2 := &toastScene{toasts: []ui.Toast{closeable("Stays")}}
	tt2 := ui.NewTester(themed(s2.view), 800, 600)
	settle(tt2)
	if !tt2.HasText("Close") {
		t.Errorf("a toast that stays has no close button: %q", tt2.Texts())
	}
}

func TestToastIcon(t *testing.T) {
	tk := theme.Light()
	for typ, want := range map[string]string{"": "", ToastSuccess: "circle-check", ToastWarning: "triangle-alert", ToastError: "circle-x"} {
		if got, _ := toastIcon(tk, typ); got != want {
			t.Errorf("toastIcon(%q) = %q, want %q", typ, got, want)
		}
	}
}

// TestToastFrontStays: the newest toast does not move as the stack spreads,
// and the older ones open above it, as wide as it, a gap apart.
func TestToastFrontStays(t *testing.T) {
	s := &toastScene{toasts: []ui.Toast{
		closeable("old"), closeable("mid"), {ID: "new", Title: "new", Action: "Undo", Timeout: -1},
	}}
	tt := ui.NewTester(themed(s.view), 800, 600)
	settle(tt)
	undo, _ := tt.Find("Undo")
	title, _ := tt.Find("new")
	tt.MoveTo(ui.Point{X: title.X + 1, Y: title.Y + title.H/2})
	for range 4 {
		tt.Advance(2 * theme.MotionBase)
	}
	if got, _ := tt.Find("Undo"); got != undo {
		t.Errorf("the action moved from %v to %v as the stack opened", undo, got)
	}
	if got, _ := tt.Find("new"); got != title {
		t.Errorf("the title moved from %v to %v as the stack opened", title, got)
	}
	old, _ := tt.Find("old")
	mid, _ := tt.Find("mid")
	if old.X != title.X || mid.X != title.X || !(old.Y < mid.Y && mid.Y < title.Y) {
		t.Fatalf("opened stack: old %v, mid %v, new %v", old, mid, title)
	}
	if step := title.Y - mid.Y; !within(mid.Y-old.Y, step) {
		t.Errorf("toasts %v and %v apart, want the same", mid.Y-old.Y, step)
	}
	tt.MoveTo(ui.Point{X: 5, Y: 5})
	for range 4 {
		tt.Advance(2 * theme.MotionBase)
	}
	if got, _ := tt.Find("Undo"); got != undo {
		t.Errorf("the action moved to %v as the stack folded, want %v", got, undo)
	}
}

// TestToastActionFromFolded: the click that opens the stack, since the
// pointer arrives with it, still reaches the front toast's action, once.
func TestToastActionFromFolded(t *testing.T) {
	acted := 0
	s := &toastScene{toasts: []ui.Toast{closeable("old"), {ID: "new", Title: "new", Action: "Undo", Timeout: -1, OnAction: func() { acted++ }}}}
	tt := ui.NewTester(themed(s.view), 800, 600)
	settle(tt)
	if err := tt.Click("Undo"); err != nil {
		t.Fatal(err)
	}
	if acted != 1 {
		t.Errorf("action ran %d times, want 1", acted)
	}
}

func within(got, want float32) bool { return got > want-1.5 && got < want+1.5 }
