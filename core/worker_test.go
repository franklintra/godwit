package core

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/imapbackend"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// setFor sets *v to x for the rest of the test.
func setFor[T any](t *testing.T, v *T, x T) {
	old := *v
	*v = x
	t.Cleanup(func() { *v = old })
}

// newWorkerEnv is newSendEnv with AutoSync on and a short backoff. The IDLE and poll
// intervals stay at 5 minutes unless a test lowers them first, so anything a test
// sees sooner came from IDLE or a wake.
func newWorkerEnv(t *testing.T, opts ...testmail.Option) (*workerEnv, <-chan events.Event) {
	t.Helper()
	parked, lockWait := make(chan struct{}, 64), make(chan struct{}, 64)
	signal := func(c chan struct{}) func(int64) {
		return func(int64) {
			select {
			case c <- struct{}{}:
			default:
			}
		}
	}
	setFor(t, &onParked, signal(parked)) // set before any worker starts
	setFor(t, &beforeLockWait, signal(lockWait))
	b0, b1 := backoffMin, backoffMax
	backoffMin, backoffMax = 20*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { backoffMin, backoffMax = b0, b1 }) // runs after the Close below
	keyring.MockInit()
	clock := useTestClock(t)
	dir := t.TempDir()
	s, err := New(bg, Options{DataDir: dir, AutoSync: true, ImageClient: loopbackImageClient()})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	ch, unsub := s.Subscribe()
	t.Cleanup(unsub)
	smtpAddr, in := testmail.StartSMTP(t)
	im := testmail.StartIMAP(t, opts...)
	acc, err := s.AddAccount(bg, internalInput(t, im.Addr, smtpAddr, "alice@example.com", true))
	require.NoError(t, err)
	e := &workerEnv{sendEnv: &sendEnv{syncEnv: &syncEnv{s: s, im: im, acc: acc, dir: dir}, smtp: in, clock: clock},
		parked: parked, lockWait: lockWait}
	waitEvent(t, ch, events.SyncFinished, 5*time.Second)
	return e, ch
}

// workerEnv is a sendEnv whose worker reports, through test hooks, when it parks
// and when any lockAccount call starts waiting.
type workerEnv struct {
	*sendEnv
	parked, lockWait chan struct{}
}

// waitSignal fails the test unless c fires within d.
func waitSignal(t *testing.T, c <-chan struct{}, what string, d time.Duration) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(d):
		t.Fatalf("%s did not happen within %s", what, d)
	}
}

// waitEvent returns the first event of type typ within d.
func waitEvent(t *testing.T, ch <-chan events.Event, typ string, d time.Duration) events.Event {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case ev := <-ch:
			if ev.Type == typ {
				return ev
			}
		case <-deadline:
			t.Fatalf("no %s within %s", typ, d)
		}
	}
}

func TestWorkerPicksUpNewMail(t *testing.T) {
	e, ch := newWorkerEnv(t)
	e.put(t, "INBOX", msg("new@x"))
	ev := waitEvent(t, ch, events.MessageReceived, 5*time.Second)
	assert.Equal(t, e.acc.ID, ev.AccountID)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'new@x'"))
	time.Sleep(300 * time.Millisecond) // settled: back in IDLE, not syncing in a loop
	assert.LessOrEqual(t, len(ofType(collect(ch), events.SyncStarted)), 1)
}

func TestWorkerPushesLocalChangesPromptly(t *testing.T) {
	e, ch := newWorkerEnv(t)
	e.put(t, "INBOX", msg("a@x"))
	waitEvent(t, ch, events.MessageReceived, 5*time.Second)
	require.NoError(t, e.s.SetFlags(bg, []int64{e.idOf(t, "a@x")}, []string{"\\Flagged"}, nil))
	require.Eventually(t, func() bool {
		got := e.onServer(t, "INBOX")
		return len(got) == 1 && got[0] == "a@x \\Flagged"
	}, 5*time.Second, 20*time.Millisecond)
}

