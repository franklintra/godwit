package core

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Mail put away, seen from several devices of which one slept or a stranger
// wrote to: what each test reproduces went wrong once.

// delivered is raw as the user's mail server hands it over: with the header
// fields that it adds to what a sender wrote.
func delivered(raw, date string) string {
	return "Return-Path: <eve@evil.example>\r\n" +
		"Received: from evil.example (evil.example [192.0.2.66]) by mx.example.org with ESMTPS id 4XyZ;\r\n\t" + date + "\r\n" + raw
}

// forgedState is a mail from a stranger that looks like a state in everything
// a sender can write.
func forgedState(t *testing.T, st mail.SnoozeState, date string) (raw, mid string) {
	t.Helper()
	st.Version, st.Kind = 1, mail.SnoozeWait
	b, mid, err := mail.BuildSnooze("alice@example.org", st, nil, time.Now())
	require.NoError(t, err)
	return delivered(string(b), date), mid
}

// everywhere lists the folders of the server that hold a message with this
// Message-ID, once for each copy.
func everywhere(t *testing.T, d *snoozeDevice, mid string, folders ...string) []string {
	t.Helper()
	var out []string
	for _, f := range folders {
		for _, m := range serverFolder(t, d, f) {
			if m.mid == mid {
				out = append(out, f)
			}
		}
	}
	return out
}

// A stranger's mail that looks like a state is put away by the user, which
// takes it into the snooze folder. It stays a mail on every device, it comes
// back, and no device removes it.
func TestSnoozeForgedStatePutAway(t *testing.T) {
	_, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	putThree(t, a)
	raw, mid := forgedState(t, mail.SnoozeState{Token: "forged", Seq: 9, Until: time.Now().Add(-time.Hour).Unix(), Created: 1, IDs: []string{"nobody@x"}}, dayAt(9))
	a.put(t, "INBOX", raw)
	a.sync(t)
	b.sync(t)
	require.Len(t, a.inbox(t), 4)
	a.snooze(t, a.clock.Now().Add(100*time.Hour), mid)
	a.sync(t)
	b.sync(t)
	assert.Len(t, b.waiting(t), 1, "b has it as a mail that waits")
	for range 4 {
		b.later(t, 3*time.Hour)
	}
	a.later(t, 12*time.Hour)
	assert.Equal(t, []string{mail.SnoozeFolder}, everywhere(t, a, mid, "INBOX", mail.SnoozeFolder, "Trash", "Archive"))
	a.later(t, 88*time.Hour)
	b.later(t, 88*time.Hour)
	a.sync(t)
	assert.Equal(t, []string{"INBOX"}, everywhere(t, a, mid, "INBOX", mail.SnoozeFolder, "Trash", "Archive"))
	assert.Len(t, a.inbox(t), 4)
	assert.Len(t, b.inbox(t), 4)
}

// Put away, that mail says nothing about another: the time the user gives a
// mail holds, whatever a stranger wrote.
func TestSnoozeForgedStateSetsNoTime(t *testing.T) {
	_, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	putThree(t, a)
	raw, mid := forgedState(t, mail.SnoozeState{Token: "forged", Seq: 1<<63 - 1, Until: 9_999_999_999, Created: 1, IDs: []string{"old@x"}}, dayAt(9))
	a.put(t, "INBOX", raw)
	a.sync(t)
	b.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), mid)
	a.sync(t)
	b.sync(t)
	b.snooze(t, b.clock.Now().Add(time.Hour), "old@x")
	b.sync(t)
	b.later(t, 2*time.Hour)
	b.later(t, 72*time.Hour)
	assert.Equal(t, []string{"INBOX"}, everywhere(t, b, "old@x", "INBOX", mail.SnoozeFolder), "b alone brings it back")
	a.later(t, 74*time.Hour)
	assert.Len(t, a.inbox(t), 4)
	assert.Len(t, b.inbox(t), 4)
	assert.Empty(t, b.waiting(t))
	assert.Equal(t, []string{"INBOX"}, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder))
}

// Outside the snooze folder too: such a mail shows where it is, and the mail it
// names is announced when it comes.
func TestSnoozeForgedStateElsewhere(t *testing.T) {
	_, ds := newDevices(t, 1)
	a := ds[0]
	putThree(t, a)
	a.sync(t)
	raw, mid := forgedState(t, mail.SnoozeState{Token: "forged", Seq: 9, Until: 1, Created: time.Now().Add(time.Hour).Unix(), IDs: []string{"soon@x"}}, dayAt(9))
	a.put(t, "Archive", raw)
	a.sync(t)
	assert.Equal(t, 1, a.count(t, "SELECT count(*) FROM messages WHERE message_id = ?", mid))
	a.put(t, "INBOX", eml("soon@x", "eve@evil.example", "alice@example.org", "soon", dayAt(10), "x"))
	a.put(t, "INBOX", eml("other@x", "bob@example.com", "alice@example.org", "other", dayAt(10), "x"))
	a.sync(t)
	assert.Equal(t, 2, a.count(t, "SELECT count(*) FROM events_log WHERE type = 'message.received' AND subject IN ('soon', 'other')"))
}

