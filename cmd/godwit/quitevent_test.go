package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/uiclient"
)

// quitLoop is a backend's desktop loop that answers quits as MyGo's does:
// each one, the backend's own (the stop it is handed) or the system's
// (ask), runs the backend's OnBeforeQuit answer (headlessDesktop.quitEvent)
// and stops the loop unless that holds it; a session's end stops it whatever
// the answer.
type quitLoop struct {
	asks chan quitAsk
}

type quitAsk struct {
	ending bool
	held   chan bool
}

func withQuitLoop(t *testing.T) *quitLoop {
	t.Helper()
	q := &quitLoop{asks: make(chan quitAsk)}
	withHeadlessDesktop(t, func() *headlessDesktop {
		d := &headlessDesktop{
			newPlatform: func(string, *core.Service) headlessPlatform { return &recordingSink{supported: true} },
		}
		d.run = func(ctx context.Context, ready func(stop func())) (bool, error) {
			loopCtx, stop := context.WithCancel(ctx)
			defer stop()
			var mu sync.Mutex // MyGo's main thread
			quit := func(ending bool) bool {
				mu.Lock()
				defer mu.Unlock()
				held := d.quitEvent(ending)
				if !held || ending {
					stop()
				}
				return held
			}
			ready(func() { quit(false) })
			for {
				select {
				case <-loopCtx.Done():
					return true, nil
				case a := <-q.asks:
					a.held <- quit(a.ending)
				}
			}
		}
		return d
	})
	return q
}

// ask delivers a quit from the system (a quit Apple Event; ending: the
// session's end) and reports whether the backend held it.
func (q *quitLoop) ask(t *testing.T, ending bool) bool {
	t.Helper()
	a := quitAsk{ending: ending, held: make(chan bool, 1)}
	select {
	case q.asks <- a:
	case <-time.After(10 * time.Second):
		t.Fatal("the backend's loop is gone")
	}
	return <-a.held
}

// uiBackend runs a backend an interface started on dir, on q's loop; done
// gets its exit code.
func uiBackend(t *testing.T, dir string) (done <-chan int, stderr *syncBuf) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stderr = &syncBuf{}
	ch := make(chan int, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ch <- run(ctx, []string{"--headless", "--data-dir", dir, "--" + uiStartedFlag}, nil, &syncBuf{}, stderr)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(15 * time.Second):
		}
	})
	return ch, stderr
}

// fakeUI is an interface as gui runs one against its backend: it watches
// the connection (watchBackend), and on the backend's QuitRequested or
// BackendStopping quits as the App does: it saves (a call to the backend),
// closes (SetUIReady off), then stops the backend (gui's OnQuit).
type fakeUI struct {
	c        *uiclient.Client
	quitting atomic.Bool
	lost     chan struct{}
	quit     chan struct{} // closed once its quit has run
	asked    atomic.Value  // the event type that asked it to quit
	saveErr  error         // the save's, once quit is closed
	stopErr  error         // StopUIBackend's, once quit is closed
}

func startFakeUI(t *testing.T, dir string) *fakeUI {
	t.Helper()
	var c *uiclient.Client
	deadline := time.Now().Add(20 * time.Second)
	for {
		var err error
		if c, err = uiclient.Dial(dir, ""); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the backend never answered: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Cleanup(func() { c.Close() })
	u := &fakeUI{c: c, lost: make(chan struct{}), quit: make(chan struct{})}
	if err := c.SetUIReady(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	watchBackend(c, &u.quitting, func() { close(u.lost) })
	evs, unsub := c.Subscribe()
	t.Cleanup(unsub)
	go func() {
		for ev := range evs {
			if ev.Type != events.QuitRequested && ev.Type != events.BackendStopping {
				continue
			}
			u.asked.Store(ev.Type)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, u.saveErr = c.GetSettings(ctx)
			_ = c.SetUIReady(ctx, false)
			u.quitting.Store(true)
			u.stopErr = c.StopUIBackend(ctx)
			cancel()
			c.Close()
			close(u.quit)
			return
		}
	}()
	return u
}

func (u *fakeUI) waitQuit(t *testing.T) {
	t.Helper()
	select {
	case <-u.quit:
	case <-u.lost:
		t.Fatal("the interface took the backend for lost")
	case <-time.After(15 * time.Second):
		t.Fatal("the interface was never asked to quit")
	}
}

func (u *fakeUI) notLost(t *testing.T) {
	t.Helper()
	select {
	case <-u.lost:
		t.Fatal("the interface took the backend for lost")
	case <-time.After(300 * time.Millisecond):
	}
}

func exitedWith(t *testing.T, done <-chan int, stderr *syncBuf) {
	t.Helper()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit code %d; stderr %q", code, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the backend kept running")
	}
}

func setBackgroundReceive(t *testing.T, c *uiclient.Client, mode string) {
	t.Helper()
	st, err := c.GetSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	st.BackgroundReceive = mode
	if _, err := c.SetSettings(t.Context(), st); err != nil {
		t.Fatal(err)
	}
}

// A quit sent to the backend (a quit Apple Event: AppleScript, a launcher's
// Quit, the Dock's) while an interface is connected quits Godwit as the
// tray's Quit does: the backend holds it, asks the interface to quit
// (QuitRequested), and stops once the interface has saved and stopped it.
// The interface never takes the backend for lost.
func TestQuitEventAsksInterfaceFirst(t *testing.T) {
	q := withQuitLoop(t)
	dir := shortDir(t)
	done, stderr := uiBackend(t, dir)
	ui := startFakeUI(t, dir)
	if !q.ask(t, false) {
		t.Error("the backend let the quit through under a connected interface")
	}
	ui.waitQuit(t)
	if got := ui.asked.Load(); got != events.QuitRequested {
		t.Errorf("the interface was asked to quit by %v, want %s", got, events.QuitRequested)
	}
	if ui.saveErr != nil {
		t.Errorf("the interface's save before quitting: %v", ui.saveErr)
	}
	// The backend may drop the connection as it goes, before its reply is
	// out; the interface quits all the same (endBackend).
	if ui.stopErr != nil && !errors.Is(ui.stopErr, rpc.ErrClosed) {
		t.Errorf("the interface's stop: %v", ui.stopErr)
	}
	exitedWith(t, done, stderr)
	ui.notLost(t)
}

