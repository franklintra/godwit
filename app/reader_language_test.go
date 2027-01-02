package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

const germanBody = "Hallo zusammen, anbei findet ihr das Protokoll der letzten Sitzung. Bitte gebt mir bis Freitag Bescheid, falls etwas fehlt."

// englishAnswer is a model's translation of a message's subject and body.
func englishAnswer(text string) coretest.Turn {
	return coretest.Turn{Text: []string{fmt.Sprintf(`{"texts":["Minutes",%q],"source":"de"}`, text)}}
}

// readsFrench is a user who reads Godwit in French and has mail translated
// into English.
func readsFrench(t *testing.T) func(*core.Settings) {
	t.Cleanup(func() { i18n.SetLanguage("zh-CN") })
	return func(st *core.Settings) {
		noAuto(st)
		st.UILanguage, st.TranslateTo, st.NoTranslate = "fr", "en", []string{"fr"}
	}
}

func (h *harness) french() {
	h.t.Helper()
	i18n.SetLanguage("fr")
	live.Bump()
	h.tt.Frame()
}

func TestReaderOffersTranslation(t *testing.T) {
	h, acc, llm := aiHarness(t, true, readsFrench(t))
	h.french()
	llm.Script(englishAnswer("The minutes are attached."), englishAnswer("You will find the minutes attached."))
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Protokoll", germanBody))
	h.openThread(m.ThreadID)
	v := h.seeBody(m.ID)
	h.see("Ce mail est en allemand.")
	if llm.Requests() != 0 {
		t.Fatal("a model was asked before the tap")
	}
	h.click("Traduire en anglais")
	h.seeTranslation(m.ID, "The minutes are attached.")
	h.see("Traduit en anglais · m1")
	h.click("Afficher l’original")
	h.see("Ce mail est en allemand.")
	if h.seeBody(m.ID); len(v.translations) != 0 {
		t.Fatal("the translation still shows")
	}
	h.click("Traduire en anglais")
	h.seeTranslation(m.ID, "The minutes are attached.")
	if n := llm.Requests(); n != 1 {
		t.Fatalf("%d requests, want 1: it was translated already", n)
	}
	h.click("Traduire à nouveau")
	h.seeTranslation(m.ID, "You will find the minutes attached.")
	if n := llm.Requests(); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
}

// A mail he reads has no line, whatever the language of the interface.
func TestReaderOffersNothingForMailHeReads(t *testing.T) {
	h, acc, _ := aiHarness(t, true, readsFrench(t))
	h.french()
	for i, body := range []string{"Bonjour, peux-tu m'envoyer le devis avant vendredi ? Merci d'avance.", "Hi John, could you send me the report before Friday? Thanks."} {
		m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, fmt.Sprint("Mail ", i), body))
		h.openThread(m.ThreadID)
		h.seeBody(m.ID)
		r := h.app.mail.reader
		h.until("the language", func() bool { return r.ai[m.ID] != nil && r.ai[m.ID].language.done })
		if l := r.ai[m.ID].language.v; l.Lang == "" || slices.ContainsFunc(h.tt.Texts(), func(s string) bool { return strings.Contains(s, "Ce mail est") }) {
			t.Fatalf("%+v; texts %q", l, h.tt.Texts())
		}
	}
}

func TestReaderNeverTranslate(t *testing.T) {
	h, acc, _ := aiHarness(t, true, readsFrench(t))
	h.french()
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Protokoll", germanBody))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.click("Ne plus proposer pour l’allemand")
	if h.tt.HasText("Ce mail est en allemand.") {
		t.Fatal("the offer stays")
	}
	saved := func(want ...string) func() bool {
		return func() bool {
			st, err := h.env.Svc.GetSettings(context.Background())
			return err == nil && slices.Equal(st.NoTranslate, want)
		}
	}
	h.until("German saved", saved("fr", "de"))
	h.see("Godwit ne propose plus de traduction pour l’allemand")
	h.click("Annuler")
	h.until("German taken back", saved("fr"))
	h.see("Ce mail est en allemand.")
}

// Without a model the offer stays, and its button says what it needs.
func TestReaderTranslationNeedsModel(t *testing.T) {
	h, acc, _ := aiHarness(t, false, readsFrench(t))
	h.french()
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Protokoll", germanBody))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.click("Traduire en anglais")
	h.see("Configurez un modèle pour traduire ce mail.")
	h.click("Ajouter un modèle")
	if r := h.app.route; r.Page != PageSettings || r.Settings != "models" {
		t.Fatalf("at %+v", r)
	}
}

// A failure shows under the line, the mail stays, and Retry translates it.
func TestReaderOfferedTranslationFails(t *testing.T) {
	h, acc, llm := aiHarness(t, true, readsFrench(t))
	h.french()
	llm.Script(coretest.Turn{Text: []string{`{"texts":[]}`}}, englishAnswer("The minutes are attached."))
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Protokoll", germanBody))
	h.openThread(m.ThreadID)
	v := h.seeBody(m.ID)
	h.click("Traduire en anglais")
	h.see("Réessayer")
	h.see("Ce mail est en allemand.")
	if len(v.translations) != 0 {
		t.Fatal("a failed translation replaced the mail")
	}
	h.click("Réessayer")
	h.seeTranslation(m.ID, "The minutes are attached.")
}