func TestWorkerReconnectsAfterServerRestart(t *testing.T) {
	e, ch := newWorkerEnv(t)
	e.im.Stop()
	waitEvent(t, ch, events.SyncFailed, 5*time.Second)
	time.Sleep(time.Second) // backoff 20ms doubling to 200ms: about 7 attempts, not a hot loop
	assert.LessOrEqual(t, len(ofType(collect(ch), events.SyncFailed)), 10)
	e.im.Restart()
	e.put(t, "INBOX", msg("back@x"))
	waitEvent(t, ch, events.MessageReceived, 30*time.Second)
}

func TestCloseStopsWorkers(t *testing.T) {
	e, _ := newWorkerEnv(t)
	// New starts a worker for an account that already exists.
	require.NoError(t, e.s.Close()) // its worker has exited: what signals below is the new one's
	synced := make(chan struct{}, 1)
	setFor(t, &afterWorkerSync, func(int64, []backend.FolderRef) {
		select {
		case synced <- struct{}{}:
		default:
		}
	})
	// The first sync can end before New returns, so wait on the hook, not an event.
	s, err := New(bg, Options{DataDir: e.dir, AutoSync: true, ImageClient: loopbackImageClient()})
	require.NoError(t, err)
	waitSignal(t, synced, "first sync", 5*time.Second) // now idling

	done := make(chan error)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return within 5s")
	}
	assert.Empty(t, s.workers)
}

func TestRemoveAccountStopsWorker(t *testing.T) {
	e, _ := newWorkerEnv(t)
	done := make(chan error)
	go func() { done <- e.s.RemoveAccount(bg, e.acc.ID) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("RemoveAccount did not return within 5s")
	}
	e.s.workersMu.Lock()
	defer e.s.workersMu.Unlock()
	assert.Empty(t, e.s.workers)
}

func TestStartupCleansOrphans(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", withAttachments("att@x", "files", 1))
	e.sync(t)
	att := store.Int(e.rows(t, "SELECT a.id FROM attachments a JOIN messages m ON m.id = a.message_id WHERE m.message_id = 'att@x'")[0][0])
	cached, _, err := e.s.GetAttachment(bg, att)
	require.NoError(t, err)

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	da, _, err := e.s.addAttachment(bg, d.ID, -1, "k.txt", "text/plain", "", []byte("keep"))
	require.NoError(t, err)
	orphanInDraft := filepath.Join(filepath.Dir(store.Str(e.rows(t, "SELECT path FROM draft_attachments WHERE id = ?", da.ID)[0][0])), "9999")
	draftFile := store.Str(e.rows(t, "SELECT path FROM draft_attachments WHERE id = ?", da.ID)[0][0])
	e.sendNew(t) // stays queued: nothing syncs
	queued := store.Str(e.rows(t, "SELECT raw_path FROM outbox WHERE state = 'queued'")[0][0])

	orphans := []string{
		filepath.Join(e.dir, "cache", strconv.FormatInt(e.acc.ID, 10), "999"),
		filepath.Join(e.dir, "cache", "77", "1"),
		filepath.Join(e.dir, "cache", strconv.FormatInt(e.acc.ID, 10), ".tmp-123"),
		filepath.Join(e.dir, "drafts", "9999", "1"),
		filepath.Join(e.dir, "outbox", "9999.eml"),
		orphanInDraft, // a live draft's directory does not shelter files no row names
	}
	for _, p := range orphans {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
	}

	e.reopen(t)
	for _, p := range orphans {
		assert.NoFileExists(t, p)
	}
	for _, p := range []string{cached, draftFile, queued} {
		assert.FileExists(t, p)
	}
}

// lockedWorkerEnv returns a worker env whose worker is blocked waiting for the
// account lock, which the test holds until it ends.
func lockedWorkerEnv(t *testing.T) *workerEnv {
	t.Helper()
	e, ch := newWorkerEnv(t)
	unlock, err := e.s.lockAccount(bg, e.acc.ID)
	require.NoError(t, err)
	t.Cleanup(unlock)
	e.put(t, "INBOX", msg("wait@x")) // IDLE ends; the next round waits for the lock
	time.Sleep(200 * time.Millisecond)
	assert.Empty(t, ofType(collect(ch), events.SyncStarted), "the round must be waiting for the lock")
	return e
}

