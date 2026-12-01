package core

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func msgIDs(ms []MessageSummary) []int64 {
	var out []int64
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

func addConversation(t *testing.T, s *Service, kind, title string, updated int64) int64 {
	t.Helper()
	r, err := s.db.Execute(t.Context(), "INSERT INTO conversations(kind, title, model, created_at, updated_at) VALUES (?, ?, '', ?, ?)", kind, title, updated, updated)
	require.NoError(t, err)
	return r.LastInsertID
}

func convIDs(cs []Conversation) []int64 {
	var out []int64
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func TestFindConversationsByTitleRecentlyUpdatedFirst(t *testing.T) {
	s := newMailContextService(t)
	old := addConversation(t, s, "ask", "Budget questions", 100)
	recent := addConversation(t, s, "ask", "Q4 budget", 300)
	addConversation(t, s, "ask", "Lunch plans", 400)
	addConversation(t, s, "assist", "budget reply", 500) // a draft's panel, not the palette's
	addMessage(t, s, "notes", "Bob <bob@x>", "the budget is in the body only", "", 200)

	got, err := s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "budget"}})
	require.NoError(t, err)
	require.Equal(t, []int64{recent, old}, convIDs(got.Conversations.Items))
	require.Equal(t, 2, got.Conversations.Total)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "budget"}, Limit: 1})
	require.NoError(t, err)
	require.Equal(t, []int64{recent}, convIDs(got.Conversations.Items))
	require.Equal(t, 2, got.Conversations.Total)
}

func TestFindContactsAreSendersByAddressLatestFirst(t *testing.T) {
	s := newMailContextService(t)
	addMessage(t, s, "a", "Bob <bob@x>", "", "", 100)
	robert := addMessage(t, s, "b", "Robert B <BOB@x>", "", "", 300)
	addMessage(t, s, "c", "bob@x", "", "", 200)
	bobby := addMessage(t, s, "d", "Bobby <bobby@y>", "", "", 400)
	addMessage(t, s, "e", "Alice <alice@x>", "", "", 500)
	addMessage(t, s, "f", "Me <me@x>", "", "", 600) // the account's own, sent

	got, err := s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "bob"}})
	require.NoError(t, err)
	require.Equal(t, []Contact{
		{Name: "Bobby", Address: "bobby@y", Addresses: []ContactAddress{{Address: "bobby@y"}}, Messages: 1, Last: time.Unix(400, 0), Received: 1, Unread: 1, Inbox: 1, Latest: bobby},
		{Name: "Robert B", Address: "bob@x", Addresses: []ContactAddress{{Address: "bob@x"}}, SearchTerms: []string{"Bob"}, Messages: 3, Last: time.Unix(300, 0), Received: 3, Unread: 3, Inbox: 3, Latest: robert},
	}, got.Contacts.Items)
	require.Equal(t, 2, got.Contacts.Total)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "robert"}})
	require.NoError(t, err)
	require.Equal(t, []Contact{{Name: "Robert B", Address: "bob@x", Addresses: []ContactAddress{{Address: "bob@x"}}, SearchTerms: []string{"Bob"}, Messages: 3, Last: time.Unix(300, 0), Received: 3, Unread: 3, Inbox: 3, Latest: robert}}, got.Contacts.Items, "any name it used")

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "me@"}})
	require.NoError(t, err)
	require.Empty(t, got.Contacts.Items, "not the user")
}

func addAttachment(t *testing.T, s *Service, messageID int64, filename string, inline bool) int64 {
	t.Helper()
	ct := "application/pdf"
	if strings.HasSuffix(filename, ".png") {
		ct = "image/png"
	}
	r, err := s.db.Execute(t.Context(), "INSERT INTO attachments(message_id, filename, content_type, size, inline) VALUES (?, ?, ?, 10, ?)", messageID, filename, ct, inline)
	require.NoError(t, err)
	return r.LastInsertID
}