// "auto" translates an opened mail without a tap, once, and the way back
// stays; a mail a program opened waits for the user.
func TestReaderTranslatesOnOpen(t *testing.T) {
	h, acc, llm := aiHarness(t, true, func(st *core.Settings) { readsFrench(t)(st); st.TranslateMode = core.TranslateAuto })
	h.french()
	llm.Script(englishAnswer("The minutes are attached."))
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Protokoll", germanBody))
	h.openThread(m.ThreadID)
	v := h.seeTranslation(m.ID, "The minutes are attached.")
	h.click("Afficher l’original")
	h.see("Traduire en anglais")
	h.app.refreshTasks()
	h.app.mail.reader.startFor(m.ID)
	h.drain()
	h.tt.Frame()
	if len(v.translations) != 0 || llm.Requests() != 1 {
		t.Fatalf("translated again unasked: %d requests", llm.Requests())
	}

	other := h.deliverOne(acc, coretest.Msg("carol@example.com", acc.Email, "Termin", germanBody))
	r := h.app.mail.reader
	r.suppressSummary = [2]int64{other.ThreadID, 0}
	h.openThread(other.ThreadID)
	h.seeBody(other.ID)
	h.see("Ce mail est en allemand.")
	if llm.Requests() != 1 {
		t.Fatal("a mail opened by a program went to the model")
	}
}

// Each message of a conversation has its own line.
func TestReaderOffersPerMessage(t *testing.T) {
	h, acc, llm := aiHarness(t, true, readsFrench(t))
	h.french()
	llm.Script(englishAnswer("The minutes are attached."))
	first := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Protokoll", germanBody, coretest.MessageID("g1@x"), at(h.clock.Now(), 2)))
	h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("eva@example.com", acc.Email, "Re: Protokoll", "Hola a todos, muchas gracias por todo. Nos vemos el lunes por la mañana en la oficina.",
		coretest.MessageID("g2@x"), coretest.InReplyTo("g1@x"), at(h.clock.Now(), 1)))
	h.openThread(first.ThreadID)
	r := h.app.mail.reader
	h.waitMail("both messages", func() bool { return len(r.msgs) == 2 })
	for _, m := range r.msgs {
		if !r.open[m.ID] {
			r.toggle(m.ID)
			live.Bump()
		}
		h.seeBody(m.ID)
	}
	h.see("Ce mail est en allemand.")
	h.see("Ce mail est en espagnol.")
	r.translateOffered(first.ID)
	live.Bump()
	h.seeTranslation(first.ID, "The minutes are attached.")
	h.see("Ce mail est en espagnol.")
	if h.tt.HasText("Ce mail est en allemand.") || r.ai[r.msgs[1].ID].translation != nil {
		t.Fatal("the other message changed too")
	}
}

// A language that is not found says nothing and is asked for again next time.
func TestReaderLanguageFails(t *testing.T) {
	h, acc, _ := aiHarness(t, true, readsFrench(t))
	h.french()
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Protokoll", germanBody))
	r := h.app.mail.reader
	r.languageFn = func(context.Context, int64) (core.MailLanguage, error) {
		return core.MailLanguage{}, errors.New("no such luck")
	}
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.until("the failure", func() bool { return r.ai[m.ID].language.err != nil })
	if h.tt.HasText("no such luck") || h.tt.HasText("Ce mail est en allemand.") {
		t.Fatalf("texts %q", h.tt.Texts())
	}
}

func TestLanguageNames(t *testing.T) {
	t.Cleanup(func() { i18n.SetLanguage("zh-CN") })
	for _, ui := range i18n.Catalog.Languages() {
		i18n.SetLanguage(ui)
		seen := map[string]string{}
		for _, tag := range []string{"de", "es", "nl", "pt", "it", "da", "no", "sv", "fi", "pl", "cs", "ru", "uk", "el", "he", "ar", "ja", "ko", "zh-Hans", "zh-Hant", "sr-Latn", "tr"} {
			name := languageName(tag)
			if name == "" || name == tag || seen[name] != "" && !strings.HasPrefix(tag, "zh-") { // some know one Chinese only
				t.Errorf("%s: %s is %q, as is %q", ui, tag, name, seen[name])
			}
			seen[name] = tag
		}
	}
	i18n.SetLanguage("fr")
	for tag, want := range map[string]string{"de": "l’allemand", "da": "le danois", "he": "l’hébreu", "hu": "le hongrois", "et": "l’estonien", "zh-Hans": "le chinois simplifié", "no": "le norvégien"} {
		if got := theLanguage(tag); got != want {
			t.Errorf("%s: %q, want %q", tag, got, want)
		}
	}
}

// The settings next to the languages not to translate: the target language,
// the mode with what leaves the computer, and a language met in mail.
func TestTranslateSettings(t *testing.T) {
	h, _, _ := aiHarness(t, true, func(st *core.Settings) { readsFrench(t)(st); st.NoTranslate = []string{"sv"} })
	h.french()
	h.aiTab(aiFeatures)
	h.see("suédois")
	h.see("Godwit reconnaît la langue d’un e-mail sur cet ordinateur. Le texte d’un e-mail n’est envoyé au traducteur choisi ci-dessus que lorsque vous demandez sa traduction.")
	h.click("Proposer de traduire")
	h.click("Traduire à l’ouverture")
	h.see("Le texte de chaque e-mail dans une langue que vous ne lisez pas est envoyé au traducteur choisi ci-dessus dès que vous ouvrez l’e-mail, sauf dans les indésirables.")
	h.click("English")
	h.click("Italiano")
	h.until("saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.TranslateMode == core.TranslateAuto && st.TranslateTo == "it"
	})
}
