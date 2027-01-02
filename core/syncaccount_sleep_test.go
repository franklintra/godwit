package core

import (
	"net/http"
	"strings"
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

// The sync of a background round asks the account too, though the phone thinks
// that it did a moment ago.
func TestSyncAccountSoonAfterSleep(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	phone.s.opts.AutoSync = true // without its loop
	mac.write("hello", "text")
	mac.sync()
	phone.s.hearAccountSoon(bg)()
	require.Empty(t, phone.drafts(), "it asked just now")
	phone.sleep(time.Hour)
	phone.s.hearAccountSoon(bg)()
	require.Len(t, phone.drafts(), 1)
}

// The request that waits at the server died with the phone's network as it
// slept, without a word. Coming to the front asks again.
func TestSyncAccountFrontAfterSleep(t *testing.T) {
	setFor(t, &syncSettle, 30*time.Millisecond)
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	require.NoError(t, phone.s.Close())
	waits := make(chan struct{}, 10)
	phone.net.fault = func(r *http.Request) (bool, bool) {
		if strings.Contains(r.URL.RawQuery, "peek=1") {
			waits <- struct{}{}
			<-r.Context().Done()
			return false, true
		}
		return false, false
	}
	phone.opts.AutoSync = true
	phone.start()
	<-waits
	mac.write("hello", "text")
	mac.sync()
	ui := WithUISession(t.Context(), phone.s)
	require.NoError(t, phone.s.SetUIForeground(ui, true))
	time.Sleep(200 * time.Millisecond)
	require.Empty(t, phone.drafts(), "the last answer is a moment old: nothing is asked")
	phone.sleep(time.Hour)
	require.NoError(t, phone.s.SetUIForeground(ui, false))
	require.NoError(t, phone.s.SetUIForeground(ui, true))
	require.Eventually(t, func() bool { return len(phone.drafts()) == 1 }, 10*time.Second, 10*time.Millisecond)
	<-waits // and a request waits again
}