func TestFindAttachmentsByFilenameWithTheirMessage(t *testing.T) {
	s := newMailContextService(t)
	old := addMessage(t, s, "Invoices", "Bob <bob@x>", "", "", 100)
	recent := addMessage(t, s, "More", "Carol <carol@x>", "", "", 200)
	a := addAttachment(t, s, old, "invoice-march.pdf", false)
	b := addAttachment(t, s, recent, "Invoice-April.pdf", false)
	addAttachment(t, s, recent, "invoice-logo.png", true) // inline: part of the body
	addAttachment(t, s, recent, "notes.txt", false)
	// Exchange marks an attached PDF inline; the body cannot show it.
	c := addAttachment(t, s, old, "invoice-scan.pdf", true)

	got, err := s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "invoice"}, Limit: 1})
	require.NoError(t, err)
	require.Equal(t, []FoundAttachment{{
		AttachmentInfo: AttachmentInfo{ID: b, Filename: "Invoice-April.pdf", ContentType: "application/pdf", Size: 10},
		MessageID:      recent, Subject: "More", From: "Carol <carol@x>", Date: time.Unix(200, 0),
	}}, got.Attachments.Items)
	require.Equal(t, 3, got.Attachments.Total)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "scan"}})
	require.NoError(t, err)
	require.Len(t, got.Attachments.Items, 1)
	require.Equal(t, c, got.Attachments.Items[0].ID)
	require.False(t, got.Attachments.Items[0].Inline)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "march"}})
	require.NoError(t, err)
	require.Len(t, got.Attachments.Items, 1)
	require.Equal(t, a, got.Attachments.Items[0].ID)
}

func TestFindFiltersOnlyMailAndAttachments(t *testing.T) {
	s := newMailContextService(t)
	bob := addMessage(t, s, "report", "Bob <bob@x>", "", "", 100)
	carol := addMessage(t, s, "report", "Carol <carol@x>", "", "", 200)
	fromBob := addAttachment(t, s, bob, "report.pdf", false)
	addAttachment(t, s, carol, "report.pdf", false)
	addConversation(t, s, "ask", "report draft", 300)

	got, err := s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "report", From: "bob"}})
	require.NoError(t, err)
	require.Equal(t, []int64{bob}, msgIDs(got.Mail.Items))
	require.Len(t, got.Attachments.Items, 1)
	require.Equal(t, fromBob, got.Attachments.Items[0].ID)
	require.Equal(t, FindGroup[Conversation]{}, got.Conversations)
	require.Equal(t, FindGroup[Contact]{}, got.Contacts)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{From: "bob"}})
	require.NoError(t, err)
	require.Equal(t, []int64{bob}, msgIDs(got.Mail.Items), "a filter needs no text")
	require.Equal(t, 1, got.Attachments.Total)
}

func TestFindKindFindsOnlyThatGroup(t *testing.T) {
	s := newMailContextService(t)
	m := addMessage(t, s, "report", "Reporter <rep@x>", "", "", 100)
	addAttachment(t, s, m, "report.pdf", false)
	addConversation(t, s, "ask", "report draft", 300)
	q := SearchQuery{Text: "rep"}

	got, err := s.Find(t.Context(), FindQuery{SearchQuery: q, Kind: "contact"})
	require.NoError(t, err)
	require.Equal(t, FindResult{Contacts: FindGroup[Contact]{Items: []Contact{{Name: "Reporter", Address: "rep@x", Addresses: []ContactAddress{{Address: "rep@x"}}, Messages: 1, Last: time.Unix(100, 0), Received: 1, Unread: 1, Inbox: 1, Latest: m}}, Total: 1}}, got)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: q, Kind: "mail"})
	require.NoError(t, err)
	require.Equal(t, 1, got.Mail.Total)
	require.Zero(t, got.Conversations.Total+got.Contacts.Total+got.Attachments.Total)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: q, Kind: "conversation"})
	require.NoError(t, err)
	require.Equal(t, 1, got.Conversations.Total)
	require.Zero(t, got.Mail.Total+got.Contacts.Total+got.Attachments.Total)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: q, Kind: "attachment"})
	require.NoError(t, err)
	require.Equal(t, 1, got.Attachments.Total)
	require.Zero(t, got.Mail.Total+got.Contacts.Total+got.Conversations.Total)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "rep", From: "rep"}, Kind: "contact"})
	require.NoError(t, err)
	require.Equal(t, FindResult{}, got, "filters leave contacts out")

	_, err = s.Find(t.Context(), FindQuery{SearchQuery: q, Kind: "thread"})
	require.Error(t, err)
}