// within fails the test unless f returns within d.
func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %s", what, d)
	}
}

func TestCloseWhileAccountLocked(t *testing.T) {
	e := lockedWorkerEnv(t)
	within(t, 5*time.Second, "Close", func() { require.NoError(t, e.s.Close()) })
}

func TestRemoveAccountWhileAccountLocked(t *testing.T) {
	e := lockedWorkerEnv(t)
	within(t, 5*time.Second, "RemoveAccount", func() { require.NoError(t, e.s.RemoveAccount(bg, e.acc.ID)) })
}

// slowExit makes every worker take 300ms to exit; call it before newWorkerEnv.
func slowExit(t *testing.T) {
	setFor(t, &beforeWorkerExit, func() { time.Sleep(300 * time.Millisecond) })
}

func workerOf(t *testing.T, e *workerEnv) *worker {
	t.Helper()
	e.s.workersMu.Lock()
	defer e.s.workersMu.Unlock()
	require.NotNil(t, e.s.workers[e.acc.ID])
	return e.s.workers[e.acc.ID]
}

func exited(w *worker) bool {
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

func TestConcurrentClose(t *testing.T) {
	slowExit(t)
	e, _ := newWorkerEnv(t)
	w := workerOf(t, e)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, e.s.Close())
			assert.True(t, exited(w), "Close returned before the worker exited")
		}()
	}
	within(t, 5*time.Second, "Close", wg.Wait)
}

func TestRemoveAccountRacingClose(t *testing.T) {
	slowExit(t)
	e, _ := newWorkerEnv(t)
	w := workerOf(t, e)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); e.s.RemoveAccount(bg, e.acc.ID) }() // may lose to Close: the DB is closed
	go func() {
		defer wg.Done()
		assert.NoError(t, e.s.Close())
		assert.True(t, exited(w), "Close returned before the removed account's worker exited")
	}()
	within(t, 5*time.Second, "RemoveAccount and Close", wg.Wait)
}

// parkWorker makes the worker's next round fail to log in and waits until the
// account is reauth_required. The keychain holds a wrong password afterwards.
func parkWorker(t *testing.T, e *workerEnv, ch <-chan events.Event) {
	t.Helper()
	require.NoError(t, keyring.Set(keyringService, e.s.keyringUser(e.acc.ID), "wrong"))
	e.put(t, "INBOX", msg("r1@x")) // the next round fails to log in
	waitEvent(t, ch, events.SyncFailed, 5*time.Second)
	require.Eventually(t, func() bool {
		a, err := e.s.account(bg, e.acc.ID)
		return err == nil && a.Status == "reauth_required"
	}, 5*time.Second, 10*time.Millisecond)
	waitSignal(t, e.parked, "worker parking", 5*time.Second) // only a reauth_required status parks it
}

// workerResumed waits until the worker imports a newly arrived message.
func workerResumed(t *testing.T, e *workerEnv, id string) {
	t.Helper()
	e.put(t, "INBOX", msg(id))
	require.Eventually(t, func() bool {
		return e.count(t, "SELECT count(*) FROM messages WHERE message_id = ?", id) == 1
	}, 5*time.Second, 20*time.Millisecond)
}

func TestWorkerParksWhileReauthRequired(t *testing.T) {
	e, ch := newWorkerEnv(t)
	parkWorker(t, e, ch)
	n := e.im.Logins()
	e.s.wakeWorker(e.acc.ID) // a local change must not log in either
	time.Sleep(time.Second)  // backoff alone would retry about 7 times
	assert.Equal(t, n, e.im.Logins(), "no logins while reauth_required")

	require.NoError(t, keyring.Set(keyringService, e.s.keyringUser(e.acc.ID), "secret"))
	require.NoError(t, e.s.SyncNow(bg, e.acc.ID)) // resumes the worker
	workerResumed(t, e, "r2@x")
}