// A sender who knows the Message-ID of a mail put away, his own, sends
// another mail with it. That one is new: it is announced, and rules see it.
func TestSnoozeSameMessageIDIsNews(t *testing.T) {
	_, ds := newDevices(t, 1)
	a := ds[0]
	putThree(t, a)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	a.later(t, time.Hour)
	later := time.Now().Add(3 * time.Hour).Format(time.RFC1123Z)
	a.put(t, "INBOX", delivered(eml("old@x", "Bob <bob@example.com>", "alice@example.org", "the second", later, "x"), later))
	a.sync(t)
	assert.Equal(t, 1, a.count(t, "SELECT count(*) FROM events_log WHERE type = 'message.received' AND subject = 'the second'"))
}

// Without MOVE, a device takes a mail that is in the inbox too for a copy that
// another device left there, and removes the one that waits. A stranger's
// mail with the same Message-ID and size is no such copy.
func TestSnoozeReturnKeepsAnotherMail(t *testing.T) {
	_, ds := newDevices(t, 1, testmail.WithoutMove())
	a := ds[0]
	a.put(t, "INBOX", eml("old@x", "Bob <bob@example.com>", "alice@example.org", "mine", dayAt(5), "the real one"))
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	a.put(t, "INBOX", eml("old@x", "Eve <eve@example.com>", "alice@example.org", "evil", dayAt(6), "not that one"))
	a.later(t, time.Hour)
	a.sync(t)
	assert.ElementsMatch(t, []string{"mine", "evil"}, titles(serverFolder(t, a, "INBOX")))
}

// Without MOVE, a device stops while it puts a mail away: the mail waits
// already, and the one in the inbox is flagged as deleted, or not yet. Its time
// comes, another device brings it back, and the first goes on. None waits. One
// is left, or two when the first could not know what became of its copy.
func TestSnoozeReturnAfterCutMove(t *testing.T) {
	for name, cut := range map[string]func(*testmail.IMAP){
		"at the expunge": func(im *testmail.IMAP) { im.DropOnNextUIDExpunge() },
		"after the copy": func(im *testmail.IMAP) { im.DropAfterNextCopy() },
	} {
		for _, goesOn := range []bool{false, true} {
			t.Run(name+map[bool]string{false: " for good", true: ""}[goesOn], func(t *testing.T) {
				im, ds := newDevices(t, 2, testmail.WithoutMove())
				a, b := ds[0], ds[1]
				putThree(t, a)
				a.sync(t)
				b.sync(t)
				a.snooze(t, a.clock.Now().Add(time.Hour), "new@x")
				a.sync(t)
				cut(im)
				a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
				require.Error(t, a.s.SyncNow(bg, a.acc.ID))
				stays := func() (out []string) {
					for _, f := range []string{"INBOX", mail.SnoozeFolder} {
						for _, m := range serverFolder(t, b, f) {
							if m.mid == "old@x" && !slices.Contains(m.flags, imap.FlagDeleted) {
								out = append(out, f)
							}
						}
					}
					return out
				}
				for range 3 {
					b.later(t, time.Hour)
					require.NotEmpty(t, stays())
				}
				assert.Equal(t, []string{"INBOX"}, stays())
				assert.Contains(t, b.inbox(t), "old")
				if !goesOn {
					return
				}
				a.clock.Advance(3 * time.Hour)
				for range 3 {
					a.sync(t)
					require.NotEmpty(t, stays())
					b.sync(t)
				}
				want := []string{"INBOX"}
				if name == "at the expunge" {
					want = append(want, "INBOX")
				}
				assert.Equal(t, want, everywhere(t, b, "old@x", "INBOX", mail.SnoozeFolder))
				assert.Equal(t, want, stays(), "none is flagged as deleted")
				for _, d := range ds {
					assert.Len(t, d.inbox(t), 3)
				}
				clean(t, a, b)
			})
		}
	}
}

// The user moves a mail that waits elsewhere, and that device stops between the
// copy and the removal. When its time comes, nothing tells the copy from one
// that he had there before: the mail is in the inbox too.
func TestSnoozeMovedHalfway(t *testing.T) {
	for role, folder := range map[string]string{"archive": "Archive", "trash": "Trash"} {
		t.Run(role, func(t *testing.T) {
			im, ds := newDevices(t, 2, testmail.WithoutMove())
			a, b := ds[0], ds[1]
			putThree(t, a)
			a.sync(t)
			a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
			a.sync(t)
			b.sync(t)
			require.NoError(t, a.s.MoveToRole(bg, []int64{a.idOf(t, "old@x")}, role))
			im.DropAfterNextCopy()
			require.Error(t, a.s.SyncNow(bg, a.acc.ID))
			require.Equal(t, []string{mail.SnoozeFolder, folder}, everywhere(t, b, "old@x", "INBOX", mail.SnoozeFolder, folder))
			for range 3 {
				b.later(t, time.Hour)
			}
			assert.Equal(t, []string{"INBOX", folder}, everywhere(t, b, "old@x", "INBOX", mail.SnoozeFolder, folder))
			a.later(t, 3*time.Hour)
			a.sync(t)
			b.sync(t)
			assert.Equal(t, []string{"INBOX", folder}, everywhere(t, b, "old@x", "INBOX", mail.SnoozeFolder, folder))
			for _, d := range ds {
				assert.Equal(t, []string{"old", "new", "mid"}, d.inbox(t))
			}
			clean(t, a, b)
		})
	}
}

