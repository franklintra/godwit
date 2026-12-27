package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/live"
)

// The list's single keys act on the open mail while the list has no focus:
// natively, and from the message's page, which has the keyboard once clicked.
// The mail leaves the list and the next one opens, so the key goes on.
func TestArchiveKeyOutsideList(t *testing.T) {
	for _, from := range []string{"window", "list", "page"} {
		t.Run(from, func(t *testing.T) {
			h, accs := starredMailPair(t)
			flight, hotel := h.items()[0], h.items()[1]
			archived := func(i int) int { return h.countIn(h.folderOf(accs[i], "archive")) }
			press := func(message int64) {
				if from == "list" { // focused, but with no row chosen
					h.app.mail.ls().key.Set("")
					h.app.mail.ls().sel.Clear()
					h.app.mail.side.focusList = true
					live.Bump()
					h.tt.Frame()
				}
				if from != "page" {
					h.tt.Key(0, ui.KeyE)
					return
				}
				h.app.BodyAct(h.seeBody(message), "archive")
				live.Bump()
			}
			h.openThread(flight.ID) // opened with no click on its row: the list has no focus
			first, second := h.messages(flight.ID)[0].ID, h.messages(hotel.ID)[0].ID
			h.seeBody(first)
			press(first)
			h.waitMailWrites()
			if archived(0) != 1 || archived(1) != 0 {
				t.Fatalf("archived %d and %d, want Flight alone", archived(0), archived(1))
			}
			h.waitMail("Flight gone from the list", func() bool { return len(h.app.mail.shown()) == 1 })
			h.until("Hotel open", func() bool { return h.app.route.ThreadID == hotel.ID && h.app.mail.reader.loaded })
			h.seeBody(second)
			press(second)
			h.waitMailWrites()
			if archived(1) != 1 {
				t.Fatal("the next mail was not archived by the same key")
			}
			h.waitMail("inbox zero", func() bool { return len(h.app.mail.shown()) == 0 })
		})
	}
}

// A page asks only for the list's keys' actions, and only while it shows.
func TestBodyActRefuses(t *testing.T) {
	h, accs := starredMailPair(t)
	flight := h.items()[0]
	h.openThread(flight.ID)
	v := h.seeBody(h.messages(flight.ID)[0].ID)
	for _, act := range []string{"junk", "empty_trash", "mark_all_read", ""} {
		h.app.BodyAct(v, act)
	}
	h.app.BodyAct(&fakeBodyView{}, "archive")
	live.Bump()
	h.waitMailWrites()
	if len(h.app.mail.shown()) != 2 || h.countIn(h.folderOf(accs[0], "archive")) != 0 {
		t.Fatal("a page's refused action changed the mail")
	}
}

// A field taking text keeps the letters.
func TestArchiveKeyLeavesText(t *testing.T) {
	h, accs := starredMailPair(t)
	h.openThread(h.items()[0].ID)
	h.app.openPalette()
	live.Bump()
	h.tt.Frame()
	h.tt.Key(0, ui.KeyE)
	h.waitMailWrites()
	if h.countIn(h.folderOf(accs[0], "archive")) != 0 {
		t.Fatal("E in the search box archived the open mail")
	}
}

// ⌘B folds the sidebar and brings it back, natively and from a message's page.
func TestSidebarKey(t *testing.T) {
	h, _ := starredMailPair(t)
	flight := h.items()[0]
	h.openThread(flight.ID)
	v := h.seeBody(h.messages(flight.ID)[0].ID)
	for i, toggle := range []func(){
		func() { h.tt.Key(ui.Cmd, ui.KeyB) }, func() { h.tt.Key(ui.Cmd, ui.KeyB) },
		func() { h.app.BodySidebar(v) }, func() { h.app.BodySidebar(v) },
	} {
		toggle()
		if want := i%2 == 0; h.app.sidebarHidden != want {
			t.Fatalf("toggle %d: sidebar hidden = %t, want %t", i, !want, want)
		}
	}
}