func TestFindNothingShowsWhatIsRecent(t *testing.T) {
	s := newMailContextService(t)
	a := addMessage(t, s, "one", "Bob <bob@x>", "", "", 100)
	b := addMessage(t, s, "two", "Bob <bob@x>", "", "", 200)
	c := addMessage(t, s, "three", "Carol <carol@x>", "", "", 300)
	att := addAttachment(t, s, a, "old.pdf", false)
	newer := addAttachment(t, s, c, "new.pdf", false)
	addAttachment(t, s, c, "logo.png", true)
	conv := addConversation(t, s, "ask", "", 50) // untitled yet
	later := addConversation(t, s, "ask", "Plans", 60)

	got, err := s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: " "}})
	require.NoError(t, err)
	require.Equal(t, []int64{c, b, a}, msgIDs(got.Mail.Items))
	require.Equal(t, []int64{later, conv}, convIDs(got.Conversations.Items))
	require.Equal(t, []Contact{
		{Name: "Bob", Address: "bob@x", Addresses: []ContactAddress{{Address: "bob@x"}}, Messages: 2, Last: time.Unix(200, 0), Received: 2, Unread: 2, Inbox: 2, Latest: b},
		{Name: "Carol", Address: "carol@x", Addresses: []ContactAddress{{Address: "carol@x"}}, Messages: 1, Last: time.Unix(300, 0), Received: 1, Unread: 1, Inbox: 1, Latest: c},
	}, got.Contacts.Items, "most mail first")
	require.Len(t, got.Attachments.Items, 2)
	require.Equal(t, []int64{newer, att}, []int64{got.Attachments.Items[0].ID, got.Attachments.Items[1].ID})
}

func TestFindMailCountsEveryHitAndShowsTheNewest(t *testing.T) {
	s := newMailContextService(t)
	a := addMessage(t, s, "budget plan", "Bob <bob@x>", "", "", 100)
	b := addMessage(t, s, "budget review", "Bob <bob@x>", "", "", 300)
	c := addMessage(t, s, "budget final", "Bob <bob@x>", "", "", 200)
	addMessage(t, s, "lunch", "Bob <bob@x>", "", "", 400)

	got, err := s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "budget"}, Limit: 2})
	require.NoError(t, err)
	require.Equal(t, []int64{b, c}, msgIDs(got.Mail.Items))
	require.Equal(t, 3, got.Mail.Total)

	got, err = s.Find(t.Context(), FindQuery{SearchQuery: SearchQuery{Text: "budget"}})
	require.NoError(t, err)
	require.Equal(t, []int64{b, c, a}, msgIDs(got.Mail.Items))
}

