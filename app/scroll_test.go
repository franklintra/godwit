package app

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// A page made anew (a Bump remakes every element in a live.Page, a scroll
// container with them) shows its content where the user had scrolled it. The
// App makes them anew all the time: a sync starting or ending, mail arriving,
// a switch turned. Each test scrolls a page, makes it anew in the ways the App
// does, and checks that an element of it stays where the scroll put it.

// change is something that makes a page anew.
type change struct {
	name string
	do   func()
}

// wantScrollKept scrolls the container under at by dy, which must move
// anchor (a text on the page), then runs each change and fails if anchor is
// no longer where the scroll put it.
func (h *harness) wantScrollKept(at ui.Point, dy float32, anchor string, changes ...change) {
	h.t.Helper()
	y := func() float32 {
		h.t.Helper()
		r, ok := h.tt.Find(anchor)
		if !ok {
			h.t.Fatalf("no %q", anchor)
		}
		return r.Y
	}
	h.drain()
	h.tt.Frame()
	top := y()
	h.tt.Scroll(at, 0, dy)
	h.tt.Frame()
	want := y()
	if math.Abs(float64(top-want)) < 1 {
		h.t.Fatalf("the wheel left %q at %v: nothing to keep", anchor, top)
	}
	for _, c := range changes {
		c.do()
		h.drain()
		h.tt.Frame()
		if got := y(); math.Abs(float64(got-want)) > 0.5 {
			h.t.Errorf("after %s: %q at %v, want %v where it was scrolled to (from %v)", c.name, anchor, got, want, top)
		}
	}
}

// event is a change that delivers ev to the App, as the backend's events come.
func (h *harness) event(name string, ev events.Event) change {
	return change{name, func() { h.post(func() { h.app.onEvent(ev) }) }}
}

// General, the longest settings page, keeps its scroll through what the
// running App does to it, each of these alone: a sync starting or ending (3
// Gmail accounts do it all the time), the window losing the front, a switch
// turned, a change of the appearance.
func TestSettingsKeepsScroll(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(h *harness, acc core.Account) change
	}{
		{"a Bump", func(*harness, core.Account) change { return change{"a Bump", live.Bump} }},
		{"a sync starting", func(h *harness, acc core.Account) change {
			return h.event("a sync starting", events.Event{Type: events.SyncStarted, AccountID: acc.ID})
		}},
		{"a sync ending", func(h *harness, acc core.Account) change {
			return h.event("a sync ending", events.Event{Type: events.SyncFinished, AccountID: acc.ID})
		}},
		{"the window going behind", func(h *harness, _ core.Account) change {
			return change{"the window going behind", func() { h.post(func() { h.app.SetForeground(false) }) }}
		}},
		{"the window back in front", func(h *harness, _ core.Account) change {
			return change{"the window back in front", func() { h.post(func() { h.app.SetForeground(true) }) }}
		}},
		{"a switch turned", func(h *harness, _ core.Account) change {
			return change{"a switch turned", func() { h.click("在应用图标显示未读数") }}
		}},
		{"the theme", func(h *harness, _ core.Account) change {
			return change{"the theme", func() {
				st := h.app.settings
				st.Theme = "dark" // the whole window is made anew
				h.app.changeSettings(st)
				live.Bump()
			}}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, acc := withAccount(t)
			h.openSettings("general")
			h.see("后台收信")
			h.wantScrollKept(ui.Point{X: 900, Y: 400}, 300, "后台收信", c.make(h, acc))
		})
	}
}

// The scroll is of the page shown: another section, or Settings opened
// again, starts at its top.
func TestSettingsSectionStartsAtTop(t *testing.T) {
	h, _ := withAccount(t)
	// where a section's heading is as it opens
	headingAt := func(sec string) float32 {
		h.t.Helper()
		h.openSettings(sec)
		_, name := h.app.page().Title()
		for _, a := range h.tt.AccessAll() {
			if a.Bounds.X > 320 && a.Name == name { // not the sidebar's item
				return a.Bounds.Y
			}
		}
		h.t.Fatalf("no heading %q", name)
		return 0
	}
	top := headingAt("privacy")
	h.openSettings("general")
	h.tt.Scroll(ui.Point{X: 900, Y: 400}, 0, 300)
	h.tt.Frame()
	if got := headingAt("privacy"); got != top {
		t.Fatalf("Privacy opened from a scrolled General: its heading at %v, want %v at its top", got, top)
	}
	h.tt.Scroll(ui.Point{X: 900, Y: 400}, 0, 300)
	h.tt.Frame()
	h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}})
	h.drain()
	h.tt.Frame()
	if got := headingAt("privacy"); got != top {
		t.Fatalf("Privacy opened again: its heading at %v, want %v at its top", got, top)
	}
}

