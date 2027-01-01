package core

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// What the reader does with mail in a language the user does not read
// (Settings.TranslateMode).
const (
	TranslateOffer = "offer" // a button over the mail; nothing leaves before the tap
	TranslateAuto  = "auto"  // translates as the mail opens (ADR 0010: only the user turns it on)
	TranslateOff   = "off"   // no button; the header's Translate stays
)

// MailLanguage is the language a mail is written in and what the reader
// offers for it.
type MailLanguage struct {
	// Lang is the main language, a BCP 47 tag: "de", "no", "zh-Hans". "" when
	// the text is too short or not clear.
	Lang string
	// Offer: the reader shows its button. Not when a good part of the mail is
	// in a language the user reads, nor with TranslateOff.
	Offer bool
	// Auto: the reader translates it without waiting for the button
	// (TranslateAuto). Never mail in a junk folder, which only gets the button.
	Auto bool
	// To is the language it is translated into: the Lang of RunSkill's Target.
	To string
}

// languageVersion is the version of what gomail.Languages answers: raise it
// when that changes, and a mail's language is found again as it opens.
const languageVersion = 1

// MailLanguage finds the language of a message from its text, on this device,
// and keeps it with the message. It reads no other message and asks no model.
// It is none of an encrypted message.
func (s *Service) MailLanguage(ctx context.Context, messageID int64) (MailLanguage, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return MailLanguage{}, err
	}
	defer end()
	if messageID, err = s.resolveID(ctx, messageID); err != nil {
		return MailLanguage{}, err
	}
	st, err := s.loadSettings(ctx)
	if err != nil {
		return MailLanguage{}, err
	}
	langs, junk, err := s.mailLanguages(ctx, messageID)
	if err != nil {
		return MailLanguage{}, err
	}
	out := MailLanguage{To: s.translateTo(st)}
	if len(langs) == 0 {
		return out, nil
	}
	out.Lang = langs[0]
	// The languages he reads: those not to translate, the one he translates
	// into, and those he chose to read Godwit in.
	reads := append([]string{out.To, s.readingLanguageOf(st), st.UILanguage}, st.NoTranslate...)
	out.Offer = st.TranslateMode != TranslateOff && !slices.ContainsFunc(langs, func(l string) bool {
		return slices.ContainsFunc(reads, func(r string) bool { return r != "" && sameLanguage(l, r) })
	})
	out.Auto = out.Offer && st.TranslateMode == TranslateAuto && !junk
	return out, nil
}

// mailLanguages is gomail.Languages of a message, as stored or found now, and
// whether the message is in a junk folder.
func (s *Service) mailLanguages(ctx context.Context, id int64) (langs []string, junk bool, err error) {
	rows, err := s.db.Query(ctx, "SELECT l.languages, "+msgInJunk+" FROM messages m LEFT JOIN message_languages l ON l.message_id = m.id AND l.version = ? WHERE m.id = ?", languageVersion, id)
	if err != nil {
		return nil, false, err
	}
	if len(rows.Values) == 0 {
		return nil, false, fmt.Errorf("message %d %w", id, errMailNotFound)
	}
	junk = store.Int(rows.Values[0][1]) != 0
	if kept := rows.Values[0][0]; kept != nil {
		return strings.Fields(store.Str(kept)), junk, nil
	}
	rows, err = s.db.Query(ctx, "SELECT "+bodyText("m")+", "+bodyHTML("m")+", m.body_truncated FROM messages m WHERE m.id = ?", id)
	if err != nil {
		return nil, false, err
	}
	if len(rows.Values) == 0 {
		return nil, false, fmt.Errorf("message %d %w", id, errMailNotFound)
	}
	r := rows.Values[0]
	langs = gomail.Languages(store.BodyString(r[0]), store.BodyString(r[1]))
	if len(langs) == 0 && store.Int(r[2]) == bodyCut { // the rest of it, once loaded, may tell
		return nil, junk, nil
	}
	if _, err := s.db.Execute(ctx, "INSERT OR REPLACE INTO message_languages(message_id, languages, version) VALUES (?, ?, ?)", id, strings.Join(langs, " "), languageVersion); err != nil {
		slog.Default().Warn("mail language not kept", "err", err) // found again next time
	}
	return langs, junk, nil
}

// translateTo is the language mail is translated into: TranslateTo, else the
// reading language.
func (s *Service) translateTo(st Settings) string {
	return cmp.Or(st.TranslateTo, s.readingLanguageOf(st))
}
