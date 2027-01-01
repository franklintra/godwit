package core

import (
	"maps"
	"os"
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

// What the user does to a mail on one device, with the folder it is in then.
// until is the time he puts it away for.
type snoozeDeed struct {
	name string
	do   func(t *testing.T, d *snoozeDevice, until time.Time)
}

var snoozeDeeds = []snoozeDeed{
	{"away", func(t *testing.T, d *snoozeDevice, until time.Time) { d.putAway(t, until, "old@x") }},
	{"back", func(t *testing.T, d *snoozeDevice, _ time.Time) {
		thread, _ := d.first(t, "old@x")
		_, err := d.s.Unsnooze(bg, []int64{thread})
		require.NoError(t, err)
	}},
	{"archive", func(t *testing.T, d *snoozeDevice, _ time.Time) {
		_, id := d.first(t, "old@x")
		require.NoError(t, d.s.MoveToRole(bg, []int64{id}, "archive"))
	}},
	{"trash", func(t *testing.T, d *snoozeDevice, _ time.Time) {
		_, id := d.first(t, "old@x")
		require.NoError(t, d.s.Delete(bg, []int64{id}))
	}},
}

// placesOf are the folders of a server of this kind, by what the user did last.
func placesOf(name string) map[string]string {
	p := map[string]string{"away": mail.SnoozeFolder, "back": "INBOX", "archive": "Archive", "trash": "Trash"}
	if strings.HasPrefix(name, "gmail") {
		p["archive"], p["trash"] = testmail.GmailAllMail, testmail.GmailTrash
	}
	return p
}

// where is the folder that has the mail on the server, which must be one. On
// Gmail it is All Mail only when nothing else is.
func (d *snoozeDevice) where(t *testing.T, name, mid string) string {
	t.Helper()
	p := placesOf(name)
	in := everywhere(t, d, mid, p["away"], p["back"], p["trash"], p["archive"])
	if strings.HasPrefix(name, "gmail") && len(in) == 2 {
		in = in[:1]
	}
	require.Len(t, in, 1)
	return in[0]
}

// putOld puts a mail in the inbox that the user has read or not.
func putOld(t *testing.T, name string, im *testmail.IMAP, d *snoozeDevice, flags ...imap.Flag) {
	t.Helper()
	raw := eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "x")
	if strings.HasPrefix(name, "gmail") {
		im.AppendInAllMail()
		im.AddGmail(raw, flags, "INBOX", testmail.GmailAllMail)
		return
	}
	d.putFlagged(t, "INBOX", raw, flags...)
}

// proven lets every device do its first Snooze, which asks the server and so
// reads what the others did. Later ones work from the list as the device knows it.
func proven(t *testing.T, ds ...*snoozeDevice) {
	t.Helper()
	for _, d := range ds {
		d.sync(t)
		u := d.putAway(t, d.clock.Now().Add(time.Hour), "old@x")
		d.sync(t)
		require.NoError(t, d.s.UndoSnooze(bg, u))
		d.sync(t)
	}
	for _, d := range ds {
		d.sync(t)
		require.Equal(t, []string{"old"}, d.inbox(t))
	}
}