func TestFindAndCompleteCardDAVContacts(t *testing.T) {
	SerializeKeyringForTest()
	prevRoots := conn.TLSRoots
	conn.TLSRoots = testmail.CardDAVRoots()
	t.Cleanup(func() { conn.TLSRoots = prevRoots })

	e := newSyncEnv(t)
	srv := testmail.StartCardDAV(t)
	srv.PutCollection("work", "Work")
	srv.PutCard("work", "bob", strings.Join([]string{
		"BEGIN:VCARD",
		"VERSION:4.0",
		"FN:Bob Builder",
		"ORG:Acme Robotics",
		"TITLE:Staff Architect",
		"EMAIL;PREF=1:bob.pref@acme.example",
		"EMAIL:bob.recent@personal.example",
		"EMAIL:bob.idle@legacy.example",
		"END:VCARD",
	}, "\r\n"))
	srv.PutCard("work", "zero-amy", strings.Join([]string{
		"BEGIN:VCARD",
		"VERSION:4.0",
		"FN:Amy Zero",
		"ORG:Acme Robotics",
		"TITLE:Director",
		"EMAIL:amy@acme.example",
		"END:VCARD",
	}, "\r\n"))
	_, err := e.s.AddAddressBook(bg, AddressBookInput{
		Preset: PresetCustom, Name: "Work", URL: srv.URL(), Username: "alice", Password: "secret",
	})
	require.NoError(t, err)

	// Historical mail header name "Robert Old" on secondary address bob.recent@personal.example.
	e.put(t, "INBOX", eml("br1@x", "Robert Old <bob.recent@personal.example>", "alice@example.com", "hi", "Thu, 08 Oct 2026 09:00:00 +0000", "b"))
	e.sync(t)

	// 1. Find matches secondary non-primary address.
	got, err := e.s.Find(bg, FindQuery{SearchQuery: SearchQuery{Text: "@legacy.example"}, Kind: "contact"})
	require.NoError(t, err)
	require.Len(t, got.Contacts.Items, 1)
	assert.Equal(t, "Bob Builder", got.Contacts.Items[0].Name)

	// 2. Find matches historical mail header name even when overridden by CardDAV FN.
	got, err = e.s.Find(bg, FindQuery{SearchQuery: SearchQuery{Text: strings.ToLower("Robert Old")}, Kind: "contact"})
	require.NoError(t, err)
	require.Len(t, got.Contacts.Items, 1)
	assert.Equal(t, "bob.pref@acme.example", got.Contacts.Items[0].Address)

	// 3. Find matches ORG/TITLE and orders Contacts with mail (Last > 0) ahead of zero-mail contacts (Last == 0).
	got, err = e.s.Find(bg, FindQuery{SearchQuery: SearchQuery{Text: "acme robotics"}, Kind: "contact"})
	require.NoError(t, err)
	require.Len(t, got.Contacts.Items, 2)
	assert.Equal(t, "Bob Builder", got.Contacts.Items[0].Name)
	assert.Equal(t, "Amy Zero", got.Contacts.Items[1].Name)
	assert.True(t, got.Contacts.Items[1].Last.IsZero())

	// 4. Account-scoped Find excludes zero-mail CardDAV contacts.
	got, err = e.s.Find(bg, FindQuery{SearchQuery: SearchQuery{AccountID: e.acc.ID, Text: "acme robotics"}, Kind: "contact"})
	require.NoError(t, err)
	require.Len(t, got.Contacts.Items, 1)
	assert.Equal(t, "Bob Builder", got.Contacts.Items[0].Name)

	// 5. CompleteContacts expands multi-address contact when query matches person name/org/historical name:
	// PREF first, then recent mail, then idle address; active contact before zero-mail contact.
	comp, err := e.s.CompleteContacts(bg, "acme robotics", 10)
	require.NoError(t, err)
	assert.Equal(t, []ContactCompletion{
		{Name: "Bob Builder", Subtitle: "Acme Robotics · Staff Architect", Address: "bob.pref@acme.example"},
		{Name: "Bob Builder", Subtitle: "Acme Robotics · Staff Architect", Address: "bob.recent@personal.example"},
		{Name: "Bob Builder", Subtitle: "Acme Robotics · Staff Architect", Address: "bob.idle@legacy.example"},
		{Name: "Amy Zero", Subtitle: "Acme Robotics · Director", Address: "amy@acme.example"},
	}, comp)

	// 6. CompleteContacts emits ONLY the matching address when query matches a specific address only.
	comp, err = e.s.CompleteContacts(bg, "@personal.example", 10)
	require.NoError(t, err)
	assert.Equal(t, []ContactCompletion{
		{Name: "Bob Builder", Subtitle: "Acme Robotics · Staff Architect", Address: "bob.recent@personal.example"},
	}, comp)

	// 7. Blank query returns empty.
	comp, err = e.s.CompleteContacts(bg, "   ", 10)
	require.NoError(t, err)
	assert.Empty(t, comp)
}