// And his mail that looks like a device's claim stops no return and is not
// tidied away as an old one.
func TestSnoozeForgedClaim(t *testing.T) {
	_, ds := newDevices(t, 1, testmail.WithoutMove())
	a := ds[0]
	putThree(t, a)
	raw, mid, err := mail.BuildSnoozeClaim("alice@example.org", "old@x", map[string]string{"X-Godwit-Claim": "eve"}, time.Now())
	require.NoError(t, err)
	a.put(t, "INBOX", delivered(string(raw), dayAt(9)))
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(100*time.Hour), mid)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	a.later(t, time.Hour)
	a.sync(t)
	assert.Equal(t, []string{"INBOX"}, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder))
	assert.Equal(t, []string{mail.SnoozeFolder}, everywhere(t, a, mid, "INBOX", mail.SnoozeFolder))
}

// The user gives a mail another time on one device while the other sleeps.
// That one wakes up after the first time and brings nothing back.
func TestSnoozeSleeperLearnsFirst(t *testing.T) {
	for name, opts := range map[string][]testmail.Option{"move": nil, "copy delete": {testmail.WithoutMove()}, "gmail": {testmail.Gmail()}} {
		t.Run(name, func(t *testing.T) {
			im, ds := newDevices(t, 2, opts...)
			mac, phone := ds[0], ds[1]
			seen := []imap.Flag{imap.FlagSeen}
			if strings.HasPrefix(name, "gmail") {
				im.AppendInAllMail()
				im.AddGmail(eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "x"), seen, "INBOX", testmail.GmailAllMail)
			} else {
				mac.putFlagged(t, "INBOX", eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "x"), seen...)
			}
			mac.sync(t)
			phone.sync(t)
			mac.snooze(t, mac.clock.Now().Add(time.Hour), "old@x")
			mac.sync(t)
			phone.sync(t)
			mac.clock.Advance(30 * time.Minute)
			until := mac.clock.Now().Add(10 * time.Hour).Truncate(time.Second)
			mac.snooze(t, until, "old@x")
			mac.sync(t)

			phone.clock.Advance(2 * time.Hour)
			require.NoError(t, phone.s.returnSnoozes(bg, 0)) // its timer, before any connection
			assert.Equal(t, []string{"old"}, phone.inbox(t), "on time here, offline")
			phone.sync(t)
			mac.clock.Advance(90 * time.Minute)
			mac.sync(t)
			for _, d := range ds {
				assert.Empty(t, d.inbox(t))
				ts, err := d.s.Snoozed(bg)
				require.NoError(t, err)
				require.Len(t, ts, 1)
				assert.Equal(t, until.Unix(), ts[0].Until.Unix())
				assert.Equal(t, `\Seen`, store.Str(d.rows(t, "SELECT flags FROM messages WHERE message_id = 'old@x'")[0][0]), "as it was")
			}
			assert.Empty(t, serverFolder(t, mac, "INBOX"))

			phone.later(t, 10*time.Hour)
			mac.later(t, 10*time.Hour)
			phone.sync(t)
			for _, d := range ds {
				assert.Equal(t, []string{"old"}, d.inbox(t))
			}
			assert.Len(t, serverFolder(t, mac, "INBOX"), 1)
			clean(t, ds...)
		})
	}
}

// A device that wakes up long after the others brought a mail back changes
// nothing about it: the user has read it since, and perhaps archived it.
func TestSnoozeLateReturnKeepsRead(t *testing.T) {
	for _, gmail := range []bool{false, true} {
		for _, archived := range []bool{false, true} {
			t.Run(map[bool]string{false: "imap", true: "gmail"}[gmail]+map[bool]string{false: " inbox", true: " archived"}[archived], func(t *testing.T) {
				opts := []testmail.Option{}
				archive := "Archive"
				if gmail {
					opts, archive = append(opts, testmail.Gmail()), testmail.GmailAllMail
				}
				im, ds := newDevices(t, 2, opts...)
				mac, phone := ds[0], ds[1]
				raw := eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "x")
				if gmail {
					im.AppendInAllMail()
					im.AddGmail(raw, []imap.Flag{imap.FlagSeen}, "INBOX", testmail.GmailAllMail)
				} else {
					mac.putFlagged(t, "INBOX", raw, imap.FlagSeen)
				}
				mac.sync(t)
				phone.sync(t)
				id := phone.idOf(t, "old@x")
				mac.snooze(t, mac.clock.Now().Add(time.Hour), "old@x")
				mac.sync(t)
				phone.sync(t)
				id = phone.idOf(t, "old@x")

				mac.later(t, time.Hour)
				mac.sync(t)
				require.Equal(t, []string{"old"}, mac.inbox(t))
				require.NoError(t, mac.s.SetFlags(bg, []int64{mac.idOf(t, "old@x")}, []string{`\Seen`}, nil))
				if archived {
					require.NoError(t, mac.s.MoveToRole(bg, []int64{mac.idOf(t, "old@x")}, "archive"))
				}
				mac.sync(t)

				problems := failures(phone)
				phone.clock.Advance(5 * time.Hour)
				require.NoError(t, phone.s.returnSnoozes(bg, 0))
				phone.sync(t)
				phone.sync(t)
				mac.sync(t)
				where := "INBOX"
				if archived {
					where = archive
				}
				found := false
				for _, m := range serverFolder(t, mac, where) {
					if m.mid == "old@x" {
						found = true
						assert.Contains(t, m.flags, imap.FlagSeen, "still read")
					}
				}
				assert.True(t, found)
				for _, d := range ds {
					want := []string{"old"}
					if archived {
						want = []string{}
					}
					assert.Equal(t, want, d.inbox(t))
					assert.Empty(t, d.waiting(t))
					assert.Equal(t, `\Seen`, store.Str(d.rows(t, "SELECT flags FROM messages WHERE message_id = 'old@x'")[0][0]))
				}
				if !archived {
					assert.Equal(t, id, phone.idOf(t, "old@x"), "the same mail here")
				}
				assert.Empty(t, problems())
				clean(t, ds...)
			})
		}
	}
}