// The user does one thing to a mail on his Mac, and another on his phone, which
// still shows the list as it was. The last one holds, whichever device the
// server hears first. Only when the mail has left both the inbox and the snooze
// folder meanwhile can the later device not know which came last: the mail stays
// where it is, and the user is told.
//
// Each case runs on one kind of server, in turn, and on all of them with
// GODWIT_SNOOZE_STORM.
func TestSnoozeLastDeedHolds(t *testing.T) {
	kinds, n := slices.Sorted(maps.Keys(stormServers)), 0
	for i, name := range kinds {
		for _, waits := range []bool{true, false} {
			for _, first := range snoozeDeeds {
				for _, last := range snoozeDeeds {
					for _, firstSyncs := range []bool{true, false} {
						if !waits && (first.name == "back" || last.name == "back" || first.name != "away" && last.name != "away") {
							continue
						}
						if n++; n%len(kinds) != i && os.Getenv("GODWIT_SNOOZE_STORM") == "" {
							continue
						}
						order := ", in this order"
						if !firstSyncs {
							order = ", told backwards"
						}
						t.Run(name+map[bool]string{true: "/it waits", false: "/it is in the inbox"}[waits]+"/"+first.name+" then "+last.name+order, func(t *testing.T) {
							im, ds := newDevices(t, 2, stormServers[name]...)
							mac, phone := ds[0], ds[1]
							putOld(t, name, im, mac)
							proven(t, mac, phone)
							pass := func(by time.Duration) {
								for _, d := range ds {
									d.clock.Advance(by)
								}
							}
							if waits {
								mac.putAway(t, mac.clock.Now().Add(10*time.Hour), "old@x")
								mac.sync(t)
								phone.sync(t)
							}
							told := failures(phone)
							pass(10 * time.Minute)
							first.do(t, mac, mac.clock.Now().Add(40*time.Hour))
							pass(10 * time.Minute)
							until := mac.clock.Now().Add(50 * time.Hour).Truncate(time.Second)
							last.do(t, phone, until)
							pass(time.Minute)
							order := []*snoozeDevice{mac, phone}
							if !firstSyncs {
								order = []*snoozeDevice{phone, mac}
							}
							for range 3 {
								for _, d := range order {
									d.sync(t)
								}
							}

							at, want := mac.where(t, name, "old@x"), placesOf(name)[last.name]
							problems := told()
							if firstSyncs && (first.name == "archive" || first.name == "trash") && first.name != last.name {
								assert.Equal(t, placesOf(name)[first.name], at)
								assert.NotEmpty(t, problems, "he is told")
								if last.name != "away" {
									clean(t, ds...)
								}
								return
							}
							assert.Equal(t, want, at)
							assert.Empty(t, problems)
							for _, d := range ds {
								inbox := []string{}
								if last.name == "back" {
									inbox = append(inbox, "old")
								}
								assert.Equal(t, inbox, d.inbox(t))
								ts, err := d.s.Snoozed(bg)
								require.NoError(t, err)
								if last.name != "away" {
									assert.Empty(t, ts)
									continue
								}
								require.Len(t, ts, 1)
								assert.Equal(t, until.Unix(), ts[0].Until.Unix())
							}
							clean(t, ds...)
							if last.name == "away" {
								pass(51 * time.Hour)
								phone.sync(t)
								mac.sync(t)
								assert.Equal(t, "INBOX", mac.where(t, name, "old@x"))
							}
						})
					}
				}
			}
		}
	}
}

// On his phone, which has an old list, the user does something and takes it back
// before the phone has a connection. That says nothing: what he did on his Mac
// holds.
func TestSnoozeUndoneOnAnOldList(t *testing.T) {
	for name := range stormServers {
		for _, mac := range []string{"back", "away"} {
			for _, phone := range []string{"away", "back"} {
				t.Run(name+"/"+mac+" on the Mac, "+phone+" undone", func(t *testing.T) {
					im, ds := newDevices(t, 2, stormServers[name]...)
					a, b := ds[0], ds[1]
					putOld(t, name, im, a, imap.FlagSeen)
					proven(t, a, b)
					pass := func(by time.Duration) {
						for _, d := range ds {
							d.clock.Advance(by)
						}
					}
					a.putAway(t, a.clock.Now().Add(10*time.Hour), "old@x")
					a.sync(t)
					b.sync(t)
					pass(10 * time.Minute)
					until := a.clock.Now().Add(40 * time.Hour).Truncate(time.Second)
					for _, deed := range snoozeDeeds {
						if deed.name == mac {
							deed.do(t, a, until)
						}
					}
					a.sync(t)
					pass(10 * time.Minute)
					thread, _ := b.first(t, "old@x")
					if phone == "away" {
						u := b.putAway(t, b.clock.Now().Add(20*time.Hour), "old@x")
						require.NoError(t, b.s.UndoSnooze(bg, u))
					} else {
						u, err := b.s.Unsnooze(bg, []int64{thread})
						require.NoError(t, err)
						require.NoError(t, b.s.UndoUnsnooze(bg, u))
					}
					assert.Equal(t, []string{"old"}, b.waiting(t), "as it was")
					assert.Empty(t, b.inbox(t))
					pass(time.Minute)
					for range 3 {
						b.sync(t)
						a.sync(t)
					}
					assert.Equal(t, placesOf(name)[mac], a.where(t, name, "old@x"))
					for _, d := range ds {
						ts, err := d.s.Snoozed(bg)
						require.NoError(t, err)
						if mac == "back" {
							assert.Equal(t, []string{"old"}, d.inbox(t))
							assert.Empty(t, ts)
							continue
						}
						require.Len(t, ts, 1)
						assert.Equal(t, until.Unix(), ts[0].Until.Unix())
						assert.Equal(t, `\Seen`, store.Str(d.rows(t, "SELECT flags FROM messages WHERE message_id = 'old@x'")[0][0]))
					}
					clean(t, ds...)
				})
			}
		}
	}
}

