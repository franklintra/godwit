package core

import (
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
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
	if name == "gmail" {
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
	if name == "gmail" && len(in) == 2 {
		in = in[:1]
	}
	require.Len(t, in, 1)
	return in[0]
}

// putOld puts a mail in the inbox that the user has read or not.
func putOld(t *testing.T, name string, im *testmail.IMAP, d *snoozeDevice, flags ...imap.Flag) {
	t.Helper()
	raw := eml("old@x", "Bob <bob@example.com>", "alice@example.org", "old", dayAt(5), "x")
	if name == "gmail" {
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
func TestSnoozeLastDeedHolds(t *testing.T) {
	for name := range stormServers {
		for _, waits := range []bool{true, false} {
			for _, first := range snoozeDeeds {
				for _, last := range snoozeDeeds {
					for _, firstSyncs := range []bool{true, false} {
						if !waits && (first.name == "back" || last.name == "back" || first.name != "away" && last.name != "away") {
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
