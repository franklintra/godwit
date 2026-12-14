package imapbackend

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/godwit-email/godwit/backend/conn"
)

// StallTimeout is how long a verb waits with nothing passing on its
// connection before it cuts the connection. go-imap bounds a response once
// its first byte arrives, but not the wait for that byte: a server that stops
// answering, or a connection lost without a reset (after a sleep, or behind a
// proxy that keeps its near end open), would otherwise hold the verb, and the
// account's sync and lock with it, until a restart. Watch's IDLE is exempt,
// its commands are not. Tests lower it.
var StallTimeout = 2 * time.Minute

// ErrStalled is a verb's error once StallTimeout passed with nothing from
// the server: a timeout (conn.FailureTimeout), and the next verb dials again.
var ErrStalled = fmt.Errorf("imap: the server stopped answering: %w", os.ErrDeadlineExceeded)

// watchdog cuts a session's connection once nothing has passed on it for
// StallTimeout while a verb runs, except while the verb works locally (hold).
type watchdog struct {
	c     *imapclient.Client
	abort func()
	mu    sync.Mutex
	timer *time.Timer
	from  time.Time // the verb's start, or the end of its last local work
	local int       // local work under way: no traffic is due
	cut   bool
	done  bool
}

// guarded is session for a verb, with a watchdog the verb must stop.
func (r *Receiver) guarded(ctx context.Context) (*imapclient.Client, *watchdog, error) {
	c, abort, _, err := r.session(ctx)
	if err != nil {
		return nil, nil, err
	}
	w := &watchdog{c: c, abort: abort, from: time.Now()}
	w.mu.Lock()
	w.timer = time.AfterFunc(StallTimeout, w.check)
	w.mu.Unlock()
	return c, w, nil
}

func (w *watchdog) check() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done || w.cut {
		return
	}
	last := w.from
	if t := conn.LastTraffic(w.c); t.After(last) {
		last = t
	}
	if w.local > 0 {
		last = time.Now()
	}
	if quiet := time.Since(last); quiet < StallTimeout {
		w.timer.Reset(StallTimeout - quiet)
		return
	}
	w.cut = true
	w.abort()
}

// hold marks local work, as a commit, during which the server owes nothing;
// the func it returns ends it.
func (w *watchdog) hold() func() {
	w.mu.Lock()
	w.local++
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		w.local--
		w.from = time.Now()
		w.mu.Unlock()
	}
}

// stop ends the watchdog; a verb it cut fails with ErrStalled.
func (w *watchdog) stop(err *error) {
	w.mu.Lock()
	w.done = true
	w.timer.Stop()
	cut := w.cut
	w.mu.Unlock()
	if cut && *err != nil {
		*err = fmt.Errorf("%w: nothing for %s", ErrStalled, StallTimeout)
	}
}