// The user gives a mail a later time on his phone, whose list is old, and the app
// is suspended seconds later: SyncSnoozed alone puts the mail away again.
func TestSyncSnoozedFollows(t *testing.T) {
	for name := range stormServers {
		t.Run(name, func(t *testing.T) {
			im, ds := newDevices(t, 2, stormServers[name]...)
			mac, phone := ds[0], ds[1]
			putOld(t, name, im, mac)
			proven(t, mac, phone)
			mac.putAway(t, mac.clock.Now().Add(10*time.Hour), "old@x")
			mac.sync(t)
			phone.sync(t)
			mac.clock.Advance(10 * time.Minute)
			phone.clock.Advance(20 * time.Minute)
			snoozeDeeds[1].do(t, mac, time.Time{})
			mac.sync(t)
			phone.putAway(t, phone.clock.Now().Add(40*time.Hour), "old@x")
			require.NoError(t, phone.s.SyncSnoozed(bg))
			if name == "no COPYUID" || name == "no UIDPLUS" {
				phone.sync(t) // finds the mail where it went
			}
			assert.Equal(t, mail.SnoozeFolder, phone.where(t, name, "old@x"))
			assert.Equal(t, []string{"old"}, phone.waiting(t))
			phone.sync(t)
			clean(t, phone)
		})
	}
}

// The server refuses the new time of a mail that another device has brought
// back: the mail is in the inbox, and the user is told.
func TestSnoozeRefusedOnAnOldList(t *testing.T) {
	for name := range stormServers {
		for _, back := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "", false: ", it still waits"}[back], func(t *testing.T) {
				im, ds := newDevices(t, 2, stormServers[name]...)
				mac, phone := ds[0], ds[1]
				putOld(t, name, im, mac)
				proven(t, mac, phone)
				until := mac.clock.Now().Add(10 * time.Hour).Truncate(time.Second)
				mac.putAway(t, until, "old@x")
				mac.sync(t)
				phone.sync(t)
				mac.clock.Advance(10 * time.Minute)
				phone.clock.Advance(20 * time.Minute)
				if back {
					snoozeDeeds[1].do(t, mac, time.Time{})
					mac.sync(t)
				}
				told := failures(phone)
				phone.putAway(t, phone.clock.Now().Add(40*time.Hour), "old@x")
				im.RefuseAppend(true)
				phone.sync(t)
				im.RefuseAppend(false)
				phone.sync(t)
				mac.sync(t)
				assert.NotEmpty(t, told())
				want := "INBOX"
				if !back {
					want = mail.SnoozeFolder
				}
				assert.Equal(t, want, phone.where(t, name, "old@x"))
				for _, d := range ds {
					ts, err := d.s.Snoozed(bg)
					require.NoError(t, err)
					if back {
						assert.Equal(t, []string{"old"}, d.inbox(t))
						assert.Empty(t, ts)
						continue
					}
					require.Len(t, ts, 1)
					assert.Equal(t, until.Unix(), ts[0].Until.Unix(), "the time it had")
				}
				clean(t, ds...)
			})
		}
	}
}

