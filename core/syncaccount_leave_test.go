package core

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/stretchr/testify/require"
)

// What waits in the outbox of a device that leaves the account is sent once:
// by that device when it told the others, and else by who the user says.
func TestSyncAccountLeaveWithOutbox(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "text")
	settle(ds...)
	mac.send(mac.draft("hello"))
	settle(ds...)
	require.Equal(t, "mac", phone.draft("hello").SendingFrom)
	require.NoError(t, mac.s.LeaveSyncAccount(bg))
	phone.sync()
	require.Empty(t, phone.drafts(), "the mac sends it")
	mac.post()
	require.Len(t, e.inbox.Messages(), 1)

	// Out of reach, it cannot tell them.
	inv, err := phone.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	mac.join(inv.URL, inv.Key)
	settle(ds...)
	mac.write("again", "text")
	mac.write("mine", "text")
	settle(ds...)
	mac.send(mac.draft("again"))
	settle(ds...)
	mac.net.cut(true)
	mac.write("never shared", "text")
	mac.send(mac.draft("never shared"))
	require.NoError(t, mac.s.LeaveSyncAccount(bg))
	mac.post()
	require.Len(t, e.inbox.Messages(), 2, "nobody else ever had that one")
	l := mac.outbox()
	require.Len(t, l, 1)
	require.Equal(t, "failed", l[0].State)
	require.Equal(t, OutboxUnconfirmed, l[0].Failure.Reason)
	require.NoError(t, mac.s.ResolveOutbox(bg, l[0].ID, "resend"))
	require.NoError(t, mac.s.SyncNow(bg, mac.acc.ID))
	require.Len(t, e.inbox.Messages(), 3)
	require.Len(t, mac.drafts(), 1, "it keeps the rest")
}

// A device that leaves tells of a draft that the others have, also when it
// never heard that they do.
func TestSyncAccountLeaveUnheard(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("hello", "text")
	settle(ds...)
	phone.edit(phone.draft("hello"), "<p>text, and more</p>")
	require.NoError(t, mac.s.DeleteDraft(bg, mac.draft("hello").ID))
	mac.sync()
	phone.net.fault = func(r *http.Request) (bool, bool) { return r.URL.Path == "/v1/records", false }
	require.ErrorIs(t, phone.s.SyncAccountNow(bg), ErrSyncAccountUnreachable)
	phone.net.fault = nil
	mac.sync()
	require.Contains(t, mac.draft("hello").HTML, "more", "it came back")
	phone.send(phone.draft("hello"))
	require.NoError(t, phone.s.LeaveSyncAccount(bg))
	mac.sync()
	require.Empty(t, mac.drafts())
	phone.post()
	require.Len(t, e.inbox.Messages(), 1)
}

// A device that was removed sends nothing that the others may send.
func TestSyncAccountRemovedWithOutbox(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	phone.write("hello", "text")
	settle(ds...)
	phone.send(phone.draft("hello"))
	settle(ds...)
	l, err := mac.s.ListSyncDevices(bg)
	require.NoError(t, err)
	require.NoError(t, mac.s.RemoveSyncDevice(bg, l[1].ID))
	phone.post()
	require.Empty(t, e.inbox.Messages())
	require.Equal(t, OutboxUnconfirmed, phone.outbox()[0].Failure.Reason)
	settle(mac)
	held := mac.draft("hello")
	require.Equal(t, "phone", held.SendingFrom)
	require.NoError(t, mac.s.TakeDraftBack(bg, held.ID))
	mac.send(mac.draft("hello"))
	mac.post()
	require.Len(t, e.inbox.Messages(), 1)
}

// A device that comes back brings what it had: the drafts that are still the
// same meet, and one that changed meanwhile stays beside the other.
func TestSyncAccountComesBack(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	dr := mac.write("same", "text")
	file := filepath.Join(t.TempDir(), "plan.txt")
	require.NoError(t, os.WriteFile(file, []byte("the plan"), 0o600))
	_, err := mac.s.AddAttachment(bg, dr.ID, file, false)
	require.NoError(t, err)
	for range 2 {
		mac.write("twice", "text") // two that are alike are two
	}
	mac.write("changed", "text")
	settle(ds...)
	require.NoError(t, phone.s.LeaveSyncAccount(bg))
	same := phone.draft("same").ID
	phone.edit(phone.draft("changed"), "<p>text of the phone</p>")
	inv, err := mac.s.InviteSyncDevice(bg, false)
	require.NoError(t, err)
	phone.join(inv.URL, inv.Key)
	settle(ds...)
	for _, d := range ds {
		subjects := map[string]int{}
		for _, dr := range d.drafts() {
			subjects[dr.Subject]++
		}
		require.Equal(t, map[string]int{"same": 1, "twice": 2, "changed": 2}, subjects, d.name)
	}
	require.Equal(t, same, phone.draft("same").ID, "the one it had, which a window may show")
	require.Len(t, phone.draft("same").Attachments, 1)
	phone.edit(phone.draft("same"), "<p>and on it goes</p>")
	settle(ds...)
	require.Contains(t, mac.draft("same").HTML, "goes")
	require.Equal(t, dr.ID, mac.draft("same").ID)
}

// An answer from the account that this device was in before says nothing
// about the one it is in now.
func TestSyncAccountLateAnswer(t *testing.T) {
	e := newAccountTest(t)
	mac := e.devices(t, "mac")[0]
	old := mac.s.syncDevice()
	require.NoError(t, mac.s.LeaveSyncAccount(bg))
	require.NoError(t, e.server.store.Reset(bg)) // nobody has its keys any more
	mac.join(e.server.url, e.server.key(t))
	mac.s.syncFailed(bg, old, ErrSyncAccountRevoked)
	mac.sync()
	mac.s.syncFailed(bg, mac.s.syncDevice(), ErrSyncAccountRevoked)
	require.ErrorIs(t, mac.s.SyncAccountNow(bg), ErrSyncAccountOff)
}

