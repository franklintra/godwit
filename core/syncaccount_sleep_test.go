package core

import (
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
)

// sleeper is the clock of a phone that slept: the wall clock went on, and the
// monotonic one, which Go compares times by, did not.
type sleeper struct {
	Clock
	slept time.Duration
}

func (c *sleeper) Now() time.Time {
	t := c.Clock.Now()
	// Of a time with a monotonic reading, the first word has the seconds of the
	// wall clock above 30 bits.
	*(*uint64)(unsafe.Pointer(&t)) += uint64(c.slept/time.Second) << 30
	return t
}

func (d *device) sleep(t time.Duration) {
	c := &sleeper{d.s.clk(), t}
	was := d.s.clk().Now()
	require.Zero(d.t, c.Now().Sub(was))
	require.Equal(d.t, t, c.Now().Round(0).Sub(was.Round(0)))
	d.s.clockMu.Lock()
	defer d.s.clockMu.Unlock()
	d.s.clock = c
}

// A phone falls asleep between the leave for a mail and the mail. Meanwhile the
// user takes the draft back elsewhere: the leave is over, however little time
// the phone thinks has gone by.
func TestSyncAccountLeaveAfterSleep(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "text")
	settle(ds...)
	phone.send(phone.draft("hello"))
	phone.clock.Advance(UndoSendWindow + time.Second)
	item := phone.outbox()[0]
	may := func() bool {
		ok, err := phone.s.mayLeave(bg, outboxRow{id: item.ID, draftID: item.DraftID, state: "queued"})
		require.NoError(t, err)
		return ok
	}
	require.True(t, may())
	mac.sync()
	require.NoError(t, mac.s.TakeDraftBack(bg, mac.draft("hello").ID))
	require.True(t, may(), "the leave is fresh: it is not asked for again")
	phone.sleep(time.Hour)
	require.False(t, may())
	require.Empty(t, phone.outbox())
}
