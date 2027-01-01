package app

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/archivetest"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
)

const testArchiveKey = "archive-key-0123456789"

func archivedInvoice(n int) archivetest.Mail {
	return archivetest.Mail{ID: int64(n), MessageID: fmt.Sprintf("<old-%d@example.com>", n), Account: "alice@example.com", From: "carol@example.com", FromName: "Carol",
		To: []string{"alice@example.com"}, Cc: []string{"dave@example.com"}, Subject: fmt.Sprintf("Old invoice %d", n), Text: "from another time",
		Date: time.Date(2014, 3, 1, 12, 0, 0, 0, time.UTC).AddDate(0, 0, n)}
}

// archivePalette is ⌘K over a mailbox with "Invoice today", and an archive
// of mails, set or not.
func archivePalette(t *testing.T, set bool, mails ...archivetest.Mail) (*harness, *archivetest.Server) {
	t.Helper()
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("Bob <bob@example.com>", "alice@example.com", "Invoice today", "pay", coretest.MessageID("here@example.com")))
	h.syncNow(accs[0])
	h.waitMail("a thread", func() bool { return len(h.items()) == 1 })
	a := archivetest.Start(t, testArchiveKey, mails...)
	if set {
		if err := h.env.Svc.SetArchiveServer(t.Context(), core.ArchiveServer{URL: a.URL, Key: a.Key}); err != nil {
			t.Fatal(err)
		}
	}
	h.tt.Key(ui.Cmd, ui.KeyK)
	h.until("the palette", func() bool { return paletteShown(h) })
	return h, a
}

func searches(a *archivetest.Server) (out []archivetest.Request) {
	for _, r := range a.Requests() {
		if r.Path == "/v1/search" {
			out = append(out, r)
		}
	}
	return out
}

func TestPaletteArchiveOnlyWhenSetAndAsked(t *testing.T) {
	h, a := archivePalette(t, false, archivedInvoice(1))
	h.typeText("invoice")
	h.seePalette("Invoice today")
	if inPalette(h, i18n.T("palette.archive")) {
		t.Fatal("the archive is offered though none is set")
	}
	h.tt.Key(0, ui.KeyEscape)
	h.until("closed", func() bool { return !paletteShown(h) })
	if err := h.env.Svc.SetArchiveServer(t.Context(), core.ArchiveServer{URL: a.URL, Key: a.Key}); err != nil {
		t.Fatal(err)
	}
	h.tt.Key(ui.Cmd, ui.KeyK)
	h.until("the palette knows the archive", func() bool { return paletteShown(h) && h.app.archiveSet })
	if inPalette(h, i18n.T("palette.archive")) {
		t.Fatal("the archive is offered with nothing to search")
	}
	h.typeText("invoice")
	h.seePalette("Invoice today")
	h.seePalette(i18n.T("palette.archive"))
	if n := len(searches(a)); n != 0 {
		t.Fatalf("%d searches before the user asked", n)
	}
	h.click(i18n.T("palette.archive"))
	h.seePalette("Old invoice 1")
	if !paletteShown(h) || !inPalette(h, "Invoice today") {
		t.Fatal("the archive's results took the place of the list's")
	}
	h.typeText(" nothing")
	h.seePalette(i18n.T("palette.archive"))
	h.until("the other search's results gone", func() bool { return !inPalette(h, "Old invoice 1") })
	h.see(i18n.Tf("palette.empty.title", "invoice nothing")) // still said, over the archive's row
	h.click(i18n.T("palette.archive"))
	h.seePalette(i18n.T("palette.archive.none"))
	if s := searches(a); len(s) != 2 || s[0].Query.Get("q") != "invoice" {
		t.Fatalf("searches %+v", s)
	}
}

