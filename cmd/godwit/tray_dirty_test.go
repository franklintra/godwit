package main

import (
	"testing"

	"github.com/godwit-email/godwit/core/events"
)

// The bus's Dropped marker stands for any event lost before it, a
// settings change or new mail among them: the tray reads everything again.
func TestTrayDirtyDropped(t *testing.T) {
	d := trayEventDirty(events.Event{Type: events.Dropped})
	if !d.settings || !d.all || !d.codes || !d.received {
		t.Fatalf("Dropped owes %+v; want settings, every count, the codes and new mail", d)
	}
}