// The user opens a mail in the list « En attente » of his phone, which another
// device has brought back: it is read in the inbox.
func TestSnoozeReadOnAnOldList(t *testing.T) {
	for name := range stormServers {
		t.Run(name, func(t *testing.T) {
			im, ds := newDevices(t, 2, stormServers[name]...)
			mac, phone := ds[0], ds[1]
			putOld(t, name, im, mac)
			proven(t, mac, phone)
			mac.putAway(t, mac.clock.Now().Add(10*time.Hour), "old@x")
			mac.sync(t)
			phone.sync(t)
			mac.clock.Advance(10 * time.Minute)
			phone.clock.Advance(20 * time.Minute)
			snoozeDeeds[1].do(t, mac, time.Time{})
			mac.sync(t)
			told := failures(phone)
			_, id := phone.first(t, "old@x")
			require.NoError(t, phone.s.SetFlags(bg, []int64{id}, []string{`\Seen`}, nil))
			for range 2 {
				phone.sync(t)
				mac.sync(t)
			}
			assert.Empty(t, told())
			in := serverFolder(t, mac, "INBOX")
			require.Len(t, in, 1)
			assert.Contains(t, in[0].flags, imap.FlagSeen)
			for _, d := range ds {
				assert.Equal(t, []string{"old"}, d.inbox(t))
			}
			clean(t, ds...)
		})
	}
}

// A mail went away and came back while the phone was off. Its list shows the
// mail where it is, but the server has it there anew. What the user does to it
// on the phone holds.
func TestSnoozeWentAndCameBack(t *testing.T) {
	for name := range stormServers {
		for _, deed := range snoozeDeeds {
			if deed.name == "back" {
				continue
			}
			t.Run(name+"/"+deed.name, func(t *testing.T) {
				im, ds := newDevices(t, 2, stormServers[name]...)
				mac, phone := ds[0], ds[1]
				putOld(t, name, im, mac)
				proven(t, mac, phone)
				pass := func(by time.Duration) {
					for _, d := range ds {
						d.clock.Advance(by)
					}
				}
				pass(10 * time.Minute)
				mac.putAway(t, mac.clock.Now().Add(time.Hour), "old@x")
				mac.sync(t)
				pass(2 * time.Hour)
				mac.sync(t)
				require.Equal(t, "INBOX", mac.where(t, name, "old@x"))
				told := failures(phone)
				deed.do(t, phone, phone.clock.Now().Add(30*time.Hour))
				for range 2 {
					phone.sync(t)
					mac.sync(t)
				}
				assert.Equal(t, placesOf(name)[deed.name], mac.where(t, name, "old@x"))
				assert.Empty(t, told())
				for _, d := range ds {
					assert.Empty(t, d.inbox(t))
				}
				clean(t, ds...)
			})
		}
	}
}

// The user archived a mail on his Mac, and then put it away on his phone, whose
// list still had it. Its time comes before the phone has a connection, or he
// wants it back: it is not in the inbox, and he is told. When he only takes back
// what he did, there is nothing to tell.
func TestSnoozeBackBeforeTheServerKnew(t *testing.T) {
	for name := range stormServers {
		for _, why := range []string{"its time came", "he wants it back", "undone"} {
			t.Run(name+"/"+why, func(t *testing.T) {
				im, ds := newDevices(t, 2, stormServers[name]...)
				mac, phone := ds[0], ds[1]
				putOld(t, name, im, mac)
				proven(t, mac, phone)
				mac.clock.Advance(10 * time.Minute)
				phone.clock.Advance(20 * time.Minute)
				snoozeDeeds[2].do(t, mac, time.Time{})
				mac.sync(t)
				told := failures(phone)
				u := phone.putAway(t, phone.clock.Now().Add(time.Hour), "old@x")
				switch why {
				case "its time came":
					phone.clock.Advance(3 * time.Hour)
					require.NoError(t, phone.s.returnSnoozes(bg, 0))
				case "he wants it back":
					phone.clock.Advance(time.Minute)
					snoozeDeeds[1].do(t, phone, time.Time{})
				case "undone":
					require.NoError(t, phone.s.UndoSnooze(bg, u))
				}
				assert.Equal(t, []string{"old"}, phone.inbox(t))
				for range 2 {
					phone.sync(t)
					mac.sync(t)
				}
				if problems := told(); why == "undone" {
					assert.Empty(t, problems)
				} else {
					assert.Len(t, problems, 1)
				}
				assert.Equal(t, placesOf(name)["archive"], mac.where(t, name, "old@x"))
				for _, d := range ds {
					assert.Empty(t, d.inbox(t))
				}
				clean(t, ds...)
			})
		}
	}
}

