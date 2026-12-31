package core

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
)

// fresh is a mail dated now, as one that just arrived.
func fresh(id string) string {
	return eml(id, "bob@example.com", "alice@example.com", "s "+id, time.Now().UTC().Format(time.RFC1123Z), "body "+id)
}

// follows waits until the worker's round has the account's live folders watched.
func (e *workerEnv) follows(t *testing.T, folder string) {
	t.Helper()
	e.put(t, folder, fresh("first@"+folder))
	e.s.wakeWorker(e.acc.ID) // a full round
	require.Eventually(t, func() bool {
		return e.count(t, "SELECT count(*) FROM messages WHERE message_id = ?", "first@"+folder) == 1
	}, 5*time.Second, 10*time.Millisecond)
	refs, err := e.s.liveFolderRefs(bg, e.acc.ID)
	require.NoError(t, err)
	require.Equal(t, []backend.FolderRef{backend.FolderRef(folder)}, refs)
}

func (e *workerEnv) arrives(t *testing.T, folder, id string) {
	t.Helper()
	e.put(t, folder, fresh(id))
	require.Eventually(t, func() bool {
		return e.count(t, "SELECT count(*) FROM events_log e JOIN messages m ON m.id = e.message_id WHERE e.type = 'message.received' AND m.message_id = ?", id) == 1
	}, 5*time.Second, 10*time.Millisecond, "%s did not arrive in %s", id, folder)
}

// Mail a filter files in a folder of the user's own arrives at once, as the
// inbox's does, not at the next full round (idleMax, five minutes).
func TestWorkerFollowsLiveFolder(t *testing.T) {
	e, _ := newWorkerEnv(t)
	require.NoError(t, e.im.User.Create("Lists", nil))
	e.follows(t, "Lists")
	for i := range 3 {
		e.arrives(t, "Lists", fmt.Sprintf("list%d@x", i))
		e.arrives(t, "INBOX", fmt.Sprintf("in%d@x", i))
	}
}

// A wake from a live folder syncs that folder, not every one.
func TestWorkerLiveFolderSyncsAlone(t *testing.T) {
	e, _ := newWorkerEnv(t)
	require.NoError(t, e.im.User.Create("Lists", nil))
	e.follows(t, "Lists")
	e.arrives(t, "Lists", "settled@x")
	e.put(t, "Archive", msg("arch@x"))
	e.arrives(t, "Lists", "list@x")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'arch@x'"), "Archive waits for a full round")
}

// A live folder's watch that lost its connection dials again on its own.
func TestLiveFolderDialsAgain(t *testing.T) {
	setFor(t, &liveRetryMin, 20*time.Millisecond)
	e, _ := newWorkerEnv(t)
	require.NoError(t, e.im.User.Create("Lists", nil))
	e.follows(t, "Lists")
	e.arrives(t, "Lists", "before@x")
	e.im.Stop()
	e.im.Restart()
	e.arrives(t, "Lists", "after@x")
}

// An account that polls watches no folder.
func TestLiveFoldersClose(t *testing.T) {
	e, ch := newWorkerEnv(t)
	require.NoError(t, e.im.User.Create("Lists", nil))
	e.follows(t, "Lists")
	e.arrives(t, "Lists", "list@x")
	collect(ch)
	every := 15
	_, err := e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{IMAPPollMinutes: &every})
	require.NoError(t, err)
	waitEvent(t, ch, events.SyncFinished, 5*time.Second)
	for n := int64(-1); n != e.im.Logins(); time.Sleep(200 * time.Millisecond) { // the rounds the change set off
		n = e.im.Logins()
	}
	e.put(t, "Lists", fresh("later@x"))
	time.Sleep(300 * time.Millisecond)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'later@x'"))
}

func TestLiveFolderRefs(t *testing.T) {
	e := newSyncEnv(t)
	for _, f := range []string{"Lists", "Busy", "Old", "Late", "Copy", "Junk", "[Gmail]/Important", "A", "B", "C"} {
		require.NoError(t, e.im.User.Create(f, nil))
	}
	e.sync(t)
	now := time.Now().Unix()
	at := func(folder, role string, n int, date, entered int64, inbox bool) {
		t.Helper()
		id := e.folderID(t, folder)
		e.rows(t, "UPDATE folders SET role = ? WHERE id = ?", role, id)
		for i := range n {
			mid := fmt.Sprintf("%s-%d@x", folder, i)
			e.rows(t, "INSERT INTO threads(account_id) VALUES (?)", e.acc.ID)
			e.rows(t, `INSERT INTO messages(account_id, thread_id, message_id, date) SELECT ?, max(id), ?, ? FROM threads`, e.acc.ID, mid, date)
			e.rows(t, `INSERT INTO message_locations(message_id, folder_id, shown, server_ref, entered_at, date) VALUES (?, ?, ?, ?, ?, ?)`,
				e.idOf(t, mid), id, 1, mid, entered, date)
			if inbox {
				e.rows(t, `INSERT INTO message_locations(message_id, folder_id, shown, server_ref, entered_at, date) VALUES (?, ?, ?, ?, ?, ?)`,
					e.idOf(t, mid), e.folderID(t, "INBOX"), 0, mid, entered, date)
			}
		}
	}
	long := int64((liveFolderDays + 1) * 86400)
	at("Lists", "", 2, now-60, now, false)
	at("Busy", "", 5, now-60, now, false)
	at("Junk", "junk", 3, now-60, now, false)
	at("Old", "", 9, now-long, now-long, false)        // no mail for months
	at("Late", "", 9, now-10*86400, now, false)        // an import
	at("Copy", "", 9, now-60, now, true)               // in the inbox too
	at("Archive", "archive", 9, now-60, now, false)    // mail the user moved
	at("[Gmail]/Important", "", 9, now-60, now, false) // a mark on mail elsewhere
	at("A", "", 1, now-60, now, false)
	at("B", "", 1, now-60, now, false) // one too many
	got, err := e.s.liveFolderRefs(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, []backend.FolderRef{"Busy", "Junk", "Lists", "A"}, got)
	assert.False(t, slices.Contains(got, "INBOX"))
}