// ↵ sends nothing to the archive unless the arrows chose its row: not when it
// is the first, nor when it comes under a pointer that rests.
func TestPaletteArchiveReturnKey(t *testing.T) {
	h, a := archivePalette(t, true, archivedInvoice(1))
	row, p := i18n.T("palette.archive"), &h.app.palette
	h.until("the palette knows the archive", func() bool { return h.app.archiveSet })
	h.typeText("zzz")
	h.see(i18n.Tf("palette.empty.title", "zzz"))
	h.seePalette(row)
	if len(p.rows) != 1 || p.chosen(0) {
		t.Fatalf("%d rows, the first chosen: %v", len(p.rows), p.chosen(0))
	}
	h.tt.Key(0, ui.KeyEnter)
	h.hover(row)
	h.until("the row under the pointer", func() bool { return p.chosen(0) })
	h.tt.Key(0, ui.KeyEnter)
	h.still()
	if n := len(searches(a)); n != 0 || !paletteShown(h) || p.arch.key != "" {
		t.Fatalf("↵ alone sent %d searches", n)
	}
	h.tt.MoveTo(ui.Point{X: 1, Y: 1})
	h.until("the pointer gone", func() bool { return !p.chosen(0) })
	h.tt.Key(0, ui.KeyDown)
	h.until("the row chosen", func() bool { return p.sel == 0 && p.chosen(0) })
	h.typeText("z") // another search: the choice starts over
	h.see(i18n.Tf("palette.empty.title", "zzzz"))
	h.tt.Key(0, ui.KeyEnter)
	h.still()
	if n := len(searches(a)); n != 0 {
		t.Fatalf("a choice made for other words sent %d searches", n)
	}
	h.tt.Key(0, ui.KeyDown)
	h.tt.Key(0, ui.KeyEnter)
	h.seePalette(i18n.T("palette.archive.none"))
	if s := searches(a); len(s) != 1 || s[0].Query.Get("q") != "zzzz" {
		t.Fatalf("searches %+v", s)
	}
}

// With nothing found here, ↵ runs the command below the archive's row, as it
// does without an archive.
func TestPaletteArchiveLeavesReturnToCommands(t *testing.T) {
	h, a := archivePalette(t, true, archivedInvoice(1))
	p := &h.app.palette
	h.until("the palette knows the archive", func() bool { return h.app.archiveSet })
	h.typeText(i18n.T("palette.action.settings"))
	h.seePalette(i18n.T("palette.archive"))
	h.until("the command chosen", func() bool {
		return len(p.rows) == 2 && p.rows[0].asks && p.sel == 1 && p.hl != ""
	})
	h.tt.Key(0, ui.KeyEnter)
	h.until("the settings", func() bool { return h.app.route.Page == PageSettings })
	if n := len(searches(a)); n != 0 {
		t.Fatalf("%d searches", n)
	}
}

// A sender alone is not searched by meaning, and nothing was missed.
func TestPaletteArchiveSenderAlone(t *testing.T) {
	h, _ := archivePalette(t, true, archivedInvoice(1))
	p := &h.app.palette
	h.post(func() {
		p.filters = []palFilter{{kind: "from", label: "Carol", set: func(f *searchFilters) { f.from = "carol@example.com" }}}
		p.find()
	})
	h.click(i18n.T("palette.archive"))
	h.seePalette("Old invoice 1")
	if inPalette(h, i18n.T("palette.archive.words")) {
		t.Error("the archive is said to have searched by words only, without words")
	}
}

// The archive gets the filters it knows, and the row names the others.
func TestPaletteArchiveFilters(t *testing.T) {
	h, a := archivePalette(t, true, archivedInvoice(1))
	h.typeText("/")
	h.until("the filter list", func() bool { return filtersShown(h) })
	h.tt.Key(0, ui.KeyDown)
	h.tt.Key(0, ui.KeyEnter) // unread
	h.typeText("/")
	h.until("the filter list", func() bool { return filtersShown(h) })
	for range 3 {
		h.tt.Key(0, ui.KeyDown)
	}
	h.tt.Key(0, ui.KeyEnter) // the account
	h.typeText("invoice")
	h.see(i18n.Tf("palette.archive.without", i18n.T("mail.filter.unread")))
	h.click(i18n.T("palette.archive"))
	h.seePalette("Old invoice 1")
	if q := searches(a)[0].Query; q.Get("account") != "alice@example.com" || q.Get("q") != "invoice" || len(q) != 2 {
		t.Fatalf("asked for %v", q)
	}

	p := palette{a: h.app, query: "devis"}
	for _, c := range []struct {
		from, text, sender string
	}{{"Carol <carol@example.com>", "devis", "carol@example.com"}, {"carol@example.com", "devis", "carol@example.com"}, {"carol", "devis carol", ""}, {"@example.com", "devis @example.com", ""}} {
		p.filters = []palFilter{{kind: "from", set: func(f *searchFilters) { f.from = c.from }}, {kind: "attach", set: func(f *searchFilters) { f.attach = true }}, {kind: "span", set: func(f *searchFilters) { f.span = 4 }}}
		q, without, ok := p.archiveQuery()
		if !ok || len(without) != 0 || q.Text != c.text || q.From != c.sender || !q.HasAttachments || q.Since.IsZero() {
			t.Errorf("%s: %+v, without %v", c.from, q, without)
		}
	}
}