// The user deletes or renames the folder in another app, just after a
// connection was lost: the account goes on syncing, and the mail that had yet
// to move is in the inbox.
func TestSnoozeFolderGoneAfterCut(t *testing.T) {
	for name, opts := range map[string][]testmail.Option{"imap": nil, "copy delete": {testmail.WithoutMove()}, "gmail": {testmail.Gmail()}} {
		for _, renamed := range []bool{false, true} {
			t.Run(name+map[bool]string{false: " deleted", true: " renamed"}[renamed], func(t *testing.T) {
				im, ds := newDevices(t, 1, opts...)
				a := ds[0]
				add := func(s string, n int) {
					raw := eml(s+"@x", "Bob <bob@example.com>", "alice@example.org", s, dayAt(n), "x")
					if strings.HasPrefix(name, "gmail") {
						im.AddGmail(raw, nil, "INBOX", testmail.GmailAllMail)
						return
					}
					a.put(t, "INBOX", raw)
				}
				add("old", 5)
				add("mid", 6)
				a.sync(t)
				// The account is known to take states, and nothing waits.
				u := a.snooze(t, a.clock.Now().Add(time.Hour), "mid@x")
				a.sync(t)
				require.NoError(t, a.s.UndoSnooze(bg, u))
				a.sync(t)
				a.sync(t)

				a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
				im.StopAfterNextAppend()
				require.Error(t, a.s.SyncNow(bg, a.acc.ID))
				im.Restart()
				c := a.dial(t)
				if renamed {
					require.NoError(t, c.Rename(mail.SnoozeFolder, "Autre", nil).Wait())
				} else {
					require.NoError(t, c.Delete(mail.SnoozeFolder).Wait())
				}
				add("new", 7)
				a.sync(t)
				a.sync(t)
				assert.ElementsMatch(t, []string{"new", "mid", "old"}, a.inbox(t))
				assert.Empty(t, a.waiting(t))
				assert.Len(t, serverFolder(t, a, "INBOX"), 3)
				clean(t, a)

				// And it can be put away again.
				a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
				a.sync(t)
				assert.Equal(t, []string{"old"}, a.waiting(t))
				a.later(t, time.Hour)
				a.sync(t)
				assert.ElementsMatch(t, []string{"new", "mid", "old"}, a.inbox(t))
				clean(t, a)
			})
		}
	}
}

// On Gmail the mail of a deleted label stays in All Mail. One whose time came
// on this device gets back to the inbox all the same.
func TestSnoozeLabelGoneAtReturn(t *testing.T) {
	im, ds := newDevices(t, 1, testmail.Gmail())
	a := ds[0]
	im.AppendInAllMail()
	m := im.AddGmail(eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "x"), []imap.Flag{imap.FlagSeen}, "INBOX", testmail.GmailAllMail)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	require.Empty(t, serverFolder(t, a, "INBOX"))
	a.clock.Advance(time.Hour)
	require.NoError(t, a.s.returnSnoozes(bg, 0))
	m.Unlabel(mail.SnoozeFolder)
	require.NoError(t, a.dial(t).Delete(mail.SnoozeFolder).Wait())
	a.sync(t)
	a.sync(t)
	assert.Equal(t, []string{"old"}, a.inbox(t))
	assert.Equal(t, []string{"old"}, titles(serverFolder(t, a, "INBOX")))
	clean(t, a)
}

// A server that refuses the folder round after round holds up no other mail.
func TestSnoozeRefusalKeepsSyncing(t *testing.T) {
	im, ds := newDevices(t, 1)
	a := ds[0]
	putThree(t, a)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	im.RefuseSelect(mail.SnoozeFolder)
	a.clock.Advance(2 * time.Hour)
	require.NoError(t, a.s.returnSnoozes(bg, 0))
	a.put(t, "INBOX", eml("late@x", "Bob <bob@example.com>", "alice@example.org", "late", dayAt(9), "x"))
	_ = a.s.SyncNow(bg, a.acc.ID)
	assert.Contains(t, a.inbox(t), "late")
	im.RefuseSelect("")
	a.sync(t)
	a.sync(t)
	assert.Len(t, serverFolder(t, a, "INBOX"), 4)
	clean(t, a)
}

