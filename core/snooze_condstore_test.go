package core

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// leftPair is a Mac and a phone on server, a kind of stormServers, which both
// know its snooze folder. put delivers a mail.
func leftPair(t *testing.T, server string) (mac, phone *snoozeDevice, put func(mid string)) {
	t.Helper()
	im, ds := newDevices(t, 2, stormServers[server]...)
	gmail := strings.HasPrefix(server, "gmail")
	if gmail {
		im.AppendInAllMail()
	}
	day := 1
	put = func(mid string) {
		t.Helper()
		day = day%28 + 1
		raw := eml(mid, "Bob <bob@example.com>", "alice@example.org", mid, dayAt(day), "body of "+mid)
		if gmail {
			im.AddGmail(raw, nil, "INBOX", testmail.GmailAllMail)
		} else {
			ds[0].putFlagged(t, "INBOX", raw)
		}
	}
	put("known@x")
	for _, d := range ds {
		d.sync(t)
		u := d.putAway(t, d.clock.Now().Add(time.Hour), "known@x")
		d.sync(t)
		require.NoError(t, d.s.UndoSnooze(bg, u))
		d.sync(t)
	}
	leftSettle(t, ds...)
	return ds[0], ds[1], put
}

func leftSettle(t *testing.T, ds ...*snoozeDevice) {
	t.Helper()
	for range 3 {
		for _, d := range ds {
			d.sync(t)
		}
	}
}

// A mail that this device moved itself, and that another one takes away before
// this one fetches the folder, is gone here too.
func TestSnoozedMailLeavesWhereItWasMoved(t *testing.T) {
	for server := range stormServers {
		if server == "no COPYUID" || server == "no UIDPLUS" {
			continue // it does not say where a mail went
		}
		for _, role := range []string{"archive", "trash"} {
			t.Run(server+" "+role, func(t *testing.T) {
				mac, phone, put := leftPair(t, server)
				put("m@x")
				put("other@x")
				leftSettle(t, mac, phone)
				phone.putAway(t, phone.clock.Now().Add(90*time.Hour), "other@x")
				leftSettle(t, phone, mac)
				phone.putAway(t, phone.clock.Now().Add(10*time.Hour), "m@x")
				require.NoError(t, phone.s.SyncSnoozed(bg))
				mac.sync(t)
				mac.clock.Advance(time.Hour)
				phone.clock.Advance(time.Hour)
				_, id := mac.first(t, "m@x")
				require.NoError(t, mac.s.MoveToRole(bg, []int64{id}, role))
				mac.sync(t)
				phone.sync(t)
				phone.sync(t)
				assert.Equal(t, []string{"other@x"}, phone.waiting(t))

				ch, stop := phone.s.Subscribe()
				phone.clock.Advance(9*time.Hour + time.Minute)
				require.NoError(t, phone.s.returnSnoozes(bg, 0))
				phone.sync(t)
				stop()
				for e := range ch {
					assert.False(t, e.Type == events.SnoozedChanged && e.Kind == SnoozeReturned, "a mail that he filed hours ago is announced")
				}
				assert.Equal(t, []string{"known@x"}, phone.inbox(t))
				assert.NotContains(t, everywhere(t, mac, "m@x", "INBOX", mail.SnoozeFolder), "INBOX")
			})
		}
		t.Run(server+" from the inbox", func(t *testing.T) {
			mac, phone, put := leftPair(t, server)
			put("m@x")
			leftSettle(t, mac, phone)
			phone.putAway(t, phone.clock.Now().Add(10*time.Hour), "m@x")
			leftSettle(t, phone, mac)
			mac.clock.Advance(time.Hour)
			phone.clock.Advance(time.Hour)
			th, _ := phone.first(t, "m@x")
			_, err := phone.s.Unsnooze(bg, []int64{th})
			require.NoError(t, err)
			require.NoError(t, phone.s.SyncSnoozed(bg))
			mac.sync(t)
			_, id := mac.first(t, "m@x")
			require.NoError(t, mac.s.MoveToRole(bg, []int64{id}, "archive"))
			mac.sync(t)
			phone.sync(t)
			phone.sync(t)
			assert.Equal(t, []string{"known@x"}, phone.inbox(t))
		})
	}
}

// Without any snooze, a mail that one device archives and another deletes goes
// to the Trash, and nobody is told of a problem.
func TestArchivedAndDeletedOnGmailIsNoProblem(t *testing.T) {
	im, ds := newDevices(t, 2, testmail.Gmail())
	mac, phone := ds[0], ds[1]
	im.AddGmail(eml("m@x", "Bob <bob@example.com>", "alice@example.org", "m", dayAt(5), "m"), nil, "INBOX", testmail.GmailAllMail)
	mac.sync(t)
	phone.sync(t)
	_, id := phone.first(t, "m@x")
	require.NoError(t, phone.s.MoveToRole(bg, []int64{id}, "archive"))
	_, id = mac.first(t, "m@x")
	require.NoError(t, mac.s.Delete(bg, []int64{id}))
	mac.sync(t)
	failed := failures(phone)
	phone.sync(t)
	phone.sync(t)
	assert.Empty(t, failed())
}

// The states of one Snooze are all of its moment: what he does half a minute
// later on another device comes after every one of them.
func TestSnoozeManyAtOnce(t *testing.T) {
	mac, phone, put := leftPair(t, "move")
	const n = 60
	for i := range n {
		put(fmt.Sprintf("c%d@x", i))
	}
	leftSettle(t, mac, phone)
	var ths []int64
	for i := range n {
		th, _ := mac.first(t, fmt.Sprintf("c%d@x", i))
		ths = append(ths, th)
	}
	_, err := mac.s.Snooze(bg, ths, mac.clock.Now().Add(50*time.Hour))
	require.NoError(t, err)
	mac.sync(t)
	mac.clock.Advance(30 * time.Second)
	phone.clock.Advance(30 * time.Second)
	last := store.Str(mac.rows(t, "SELECT k.message_id_hdr FROM snoozes s JOIN snooze_mail k ON k.snooze_id = s.id WHERE k.message_id_hdr LIKE 'c%' ORDER BY s.seq DESC, s.id DESC LIMIT 1")[0][0])
	_, id := phone.first(t, last)
	require.NoError(t, phone.s.MoveToRole(bg, []int64{id}, "archive"))
	leftSettle(t, phone, mac)
	assert.Equal(t, []string{"Archive"}, everywhere(t, mac, last, "INBOX", mail.SnoozeFolder, "Archive", "Trash"))
}
