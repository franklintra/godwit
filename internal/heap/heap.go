// Package heap gives the memory a burst of work took back to the system.
package heap

import (
	"runtime/debug"
	"sync"
	"time"
)

// settle is how long Release waits: for the frame that lets go of what was
// shown, and for the burst to end.
const settle = 3 * time.Second

// free is a var for tests.
var free = debug.FreeOSMemory

var pending struct {
	sync.Mutex
	timer *time.Timer
}

// Release collects what nothing holds any more and returns its pages to the
// system, a little after the last call of a burst. An interface at rest
// allocates next to nothing, so Go's own collections are minutes apart and
// its background scavenger keeps pages it saw in use: on a Mac short of
// memory they are compressed or swapped by then, and still count as the
// app's. Call it once something large is let go, not from a loop.
func Release() {
	pending.Lock()
	defer pending.Unlock()
	if pending.timer != nil {
		pending.timer.Stop()
	}
	pending.timer = time.AfterFunc(settle, free)
}
