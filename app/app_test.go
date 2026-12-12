package app

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/live"
)

func TestAppStartsAndRenders(t *testing.T) {
	h := newHarness(t)
	h.until("accounts and settings loaded", func() bool { return h.app.loaded })
	if len(h.app.accounts) != 0 || h.app.settings.Theme != "system" {
		t.Fatalf("accounts %v settings %+v", h.app.accounts, h.app.settings)
	}
}

// startedIdle is a harness whose initial load has applied, so the post queue is empty.
func startedIdle(t *testing.T) *harness {
	h := newHarness(t)
	h.until("initial load", func() bool { return h.app.loaded && h.app.taskModels != nil }) // and its task query
	return h
}

func TestDoRunsOffUIThread(t *testing.T) {
	h := startedIdle(t)
	ran := make(chan struct{})
	var done bool
	h.app.do(func(context.Context) error { close(ran); return errors.New("boom") }, func(err error) {
		if err == nil || err.Error() != "boom" {
			t.Errorf("done err %v", err)
		}
		done = true
	})
	<-ran
	h.queued("done", 1)
	if done {
		t.Fatal("done ran before the post queue was drained")
	}
	h.drain()
	if !done {
		t.Fatal("done did not run when the queue was drained")
	}
}

func TestCloseCancelsWork(t *testing.T) {
	h := startedIdle(t)
	started := make(chan struct{})
	ctxErr := make(chan error, 1)
	var done bool
	h.app.do(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		ctxErr <- ctx.Err()
		return ctx.Err()
	}, func(error) { done = true })
	<-started
	h.app.Close()
	select {
	case err := <-ctxErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ctx err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cancel the work's context")
	}
	h.queued("the cancelled work's done", 1)
	h.drain()
	if done {
		t.Fatal("done ran after Close")
	}
	// after also stops firing.
	var fired bool
	h.app.after(time.Second, func() { fired = true })
	h.advance(2 * time.Second)
	if fired {
		t.Fatal("after fired after Close")
	}
}

func TestStaleResultDropped(t *testing.T) {
	h := startedIdle(t)
	release := make(chan struct{})
	var result string
	var fresh string
	h.app.query(func(context.Context) error { <-release; result = "old"; return nil }, func(error) { fresh = result })
	h.app.gen++ // a navigation
	close(release)
	h.queued("the old result", 1)
	h.drain()
	if fresh != "" {
		t.Fatalf("a stale result was applied: %q", fresh)
	}
	var cur bool
	h.app.query(func(context.Context) error { return nil }, func(error) { cur = true })
	h.until("current query applied", func() bool { return cur })
}

func TestFakeClockAfter(t *testing.T) {
	h := newHarness(t)
	var order []string
	h.app.after(2*time.Second, func() { order = append(order, "b") })
	h.app.after(time.Second, func() { order = append(order, "a") })
	stop := h.app.after(time.Second, func() { order = append(order, "stopped") })
	stop()
	h.advance(999 * time.Millisecond)
	if len(order) != 0 {
		t.Fatalf("fired early: %v", order)
	}
	h.advance(5 * time.Second)
	if len(order) != 2 || order[0] != "a" || order[1] != "b" {
		t.Fatalf("order %v", order)
	}
	// stop after the timer fired but before its callback ran on the UI thread.
	var late bool
	stop = h.app.after(time.Second, func() { late = true })
	h.clock.advance(time.Second) // fires, posts, does not drain
	stop()
	h.drain()
	if late {
		t.Fatal("a stopped after ran")
	}
	if !h.clock.Now().Equal(newFakeClock().Now().Add(6999 * time.Millisecond)) {
		t.Fatalf("clock now %v", h.clock.Now())
	}
}

func TestLoadError(t *testing.T) {
	h := newHarness(t, func(e *coretest.Env) { e.Svc.Close() })
	h.until("load error", func() bool { return h.app.loadErr != nil })
	if h.app.loaded { // the closed Service fails the read
		t.Fatalf("loadErr %v loaded %v", h.app.loadErr, h.app.loaded)
	}
	h.app.fetch = func(context.Context) (core.Settings, []core.Account, error) {
		return core.Settings{Theme: "dark"}, nil, nil
	}
	h.app.load()
	live.Bump()
	h.until("a later load succeeds", func() bool { return h.app.loaded })
	if h.app.loadErr != nil || h.app.settings.Theme != "dark" {
		t.Fatalf("loadErr %v settings %+v", h.app.loadErr, h.app.settings)
	}
}

