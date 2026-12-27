package app

import (
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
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
