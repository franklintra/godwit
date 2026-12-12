package app

import (
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
)

// The sender's menu on a message of a conversation replies to, replies to all
// of or forwards that message; the title bar still answers the conversation's
// newest.
func TestReplyToChosenMessage(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc, base := accs[0], h.clock.Now()
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Plan", "first words", coretest.MessageID("p1@x"), at(base, 3)))
	h.put(acc, "INBOX", coretest.Msg("carol@example.com", acc.Email, "Re: Plan", "a question", coretest.MessageID("p2@x"),
		coretest.InReplyTo("p1@x"), coretest.Header("Cc: dave@example.com"), at(base, 2)))
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Re: Plan", "something else", coretest.MessageID("p3@x"),
		coretest.InReplyTo("p2@x"), at(base, 1)))
	h.syncNow(acc)
	h.waitMail("the thread", func() bool { return len(h.items()) == 1 })
	item := h.items()[0]
	msgs := h.messages(item.ID)
	if len(msgs) != 3 {
		t.Fatalf("%d messages in the thread", len(msgs))
	}
	mid := msgs[1]
	h.openThread(item.ID)
	h.seeBody(msgs[2].ID)
	r := h.app.mail.reader
	h.post(func() { r.toggle(mid.ID) })
	h.seeBody(mid.ID)

	var last int64
	choose := func(item string) core.Draft {
		t.Helper()
		h.click("carol@example.com")
		if !slices.Contains(h.tt.Menu(), i18n.T("reader.copy_address")) {
			t.Fatalf("menu %q", h.tt.Menu())
		}
		if err := h.tt.ChooseMenuItem(item); err != nil {
			t.Fatalf("%v; menu %q", err, h.tt.Menu())
		}
		h.drain()
		last = h.composeOpened(last)
		return h.draft(last)
	}

	if d := choose(i18n.T("reader.reply_all")); d.SourceMessageID != mid.ID || d.Mode != "reply_all" ||
		!slices.Contains(d.To, "carol@example.com") || !slices.Contains(d.Cc, "dave@example.com") {
		t.Errorf("reply all from the middle message: %+v", d)
	}
	if d := choose(i18n.T("reader.reply")); d.SourceMessageID != mid.ID || d.Mode != "reply" ||
		!slices.Equal(d.To, []string{"carol@example.com"}) || slices.Contains(d.Cc, "dave@example.com") {
		t.Errorf("reply from the middle message: %+v", d)
	}
	if d := choose(i18n.T("reader.forward")); d.SourceMessageID != mid.ID || d.Mode != "forward" {
		t.Errorf("forward from the middle message: %+v", d)
	}

	h.post(func() { r.draft("reply_all") })
	last = h.composeOpened(last)
	if d := h.draft(last); d.SourceMessageID != msgs[2].ID {
		t.Errorf("the title bar answers %d, want the newest, %d", d.SourceMessageID, msgs[2].ID)
	}
}