// TestWorkerResumesAndSyncsAutomaticallyAfterReauth: a worker parked on
// reauth_required resumes after UpdatePassword, with no SyncNow, and imports new mail.
func TestWorkerResumesAndSyncsAutomaticallyAfterReauth(t *testing.T) {
	e, ch := newWorkerEnv(t)
	parkWorker(t, e, ch)
	n := e.im.Logins()

	// While parked, no further logins occur
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, n, e.im.Logins(), "no logins while reauth_required")

	// Incoming message arrives on the server while the worker is parked
	e.put(t, "INBOX", msg("after-reauth@x"))

	// User updates the password (normal reauthentication flow via UpdatePassword)
	require.NoError(t, e.s.UpdatePassword(bg, e.acc.ID, "secret"))

	// Account status must be restored to ok
	a, err := e.s.account(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, "ok", a.Status)
	assert.Empty(t, a.StatusDetail)

	// Worker must automatically unpark, run a sync round, and import the message without SyncNow
	require.Eventually(t, func() bool {
		return e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'after-reauth@x'") == 1
	}, 5*time.Second, 20*time.Millisecond, "parked worker automatically resumed and imported mail")

	// Worker is back in IDLE and imports another subsequent message
	workerResumed(t, e, "subsequent@x")
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'subsequent@x'"))
}

func TestReauthResumesOnLoginEvenIfSyncFails(t *testing.T) {
	e, ch := newWorkerEnv(t)
	parkWorker(t, e, ch)
	n := e.im.Logins() // parked: nothing logs in until SyncNow
	require.NoError(t, keyring.Set(keyringService, e.s.keyringUser(e.acc.ID), "secret"))
	e.im.DropNextFetch() // LOGIN succeeds, the sync then fails
	require.Error(t, e.s.SyncNow(bg, e.acc.ID))
	a, err := e.s.account(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, "ok", a.Status, "a successful LOGIN clears reauth_required")
	// SyncNow's own LOGIN plus at least one by the resumed worker.
	require.Eventually(t, func() bool { return e.im.Logins() >= n+2 }, 5*time.Second, 10*time.Millisecond, "worker resumes")
	workerResumed(t, e, "r2@x")
}

func TestSyncNowQueuedBeforeParkStillResumes(t *testing.T) {
	e, ch := newWorkerEnv(t)
	unlock, err := e.s.lockAccount(bg, e.acc.ID)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- e.s.SyncNow(bg, e.acc.ID) }() // starts while the account is fine
	waitSignal(t, e.lockWait, "SyncNow waiting for the lock", 5*time.Second)
	parkWorker(t, e, ch) // the worker's IDLE login fails without needing the lock; it parks
	require.NoError(t, keyring.Set(keyringService, e.s.keyringUser(e.acc.ID), "secret"))
	unlock()
	require.NoError(t, <-done)
	workerResumed(t, e, "r2@x")
}

func TestCancelledSyncIsNotAFailure(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t)
	ch, unsub := e.s.Subscribe()
	defer unsub()
	ctx, cancel := context.WithCancel(bg)
	beforeOutboxItem = func(int64) { cancel() }
	t.Cleanup(func() { beforeOutboxItem = nil })
	require.Error(t, e.s.SyncNow(ctx, e.acc.ID))
	assert.Empty(t, ofType(collect(ch), events.SyncFailed))
}

