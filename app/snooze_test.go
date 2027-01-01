package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

func snoozeHarness(t *testing.T) (*harness, core.Account) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.clock.mu.Lock()
	h.clock.now = time.Now() // the engine's clock: it refuses a time gone by
	h.clock.mu.Unlock()
	base := h.clock.Now()
	for i, s := range []string{"first", "second"} {
		h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", s, "x", at(base, i+1)))
	}
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	return h, accs[0]
}

// B offers the times, one puts the mail away, and the toast takes it back.
func TestSnoozeKeyAndUndo(t *testing.T) {
	h, _ := snoozeHarness(t)
	h.click("first")
	h.waitMail("first read by the reader", func() bool { return h.items()[0].Unread == 0 })
	h.click("first")
	h.tt.Key(0, ui.KeyB)
	h.see(i18n.T("mail.snooze.note"))
	times := core.SnoozeTimesAt(h.clock.Now())
	i := slices.IndexFunc(times, func(s core.SnoozeTime) bool { return s.Kind == "tomorrow" })
	tomorrow := times[i]
	h.click(snoozeTimeName(tomorrow) + " · " + h.app.snoozeReadout(tomorrow.At))
	h.waitMail("first away", func() bool { return len(h.items()) == 1 && h.app.mail.snoozed == 1 })
	h.see(i18n.Tf("mail.snooze.done", h.app.snoozeReadout(tomorrow.At)))
	h.click(i18n.T("compose.undo"))
	h.waitMail("first back", func() bool { return len(h.items()) == 2 && h.app.mail.snoozed == 0 })
	if it := h.items()[0]; it.Subject != "first" || it.Unread != 0 || !it.Returned.IsZero() {
		t.Fatalf("after the undo: %+v", it)
	}
}

// The sidebar's list shows what waits by when it returns; a mail brought back
// from it is on top of the inbox, unread and marked.
func TestSnoozedList(t *testing.T) {
	h, acc := snoozeHarness(t)
	h.post(func() {
		p := h.app.mail
		p.snooze([]mailItem{p.items[0]}, h.clock.Now().Add(72*time.Hour))
		p.snooze([]mailItem{p.items[1]}, h.clock.Now().Add(48*time.Hour))
		live.Bump()
	})
	h.waitMail("both away", func() bool { return len(h.items()) == 0 && h.app.mail.snoozed == 2 })
	h.waitMail("none counted as unread", func() bool { return h.app.unread[acc.ID] == 0 })
	h.click(i18n.T("mail.unified.snoozed"))
	h.waitMail("the list", func() bool { return len(h.items()) == 2 })
	if a, b := h.items()[0], h.items()[1]; a.Subject != "second" || b.Subject != "first" || !a.Date.Before(b.Date) {
		t.Fatalf("not by return: %q %v, %q %v", a.Subject, a.Date, b.Subject, b.Date)
	}
	if title, _ := h.app.mail.Title(); title != i18n.T("mail.unified.snoozed") {
		t.Fatalf("title %q", title)
	}
	h.post(func() {
		h.app.mail.snooze([]mailItem{h.app.mail.items[1]}, h.clock.Now().Add(24*time.Hour))
		live.Bump()
	})
	h.waitMail("another time sorts it first", func() bool { return len(h.items()) == 2 && h.items()[0].Subject == "first" })
	h.post(func() { h.app.mail.doAct("inbox", []mailItem{h.app.mail.items[1]}); live.Bump() })
	h.waitMail("second left the list", func() bool { return len(h.items()) == 1 && h.app.mail.snoozed == 1 })
	h.click(i18n.T("mail.unified.inbox"))
	h.waitMail("second in the inbox", func() bool {
		return len(h.items()) == 1 && h.items()[0].Subject == "second" && !h.items()[0].Returned.IsZero() && h.items()[0].Unread == 1
	})
	// Deleting mail that waits works from its list.
	h.click(i18n.T("mail.unified.snoozed"))
	h.waitMail("the list again", func() bool { return len(h.items()) == 1 && h.items()[0].Subject == "first" })
	h.post(func() { h.app.mail.doAct("delete", h.app.mail.items); live.Bump() })
	h.waitMail("deleted", func() bool { return len(h.items()) == 0 && h.folderOf(acc, "trash").Total == 1 })
}

