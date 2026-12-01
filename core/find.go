package core

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core/store"
)

// FindQuery is a search across kinds: Kind "" finds every kind, or one of
// "mail", "conversation", "contact" and "attachment". Limit caps each group
// (0: the default). The filters apply to mail and attachments; with one
// set, the other groups find nothing.
type FindQuery struct {
	SearchQuery
	Kind  string
	Limit int
}

// FindGroup is the first hits of a kind and how many there are in all.
type FindGroup[T any] struct {
	Items []T
	Total int
}

// FindResult is Find's hits by kind.
type FindResult struct {
	Mail          FindGroup[MessageSummary]
	Conversations FindGroup[Conversation] // Wit's (kind "ask"), as ListConversations lists them
	Contacts      FindGroup[Contact]
	Attachments   FindGroup[FoundAttachment]
}

// FoundAttachment is an attachment and the message it came with.
type FoundAttachment struct {
	AttachmentInfo
	MessageID     int64
	Subject, From string
	Date          time.Time
}

// Find searches mail, Wit conversations, contacts and attachments at once,
// each group newest first. With no text and no filter each group is what is
// recent, contacts those who sent the most mail.
func (s *Service) Find(ctx context.Context, q FindQuery) (FindResult, error) {
	var res FindResult
	if !slices.Contains([]string{"", "mail", "conversation", "contact", "attachment"}, q.Kind) {
		return res, fmt.Errorf("unknown kind %q", q.Kind)
	}
	var err error
	if q.SearchQuery, err = s.withSenders(ctx, q.SearchQuery); err != nil {
		return res, err
	}
	want := func(kind string, filterable bool) bool {
		return (q.Kind == "" || q.Kind == kind) && (filterable || !q.Filtered())
	}
	if want("mail", true) {
		if res.Mail, err = s.findMail(ctx, q); err != nil {
			return res, err
		}
	}
	if want("conversation", false) {
		if res.Conversations, err = s.findConversations(ctx, q); err != nil {
			return res, err
		}
	}
	if want("contact", false) {
		if res.Contacts, err = s.findContacts(ctx, q); err != nil {
			return res, err
		}
	}
	if want("attachment", true) {
		if res.Attachments, err = s.findAttachments(ctx, q); err != nil {
			return res, err
		}
	}
	return res, nil
}

// firstOf is a group of all, its first limit shown.
func firstOf[T any](all []T, limit int) FindGroup[T] {
	return FindGroup[T]{Items: all[:min(len(all), clampLimit(limit))], Total: len(all)}
}

func (s *Service) findMail(ctx context.Context, q FindQuery) (FindGroup[MessageSummary], error) {
	cond, args := searchText(q.Text)
	fcond, fargs := searchFilter(q.SearchQuery)
	cond, args = cond+" AND "+fcond, append(args, fargs...)
	rows, err := s.db.Query(ctx, "SELECT count(*) FROM messages m WHERE "+cond, args...)
	if err != nil {
		return FindGroup[MessageSummary]{}, err
	}
	items, err := s.searchMessages(ctx, cond, args, q.Limit)
	return FindGroup[MessageSummary]{Items: items, Total: int(store.Int(rows.Values[0][0]))}, err
}

// attachedFile is the SQL test, on attachments a, for a file: anything but
// an image the body shows (shownInline).
const attachedFile = `NOT (a.inline = 1 AND a.content_type LIKE 'image/%')`

// findAttachments matches the filenames of attachments that are not part of
// a body; the filters apply to their messages.
func (s *Service) findAttachments(ctx context.Context, q FindQuery) (FindGroup[FoundAttachment], error) {
	fcond, fargs := searchFilter(q.SearchQuery)
	cond := attachedFile + ` AND a.filename LIKE ? ESCAPE '\' AND ` + fcond
	args := append([]any{likeArg(strings.TrimSpace(q.Text))}, fargs...)
	from := " FROM attachments a JOIN messages m ON m.id = a.message_id WHERE " + cond
	n, err := s.db.Query(ctx, "SELECT count(*)"+from, args...)
	if err != nil {
		return FindGroup[FoundAttachment]{}, err
	}
	rows, err := s.db.Query(ctx, "SELECT a.id, a.filename, a.content_type, a.size, m.id, m.subject, m.from_addr, m.date"+from+
		" ORDER BY m.date DESC, a.id DESC LIMIT ?", append(args, clampLimit(q.Limit))...)
	if err != nil {
		return FindGroup[FoundAttachment]{}, err
	}
	g := FindGroup[FoundAttachment]{Items: make([]FoundAttachment, 0, len(rows.Values)), Total: int(store.Int(n.Values[0][0]))}
	for _, r := range rows.Values {
		g.Items = append(g.Items, FoundAttachment{
			AttachmentInfo: AttachmentInfo{ID: store.Int(r[0]), Filename: store.Str(r[1]), ContentType: store.Str(r[2]), Size: int(store.Int(r[3]))},
			MessageID:      store.Int(r[4]), Subject: store.Str(r[5]), From: store.Str(r[6]), Date: time.Unix(store.Int(r[7]), 0),
		})
	}
	return g, nil
}

func contactMatchesPerson(c Contact, text string) bool {
	if strings.Contains(strings.ToLower(c.Name), text) || strings.Contains(strings.ToLower(c.Subtitle), text) {
		return true
	}
	return slices.ContainsFunc(c.SearchTerms, func(n string) bool { return strings.Contains(strings.ToLower(n), text) })
}

func compareSearchedContacts(a, b Contact) int {
	if a.Last.IsZero() != b.Last.IsZero() {
		if !a.Last.IsZero() {
			return -1
		}
		return 1
	}
	if a.Last.IsZero() {
		ak := cmp.Or(strings.ToLower(a.Name), a.Address)
		bk := cmp.Or(strings.ToLower(b.Name), b.Address)
		return cmp.Or(strings.Compare(ak, bk), strings.Compare(a.Address, b.Address))
	}
	return cmp.Or(b.Last.Compare(a.Last), strings.Compare(a.Address, b.Address))
}

// findContacts matches the contacts of the query's account (every account's and
// zero-mail address-book contacts for 0) by any address, name, historical name,
// or organization/title.
func (s *Service) findContacts(ctx context.Context, q FindQuery) (FindGroup[Contact], error) {
	all, err := s.contacts(ctx, q.AccountID)
	if err != nil {
		return FindGroup[Contact]{}, err
	}
	text := strings.ToLower(strings.TrimSpace(q.Text))
	if text != "" {
		all = slices.DeleteFunc(all, func(c Contact) bool {
			return !contactMatchesPerson(c, text) &&
				!slices.ContainsFunc(c.Addresses, func(ea ContactAddress) bool { return strings.Contains(ea.Address, text) })
		})
		// something typed: the latest mail first, zero-mail contacts after; else the people mailed most, as contacts come
		slices.SortStableFunc(all, compareSearchedContacts)
	}
	return firstOf(all, q.Limit), nil
}

// findConversations matches titles only, not what was said.
func (s *Service) findConversations(ctx context.Context, q FindQuery) (FindGroup[Conversation], error) {
	rows, err := s.db.Query(ctx, "SELECT "+convCols+` WHERE kind = 'ask' AND title LIKE ? ESCAPE '\' ORDER BY updated_at DESC, id DESC`,
		likeArg(strings.TrimSpace(q.Text)))
	if err != nil {
		return FindGroup[Conversation]{}, err
	}
	all := make([]Conversation, 0, len(rows.Values))
	for _, r := range rows.Values {
		all = append(all, scanConversation(r))
	}
	return firstOf(all, q.Limit), nil
}