// Taking an Unsnooze back puts away what waited, as it was, and nothing else.
func TestUndoUnsnooze(t *testing.T) {
	for _, sent := range []bool{false, true} {
		t.Run(map[bool]string{false: "before the server knew", true: "after"}[sent], func(t *testing.T) {
			_, ds := newDevices(t, 2)
			a, b := ds[0], ds[1]
			putThree(t, a)
			a.sync(t)
			require.NoError(t, a.s.SetFlags(bg, []int64{a.idOf(t, "old@x")}, []string{`\Seen`}, nil))
			until := a.clock.Now().Add(50 * time.Hour).Truncate(time.Second)
			a.snooze(t, until, "old@x")
			a.sync(t)
			a.put(t, "INBOX", eml("re@x", "Bob <bob@example.com>", "alice@example.org", "Re: old", dayAt(9), "more", "In-Reply-To: <old@x>", "References: <old@x>"))
			a.sync(t)
			b.sync(t)

			u, err := a.s.Unsnooze(bg, []int64{a.threadOf(t, "old@x")})
			require.NoError(t, err)
			require.Len(t, u.Messages, 1)
			assert.Equal(t, a.idOf(t, "old@x"), u.Messages[0].MessageID)
			assert.Equal(t, until.Unix(), u.Messages[0].Until.Unix())
			assert.True(t, u.Messages[0].Read)
			assert.Empty(t, a.waiting(t))
			if sent {
				a.sync(t)
				b.sync(t)
				assert.Empty(t, b.waiting(t))
			}
			require.NoError(t, a.s.UndoUnsnooze(bg, u))
			for range 2 {
				assert.Equal(t, []string{"old"}, a.waiting(t))
				assert.Len(t, a.inbox(t), 3, "the reply stays")
				a.sync(t)
			}
			b.sync(t)
			for _, d := range ds {
				assert.Len(t, d.inbox(t), 3)
				ts, err := d.s.Snoozed(bg)
				require.NoError(t, err)
				require.Len(t, ts, 1)
				assert.Equal(t, until.Unix(), ts[0].Until.Unix())
				assert.Equal(t, `\Seen`, store.Str(d.rows(t, "SELECT flags FROM messages WHERE message_id = 'old@x'")[0][0]))
				assert.Empty(t, store.Str(d.rows(t, "SELECT flags FROM messages WHERE message_id = 're@x'")[0][0]))
			}
			mails, states := split(serverFolder(t, a, mail.SnoozeFolder))
			assert.Equal(t, []string{"old"}, mails)
			assert.Equal(t, 1, states)
			clean(t, ds...)
		})
	}
}

// SyncSnoozed has the server take what was done here at once, and nothing more:
// an app that is about to be suspended calls it.
func TestSyncSnoozed(t *testing.T) {
	_, ds := newDevices(t, 1)
	a := ds[0]
	putThree(t, a)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "mid@x")
	a.sync(t)
	logins := a.im.Logins()
	require.NoError(t, a.s.SyncSnoozed(bg))
	assert.Equal(t, logins, a.im.Logins(), "nothing to send: no connection")

	a.put(t, "INBOX", eml("late@x", "Bob <bob@example.com>", "alice@example.org", "late", dayAt(9), "x"))
	u := a.snooze(t, a.clock.Now().Add(2*time.Hour), "old@x")
	require.NoError(t, a.s.SyncSnoozed(bg))
	assert.Equal(t, logins+1, a.im.Logins())
	mails, states := split(serverFolder(t, a, mail.SnoozeFolder))
	assert.ElementsMatch(t, []string{"mid", "old"}, mails)
	assert.Equal(t, 2, states)
	assert.NotContains(t, a.inbox(t), "late", "the rest waits for a sync")

	require.NoError(t, a.s.UndoSnooze(bg, u))
	require.NoError(t, a.s.SyncSnoozed(bg))
	mails, states = split(serverFolder(t, a, mail.SnoozeFolder))
	assert.Equal(t, []string{"mid"}, mails)
	assert.Equal(t, 1, states, "the state went with it")

	a.clock.Advance(time.Hour)
	require.NoError(t, a.s.returnSnoozes(bg, 0))
	require.NoError(t, a.s.SyncSnoozed(bg))
	mails, _ = split(serverFolder(t, a, mail.SnoozeFolder))
	assert.Empty(t, mails)
	assert.True(t, strings.Contains(strings.Join(titles(serverFolder(t, a, "INBOX")), " "), "mid"))
	a.sync(t)
	clean(t, a)
}

// Another device brings a mail back while this one puts it away again, and the
// server then refuses that: the mail shows in the inbox here too.
func TestSnoozeRefusedWhileBroughtBack(t *testing.T) {
	im, ds := newDevices(t, 2)
	a, b := ds[0], ds[1]
	putThree(t, a)
	a.sync(t)
	b.sync(t)
	b.snooze(t, b.clock.Now().Add(100*time.Hour), "mid@x") // its first, which asks the server
	b.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	b.sync(t)
	b.clock.Advance(time.Hour)
	require.NoError(t, b.s.returnSnoozes(bg, 0)) // here, offline
	b.snooze(t, b.clock.Now().Add(5*time.Hour), "old@x")
	a.later(t, time.Hour) // and on the server by a
	im.RefuseAppend(true)
	b.sync(t)
	b.sync(t)
	assert.Contains(t, b.inbox(t), "old")
	assert.Equal(t, []string{"INBOX"}, everywhere(t, b, "old@x", "INBOX", mail.SnoozeFolder))
	clean(t, b)
}

// The user archives a mail that he put away before the server knew, and the
// server refuses to put it away: it is archived.
func TestSnoozeRefusedThenArchived(t *testing.T) {
	im, ds := newDevices(t, 1)
	a := ds[0]
	putThree(t, a)
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "mid@x")
	a.sync(t)
	a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
	require.NoError(t, a.s.MoveToRole(bg, []int64{a.idOf(t, "old@x")}, "archive"))
	im.RefuseAppend(true)
	a.sync(t)
	a.sync(t)
	assert.Equal(t, []string{"Archive"}, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder, "Archive"))
	assert.Equal(t, []string{"new"}, a.inbox(t))
	clean(t, a)
}