// A keychain that does not open when Godwit starts is no account that ended.
func TestSyncAccountKeychain(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	phone := ds[1]
	require.NoError(t, phone.s.Close())
	user, get := phone.s.syncAccountUser(), keyringGet
	locked := true
	setFor(t, &keyringGet, func(service, u string) (string, error) {
		if locked && u == user {
			return "", errors.New("locked")
		}
		return get(service, u)
	})
	phone.start()
	a, err := phone.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.True(t, a.On)
	require.ErrorIs(t, phone.s.SyncAccountNow(bg), ErrSyncAccountUnreachable)
	locked = false
	phone.sync()

	// One that lost the keys has to join again, and says so.
	require.NoError(t, phone.s.Close())
	require.NoError(t, deleteSecret(user))
	phone.start()
	a, err = phone.s.GetSyncAccount(bg)
	require.NoError(t, err)
	require.False(t, a.On)
	require.Equal(t, SyncProblemRevoked, a.Problem)
}

// A reply that came before the mail it answers finds it later.
func TestSyncAccountAnswerArrives(t *testing.T) {
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	_, err := e.im.User.Append("INBOX", strings.NewReader("From: bob@example.com\r\nTo: "+testEmail+"\r\nSubject: boats\r\nMessage-ID: <boats@example.com>\r\nDate: Mon, 02 Nov 2026 10:00:00 +0000\r\n\r\nhow many?\r\n"), &imap.AppendOptions{})
	require.NoError(t, err)
	require.NoError(t, mac.s.SyncNow(bg, mac.acc.ID))
	rows, err := mac.s.db.Query(bg, "SELECT id FROM messages")
	require.NoError(t, err)
	answer, err := mac.s.NewDraft(bg, mac.acc.ID, "reply", rows.Values[0][0].(int64))
	require.NoError(t, err)
	mac.edit(answer, "<p>three</p>"+answer.HTML)
	settle(ds...)
	require.Zero(t, phone.drafts()[0].SourceMessageID)
	require.NoError(t, phone.s.SyncNow(bg, phone.acc.ID))
	asked := phone.net.asked
	phone.sync()
	dr := phone.drafts()[0]
	require.NotZero(t, dr.SourceMessageID)
	require.Equal(t, asked+1, phone.net.asked, "which is no change to tell")
	phone.send(dr)
	phone.post()
	require.Contains(t, string(e.inbox.Messages()[0].Data), "In-Reply-To: <boats@example.com>")
}

// One record that the server would not take holds up no other.
func TestSyncAccountTooLarge(t *testing.T) {
	setFor(t, &maxSyncRecord, 20_000)
	e := newAccountTest(t)
	ds := e.devices(t, "mac", "phone")
	mac, phone := ds[0], ds[1]
	mac.write("large", strings.Repeat("word ", 5000))
	mac.write("small", "text")
	settle(ds...)
	require.Len(t, phone.drafts(), 1)
	mac.send(mac.draft("large"))
	mac.post()
	require.Len(t, e.inbox.Messages(), 1, "nobody else has it")
	mac.write("large", strings.Repeat("word ", 5000))
	mac.edit(mac.draft("large"), "<p>short now</p>")
	settle(ds...)
	require.Len(t, phone.drafts(), 2)
}

// A poor line gets through as long as the answer begins in time.
func TestSyncAccountSlowLine(t *testing.T) {
	var silent atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if silent.Load() {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,`))
		_ = http.NewResponseController(w).Flush()
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`"service":"godwit-sync"}`))
	}))
	defer srv.Close()
	v := &syncServer{url: srv.URL, client: srv.Client()}
	_, err := v.do(bg, 100*time.Millisecond, http.MethodGet, "/", nil, syncAnswerMax)
	require.NoError(t, err)
	setFor(t, &syncBodyTimeout, 50*time.Millisecond)
	_, err = v.do(bg, 100*time.Millisecond, http.MethodGet, "/", nil, syncAnswerMax)
	require.ErrorIs(t, err, ErrSyncAccountUnreachable, "one that stops on the way")
	silent.Store(true)
	_, err = v.do(bg, 100*time.Millisecond, http.MethodGet, "/", nil, syncAnswerMax)
	require.ErrorIs(t, err, ErrSyncAccountUnreachable)
}

// A draft that another device deletes while this one lists them is not there,
// and no error.
func TestListDraftsWhileDeleted(t *testing.T) {
	d := newAccountTest(t).device(t, "mac")
	for range 60 {
		d.write("draft", "text")
	}
	l := d.drafts()
	done := make(chan error, 1)
	go func() {
		for _, dr := range l {
			if err := d.s.DeleteDraft(bg, dr.ID); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		_, err := d.s.ListDrafts(bg, d.acc.ID)
		require.NoError(t, err)
		n, cursor := 0, ""
		for range 100 {
			page, err := d.s.ListDraftsPage(bg, d.acc.ID, cursor, 7)
			require.NoError(t, err)
			n += len(page.Drafts)
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		require.Empty(t, cursor)
		require.LessOrEqual(t, n, 60)
		select {
		case err := <-done:
			require.NoError(t, err)
			require.Empty(t, d.drafts())
			return
		default:
		}
	}
}