// oldRecentFind is what Find's mail and attachments groups were before
// newestByAccount: one query of every account, newest first. Its mail
// group holds for blank text only; its attachments group for any text.
func oldRecentFind(t *testing.T, s *Service, q FindQuery) (FindGroup[MessageSummary], FindGroup[FoundAttachment]) {
	t.Helper()
	fcond, fargs := searchFilter(q.SearchQuery)
	n, err := s.db.Query(t.Context(), "SELECT count(*) FROM messages m WHERE 1 AND "+fcond, fargs...)
	require.NoError(t, err)
	items, err := s.searchMessages(t.Context(), "1 AND "+fcond, fargs, q.Limit)
	require.NoError(t, err)
	mail := FindGroup[MessageSummary]{Items: items, Total: int(store.Int(n.Values[0][0]))}

	from := ` FROM attachments a JOIN messages m ON m.id = a.message_id WHERE ` + attachedFile + ` AND a.filename LIKE ? ESCAPE '\' AND ` + fcond
	args := append([]any{likeArg(strings.TrimSpace(q.Text))}, fargs...)
	n, err = s.db.Query(t.Context(), "SELECT count(*)"+from, args...)
	require.NoError(t, err)
	rows, err := s.db.Query(t.Context(), "SELECT a.id, a.filename, a.content_type, a.size, m.id, m.subject, m.from_addr, m.date"+from+
		" ORDER BY m.date DESC, a.id DESC LIMIT ?", append(args, clampLimit(q.Limit))...)
	require.NoError(t, err)
	att := FindGroup[FoundAttachment]{Items: []FoundAttachment{}, Total: int(store.Int(n.Values[0][0]))}
	for _, r := range rows.Values {
		att.Items = append(att.Items, FoundAttachment{
			AttachmentInfo: AttachmentInfo{ID: store.Int(r[0]), Filename: store.Str(r[1]), ContentType: store.Str(r[2]), Size: int(store.Int(r[3]))},
			MessageID:      store.Int(r[4]), Subject: store.Str(r[5]), From: store.Str(r[6]), Date: time.Unix(store.Int(r[7]), 0),
		})
	}
	return mail, att
}

// addRandomAttachments gives countsStore's mail attachments (inline or
// not, some with no filename), and some mail no date.
func addRandomAttachments(t *testing.T, s *Service, seed uint64) {
	t.Helper()
	r := rand.New(rand.NewPCG(seed, 13))
	rows, err := s.db.Query(t.Context(), "SELECT id FROM messages ORDER BY id")
	require.NoError(t, err)
	for _, row := range rows.Values {
		id := store.Int(row[0])
		if r.IntN(25) == 0 {
			_, err := s.db.Execute(t.Context(), "UPDATE messages SET date = NULL WHERE id = ?", id)
			require.NoError(t, err)
		}
		for range r.IntN(4) {
			var name any = fmt.Sprintf("f%d.pdf", r.IntN(100))
			if r.IntN(10) == 0 {
				name = nil
			}
			_, err := s.db.Execute(t.Context(), "INSERT INTO attachments(message_id, filename, content_type, size, inline) VALUES (?, ?, 'application/pdf', 10, ?)",
				id, name, r.IntN(3) == 0)
			require.NoError(t, err)
		}
	}
}