func TestPaletteArchivePagesAndErrors(t *testing.T) {
	mails := []archivetest.Mail{}
	for i := 1; i <= 30; i++ {
		mails = append(mails, archivedInvoice(i))
	}
	here := archivedInvoice(40) // the list shows this one already
	here.MessageID, here.From = "<here@example.com>", "bob@example.com"
	h, a := archivePalette(t, true, append(mails, here)...)
	a.WordsOnly(true)
	h.typeText("invoice")
	h.seePalette("Invoice today")
	a.Answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	h.click(i18n.T("palette.archive"))
	h.seePalette(i18n.T("error.archive_unavailable"))
	h.seePalette(i18n.T("common.retry"))

	hold := make(chan struct{})
	a.Answer(func(w http.ResponseWriter, r *http.Request) { <-hold; http.Error(w, "", http.StatusUnauthorized) })
	h.click(i18n.T("error.archive_unavailable"))
	h.seePalette(i18n.T("palette.archive.searching"))
	close(hold)
	h.seePalette(i18n.T("error.archive_key"))

	a.Answer(nil)
	h.click(i18n.T("error.archive_key"))
	h.seePalette("Old invoice 30")
	h.seePalette(i18n.T("palette.archive.words"))
	if inPalette(h, "Old invoice 40") {
		t.Error("a mail the list shows is there twice")
	}
	if n := len(h.app.palette.arch.hits); n != archivetest.PageSize {
		t.Fatalf("%d hits", n)
	}
	p := &h.app.palette
	h.post(func() {
		p.choose(slices.IndexFunc(p.rows, func(it palItem) bool { return it.title == i18n.T("palette.archive.more") }))
	})
	h.until("the second page", func() bool { return len(p.arch.hits) == 31 && p.arch.next == 0 })
	if inPalette(h, i18n.T("palette.archive.more")) {
		t.Error("more is offered at the end")
	}
	if s := searches(a); s[len(s)-1].Query.Get("offset") != "25" {
		t.Errorf("the last search asked for %v", s[len(s)-1].Query)
	}
}

