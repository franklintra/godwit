package core

import (
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/internal/testllm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const germanMail = "Hallo zusammen,\n\nanbei findet ihr das Protokoll der letzten Sitzung. Bitte gebt mir bis Freitag Bescheid, falls etwas fehlt.\n\nViele Grüße"

// translateSettings saves the settings of a user who reads French and English.
func translateSettings(t *testing.T, s *Service, mod func(*Settings)) {
	t.Helper()
	st, err := s.GetSettings(t.Context())
	require.NoError(t, err)
	st.UILanguage, st.ReadingLanguage, st.NoTranslate, st.TranslateTo, st.TranslateMode = "fr", "", nil, "en", ""
	if mod != nil {
		mod(&st)
	}
	_, err = s.SetSettings(t.Context(), st)
	require.NoError(t, err)
}

func TestMailLanguage(t *testing.T) {
	e := newSkillEnv(t)
	look := func() MailLanguage {
		t.Helper()
		l, err := e.s.MailLanguage(t.Context(), e.msg)
		require.NoError(t, err)
		return l
	}
	body := func(text string) { // a body another one replaces is only in tests: what was found goes
		t.Helper()
		setBody(t, e, text, "")
		_, err := e.s.db.Execute(t.Context(), "DELETE FROM message_languages")
		require.NoError(t, err)
	}
	translateSettings(t, e.s, nil)
	body(germanMail)
	assert.Equal(t, MailLanguage{Lang: "de", Offer: true, To: "en"}, look())
	assert.Empty(t, e.srv.Requests(), "no model is asked")

	translateSettings(t, e.s, func(st *Settings) { st.TranslateMode = TranslateAuto })
	assert.Equal(t, MailLanguage{Lang: "de", Offer: true, Auto: true, To: "en"}, look())
	_, err := e.s.db.Execute(t.Context(), "UPDATE folders SET role = 'junk'")
	require.NoError(t, err)
	assert.Equal(t, MailLanguage{Lang: "de", Offer: true, To: "en"}, look(), "junk goes to no model unasked")
	_, err = e.s.db.Execute(t.Context(), "UPDATE folders SET role = 'inbox'")
	require.NoError(t, err)

	for name, mod := range map[string]func(*Settings){
		"off":                  func(st *Settings) { st.TranslateMode = TranslateOff },
		"a language he reads":  func(st *Settings) { st.NoTranslate = []string{"de-CH"} },
		"his reading language": func(st *Settings) { st.ReadingLanguage = "de" },
		"the interface's":      func(st *Settings) { st.UILanguage, st.ReadingLanguage = "de", "fr" },
		"the target":           func(st *Settings) { st.TranslateTo = "de" },
	} {
		translateSettings(t, e.s, mod)
		l := look()
		assert.Equal(t, "de", l.Lang, name)
		assert.False(t, l.Offer || l.Auto, name)
	}

	translateSettings(t, e.s, func(st *Settings) { st.TranslateTo = "" })
	assert.Equal(t, MailLanguage{Lang: "de", Offer: true, To: "fr"}, look(), "the reading language")

	translateSettings(t, e.s, nil)
	body("Bonjour, peux-tu m'envoyer le devis avant vendredi ? Merci d'avance.")
	assert.Equal(t, MailLanguage{Lang: "fr", To: "en"}, look())
	body("Guten Tag, Ihre Karte läuft Ende Monat ab. Sie erhalten die neue Karte in den nächsten Tagen.\n\nBonjour, votre carte arrive à échéance à la fin du mois. Vous recevrez la nouvelle carte ces prochains jours.")
	assert.False(t, look().Offer, "half of it is French")
	body("Ok")
	assert.Equal(t, MailLanguage{To: "en"}, look())

	_, err = e.s.MailLanguage(t.Context(), 1<<40)
	assert.Error(t, err)
}

// What was found stays with the message until it goes or the detector
// changes; a body that is not all here yet is looked at again.
func TestMailLanguageIsKept(t *testing.T) {
	e := newSkillEnv(t)
	look := func() string {
		t.Helper()
		l, err := e.s.MailLanguage(t.Context(), e.msg)
		require.NoError(t, err)
		return l.Lang
	}
	run := func(sql string) {
		t.Helper()
		_, err := e.s.db.Execute(t.Context(), sql)
		require.NoError(t, err)
	}
	setBody(t, e, "", "")
	run("UPDATE messages SET body_truncated = 1")
	assert.Empty(t, look())
	setBody(t, e, germanMail, "")
	run("UPDATE messages SET body_truncated = 0")
	assert.Equal(t, "de", look(), "the whole body came")
	run("UPDATE message_languages SET languages = 'sv'")
	assert.Equal(t, "sv", look(), "kept")
	run("UPDATE message_languages SET version = 0")
	assert.Equal(t, "de", look(), "found by an older detector")
	run("DELETE FROM messages")
	rows, err := e.s.db.Query(t.Context(), "SELECT 1 FROM message_languages")
	require.NoError(t, err)
	assert.Empty(t, rows.Values)
}

// The translation goes to TranslateTo, unless the call names a language, and
// Again asks the model anew.
func TestTranslateToAndAgain(t *testing.T) {
	e := newSkillEnv(t)
	translateSettings(t, e.s, nil)
	setBody(t, e, germanMail, "")
	for _, html := range []bool{true, false} {
		before := len(e.srv.Requests())
		answer := func(s string) testllm.Turn {
			if html {
				s = `{"texts":["` + s + `","` + s + `"],"source":"de"}`
			}
			return testllm.Turn{Text: []string{s}}
		}
		one, two := "The minutes of the last meeting are attached.", "You will find the last meeting's minutes attached."
		e.srv.Script(answer(one), answer(two))
		tg := Target{Kind: "message", ID: e.msg, PreserveHTML: html}
		assert.Contains(t, strings.Join(texts(e.run(t, "translate", tg)), ""), one)
		assert.Contains(t, string(e.srv.Requests()[before].System), "Target language: en.")
		assert.Contains(t, strings.Join(texts(e.run(t, "translate", tg)), ""), one, "cached")
		again := tg
		again.Again = true
		assert.Contains(t, strings.Join(texts(e.run(t, "translate", again)), ""), two)
		assert.Contains(t, strings.Join(texts(e.run(t, "translate", tg)), ""), two, "the new one is kept")
		assert.Len(t, e.srv.Requests(), before+2)
	}
}

// A plugin's plain translation follows the same languages.
func TestPluginTranslatesToSetting(t *testing.T) {
	e := newSkillEnv(t)
	record := useNativeTranslator(t, e.s, nil)
	translateSettings(t, e.s, nil)
	setBody(t, e, germanMail, "")
	tg := Target{Kind: "message", ID: e.msg}
	e.run(t, "translate", tg)
	tg.Again = true
	e.run(t, "translate", tg)
	tg.Lang, tg.Again = "es", false
	e.run(t, "translate", tg)
	var to []any
	for _, r := range translateRequests(t, record) {
		to = append(to, r["target"])
	}
	assert.Equal(t, []any{"en", "en", "es"}, to)
}

func TestSameLanguageNorwegian(t *testing.T) {
	assert.True(t, sameLanguage("no", "nb"))
	assert.True(t, sameLanguage("nn", "no-NO"))
	assert.False(t, sameLanguage("no", "da"))
}
