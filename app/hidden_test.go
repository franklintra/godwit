package app

import (
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/live"
)

// Mail that changes and syncs that run while the window is hidden make no
// elements: MyGo frees those a remake drops only in a frame, and a hidden
// window draws none, so each round would grow its tables for good.
func TestHiddenWindowMakesNoElements(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	id := accs[0].ID
	h.putMany(accs[0], 20)
	h.waitMail("threads", func() bool { return len(h.items()) == 20 })
	h.inWindow = true
	for range 5 {
		h.advance(time.Second)
		h.tt.Advance(time.Second)
	}
	h.tt.SetWindowHidden(true)
	h.tt.Frame()
	before := h.tt.Stats().Made
	const rounds = 200
	for range rounds {
		for _, typ := range []string{events.SyncStarted, events.SyncProgress, events.MessagesChanged, events.SyncFinished} {
			h.app.onUI(func() { h.app.onEvent(events.Event{Type: typ, AccountID: id}) })
		}
	}
	h.drain()
	// Read before the frame the Tester draws all the same.
	h.win.Post(func() {
		if made := h.tt.Stats().Made - before; made != 0 {
			t.Errorf("hidden, %d sync rounds made %d elements, want none", rounds, made)
		}
	})
	h.tt.Frame()
}

// So do the calls that Bump themselves, as the platform's, with a mail open
// that has attachments: a covered window kept each round's pills.
func TestHiddenWindowMakesNoElementsForDirectBumps(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	m := h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "Report", "see attached",
		coretest.Attachment("report.pdf", "application/pdf", []byte("%PDF-1.4 report body"))))
	h.openThread(m.ThreadID)
	h.see("report.pdf")
	h.inWindow = true
	h.tt.SetWindowHidden(true)
	h.tt.Frame()
	before := h.tt.Stats().Made
	const rounds = 200
	for i := range rounds {
		h.win.Post(func() { h.app.SetForeground(i%2 == 0) })
		h.win.Post(live.Bump)
	}
	h.win.Post(func() {
		if made := h.tt.Stats().Made - before; made != 0 {
			t.Errorf("hidden, %d rounds made %d elements, want none", rounds, made)
		}
	})
	h.tt.Frame()
	h.tt.SetWindowHidden(false)
	h.tt.Frame()
	h.see("report.pdf")
}

// Nor once parts of the window went: the attachments of the mail read
// before, whose bindings went with them.
func TestHiddenWindowMakesNoElementsAfterAnotherMail(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	acc := accs[0]
	first := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Report", "see attached",
		coretest.Attachment("report.pdf", "application/pdf", []byte("%PDF-1.4 report body"))))
	h.openThread(first.ThreadID)
	h.see("report.pdf")
	second := h.deliverOne(acc, coretest.Msg("carol@example.com", acc.Email, "Lunch", "noon at the usual place"))
	h.openThread(second.ThreadID)
	h.inWindow = true
	h.tt.Frame()
	h.tt.SetWindowHidden(true)
	h.tt.Frame()
	before := h.tt.Stats().Made
	const rounds = 200
	for i := range rounds {
		h.win.Post(func() { h.app.SetForeground(i%2 == 0) })
		h.win.Post(live.Bump)
		h.app.onUI(func() { h.app.onEvent(events.Event{Type: events.MessagesChanged, AccountID: acc.ID}) })
	}
	h.drain()
	h.win.Post(func() {
		if made := h.tt.Stats().Made - before; made != 0 {
			t.Errorf("hidden, %d rounds made %d elements, want none", rounds, made)
		}
	})
	h.tt.Frame()
}