func TestArchivedMailPage(t *testing.T) {
	m := archivedInvoice(7)
	m.HTML = `<p>Bonjour</p><img src="https://img.example/a.png">`
	m.Files = []archivetest.File{{ID: "f1", Name: "facture.pdf", Type: "application/pdf", Data: []byte("%PDF old")}}
	h, a := archivePalette(t, true, m, archivedInvoice(8))
	from := h.app.route
	h.typeText("invoice")
	h.seePalette("Invoice today")
	h.click(i18n.T("palette.archive"))
	h.seePalette("Old invoice 7")
	h.click("Old invoice 7")
	h.until("the page", func() bool { return h.app.route == Route{Page: PageArchived, Archived: 7} && !paletteShown(h) })
	h.see(i18n.T("archive.note"))
	h.see("<carol@example.com>")
	h.see(i18n.Tf("reader.cc", "dave@example.com"))
	h.see(i18n.Plural("reader.images_not_loaded", 1))
	v := h.plat.view(-7)
	if v == nil {
		t.Fatal("no body page")
	}
	h.post(func() { h.app.BodyHeight(v, -7, 300); h.app.BodyPainted(v, -7) })
	h.until("the body at its height", func() bool { box, ok := h.viewBox(v); return ok && box.H > 290 }) // it scans every other line
	h.post(func() { h.app.BodyLink(v, "https://example.com/x") })
	h.until("the link asks first", func() bool { return h.app.linkOpen })
	h.post(func() { h.app.linkOpen = false })
	h.post(func() { h.app.BodyAct(v, "delete"); h.app.BodyPrint(v) })
	h.until("printed", func() bool { return slices.Contains(h.plat.Calls(), "Print -7") })

	// Its attachment.
	h.click("facture.pdf")
	path := h.callArg("OpenPath")
	if data, err := os.ReadFile(path); err != nil || string(data) != "%PDF old" || filepath.Base(path) != "facture.pdf" {
		t.Fatalf("opened %q: %q, %v", path, data, err)
	}

	// Its answers.
	h.clickEnabled(i18n.T("reader.reply_all"))
	d := h.draft(h.composeOpened(0))
	if d.Mode != "reply_all" || !slices.Equal(d.Cc, []string{"dave@example.com"}) || !strings.Contains(d.HTML, "Bonjour") {
		t.Fatalf("draft %+v", d)
	}
	h.clickEnabled(i18n.T("reader.forward"))
	f := h.draft(h.composeOpened(d.ID))
	if f.Mode != "forward" || len(f.Attachments) != 1 {
		t.Fatalf("forward %+v", f)
	}
	h.until("ready again", func() bool { return h.enabled(i18n.T("reader.reply")) })
	h.tt.Key(ui.Cmd, ui.KeyR)
	r := h.draft(h.composeOpened(f.ID))
	if r.Mode != "reply" || len(r.Cc) != 0 {
		t.Fatalf("⌘R made %+v", r)
	}
	h.until("ready again", func() bool { return h.enabled(i18n.T("reader.reply")) })
	h.post(func() {
		if s := h.app.menuState(); !s.Reply || s.Mail || s.Document {
			t.Errorf("menu %+v", s)
		}
		h.app.RunMenuCommand(MenuReplyAll)
	})
	if all := h.draft(h.composeOpened(r.ID)); all.Mode != "reply_all" {
		t.Fatalf("the menu made %+v", all)
	}

	// Escape goes back to the search as it was, then the palette closes.
	asked := len(searches(a))
	h.tt.Key(0, ui.KeyEscape)
	h.until("the results again", func() bool { return h.app.route == from && inPalette(h, "Old invoice 8") })
	if h.plat.view(-7) != nil {
		t.Error("the body page outlives the screen")
	}
	if len(searches(a)) != asked {
		t.Error("going back asked the archive again")
	}
	h.tt.Key(0, ui.KeyEscape)
	h.until("closed", func() bool { return !paletteShown(h) })
	if h.app.route != from {
		t.Fatalf("route %+v", h.app.route)
	}

	// From the body's own page too, and forward reads the mail again.
	h.post(func() { h.app.Navigate(1) })
	h.until("the page again", func() bool { return h.plat.view(-7) != nil })
	h.post(func() { h.app.BodyNavigate(h.plat.view(-7), -1) })
	h.until("back", func() bool { return h.app.route == from })
}

func TestArchivedMailPageError(t *testing.T) {
	h, a := archivePalette(t, true, archivedInvoice(7))
	h.tt.Key(0, ui.KeyEscape)
	h.navigate(Route{Page: PageArchived, Archived: 99})
	h.see(i18n.T("error.archive_gone"))
	if h.enabled(i18n.T("reader.reply")) {
		t.Error("a mail that did not come can be answered")
	}
	a.Answer(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id":99,"subject":"Now here","text":"x"}`)
	})
	h.click(i18n.T("common.retry"))
	h.see("Now here")
}

// A search under way does not hold up the next one, whose answer alone shows.
func TestPaletteArchiveSearchReplaced(t *testing.T) {
	h, a := archivePalette(t, true, archivedInvoice(1))
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	a.Answer(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "invoice" {
			select {
			case <-hold:
			case <-r.Context().Done():
			}
		}
		_, _ = io.WriteString(w, `{"hits":[{"id":5,"subject":"Second search","from":"x@example.com"}],"next":0,"meaning":true}`)
	})
	h.typeText("invoice")
	h.click(i18n.T("palette.archive"))
	h.seePalette(i18n.T("palette.archive.searching"))
	h.typeText(" old")
	h.click(i18n.T("palette.archive"))
	h.seePalette("Second search")
}

