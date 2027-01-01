package app

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

// calendarOf is a request of camille's to alice on day, with extra lines.
func calendarOf(day time.Time, lines ...string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:point@atelier.example\r\nDTSTAMP:20270104T091500Z\r\n" +
		"DTSTART;TZID=America/New_York:" + day.Format("20060102") + "T080000\r\nDTEND;TZID=America/New_York:" + day.Format("20060102") + "T090000\r\n" +
		"SUMMARY:Point maquette\r\nLOCATION:12 rue des Lilas\\, Paris\r\nX-GOOGLE-CONFERENCE:https://meet.google.com/abc-defg-hij\r\nRRULE:FREQ=WEEKLY;COUNT=4\r\n" +
		"ORGANIZER;CN=Camille Moreau:mailto:camille@atelier.example\r\nATTENDEE;PARTSTAT=ACCEPTED;CN=Camille Moreau:mailto:camille@atelier.example\r\n" +
		"ATTENDEE;PARTSTAT=NEEDS-ACTION;CN=Alice:mailto:alice@example.com\r\nATTENDEE;PARTSTAT=TENTATIVE;CN=Hugo Bernard:mailto:hugo@projet.example\r\n" +
		strings.Join(append(lines, ""), "\r\n") + "END:VEVENT\r\nEND:VCALENDAR\r\n")
}

// invitationHarness shows an invitation from from, in English.
func invitationHarness(t *testing.T, from string, cal []byte) (*harness, core.Account, int64) {
	t.Helper()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("zh-Hans") })
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	i18n.SetLanguage("en")
	live.Bump()
	m := h.deliverOne(accs[0], coretest.Msg(from, accs[0].Email, "Invitation", "Hello.", coretest.Attachment("invite.ics", "text/calendar; charset=utf-8", cal)))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	return h, accs[0], m.ID
}

func (h *harness) invitation(id int64) core.Invitation {
	h.t.Helper()
	v, err := h.env.Svc.GetInvitation(context.Background(), id, "en")
	if err != nil || v == nil {
		h.t.Fatal(v, err)
	}
	return *v
}

// picture writes what shows to $GODWIT_SHOTS, to look at.
func (h *harness) picture(name string) {
	dir := os.Getenv("GODWIT_SHOTS")
	if dir == "" {
		return
	}
	h.tt.Advance(time.Second)
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		h.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, h.tt.Image()); err != nil {
		h.t.Fatal(err)
	}
}

func TestInvitationCard(t *testing.T) {
	day := time.Now().AddDate(0, 0, 20)
	h, acc, id := invitationHarness(t, "Camille Moreau <camille@atelier.example>", calendarOf(day))
	h.see("Point maquette")
	h.see("12 rue des Lilas, Paris")
	h.see("meet.google.com")
	h.see("Organizer: Camille Moreau")
	h.see("3 guests · 1 yes · 1 maybe · 1 no reply")
	h.see("invite.ics") // it stays an attachment
	h.picture("invitation")
	h.click("3 guests · 1 yes · 1 maybe · 1 no reply")
	h.see("Hugo Bernard")

	h.click("Accept")
	h.see("You accepted")
	h.see("3 guests · 2 yes · 1 maybe")
	h.see("已接受：Point maquette · alice@example.com") // the outbox's toast, in the language of the settings
	h.picture("invitation-accepted")
	h.click("Undo")
	h.until("the card asks again", func() bool { return h.count("You accepted") == 0 && h.invitation(id).Answer == nil })
	if _, composed := h.lastCompose(); h.outbox(acc) != 0 || composed {
		t.Fatalf("%d items left, compose opened: %v", h.outbox(acc), composed)
	}

	h.click("Add a note…")
	h.click("A note for the organizer, sent with your answer")
	h.typeText("See you there")
	h.picture("invitation-note")
	h.click("Decline")
	h.see("You declined")
	if a := h.invitation(id).Answer; a == nil || a.Status != "declined" || a.Note != "See you there" {
		t.Fatalf("answer %+v", a)
	}

	h.click("Add to Calendar")
	if p := h.callArg("OpenPath"); filepath.Base(p) != "Point maquette.ics" {
		t.Fatalf("opened %q", p)
	}
}

// The organizer is not the sender: the answer shows where it goes, and only
// the second click sends it.
func TestInvitationCardAsks(t *testing.T) {
	h, acc, id := invitationHarness(t, "Eve <eve@elsewhere.example>", calendarOf(time.Now().AddDate(0, 0, 20)))
	h.see("camille@atelier.example, the organizer, is not who sent this email.")
	h.click("Accept")
	h.see("Your answer goes to camille@atelier.example, who will know that you read this email.")
	h.picture("invitation-asks")
	if n := h.outbox(acc); n != 0 {
		t.Fatal("sent before the user confirmed")
	}
	h.click("Cancel")
	h.click("Accept")
	h.click("Send Answer")
	h.see("You accepted")
	if a := h.invitation(id).Answer; a == nil || a.Status != "accepted" {
		t.Fatalf("answer %+v", a)
	}
}

func TestInviteWhen(t *testing.T) {
	i18n.SetLanguage("fr")
	t.Cleanup(func() { i18n.SetLanguage("zh-Hans") })
	paris, _ := time.LoadLocation("Europe/Paris")
	now := time.Date(2027, 1, 5, 9, 0, 0, 0, paris)
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, c := range []struct {
		start, end  string
		allDay      bool
		zone        string
		offset      int
		when, there string
	}{
		{"2027-01-14T13:00:00Z", "2027-01-14T14:00:00Z", false, "Europe/Paris", 3600, "jeudi 14 janvier 2027, 14:00\u2009–\u200915:00", ""},
		{"2027-01-14T13:00:00Z", "2027-01-14T14:00:00Z", false, "", 0, "jeudi 14 janvier 2027, 14:00\u2009–\u200915:00", ""},
		{"2027-01-14T13:00:00Z", "2027-01-14T14:00:00Z", false, "America/New_York", -5 * 3600, "jeudi 14 janvier 2027, 14:00\u2009–\u200915:00", "08:00\u2009–\u200909:00 (New York)"},
		{"2027-01-14T23:30:00Z", "2027-01-15T00:30:00Z", false, "", -8 * 3600, "vendredi 15 janvier 2027, 00:30\u2009–\u200901:30", "jeudi 14 janvier, 15:30\u2009–\u200916:30 (UTC-08:00)"},
		{"2027-02-13T00:00:00Z", "2027-02-14T00:00:00Z", true, "", 0, "samedi 13 février 2027, toute la journée", ""},
		{"2027-02-13T00:00:00Z", "2027-02-16T00:00:00Z", true, "", 0, "samedi 13\u2009–\u2009lundi 15 février 2027", ""},
	} {
		when, there := inviteWhen(at(c.start), at(c.end), c.allDay, c.zone, c.offset, now)
		if when != c.when || there != c.there {
			t.Errorf("%s: %q, %q", c.start, when, there)
		}
	}
}