// With nothing typed, Find reads each account's newest mail and
// attachments and keeps the newest of those. Its groups equal the one
// query of every account it replaced, on countsStore's mailbox (ties on
// the date, mail with no date, deletes waiting or done, server copies of
// drafts, an account with no mail), for each kind, account and limit,
// before and after random flag changes, deletes and new attachments.
func TestFindRecentMatchesOneQuery(t *testing.T) {
	flagSets := []string{"", `\Seen`, `\Flagged`, `\Seen \Flagged`}
	for seed := range uint64(5) {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			s := countsStore(t, seed)
			_, err := s.db.Execute(t.Context(), `INSERT INTO accounts(id, email) VALUES (4, 'd@x')`)
			require.NoError(t, err)
			addRandomAttachments(t, s, seed)
			check := func() {
				t.Helper()
				for _, acc := range []int64{0, 1, 2, 3, 4} {
					for _, limit := range []int{0, 1, 3, 7, 200} {
						for _, kind := range []string{"", "mail", "attachment"} {
							q := FindQuery{SearchQuery: SearchQuery{AccountID: acc, Text: " "}, Kind: kind, Limit: limit}
							got, err := s.Find(t.Context(), q)
							require.NoError(t, err)
							mail, att := oldRecentFind(t, s, q)
							if kind != "attachment" {
								require.Equal(t, mail, got.Mail, "mail, account %d, limit %d", acc, limit)
							}
							if kind != "mail" {
								require.Equal(t, att, got.Attachments, "attachments, account %d, limit %d", acc, limit)
							}
						}
					}
				}
			}
			check()
			// typed text: the attachments' count reads the mail's IDs
			// from an index, not each attachment's message row
			for _, acc := range []int64{0, 2} {
				for _, text := range []string{"f1", "f99.pdf", "zz"} {
					q := FindQuery{SearchQuery: SearchQuery{AccountID: acc, Text: text}, Kind: "attachment", Limit: 5}
					got, err := s.Find(t.Context(), q)
					require.NoError(t, err)
					_, att := oldRecentFind(t, s, q)
					require.Equal(t, att, got.Attachments, "attachments %q, account %d", text, acc)
				}
			}
			r := rand.New(rand.NewPCG(seed, 17))
			rows, err := s.db.Query(t.Context(), "SELECT id, account_id FROM messages ORDER BY id")
			require.NoError(t, err)
			for _, row := range rows.Values {
				id, acc := store.Int(row[0]), store.Int(row[1])
				switch r.IntN(10) {
				case 0:
					_, err = s.db.Execute(t.Context(), "UPDATE messages SET flags = ? WHERE id = ?", flagSets[r.IntN(len(flagSets))], id)
				case 1:
					_, err = s.db.Execute(t.Context(), "INSERT INTO ops(account_id, message_id, kind, state) VALUES (?, ?, 'purge', 'pending')", acc, id)
				case 2:
					_, err = s.db.Execute(t.Context(), "DELETE FROM messages WHERE id = ?", id)
				case 3:
					_, err = s.db.Execute(t.Context(), "UPDATE messages SET date = date + 3600 WHERE id = ?", id)
				}
				require.NoError(t, err)
			}
			addRandomAttachments(t, s, seed+100)
			check()
		})
	}
}

// Each account's newest mail and attachments walk messages_account_date
// and stop at the limit: no scan or sort of every message.
func TestFindRecentPlans(t *testing.T) {
	s := countsStore(t, 1)
	fcond, fargs := searchFilter(SearchQuery{})
	p := plan(t, s, "SELECT m.id FROM messages m WHERE 1 AND "+fcond+" AND m.account_id = ? ORDER BY m.date DESC, m.id DESC LIMIT ?", append(fargs, 1, 3)...)
	t.Logf("newest mail of an account:\n%s", p)
	assert.Contains(t, p, "messages_account_date")
	assert.NotContains(t, p, "TEMP B-TREE")
	p = plan(t, s, `SELECT a.id FROM messages m CROSS JOIN attachments a ON a.message_id = m.id WHERE `+attachedFile+` AND a.filename LIKE ? ESCAPE '\' AND `+
		fcond+" AND m.account_id = ? ORDER BY m.date DESC, a.id DESC LIMIT ?", append([]any{likeArg("")}, append(fargs, 1, 3)...)...)
	t.Logf("newest attachments of an account:\n%s", p)
	assert.Contains(t, p, "messages_account_date")
	assert.Contains(t, p, "attachments_message")
	assert.NotContains(t, p, "TEMP B-TREE FOR ORDER BY", "at most a sort of one date's attachments")
	p = plan(t, s, "SELECT count(*) FROM messages m WHERE 1 AND "+fcond, fargs...)
	t.Logf("count of all mail:\n%s", p)
	p = plan(t, s, `SELECT count(*) FROM attachments a WHERE `+attachedFile+` AND a.filename LIKE ? ESCAPE '\' AND a.message_id IN (SELECT m.id FROM messages m WHERE `+
		fcond+")", append([]any{likeArg("")}, fargs...)...)
	t.Logf("count of the attachments:\n%s", p)
	assert.Regexp(t, `SCAN m USING COVERING INDEX`, p, "the mail's IDs from an index")
	assert.NotRegexp(t, `(SCAN|SEARCH) m\b( USING INDEX| USING INTEGER|$|\n)`, p, "no message row")
}