// A search ends on the server too once the palette closes or has other words.
func TestPaletteArchiveSearchLeft(t *testing.T) {
	h, a := archivePalette(t, true, archivedInvoice(1))
	left := make(chan struct{}, 2)
	a.Answer(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done(); left <- struct{}{} })
	gone := func() bool { return len(left) > 0 }
	h.typeText("invoice")
	h.click(i18n.T("palette.archive"))
	h.seePalette(i18n.T("palette.archive.searching"))
	h.typeText("s")
	h.until("the first search ended", gone)
	<-left
	h.tt.Key(0, ui.KeyBackspace)
	h.seePalette(i18n.T("palette.archive")) // not "nothing found"
	h.click(i18n.T("palette.archive"))
	h.seePalette(i18n.T("palette.archive.searching"))
	h.tt.Key(0, ui.KeyEscape)
	h.until("the second search ended", gone)
}

// The set-up of a phone says that the archive's key goes along.
func TestSettingsDeviceNamesTheArchive(t *testing.T) {
	h, _, _ := deviceHarness(t)
	a := archivetest.Start(t, testArchiveKey)
	if err := h.env.Svc.SetArchiveServer(t.Context(), core.ArchiveServer{URL: a.URL, Key: a.Key}); err != nil {
		t.Fatal(err)
	}
	h.click(i18n.T("settings.device.button"))
	h.see(i18n.T("settings.device.archive"))
}

// A hit that this computer holds opens as any mail.
func TestPaletteArchiveOpensLocalMail(t *testing.T) {
	here := archivedInvoice(40)
	here.MessageID, here.From, here.Subject, here.Means = "<here@example.com>", "bob@example.com", "Invoice today", "roofing"
	h, _ := archivePalette(t, true, here)
	h.typeText("roofing") // which this computer does not find
	h.see(i18n.Tf("palette.empty.title", "roofing"))
	h.click(i18n.T("palette.archive"))
	h.seePalette("Invoice today")
	want := h.items()[0]
	p := &h.app.palette
	h.post(func() { p.choose(slices.IndexFunc(p.rows, func(it palItem) bool { return it.hit != nil })) })
	h.until("the mail", func() bool { return h.app.route.Page == PageMail && h.app.route.ThreadID == want.threadID() })
}

func TestSettingsArchive(t *testing.T) {
	h, _ := quietAccount(t)
	a := archivetest.Start(t, testArchiveKey)
	p := h.openSettings("archive")
	h.see(i18n.T("settings.archive.help"))
	if h.enabled(i18n.T("common.save")) {
		t.Error("an empty form can be saved")
	}
	save := func(url, key string) {
		h.post(func() { p.archive.url, p.archive.key = url, key })
		h.drain()
		h.clickEnabled(i18n.T("common.save"))
	}
	save("http://archive.example", testArchiveKey)
	h.see(i18n.T("error.archive_server"))
	save(a.URL, "wrong-key-0123456789")
	h.see(i18n.T("error.archive_key"))
	save(a.URL, testArchiveKey)
	h.see(i18n.T("settings.archive.saved"))
	h.until("the key gone from the form", func() bool { return p.archive.saved == a.URL && p.archive.key == "" && h.app.archiveSet })

	h.post(func() { p.archive.url = "https://other.example" })
	h.drain()
	h.tt.Frame()
	if h.enabled(i18n.T("common.save")) {
		t.Error("the saved key can go to another address")
	}
	h.click(i18n.T("settings.archive.remove"))
	h.until("forgotten", func() bool { return p.archive.saved == "" && !h.app.archiveSet })
	if got, err := h.env.Svc.GetArchiveServer(t.Context()); err != nil || got != (core.ArchiveServer{}) {
		t.Errorf("still there: %+v, %v", got, err)
	}
}
