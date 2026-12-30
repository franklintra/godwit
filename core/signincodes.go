package core

import (
	"context"
	"time"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// SignInCode is a locally extracted sign-in code or sign-in link (or both)
// from mail that just arrived.
type SignInCode struct {
	MessageID, AccountID int64
	Code, Link, From     string
	LinkKind             string // what Link does: mail.LinkSignIn, LinkConfirm or LinkReset
	ReceivedAt           time.Time
}

// RecentSignInCodes reads the arrival log so a dropped UI event cannot lose
// a code. Initial imports and backfills never enter that log. Fifteen minutes
// is a display window, not a claim about the server's validity period. The
// arrival time bounds recency; a sender's clock running ahead does not hide
// a code. Mail a server's filter files as it arrives counts too (filedArrival):
// a sender's unsubscribe header is enough for one to call it a newsletter.
// None while the built-in plugin is off.
func (s *Service) RecentSignInCodes(ctx context.Context, now time.Time) ([]SignInCode, error) {
	if on, err := s.builtinOn(ctx, SignInCodesPlugin); !on || err != nil {
		return nil, err
	}
	since := now.Add(-15 * time.Minute).Unix()
	dated := now.Add(-24 * time.Hour).Unix() // late delivery or a slow sender clock still counts; a moved old mail does not
	rows, err := s.db.Query(ctx, `SELECT m.id, m.subject, m.from_addr, `+bodyText("m")+`, `+bodyHTML("m")+`, MAX(e.created_at), `+codeMailCond+`, m.account_id
		FROM events_log e JOIN messages m ON m.id = e.message_id JOIN folders f ON f.id = `+shownFolder+`
		WHERE e.type = 'message.received' AND e.created_at > ? AND m.date > ? AND (f.role = 'inbox' OR `+filedArrival+`)
		GROUP BY m.id ORDER BY MAX(e.created_at) DESC, m.id DESC`, since, dated, dated)
	if err != nil {
		return nil, err
	}
	var out []SignInCode
	for _, row := range rows.Values {
		subject, text, html := store.Str(row[1]), store.BodyString(row[3]), store.BodyString(row[4])
		code, link, kind := signInFinds(subject, text, html, store.Int(row[6]) != 0)
		if mail.MeetingPasscode(text, html, code) { // every invitation and update would raise the banner
			code = ""
		}
		if code != "" || link != "" {
			out = append(out, SignInCode{MessageID: store.Int(row[0]), AccountID: store.Int(row[7]), Code: code, Link: link, LinkKind: kind, From: store.Str(row[2]), ReceivedAt: time.Unix(store.Int(row[5]), 0)})
		}
	}
	return out, nil
}

// filedArrival: arrival e of message m came straight into folder f, one of the
// user's own (no role: not junk, trash, sent, archive or all mail). An earlier
// arrival of the same mail means it was moved there or filed twice, and that
// one counts; all mail's copy of everything is no such arrival. Binds the
// oldest arrival time to look back to.
const filedArrival = `(COALESCE(f.role, '') = '' AND f.role_override = '' AND NOT EXISTS (
	SELECT 1 FROM events_log p WHERE p.type = 'message.received' AND p.created_at > ? AND p.seq < e.seq
		AND p.account_id = e.account_id AND p.message_id IS NOT e.message_id
		AND p.msg_date IS e.msg_date AND p.from_addr IS e.from_addr AND p.subject IS e.subject
		AND NOT EXISTS (SELECT 1 FROM message_locations pl JOIN folders pf ON pf.id = pl.folder_id
			WHERE pl.message_id = p.message_id AND pf.role = 'all')))`

// codeMailCond: message m is under the Codes label (preset otp), put there
// by the classifier or by hand.
const codeMailCond = `EXISTS (SELECT 1 FROM message_labels ml JOIN labels l ON l.id = ml.label_id
	WHERE ml.message_id = m.id AND ml.active = 1 AND l.slug = 'otp')`

// signInFinds are a mail's sign-in code and action link. The lexicons read
// mail in the languages they list; on a code mail (codeMail: under the Codes
// label, which the classifier sets in any language) where they find
// nothing, how the mail looks speaks instead: its emphasized code, else its
// one button.
func signInFinds(subject, text, html string, codeMail bool) (code, link, kind string) {
	code = mail.SignInCode(subject, text, html)
	link, kind = mail.ActionLink(subject, text, html)
	if codeMail && code == "" && link == "" {
		if code = mail.EmphasizedCode(subject, text, html); code == "" { // a code mail's button is seldom what signs in
			link, kind = mail.PrimaryButton(subject, text, html)
		}
	}
	return code, link, kind
}