// The user wants a mail back, and the connection is lost once the server has the
// state that says so. He takes that back. Meanwhile another device has read the
// state, and brought the mail back: it is put away again.
func TestUndoUnsnoozeAfterOthersHeard(t *testing.T) {
	for name := range stormServers {
		t.Run(name, func(t *testing.T) {
			im, ds := newDevices(t, 2, stormServers[name]...)
			a, b := ds[0], ds[1]
			putOld(t, name, im, a)
			proven(t, a, b)
			until := a.clock.Now().Add(50 * time.Hour).Truncate(time.Second)
			a.putAway(t, until, "old@x")
			a.sync(t)
			b.sync(t)
			a.clock.Advance(10 * time.Minute)
			b.clock.Advance(20 * time.Minute)
			thread, _ := a.first(t, "old@x")
			u, err := a.s.Unsnooze(bg, []int64{thread})
			require.NoError(t, err)
			recv, release, err := a.s.dialAccount(bg, a.acc.ID)
			require.NoError(t, err)
			require.NoError(t, a.s.sendSnoozes(bg, recv, a.acc.ID, false)) // and no move after it
			release()
			a.clock.Advance(time.Minute)
			require.NoError(t, a.s.UndoUnsnooze(bg, u))
			b.sync(t)
			require.Equal(t, "INBOX", b.where(t, name, "old@x"))
			for range 2 {
				a.sync(t)
				b.sync(t)
			}
			assert.Equal(t, mail.SnoozeFolder, a.where(t, name, "old@x"))
			for _, d := range ds {
				ts, err := d.s.Snoozed(bg)
				require.NoError(t, err)
				require.Len(t, ts, 1)
				assert.Equal(t, until.Unix(), ts[0].Until.Unix())
			}
			clean(t, ds...)
		})
	}
}

// On Gmail the user deletes a mail that has another UID by now, and the Trash has
// gotten another message with the same content. That one is not the mail he
// deleted.
func TestSnoozeGmailTwinInTheTrash(t *testing.T) {
	im, ds := newDevices(t, 2, testmail.Gmail())
	a, b := ds[0], ds[1]
	putOld(t, "gmail", im, a)
	proven(t, a, b)
	a.clock.Advance(10 * time.Minute)
	b.clock.Advance(10 * time.Minute)
	u := b.putAway(t, b.clock.Now().Add(time.Hour), "old@x")
	b.sync(t)
	require.NoError(t, b.s.UndoSnooze(bg, u))
	b.sync(t)
	a.clock.Advance(10 * time.Minute)
	_, id := a.first(t, "old@x")
	require.NoError(t, a.s.Delete(bg, []int64{id}))
	im.AddGmail(eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "x"), nil, testmail.GmailTrash)
	a.sync(t)
	a.sync(t)
	b.sync(t)
	assert.Empty(t, serverFolder(t, a, "INBOX"))
	assert.Len(t, serverFolder(t, a, testmail.GmailTrash), 2)
	for _, d := range ds {
		assert.Empty(t, d.inbox(t))
		assert.Equal(t, 2, d.count(t, "SELECT count(*) FROM messages WHERE message_id = 'old@x'"))
	}
	clean(t, ds...)
}
