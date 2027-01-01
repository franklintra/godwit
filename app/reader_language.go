package app

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// The line over a mail in a language the user does not read: which one, and
// its translation on demand (core.MailLanguage).

// neverTranslateUndo is how long the toast offers to take back 不再提示.
const neverTranslateUndo = 8 * time.Second

// languageName names a language in the UI's language: "allemand", "简体中文".
func languageName(tag string) string {
	t, err := language.Parse(tag)
	if err != nil {
		return tag
	}
	base, _ := t.Base()
	switch base.String() {
	case "no", "nb", "nn": // the library says Bokmål for all three
		return i18n.T("reader.lang.no")
	}
	in, err := language.Parse(i18n.Language())
	if err != nil { // a pseudo locale
		in = language.English
	}
	names := display.Languages(in)
	if base.String() == "zh" { // its script says which
		if name := names.Name(t); name != "" {
			return name
		}
	}
	return cmp.Or(names.Name(base), tag)
}

// theLanguage is languageName as it follows "for": French says "l’allemand".
func theLanguage(tag string) string {
	name := languageName(tag)
	if i18n.Language() != "fr" {
		return name
	}
	first, _, _ := strings.Cut(name, " ")
	if strings.ContainsAny(first[:1], "aeiou") || strings.HasPrefix(first, "é") || first == "hébreu" {
		return "l’" + name
	}
	return "le " + name
}

// loadLanguage finds the language of an open message, on this device.
func (r *reader) loadLanguage(id int64, force bool) {
	st, a, get := r.state(id), r.p.a, r.languageFn
	st.language.then = func() { a.mail.reader.autoTranslate(id) } // kept with the fetch, so it holds no session
	fetchInto(r, &st.language, force, func(ctx context.Context) (core.MailLanguage, error) { return get(ctx, id) }, nil)
}

// languageSettings are the settings that what MailLanguage offers follows.
func languageSettings(st core.Settings) string {
	return strings.Join(append([]string{st.TranslateMode, st.TranslateTo, st.ReadingLanguage, st.UILanguage}, st.NoTranslate...), "\n")
}

// languagesChanged asks again what the messages read offer, once settings
// that it follows are saved.
func (r *reader) languagesChanged() {
	now := languageSettings(r.p.a.settingsOK)
	if now == r.languagesAt {
		return
	}
	r.languagesAt = now
	for id, st := range r.ai {
		st.language.restart()
		if b := r.bodies[id]; b != nil && b.ready {
			r.loadLanguage(id, true)
		}
	}
}

// autoTranslate translates an open message as it opens, where the user chose
// so (core.TranslateAuto), once. A mail a program opened waits for the user.
func (r *reader) autoTranslate(id int64) {
	st := r.state(id)
	if l := st.language; !l.done || !l.v.Auto || !r.open[id] || r.noAutoSummary || st.translation != nil ||
		r.p.a.settings.TranslateMode != core.TranslateAuto || !r.taskReady("translate") {
		return
	}
	r.toggleTranslate(id)
}

// translationLine is over the body of a message that can be translated: in
// which language it is and the offer to translate it, then what it was
// translated into and the way back.
func (r *reader) translationLine(id int64, st *msgAI) {
	tr, shown := st.translation, r.trShown(st)
	same := shown && tr.done && strings.TrimSpace(tr.text) == "" // translationState says so
	offer := st.language.v.Offer && !same
	translated := shown && !same && (tr.done || !offer)
	if !translated && !offer {
		return
	}
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	link := func(label string, on func()) ui.Element {
		return kit.Button(label, kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).OnClick(live.H(on))
	}
	ui.Row().Style(style.Wrap(true), style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
		ui.Icon(icons.Get("languages")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm)).Style(style.TextColor(t.Muted))
		if translated {
			kit.Text(modelLabel(i18n.Tf("reader.ai.translated", shortLang(tr.lang), tr.model)), t.Text.Xs).Style(style.TextColor(t.Muted))
			link(i18n.T("reader.ai.show_original"), func() { r.toggleTranslate(id) })
			if tr.done {
				link(i18n.T("reader.translate_again"), func() { r.translateAgain(id) })
			}
			return
		}
		lang := st.language.v.Lang
		kit.Text(i18n.Tf("reader.language", languageName(lang)), t.Text.Xs).Style(style.TextColor(t.Muted))
		if !shown { // else it is under way, or its failure shows with Retry
			link(i18n.Tf("wit.compose.translate_to", shortLang(r.translateLang())), func() { r.translateOffered(id) })
		}
		link(i18n.Tf("reader.language.never", theLanguage(lang)), func() { r.neverTranslate(lang) }).Style(style.TextColor(t.Muted))
	})
	if st.noModel && !r.taskReady("translate") {
		kit.Alert(kit.ToneWarning, i18n.T("reader.translate.no_model"), func() {
			kit.Button(i18n.T("wit.compose.translate_only_models"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneWarning}).Style(style.NoShrink(true)).
				OnClick(func() { defer live.Bump(); r.p.a.navigate(Route{Page: PageSettings, Settings: "models"}) })
		})
	}
}

// translateOffered is the offer's button: the translation, or what it needs.
func (r *reader) translateOffered(id int64) {
	st := r.state(id)
	if st.noModel = !r.taskReady("translate"); !st.noModel {
		r.toggleTranslate(id)
	}
}

// translateAgain asks for another translation of a message, past the cache.
func (r *reader) translateAgain(id int64) {
	st := r.state(id)
	st.showTr = true
	st.translation = r.streamOn(core.Target{Kind: "message", ID: id, PreserveHTML: true, Again: true}, "translate")
}

// neverTranslate adds a language to those the user reads, with a toast to
// take it back.
func (r *reader) neverTranslate(lang string) {
	a := r.p.a
	set := func(on bool) {
		st := a.settings
		st.NoTranslate = slices.DeleteFunc(slices.Clone(st.NoTranslate), func(l string) bool { return l == lang })
		if on {
			st.NoTranslate = append(st.NoTranslate, lang)
		}
		r.languagesAt = "" // ask again, saved or not
		a.changeSettings(st)
	}
	if slices.Contains(a.settings.NoTranslate, lang) {
		return
	}
	set(true)
	for _, st := range r.ai { // at once; languagesChanged asks again once it is saved
		if st.language.v.Lang == lang {
			st.language.v.Offer, st.language.v.Auto = false, false
		}
	}
	a.addToast(ui.Toast{ID: "never-translate-" + lang, Title: i18n.Tf("reader.language.never_done", theLanguage(lang)),
		Action: i18n.T("compose.undo"), Timeout: neverTranslateUndo, OnAction: func() { defer live.Bump(); set(false) }}, a.clock.Now().Add(neverTranslateUndo))
}