// first is the thread and the id of the first message here with this
// Message-ID, which others may have too.
func (d *snoozeDevice) first(t *testing.T, mid string) (thread, id int64) {
	t.Helper()
	r := d.rows(t, "SELECT thread_id, id FROM messages WHERE message_id = ? ORDER BY id LIMIT 1", mid)
	require.Len(t, r, 1)
	return store.Int(r[0][0]), store.Int(r[0][1])
}

// putAway snoozes the conversation of first.
func (d *snoozeDevice) putAway(t *testing.T, until time.Time, mid string) SnoozeUndo {
	t.Helper()
	thread, _ := d.first(t, mid)
	u, err := d.s.Snooze(bg, []int64{thread}, until)
	require.NoError(t, err)
	return u
}

// Without MOVE, a return is cut off just before the COPY. The same mail is
// somewhere else too, where the user put it: that says nothing about the
// return, and the mail is back in the inbox.
func TestSnoozeReturnTrustsNoOtherCopy(t *testing.T) {
	raw := eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "the same twice")
	for _, where := range []string{"Trash", "Archive", "Junk", "INBOX"} {
		t.Run(where, func(t *testing.T) {
			im, ds := newDevices(t, 1, testmail.WithoutMove())
			a := ds[0]
			if where == "Junk" {
				require.NoError(t, a.dial(t).Create(where, nil).Wait())
			}
			a.put(t, "INBOX", raw)
			a.sync(t)
			a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
			a.sync(t)
			a.put(t, where, raw)
			a.sync(t)
			im.DropBeforeNextCopy()
			a.clock.Advance(time.Hour)
			require.Error(t, a.s.SyncNow(bg, a.acc.ID))
			for range 4 {
				a.later(t, time.Hour)
			}
			places := []string{"INBOX", mail.SnoozeFolder}
			if where != "INBOX" {
				places = append(places, where)
			}
			assert.Equal(t, []string{"INBOX", where}, everywhere(t, a, "old@x", places...))
			assert.Empty(t, a.waiting(t))
			clean(t, a)
		})
	}
}

// The same, as the user comes to it: he has a mail twice, deletes one and puts
// the other away.
func TestSnoozeOneOfTwoDeleted(t *testing.T) {
	im, ds := newDevices(t, 1, testmail.WithoutMove())
	a := ds[0]
	for range 2 {
		a.put(t, "INBOX", eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "the same twice"))
	}
	a.sync(t)
	_, id := a.first(t, "old@x")
	require.NoError(t, a.s.Delete(bg, []int64{id}))
	a.sync(t)
	a.putAway(t, a.clock.Now().Add(time.Hour), "old@x")
	a.sync(t)
	require.Equal(t, []string{mail.SnoozeFolder, "Trash"}, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder, "Trash"))
	im.DropBeforeNextCopy()
	a.clock.Advance(time.Hour)
	require.Error(t, a.s.SyncNow(bg, a.acc.ID))
	for range 4 {
		a.later(t, time.Hour)
	}
	assert.Equal(t, []string{"INBOX", "Trash"}, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder, "Trash"))
	clean(t, a)
}

// Two identical mails wait, and both come back.
func TestSnoozeTwoCopiesComeBack(t *testing.T) {
	for name, opts := range map[string][]testmail.Option{"move": nil, "copy delete": {testmail.WithoutMove()}} {
		t.Run(name, func(t *testing.T) {
			_, ds := newDevices(t, 2, opts...)
			a, b := ds[0], ds[1]
			for range 2 {
				a.put(t, "INBOX", eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "the same twice"))
			}
			a.sync(t)
			a.putAway(t, a.clock.Now().Add(time.Hour), "old@x")
			a.sync(t)
			b.sync(t)
			for range 3 {
				b.later(t, time.Hour)
				a.later(t, time.Hour)
			}
			assert.Equal(t, []string{"INBOX", "INBOX"}, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder))
			clean(t, ds...)
		})
	}
}

// A server that keeps no keywords gives no proof of whose copy is in the inbox
// after a return was cut off. The mail is there, twice at worst, and none waits
// for ever.
func TestSnoozeReturnWithoutKeywords(t *testing.T) {
	for name, cut := range map[string]func(*testmail.IMAP){
		"before the copy": func(im *testmail.IMAP) { im.DropBeforeNextCopy() },
		"after the copy":  func(im *testmail.IMAP) { im.DropAfterNextCopy() },
		"at the expunge":  func(im *testmail.IMAP) { im.DropOnNextUIDExpunge() },
	} {
		t.Run(name, func(t *testing.T) {
			im, ds := newDevices(t, 1, testmail.WithoutMove(), testmail.WithoutKeywords())
			a := ds[0]
			putThree(t, a)
			a.sync(t)
			a.snooze(t, a.clock.Now().Add(time.Hour), "old@x")
			a.sync(t)
			cut(im)
			a.clock.Advance(time.Hour)
			require.Error(t, a.s.SyncNow(bg, a.acc.ID))
			a.later(t, time.Minute)
			a.later(t, time.Minute)
			want := []string{"INBOX", "INBOX"}
			if name == "before the copy" {
				want = want[:1]
			}
			assert.Equal(t, want, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder))
			assert.Empty(t, a.waiting(t))
			clean(t, a)
		})
	}
}