// Under 一直继续 a quit sent to the backend is the tray's plain Quit: the
// interface quits, receiving goes on; with no interface it stops the backend.
func TestQuitEventUnderAlways(t *testing.T) {
	q := withQuitLoop(t)
	dir := shortDir(t)
	done, stderr := uiBackend(t, dir)
	ui := startFakeUI(t, dir)
	setBackgroundReceive(t, ui.c, core.BackgroundReceiveAlways)
	if !q.ask(t, false) {
		t.Error("the backend let the quit through under a connected interface")
	}
	ui.waitQuit(t)
	if ui.stopErr == nil {
		t.Error("the interface's stop was taken under 一直继续")
	}
	ui.notLost(t)
	select {
	case code := <-done:
		t.Fatalf("the backend stopped under 一直继续 (code %d)", code)
	case <-time.After(300 * time.Millisecond):
	}
	if q.ask(t, false) {
		t.Error("the backend held a quit with no interface connected")
	}
	exitedWith(t, done, stderr)
}

// The session ending (logout, restart, shutdown) is never held: the backend
// tells the connected interface it is going (BackendStopping) before it
// closes, and gives it a moment to save, so the interface quits too and does
// not take it for lost (no dialog during a logout).
func TestSessionEndTellsInterface(t *testing.T) {
	q := withQuitLoop(t)
	dir := shortDir(t)
	done, stderr := uiBackend(t, dir)
	ui := startFakeUI(t, dir)
	if q.ask(t, true) {
		t.Error("the backend held the session's end")
	}
	ui.waitQuit(t)
	if got := ui.asked.Load(); got != events.BackendStopping {
		t.Errorf("the interface was asked to quit by %v, want %s", got, events.BackendStopping)
	}
	if ui.saveErr != nil {
		t.Errorf("the interface's save before quitting: %v", ui.saveErr)
	}
	exitedWith(t, done, stderr)
	ui.notLost(t)
}

// A backend that keeps an interface waiting past stopNoticeWait still goes:
// a logout is never held up for long. The interface, still saving (its own
// quit has not begun), has had the notice by then and does not take the
// connection's end for the backend lost at once; one that never begins its
// quit (its prompt kept it open) is lost after lostGrace, not left running on
// no backend.
func TestSessionEndDoesNotWaitLong(t *testing.T) {
	q := withQuitLoop(t)
	dir := shortDir(t)
	done, stderr := uiBackend(t, dir)
	c := dialUIWait(t, dir) // ready, and never quits
	if err := c.SetUIReady(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var quitting atomic.Bool
	lost := make(chan struct{})
	watchBackend(c, &quitting, func() { close(lost) })
	time.Sleep(100 * time.Millisecond) // the watch subscribed
	start := time.Now()
	q.ask(t, true)
	exitedWith(t, done, stderr)
	if d := time.Since(start); d > stopNoticeWait+5*time.Second {
		t.Errorf("the backend took %v to go at the session's end", d)
	}
	select {
	case <-lost:
		t.Fatal("the interface took the backend, gone after its notice, for lost")
	case <-time.After(300 * time.Millisecond):
	}
	select {
	case <-lost:
	case <-time.After(lostGrace + 5*time.Second):
		t.Fatal("an interface kept open after the backend went was never told")
	}
}

// With no interface connected a quit sent to the backend quits it, as before.
func TestQuitEventWithoutInterface(t *testing.T) {
	q := withQuitLoop(t)
	dir := shortDir(t)
	done, stderr := uiBackend(t, dir)
	dialUIWait(t, dir).Close()
	time.Sleep(300 * time.Millisecond) // the backend saw it go
	if q.ask(t, false) {
		t.Error("the backend held a quit with no interface connected")
	}
	exitedWith(t, done, stderr)
}

// A backend that dies without a word (a crash, a kill) is still lost to the
// interface, which says so (backendLost).
func TestBackendDeathStillLost(t *testing.T) {
	s := startsBackends(t)
	dir := shortDir(t)
	c := connect(t, dir)
	lost := make(chan struct{})
	var quitting atomic.Bool
	watchBackend(c, &quitting, func() { close(lost) })
	time.Sleep(100 * time.Millisecond) // the watch subscribed
	if err := s.last().Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lost:
	case <-time.After(10 * time.Second):
		t.Fatal("the interface did not take the killed backend for lost")
	}
}

// A backend the interface stops itself (its quit) is not lost either.
func TestBackendStoppedByInterfaceNotLost(t *testing.T) {
	startsBackends(t)
	dir := shortDir(t)
	c := connect(t, dir)
	var quitting atomic.Bool
	lost := make(chan struct{})
	watchBackend(c, &quitting, func() { close(lost) })
	quitting.Store(true)
	stopBackend(c)
	exited(t, dir)
	select {
	case <-lost:
		t.Fatal("the interface's own quit taken for a crash")
	case <-time.After(300 * time.Millisecond):
	}
}

func dialUIWait(t *testing.T, dir string) *uiclient.Client {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		c, err := uiclient.Dial(dir, "")
		if err == nil {
			t.Cleanup(func() { c.Close() })
			return c
		}
		if time.Now().After(deadline) {
			t.Fatalf("the backend never answered: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
