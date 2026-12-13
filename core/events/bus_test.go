package events

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFanOut(t *testing.T) {
	b := New()
	a, cancelA := b.Subscribe()
	defer cancelA()
	c, cancelC := b.Subscribe()
	defer cancelC()

	b.Publish(Event{Type: MessageReceived, AccountID: 1, FolderID: 2, MessageIDs: []int64{3}})

	for _, ch := range []<-chan Event{a, c} {
		select {
		case ev := <-ch:
			assert.Equal(t, MessageReceived, ev.Type)
			assert.Equal(t, int64(1), ev.AccountID)
			assert.Equal(t, int64(2), ev.FolderID)
			assert.Equal(t, []int64{3}, ev.MessageIDs)
		case <-time.After(time.Second):
			t.Fatal("subscriber did not receive event")
		}
	}
}

func TestSlowSubscriberDoesNotBlock(t *testing.T) {
	b := New()
	_, cancelSlow := b.Subscribe() // never read
	defer cancelSlow()
	fast, cancelFast := b.Subscribe()
	defer cancelFast()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			b.Publish(Event{Type: MessagesChanged, FolderID: int64(i)})
		}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Publish blocked on a slow subscriber")
	}

	// The fast subscriber keeps a bounded number (its buffer, one in hand and
	// a full queue), the last one included.
	var last Event
	n := 0
	for ev := range drain(fast) {
		last = ev
		n++
	}
	require.LessOrEqual(t, n, 2*subscriberBuffer+1)
	assert.Equal(t, int64(999), last.FolderID)
}

// drain is what ch delivers until it stays quiet for 100 ms.
func drain(ch <-chan Event) <-chan Event {
	out := make(chan Event)
	go func() {
		defer close(out)
		for {
			select {
			case ev := <-ch:
				out <- ev
			case <-time.After(100 * time.Millisecond):
				return
			}
		}
	}()
	return out
}

// A command (the tray's Quit) survives a burst of updates behind a slow
// reader, in its place: only updates are dropped.
func TestCommandSurvivesBurst(t *testing.T) { commandSurvivesBurst(t, QuitRequested) }

// So does the backend's notice that it is stopping: the interface judges the
// connection's drop by it.
func TestBackendStoppingSurvivesBurst(t *testing.T) { commandSurvivesBurst(t, BackendStopping) }

func commandSurvivesBurst(t *testing.T, command string) {
	b := New()
	ch, cancel := b.Subscribe()
	defer cancel()
	for range subscriberBuffer { // fills the channel: what follows queues
		b.Publish(Event{Type: MessagesChanged, FolderID: -1})
	}
	b.Publish(Event{Type: command})
	for i := range 3 * subscriberBuffer {
		b.Publish(Event{Type: MessagesChanged, FolderID: int64(i)})
	}
	var got []Event
	for ev := range drain(ch) {
		got = append(got, ev)
	}
	q := slices.IndexFunc(got, func(e Event) bool { return e.Type == command })
	require.GreaterOrEqual(t, q, 0, "the command was dropped")
	for _, e := range got[:q] { // the channel's, then at most one the forwarder held
		assert.Equal(t, int64(-1), e.FolderID)
	}
	assert.Equal(t, int64(3*subscriberBuffer-1), got[len(got)-1].FolderID)
	for i := q + 2; i < len(got); i++ {
		assert.Less(t, got[i-1].FolderID, got[i].FolderID, "order kept")
	}
}

func TestUnsubscribeClosesChannel(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe()
	cancel()
	cancel() // safe to call twice

	_, ok := <-ch
	assert.False(t, ok, "channel should be closed after unsubscribe")

	// Publishing after unsubscribe must not panic.
	assert.NotPanics(t, func() { b.Publish(Event{Type: SyncStarted}) })
}

// The tap sees every event, in publish order, even past a subscriber that
// drops; concurrent publishers get one order.
func TestTapSeesEveryEvent(t *testing.T) {
	b := New()
	var seen []int64
	b.Tap(func(e Event) { seen = append(seen, e.FolderID) }) // under the Bus's lock
	_, cancel := b.Subscribe()                               // never read
	defer cancel()
	done := make(chan struct{})
	for g := range 4 {
		go func() {
			defer func() { done <- struct{}{} }()
			for i := range 500 {
				b.Publish(Event{Type: MessagesChanged, FolderID: int64(g*1000 + i)})
			}
		}()
	}
	for range 4 {
		<-done
	}
	require.Len(t, seen, 2000)
	for g := range 4 { // each publisher's own events keep their order
		var mine []int64
		for _, f := range seen {
			if f/1000 == int64(g) {
				mine = append(mine, f)
			}
		}
		assert.True(t, slices.IsSorted(mine))
		assert.Len(t, mine, 500)
	}
}

// A subscriber that falls behind gets a Dropped marker where it lost
// events, then the newest events in order; after it catches up, a new loss
// gets a new marker. The forwarder may hand a marker on while the burst
// goes on, so a later loss in the same burst gets its own: every gap is
// right after a marker.
func TestDroppedMarker(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe()
	defer cancel()
	burst := func(from int) []Event {
		for i := range 3 * subscriberBuffer {
			b.Publish(Event{Type: MessagesChanged, FolderID: int64(from + i)})
		}
		var got []Event
		for ev := range drain(ch) {
			got = append(got, ev)
		}
		return got
	}
	for round, from := range []int{0, 10_000} {
		got := burst(from)
		marks, lost := 0, false
		prev := int64(from - 1) // the last event before the gap or marker
		for i, e := range got {
			if e.Type == Dropped {
				marks++
				continue
			}
			if e.FolderID != prev+1 {
				lost = true
				require.True(t, i > 0 && got[i-1].Type == Dropped, "round %d: events %d..%d were lost without a marker", round, prev+1, e.FolderID-1)
			}
			prev = e.FolderID
		}
		require.Positive(t, marks, "round %d: a marker for the burst", round)
		assert.True(t, lost, "round %d: the burst overflowed the queue", round)
		assert.NotEqual(t, Dropped, got[len(got)-1].Type, "round %d: the newest events follow the last marker", round)
		assert.Equal(t, int64(from+3*subscriberBuffer-1), prev, "round %d: the newest event arrives", round)
	}
}

// A reader that keeps up never sees a marker.
func TestNoMarkerWithoutLoss(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe()
	defer cancel()
	for i := range 10 * subscriberBuffer {
		b.Publish(Event{Type: MessagesChanged, FolderID: int64(i)})
		ev := <-ch
		require.NotEqual(t, Dropped, ev.Type)
	}
}