// The user takes back a Snooze of a conversation of which one mail waited
// already, and the other, with the same Message-ID, was in the inbox. That one
// is in the inbox again, and stays there.
func TestSnoozeUndoOfAnotherCopy(t *testing.T) {
	for name := range stormServers {
		t.Run(name, func(t *testing.T) {
			im, ds := newDevices(t, 2, stormServers[name]...)
			a, b := ds[0], ds[1]
			arrive := func(day int) {
				raw := eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(day), "body")
				if strings.HasPrefix(name, "gmail") {
					im.AddGmail(raw, nil, "INBOX", testmail.GmailAllMail)
					return
				}
				a.put(t, "INBOX", raw)
			}
			if strings.HasPrefix(name, "gmail") {
				im.AppendInAllMail()
			}
			arrive(5)
			a.sync(t)
			until := a.clock.Now().Add(100 * time.Hour).Truncate(time.Second)
			a.putAway(t, until, "old@x")
			a.sync(t)
			arrive(6)
			a.sync(t)
			b.sync(t)
			a.clock.Advance(time.Minute)
			b.clock.Advance(time.Minute)
			u := a.putAway(t, a.clock.Now().Add(time.Hour), "old@x")
			require.NoError(t, a.s.SyncSnoozed(bg))
			a.clock.Advance(5 * time.Second)
			require.NoError(t, a.s.UndoSnooze(bg, u))
			for range 3 {
				assert.Len(t, a.inbox(t), 1)
				require.NoError(t, a.s.SyncSnoozed(bg))
				a.sync(t)
				b.sync(t)
			}
			assert.Equal(t, []string{"INBOX", mail.SnoozeFolder}, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder))
			for _, d := range ds {
				assert.Equal(t, []string{"old"}, d.inbox(t))
				ts, err := d.s.Snoozed(bg)
				require.NoError(t, err)
				require.Len(t, ts, 1)
				assert.Equal(t, until.Unix(), ts[0].Until.Unix())
			}
			a.later(t, 100*time.Hour)
			b.later(t, 100*time.Hour)
			a.sync(t)
			assert.Equal(t, []string{"INBOX", "INBOX"}, everywhere(t, a, "old@x", "INBOX", mail.SnoozeFolder))
			clean(t, ds...)
		})
	}
}

// The user brings a mail back on one device without a connection, and gives it
// another time on the other. What he did last holds, whichever device the
// server hears first.
func TestSnoozeBackOrAnotherTime(t *testing.T) {
	for name := range stormServers {
		for _, backLast := range []bool{false, true} {
			for _, macFirst := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, back last %v, mac first %v", name, backLast, macFirst), func(t *testing.T) {
					im, ds := newDevices(t, 2, stormServers[name]...)
					mac, phone := ds[0], ds[1]
					raw := eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "x")
					if strings.HasPrefix(name, "gmail") {
						im.AppendInAllMail()
						im.AddGmail(raw, nil, "INBOX", testmail.GmailAllMail)
					} else {
						mac.put(t, "INBOX", raw)
					}
					mac.sync(t)
					mac.snooze(t, mac.clock.Now().Add(10*time.Hour), "old@x")
					mac.sync(t)
					phone.sync(t)
					pass := func(by time.Duration) {
						mac.clock.Advance(by)
						phone.clock.Advance(by)
					}
					pass(time.Minute)
					until := mac.clock.Now().Add(50 * time.Hour).Truncate(time.Second)
					back := func() {
						_, err := mac.s.Unsnooze(bg, []int64{mac.threadOf(t, "old@x")})
						require.NoError(t, err)
					}
					if backLast {
						phone.snooze(t, until, "old@x")
						pass(time.Minute)
						back()
					} else {
						back()
						pass(time.Minute)
						phone.snooze(t, until, "old@x")
					}
					pass(time.Minute)
					first, second := mac, phone
					if !macFirst {
						first, second = phone, mac
					}
					for range 3 {
						first.sync(t)
						second.sync(t)
					}
					want := mail.SnoozeFolder
					if backLast {
						want = "INBOX"
					}
					assert.Equal(t, []string{want}, everywhere(t, mac, "old@x", "INBOX", mail.SnoozeFolder))
					for _, d := range ds {
						if backLast {
							assert.Equal(t, []string{"old"}, d.inbox(t))
							continue
						}
						ts, err := d.s.Snoozed(bg)
						require.NoError(t, err)
						require.Len(t, ts, 1)
						assert.Equal(t, until.Unix(), ts[0].Until.Unix())
					}
					clean(t, ds...)
				})
			}
		}
	}
}