// A load asked for while one reads waits for it, then runs once, however
// many were asked: the newest settings apply last, and only one load reads
// at a time.
func TestLoadSingleFlight(t *testing.T) {
	h := startedIdle(t)
	var inFlight, most atomic.Int32
	gate := func(theme string, release chan struct{}) func(context.Context) (core.Settings, []core.Account, error) {
		return func(context.Context) (core.Settings, []core.Account, error) {
			n := inFlight.Add(1)
			defer inFlight.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			<-release
			return core.Settings{Theme: theme}, nil, nil
		}
	}
	h.until("no load in flight", func() bool { return !h.app.loads.loading })
	first, second := make(chan struct{}), make(chan struct{})
	reads := h.app.loads.Gen()
	h.app.fetch = gate("light", first)
	live.Bump()
	h.app.load()
	live.Bump()
	h.app.fetch = gate("dark", second)
	live.Bump()
	for range 5 {
		h.app.load()
		live.Bump()
	}
	if got := h.app.loads.Gen() - reads; got != 1 || !h.app.loadAgain {
		t.Fatalf("%d loads started while one read, again %v", got, h.app.loadAgain)
	}
	close(first)
	h.until("the first load applied", func() bool { return h.app.settings.Theme == "light" })
	close(second)
	h.until("the queued load applied", func() bool { return h.app.settings.Theme == "dark" && !h.app.loads.loading })
	if got := h.app.loads.Gen() - reads; got != 2 || most.Load() != 1 {
		t.Fatalf("%d loads for six asked, %d at once", got, most.Load())
	}
}

// slowBlocked answers BlockedSenders with what it read once release closes:
// a load slower than what the user does meanwhile.
type slowBlocked struct {
	Service
	read, release chan struct{}
}

func (s slowBlocked) BlockedSenders(ctx context.Context) ([]string, error) {
	l, err := s.Service.BlockedSenders(ctx)
	close(s.read)
	<-s.release
	return l, err
}

// A load that read the blocked senders before a block made here, and
// answers after it, leaves the block in place.
func TestLoadKeepsBlockMadeMeanwhile(t *testing.T) {
	h := startedIdle(t)
	svc, fetch := h.app.svc, h.app.fetch
	slow := slowBlocked{svc, make(chan struct{}), make(chan struct{})}
	h.app.svc = slow
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx)
		st.Theme = "dark" // marks this load's answer
		return st, accs, err
	}
	h.app.load()
	live.Bump()
	<-slow.read
	h.app.svc = svc
	live.Bump()
	h.app.setBlocked("bob@example.com", true, nil)
	h.until("blocked", func() bool { return slices.Contains(h.app.blocked, "bob@example.com") })
	close(slow.release)
	h.until("the load applied", func() bool { return h.app.settings.Theme == "dark" })
	if !slices.Contains(h.app.blocked, "bob@example.com") {
		t.Fatalf("a load that read the list before the block took it back: %q", h.app.blocked)
	}
}

func TestStartCtxStopsEventPump(t *testing.T) {
	h := startedIdle(t)
	h.stop()
	select {
	case <-h.app.pumpDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the event pump kept running after Start's ctx was cancelled")
	}
	h.mu.Lock()
	before := len(h.queue) // posted before the pump stopped, and not drained yet
	h.mu.Unlock()
	st := h.app.settings
	st.Theme = "dark"
	if _, err := h.env.Svc.SetSettings(context.Background(), st); err != nil { // publishes settings.changed
		t.Fatal(err)
	}
	h.mu.Lock()
	n := len(h.queue) - before
	h.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d callbacks posted after the pump stopped", n)
	}
}

func TestMailReadyWaitsForInboxList(t *testing.T) {
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		acc := e.AddAccount(t, "alice@example.com")
		e.Deliver(t, acc.ID, "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Bench hello", "body"))
	})
	if h.app.MailReady() {
		t.Fatal("MailReady before first load drained")
	}
	releaseList := make(chan struct{})
	inReload := make(chan struct{}, 1)
	h.app.mail.fetched = func() {
		inReload <- struct{}{}
		<-releaseList
	}
	h.until("accounts loaded and mail reload started", func() bool { return h.app.loaded })
	<-inReload
	if h.app.MailReady() {
		t.Fatal("MailReady while inbox list reload is still in flight")
	}
	close(releaseList)
	h.until("mail list ready", h.app.MailReady)
	if !h.tt.HasText("Bench hello") {
		t.Fatalf("mail list missing seeded subject; texts %q", h.tt.Texts())
	}
}

func TestMailReadyOnboarding(t *testing.T) {
	h := newHarness(t)
	if h.app.MailReady() {
		t.Fatal("MailReady before onboarding load drained")
	}
	h.until("onboarding ready", h.app.MailReady)
}