// A server whose push connection fails before it starts is polled: the round
// still syncs.
func TestWorkerSyncsWhenWatchFails(t *testing.T) {
	synced := make(chan struct{}, 8)
	setFor(t, &afterWorkerSync, func(int64, []backend.FolderRef) {
		select {
		case synced <- struct{}{}:
		default:
		}
	})
	b0, b1 := backoffMin, backoffMax
	backoffMin, backoffMax = 20*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { backoffMin, backoffMax = b0, b1 })
	keyring.MockInit()
	s, err := New(bg, Options{DataDir: t.TempDir(), AutoSync: true, ImageClient: loopbackImageClient()})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	st, err := s.GetSettings(bg)
	require.NoError(t, err)
	st.ExperimentalJMAP = true
	_, err = s.SetSettings(bg, st)
	require.NoError(t, err)
	jm := testmail.StartJMAP(t)
	smtpAddr, inbox := testmail.StartSMTP(t)
	inbox.SetPassword("test-smtp-password")
	u, err := url.Parse(jm.URL())
	require.NoError(t, err)
	jh, jp := splitAddr(t, u.Host)
	sh, sp := splitAddr(t, smtpAddr)
	in := AccountInput{Email: "alice@example.com", Username: "alice", Password: "secret", SendPassword: "test-smtp-password",
		Receiving: Server{Protocol: auth.JMAP, Host: jh, Port: jp, Security: SecurityNone, Auth: AuthAPIToken},
		Sending:   Server{Host: sh, Port: sp, Security: SecurityNone}}
	jm.Redirect("/jmap/eventsource", "http://127.0.0.1:1/elsewhere")
	_, err = s.AddAccount(bg, in)
	require.NoError(t, err)
	waitSignal(t, synced, "a background sync", 10*time.Second)
}

// The worker polls as often as the receiving backend declares.
func TestWorkerPollsWithoutIdle(t *testing.T) {
	setFor(t, &imapbackend.PollInterval, 200*time.Millisecond)
	e, ch := newWorkerEnv(t, testmail.WithoutIdle())
	e.put(t, "INBOX", msg("p@x"))
	waitEvent(t, ch, events.MessageReceived, 5*time.Second)
}

// A server change wakes a sync of only the folders Watch says changed: new
// mail in INBOX does not pull the other folders, the next full round does.
func TestWorkerWakeSyncsOnlyWhatChanged(t *testing.T) {
	e, ch := newWorkerEnv(t)
	e.put(t, "Archive", msg("arch@x"))
	e.put(t, "INBOX", msg("new@x"))
	ev := waitEvent(t, ch, events.MessageReceived, 5*time.Second)
	assert.Equal(t, []int64{e.idOf(t, "new@x")}, ev.MessageIDs)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'arch@x'"), "Archive waits for a full round")
}

// INBOX mail arriving more often than idleMax does not put off the full
// round: rounds of INBOX alone keep the deadline the last full round set.
func TestWorkerInboxWakesKeepFullDeadline(t *testing.T) {
	setFor(t, &idleMax, 500*time.Millisecond)
	e, _ := newWorkerEnv(t)
	e.put(t, "Archive", msg("arch@x"))
	for i := 0; i < 40; i++ {
		e.put(t, "INBOX", msg(fmt.Sprintf("in%d@x", i)))
		if e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'arch@x'") > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("Archive never synced while INBOX kept changing")
}

func TestWorkerFullRoundFindsOtherFolders(t *testing.T) {
	setFor(t, &idleMax, 200*time.Millisecond)
	e, ch := newWorkerEnv(t)
	e.put(t, "Archive", msg("arch@x"))
	waitEvent(t, ch, events.MessageReceived, 5*time.Second)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'arch@x' AND "+shownCol+" = ?", e.folderID(t, "Archive")))
}

func TestWorkerDeliversSend(t *testing.T) {
	e, _ := newWorkerEnv(t)
	mid := e.sendNew(t)
	require.Eventually(t, func() bool { return len(e.smtp.Messages()) == 1 }, 5*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		return e.count(t, "SELECT count(*) FROM outbox WHERE message_id_hdr = ? AND state = 'done'", mid) == 1
	}, 5*time.Second, 20*time.Millisecond)
}