// A device stores the state and is cut off before the mail moves. Another takes
// the state for lost and removes it: on a server without UIDPLUS it only flags
// it. The first goes on, and the mail waits until its time.
func TestSnoozeStateTidiedOnEveryServer(t *testing.T) {
	for name := range stormServers {
		for _, cut := range []string{"before the move", "after the append"} {
			if strings.HasPrefix(name, "gmail") && cut == "before the move" {
				continue // nothing is cut off between its labels
			}
			t.Run(name+", cut off "+cut, func(t *testing.T) {
				im, ds := newDevices(t, 2, stormServers[name]...)
				a, b := ds[0], ds[1]
				putOld(t, name, im, a)
				proven(t, a, b)
				if cut == "before the move" {
					im.DropBeforeNextCopy()
					im.DropBeforeNextMove()
				} else {
					im.DropAfterNextAppend()
				}
				a.snooze(t, a.clock.Now().Add(100*time.Hour), "old@x")
				require.Error(t, a.s.SyncSnoozed(bg))
				im.ClearFaults()
				b.sync(t)
				b.later(t, 2*time.Hour)
				b.sync(t)
				a.later(t, 3*time.Hour)
				for range 3 {
					b.sync(t)
					a.sync(t)
					a.clock.Advance(20 * time.Minute)
					b.clock.Advance(20 * time.Minute)
				}
				for _, d := range ds {
					assert.Equal(t, []string{"old"}, d.waiting(t))
				}
				mails, _ := split(serverFolder(t, a, mail.SnoozeFolder))
				assert.Equal(t, []string{"old"}, mails)
				a.later(t, 100*time.Hour)
				b.later(t, 100*time.Hour)
				assert.Equal(t, "INBOX", a.where(t, name, "old@x"))
				clean(t, a, b)
			})
		}
	}
}

// Without a connection, the user puts a mail away that he has read, and its
// time comes. On the server it never left the inbox, where he may have read it
// on another device since: what the server says of it holds.
func TestSnoozeNeverSentKeepsRead(t *testing.T) {
	for name := range stormServers {
		for _, tried := range []bool{false, true} {
			if tried && strings.HasPrefix(name, "gmail") {
				continue // its moves are changes of labels, each read again
			}
			t.Run(name+map[bool]string{false: "", true: " cut off"}[tried], func(t *testing.T) {
				im, ds := newDevices(t, 2, stormServers[name]...)
				mac, phone := ds[0], ds[1]
				if strings.HasPrefix(name, "gmail") {
					im.AppendInAllMail()
					for i, s := range []string{"old", "mid"} {
						im.AddGmail(eml(s+"@x", "Bob <bob@example.com>", "alice@example.org", s, dayAt(5+i), "x"), []imap.Flag{imap.FlagSeen}, "INBOX", testmail.GmailAllMail)
					}
				} else {
					for i, s := range []string{"old", "mid"} {
						mac.putFlagged(t, "INBOX", eml(s+"@x", "Bob <bob@example.com>", "alice@example.org", s, dayAt(5+i), "x"), imap.FlagSeen)
					}
				}
				phone.sync(t)
				phone.snooze(t, phone.clock.Now().Add(100*time.Hour), "mid@x") // its first, which asks the server
				phone.sync(t)
				mac.sync(t)
				phone.snooze(t, phone.clock.Now().Add(time.Hour), "old@x")
				if tried {
					im.DropBeforeNextCopy()
					im.DropBeforeNextMove()
					require.Error(t, phone.s.SyncNow(bg, phone.acc.ID))
					im.ClearFaults()
				}
				phone.clock.Advance(3 * time.Hour)
				require.NoError(t, phone.s.returnSnoozes(bg, 0))
				assert.Equal(t, []string{"old"}, phone.inbox(t))
				for range 3 {
					phone.sync(t)
				}
				mac.later(t, 3*time.Hour)
				in := serverFolder(t, mac, "INBOX")
				require.Len(t, in, 1)
				assert.Contains(t, in[0].flags, imap.FlagSeen, "nobody marked it unread")
				for _, d := range ds {
					assert.Equal(t, []string{"old"}, d.inbox(t))
					assert.Equal(t, `\Seen`, store.Str(d.rows(t, "SELECT flags FROM messages WHERE message_id = 'old@x'")[0][0]))
				}
				clean(t, ds...)
			})
		}
	}
}

// The move that puts a mail away is cut off, and then the server refuses the
// state, which another device had taken for lost: the mail is in the inbox, and
// nothing waits for ever.
func TestSnoozeCutThenRefused(t *testing.T) {
	for name := range stormServers {
		for _, why := range []string{"refused", "undone"} {
			t.Run(name+"/"+why, func(t *testing.T) {
				im, ds := newDevices(t, 2, stormServers[name]...)
				a, b := ds[0], ds[1]
				putOld(t, name, im, a)
				proven(t, a, b)
				im.DropBeforeNextCopy()
				im.DropBeforeNextMove()
				u := a.putAway(t, a.clock.Now().Add(100*time.Hour), "old@x")
				require.Error(t, a.s.SyncSnoozed(bg))
				im.ClearFaults()
				b.sync(t)
				b.later(t, 2*time.Hour)
				a.clock.Advance(2 * time.Hour)
				if why == "refused" {
					im.RefuseAppend(true)
				} else {
					im.RefuseSelect(mail.SnoozeFolder)
					_ = a.s.SyncSnoozed(bg)
					im.ClearFaults()
					require.NoError(t, a.s.UndoSnooze(bg, u))
				}
				_ = a.s.SyncNow(bg, a.acc.ID)
				im.RefuseAppend(false)
				for range 2 {
					a.sync(t)
					b.sync(t)
				}
				assert.Equal(t, "INBOX", a.where(t, name, "old@x"))
				for _, d := range ds {
					assert.Equal(t, []string{"old"}, d.inbox(t))
					assert.Empty(t, d.waiting(t))
				}
				clean(t, ds...)
			})
		}
	}
}