// Where no mail of an inbox shows, the menus and the B key offer no snooze, and
// say why; a search offers it.
func TestSnoozeOnlyFromInbox(t *testing.T) {
	h, acc := snoozeHarness(t)
	h.post(func() { h.app.mail.doAct("archive", []mailItem{h.app.mail.items[0]}); live.Bump() })
	h.waitMail("first archived", func() bool { return len(h.items()) == 1 && h.folderOf(acc, "archive").Total == 1 })
	h.waitMail("snooze in the inbox", func() bool { return h.app.mail.cannotSnooze(h.app.mail.items) == "" })
	h.click(i18n.T("mail.folder.archive"))
	h.waitMail("none in the archive", func() bool {
		return len(h.items()) == 1 && h.items()[0].Subject == "first" && h.app.mail.cannotSnooze(h.app.mail.items) == i18n.T("error.snooze_nothing")
	})
	h.post(func() { h.app.mail.doAct("snooze", h.app.mail.items); live.Bump() })
	h.see(i18n.T("error.snooze_nothing"))
	h.waitMail("no time offered", func() bool { return !h.app.mail.snoozing.open })
	// Found in the palette, a mail may be anywhere.
	h.post(func() { h.app.mail.askSnoozeMessage(h.app.mail.items[0].Msg); live.Bump() })
	h.waitMail("the times", func() bool { return h.app.mail.snoozing.open })
}

func TestWaitTime(t *testing.T) {
	now := time.Date(2027, 1, 6, 9, 0, 0, 0, time.UTC) // a Wednesday
	for want, at := range map[string]time.Time{
		i18n.FormatTime(now.Add(3 * time.Hour)):               now.Add(3 * time.Hour),
		i18n.T("mail.weekday.1") + " " + i18n.FormatTime(now): now.AddDate(0, 0, 5),
		i18n.FormatDate(now.AddDate(0, 0, 9), now):            now.AddDate(0, 0, 9),
	} {
		if got := waitTime(now, at); got != want {
			t.Errorf("%v: %q, want %q", at, got, want)
		}
	}
}

// Mail that comes back on time notifies, as a reminder does; mail the user
// brings back does not.
func TestSnoozeReturnNotifies(t *testing.T) {
	r := newNotifierRig(t, func(s *core.Settings) { s.NotifyPreview = true })
	r.deliver("INBOX", coretest.Msg("bob@example.com", "alice@example.com", "remind me", "x"))
	r.waitNotes(1)
	page, err := r.env.Svc.ListThreads(t.Context(), core.View{Unified: "inbox"}, "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("inbox %v, %v", page.Items, err)
	}
	ids := []int64{page.Items[0].ID}
	snooze := func(d time.Duration) {
		t.Helper()
		if _, err := r.env.Svc.Snooze(t.Context(), ids, time.Now().Add(d)); err != nil {
			t.Fatal(err)
		}
		if err := r.env.Svc.SyncNow(t.Context(), r.acc.ID); err != nil {
			t.Fatal(err)
		}
	}
	snooze(time.Hour)
	if _, err := r.env.Svc.Unsnooze(t.Context(), ids); err != nil {
		t.Fatal(err)
	}
	snooze(2 * time.Hour)
	r.env.AdvanceClock(3 * time.Hour)
	if err := r.env.Svc.SyncNow(t.Context(), r.acc.ID); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); len(r.sink.Notes()) < 2 && time.Now().Before(end); { // the event may still be on its way
		r.clock.advance(NotifyWait)
		time.Sleep(time.Millisecond)
	}
	if notes := r.waitNotes(2); len(notes) != 2 || notes[1].Subtitle != "remind me" {
		t.Fatalf("notes %+v", notes)
	}
}