// A send's undo window and a permanent delete's each wake the worker at their
// own time: neither puts off the other.
func TestWorkerKeepsSendAndPurgeTimes(t *testing.T) {
	e, ch := newWorkerEnv(t)
	e.put(t, "Trash", msg("bin@x"))
	e.sync(t)
	// change makes a local change and waits for the worker's round after it, so
	// the clock moves only once that round set its times.
	change := func(f func() error) {
		t.Helper()
		for len(ch) > 0 {
			<-ch
		}
		require.NoError(t, f())
		waitEvent(t, ch, events.SyncFinished, 5*time.Second)
	}
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"bob@example.com"}, "hello", "<p>hi</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	change(func() error { return e.s.Send(bg, d.ID) })
	e.clock.Advance(UndoSendWindow / 2)
	change(func() error { return e.s.DeleteForever(bg, []int64{e.idOf(t, "bin@x")}) }) // due after the send
	e.clock.Advance(UndoSendWindow / 2)
	require.Eventually(t, func() bool { return len(e.smtp.Messages()) == 1 }, 5*time.Second, 20*time.Millisecond,
		"the send goes when its window ends, not the purge's")
	assert.Equal(t, []string{"bin@x"}, e.onServer(t, "Trash"), "still in its undo window")
	e.clock.Advance(UndoPurgeWindow - UndoSendWindow/2)
	require.Eventually(t, func() bool { return len(e.onServer(t, "Trash")) == 0 }, 5*time.Second, 20*time.Millisecond,
		"the purge goes when its window ends, with no sync asked for")
}

func TestLoginClearsReauthSetAfterDialReadStatus(t *testing.T) {
	e := newSyncEnv(t) // no worker: the hook below is only called by this test's SyncNow
	setFor(t, &afterAccountRead, func(id int64) {
		_, err := e.s.db.Execute(bg, "UPDATE accounts SET status = 'reauth_required' WHERE id = ?", id)
		require.NoError(t, err)
	})
	e.put(t, "INBOX", msg("f@x")) // something to FETCH
	e.im.DropNextFetch()          // LOGIN succeeds, the sync then fails, so only the LOGIN can clear it
	require.Error(t, e.s.SyncNow(bg, e.acc.ID))
	a, err := e.s.account(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, "ok", a.Status)
}

// IMAP accepts the password but SMTP refuses it: only the outbox pauses. The
// worker keeps syncing mail without SMTP logins, the message waits unharmed,
// and only an SMTP login on an explicit SyncNow clears it.
func TestSMTPAuthFailurePausesOnlyOutbox(t *testing.T) {
	e, ch := newWorkerEnv(t)
	e.smtp.RejectAuth(true)
	base := e.smtp.AuthAttempts()
	e.sendNew(t) // wakes the worker
	ev := waitEvent(t, ch, events.SyncFailed, 5*time.Second)
	assert.Contains(t, ev.Error, "authentication failed")
	acc, err := e.s.account(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, "reauth_required", acc.Status, "the user is asked for the password")
	assert.Equal(t, "auth_rejected", acc.StatusDetail)
	r := e.rows(t, "SELECT state, attempts FROM outbox")
	assert.Equal(t, []any{"queued", int64(0)}, r[0], "the item is not charged for the login")

	for i := range 3 {
		e.sendNew(t)                                 // wakes the worker for a round
		workerResumed(t, e, fmt.Sprintf("m%d@x", i)) // mail still arrives in the background
	}
	assert.Equal(t, 1, e.smtp.AuthAttempts()-base, "one SMTP login across the rounds")
	select {
	case <-e.parked:
		t.Fatal("an SMTP-only failure parked the worker")
	default:
	}

	assert.ErrorIs(t, e.s.SyncNow(bg, e.acc.ID), backend.ErrAuthFailed)
	assert.Equal(t, 2, e.smtp.AuthAttempts()-base, "an explicit sync tries SMTP once")
	assert.Empty(t, e.smtp.Messages())

	e.smtp.RejectAuth(false)
	require.NoError(t, e.s.SyncNow(bg, e.acc.ID))
	acc, err = e.s.account(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, "ok", acc.Status)
	assert.Empty(t, acc.StatusDetail)
	assert.Len(t, e.smtp.Messages(), 4)
}