// The control that has the focus takes it over as its page is made anew, and
// the page does not scroll to show it: the user may have scrolled away from
// it (a switch turned, a field typed in), and a sync would take them back.
func TestSettingsScrollIgnoresFocusedControl(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("general")
	h.see("保留显示的邮件数")
	h.click("保留显示的邮件数") // far down the page; the field takes the focus
	if !h.tt.Focused("保留显示的邮件数") {
		t.Fatal("the field did not take the focus")
	}
	h.tt.Scroll(ui.Point{X: 900, Y: 400}, 0, -100000) // to the top, the field out of the window
	h.tt.Frame()
	h.wantScrollKept(ui.Point{X: 900, Y: 400}, 100, "后台收信", // the sidebar's items sit in the same text: one scrolled shows
		change{"a Bump", live.Bump},
		h.event("a sync ending", events.Event{Type: events.SyncFinished}),
	)
	if !h.tt.Focused("保留显示的邮件数") {
		t.Fatal("the field lost the focus")
	}
}

// The sidebars, each a list of its own, keep their scroll as the sidebar is
// made anew: the mail page's as the counts change, Settings' as it does for
// any Bump.
func TestSidebarKeepsScroll(t *testing.T) {
	t.Run("mail", func(t *testing.T) {
		h, accs := mailHarness(t, nil, "alice@example.com", "bob@example.com", "carol@example.com")
		h.resize(1280, 330) // the lists of three accounts do not fit
		h.wantScrollKept(ui.Point{X: 100, Y: 150}, 100, "已标星",
			change{"a new mail", func() {
				h.put(accs[1], "INBOX", coretest.Msg("dan@example.com", accs[1].Email, "News", "body"))
				h.syncNow(accs[1])
				h.waitMail("the count", func() bool { f, ok := h.app.mail.inboxFolder(accs[1].ID); return ok && f.Unread == 1 })
			}},
		)
	})
	t.Run("settings", func(t *testing.T) {
		h, _ := withAccount(t)
		h.resize(1280, 330)
		h.openSettings("general")
		h.wantScrollKept(ui.Point{X: 100, Y: 150}, 100, "关于", change{"a Bump", live.Bump})
	})
}

// The pages of Mail made anew as mail and drafts change keep their scroll: the
// draft pane, and the outbox's list.
func TestMailPagesKeepScroll(t *testing.T) {
	t.Run("draft", func(t *testing.T) {
		h, ds := draftsHarness(t, "Long draft")
		d := ds[0]
		var body strings.Builder
		for i := range 60 {
			fmt.Fprintf(&body, "<p>paragraph %d</p>", i)
		}
		d.HTML = body.String()
		if _, err := h.env.Svc.SaveDraft(context.Background(), d); err != nil {
			t.Fatal(err)
		}
		h.resize(1280, 400)
		h.click("Long draft")
		h.until("the body", func() bool { h.advance(refreshEvery); return h.tt.HasText("paragraph 3") })
		h.tt.Advance(2 * theme.MotionBase)
		h.wantScrollKept(ui.Point{X: 900, Y: 250}, 200, "paragraph 3",
			change{"a Bump", live.Bump},
			h.event("a sync ending", events.Event{Type: events.SyncFinished}),
		)
	})
	t.Run("outbox", func(t *testing.T) {
		h, _ := mailHarness(t, nil, "alice@example.com")
		h.resize(1280, 400)
		h.navigate(Route{Page: PageMail, View: core.View{Unified: "outbox"}})
		h.until("the view read", func() bool { return !h.app.mail.list.loading && h.app.mail.listPane() == "outbox" })
		h.settle()
		for i := range 20 {
			h.app.mail.outbox = append(h.app.mail.outbox, outboxEntry{
				OutboxItem: core.OutboxItem{ID: int64(i + 1), To: []string{fmt.Sprintf("rcpt%d@example.com", i)}, Subject: fmt.Sprintf("subject %d", i), State: "queued"},
				Account:    "alice@example.com"})
		}
		live.Bump()
		h.drain()
		h.tt.Frame()
		h.wantScrollKept(ui.Point{X: 500, Y: 250}, 200, "subject 5", change{"a Bump", live.Bump})
	})
}

// The long forms, a rule's and a view's, and the first-run page keep their
// scroll as they are made anew: every select and switch in them Bumps.
func TestEditorsKeepScroll(t *testing.T) {
	t.Run("rule", func(t *testing.T) {
		h, _ := withAccount(t)
		h.resize(1280, 400)
		h.openSettings("rules")
		h.click("新建规则")
		h.wantScrollKept(ui.Point{X: 500, Y: 250}, 150, "添加动作", change{"a Bump", live.Bump})
	})
	t.Run("view", func(t *testing.T) {
		h, _ := withAccount(t)
		h.resize(1280, 400)
		p := h.app.mail
		h.post(func() { p.openViewEditor(newViewEditor(p)) })
		h.drain()
		live.Bump()
		h.see("从模板创建")
		h.wantScrollKept(ui.Point{X: 500, Y: 250}, 150, "从模板创建", change{"a Bump", live.Bump})
	})
	t.Run("first run", func(t *testing.T) {
		h := newHarness(t)
		h.until("the first-run page", func() bool { return h.app.loaded && h.app.route.Page == PageOnboarding })
		h.resize(1280, 260)
		h.see("其他邮箱")
		h.wantScrollKept(ui.Point{X: 800, Y: 150}, 100, "其他邮箱", change{"a Bump", live.Bump})
	})
}