// TestSyncNowDoesNotTriggerDuplicateWorkerSync: a SyncNow while the worker idles
// runs one sync, not a second one from the worker, and the worker still picks up new mail.
func TestSyncNowDoesNotTriggerDuplicateWorkerSync(t *testing.T) {
	e, ch := newWorkerEnv(t)

	syncStarted := make(chan struct{}, 10)
	syncFinished := make(chan struct{}, 10)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					return
				}
				switch ev.Type {
				case events.SyncStarted:
					syncStarted <- struct{}{}
				case events.SyncFinished:
					syncFinished <- struct{}{}
				}
			case <-done:
				return
			}
		}
	}()

	// Execute manual SyncNow
	require.NoError(t, e.s.SyncNow(bg, e.acc.ID))
	waitSignal(t, syncStarted, "SyncNow SyncStarted", 5*time.Second)
	waitSignal(t, syncFinished, "SyncNow SyncFinished", 5*time.Second)

	// Ensure no second SyncStarted fires from an unneeded worker wake
	select {
	case <-syncStarted:
		t.Fatal("unexpected duplicate SyncStarted fired after SyncNow")
	case <-time.After(250 * time.Millisecond):
	}

	// Verify worker remains functional for real incoming server events
	e.put(t, "INBOX", msg("after-syncnow@x"))
	waitSignal(t, syncStarted, "worker handles new incoming mail", 5*time.Second)
	waitSignal(t, syncFinished, "worker finished incoming mail sync", 5*time.Second)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'after-syncnow@x'"))
}

// TestSyncNowConcurrentWithIncomingMail: a SyncNow racing new mail on the server
// loses no message.
func TestSyncNowConcurrentWithIncomingMail(t *testing.T) {
	e, _ := newWorkerEnv(t)

	unlock, err := e.s.lockAccount(bg, e.acc.ID)
	require.NoError(t, err)

	syncNowDone := make(chan error, 1)
	go func() {
		syncNowDone <- e.s.SyncNow(bg, e.acc.ID)
	}()

	waitSignal(t, e.lockWait, "SyncNow waiting for lock", 5*time.Second)

	e.put(t, "INBOX", msg("concurrent@x"))

	unlock()

	require.NoError(t, <-syncNowDone)

	workerResumed(t, e, "concurrent@x")
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'concurrent@x'"))
}

// A server that keeps reporting changes ends IDLE as soon as it starts. Rounds
// then back off as failures do instead of running back to back (#453).
func TestWorkerPacesServerChatter(t *testing.T) {
	e, ch := newWorkerEnv(t)
	e.put(t, "INBOX", msg("c@x"))
	waitEvent(t, ch, events.MessageReceived, 5*time.Second)
	c := e.dial(t)
	_, err := c.Select("INBOX", nil).Wait()
	require.NoError(t, err)
	collect(ch)
	var all imap.UIDSet
	all.AddRange(1, 0)
	deadline := time.Now().Add(time.Second)
	for i := 0; time.Now().Before(deadline); i++ { // a flag change every 5ms
		op := imap.StoreFlagsAdd
		if i%2 == 1 {
			op = imap.StoreFlagsDel
		}
		require.NoError(t, c.Store(all, &imap.StoreFlags{Op: op, Silent: true, Flags: []imap.Flag{imap.FlagFlagged}}, nil).Close())
		time.Sleep(5 * time.Millisecond)
	}
	// backoff 20ms doubling to 200ms: about 8 rounds in the second, not one per change
	assert.LessOrEqual(t, len(ofType(collect(ch), events.SyncStarted)), 12)

	// A local change still goes out at once.
	require.NoError(t, e.s.SetFlags(bg, []int64{e.idOf(t, "c@x")}, []string{"\\Seen"}, nil))
	require.Eventually(t, func() bool {
		got := e.onServer(t, "INBOX")
		return len(got) == 1 && strings.Contains(got[0], "\\Seen")
	}, 5*time.Second, 20*time.Millisecond)
}
