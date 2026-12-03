package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/richtext"
	"github.com/godwit-email/godwit/internal/theme"
)

// The AI of the reader, per message: every expanded message gets its
// summary and plugin cards and can be translated; the header's Summary,
// Translate and skill menu act on the newest one, which alone gets quick
// replies. ponytail: r.ai keeps every message read this session; evict the
// oldest if memory ever matters.

// aiRun is a skill's or action's output, streamed in on the UI thread, with
// the model and target language it ran with.
type aiRun struct {
	text, model, lang string
	doc               richtext.Doc // a plugin action's HTML output
	markdown          *markdown.Options
	translations      map[string]string
	err               error
	running, done     bool
	target            core.Target // what it ran on
}

// fetch is a read for the reader: done once it succeeded; a failure keeps
// err for a retry. at is the session of the last attempt, by its visit:
// the fetch outlives sessions, so it must not hold one.
type fetch[T any] struct {
	latest // only the newest read lands
	v      T
	done   bool
	err    error
	at     uint64
}

// fetchInto reads into f unless it is read, being read, or (without force)
// was tried during this visit. failed, if set, hears a failure.
// restart forgets what was read and drops a read in flight, so the next
// fetchInto reads afresh.
func (f *fetch[T]) restart() {
	f.Stop()
	f.done = false
}

func fetchInto[T any](r *reader, f *fetch[T], force bool, get func(context.Context) (T, error), failed func(error)) {
	if f.done || f.loading && f.at == r.visit || !force && f.at == r.visit {
		return
	}
	s, ctx := r.session, r.aiContext() // stopAI cancels it; a restart does not
	f.at, f.err = s.visit, nil

	var v T
	f.Run(r.p.a, func(context.Context) (err error) {
		v, err = get(ctx)
		return err
	}, func(err error) {
		if !r.has(s) {
			return
		}
		if err != nil {
			f.err = err
			if failed != nil {
				failed(err)
			}
			return
		}
		f.v, f.done = v, true
	})
}

// msgAI is the AI state of one message.
type msgAI struct {
	summary     *aiRun
	sumShown    *bool // the Summary action's choice; nil follows Settings.SummaryMode
	translation *aiRun
	showTr      bool // the translation was asked to show
	result      *aiResult
	cards       fetch[[]core.Card]
	tags        fetch[[]core.Tag]
	quick       fetch[[]core.QuickReply]
	gist        fetch[string]
}

// aiResult is the closable card of a skill or action run from the menu.
type aiResult struct {
	title string
	run   *aiRun
}

// egressAsk is an action whose plugin wants to send data out.
type egressAsk struct {
	id, title string
	msgID     int64
	plugin    string
	hosts     []string
}

func (r *reader) state(id int64) *msgAI {
	s := r.ai[id]
	if s == nil {
		s = &msgAI{}
		r.ai[id] = s
	}
	return s
}

// aiReady reports whether a default model is set: the skill menu's skills need it.
func (r *reader) aiReady() bool { return r.p.a.settings.DefaultModel != "" }

// taskReady reports whether core resolves a model for the reader task:
// "summarize", "translate" or "" for quick replies (App.taskModels).
func (r *reader) taskReady(task string) bool { return r.p.a.taskModels[task] }

// modelOf is a model reference (service/model) without its service.
func modelOf(ref string) string {
	if _, m, ok := strings.Cut(ref, "/"); ok {
		return m
	}
	return ref
}

// modelLabel drops the empty model slot that ends a label until the run
// reports its model.
func modelLabel(s string) string { return strings.TrimSuffix(s, " · ") }

// readingLang is the language mail is translated into.
func (r *reader) readingLang() string {
	st := r.p.a.settings
	return cmp.Or(st.ReadingLanguage, st.UILanguage, r.p.a.sysLang, "en")
}

// shortLang names a reading language in the UI's language, briefly: 中文, not 简体中文.
func shortLang(tag string) string {
	base, _, _ := strings.Cut(strings.ToLower(tag), "-")
	switch base {
	case "de", "en", "es", "fr", "it", "ja", "ko", "nl", "pl", "pt", "ru", "tr", "vi", "zh":
		return i18n.T("reader.lang." + base)
	}
	return i18n.T("reader.lang.en")
}

// summaryShown reports whether a message's summary shows: with a model,
// as the Summary action chose, else as Settings.SummaryMode says.
func (r *reader) summaryShown(st *msgAI) bool {
	if !r.taskReady("summarize") {
		return false
	}
	if st.sumShown != nil {
		return *st.sumShown
	}
	return summaryOnOpen(r.p.a.settings)
}

// summaryOnOpen is whether 邮件总结 summarizes mail as it opens: any level but 关.
func summaryOnOpen(st core.Settings) bool {
	return st.SummaryMode == core.SummaryOpen || st.SummaryMode == core.SummaryArrive
}

// trShown reports whether a message shows its translation: asked for, and
// into the current reading language.
func (r *reader) trShown(st *msgAI) bool {
	return st.showTr && st.translation != nil && st.translation.lang == r.readingLang()
}

// aiContext is the context of the session's AI work.
func (r *reader) aiContext() context.Context {
	if r.aiCtx == nil {
		r.aiCtx, r.aiStop = context.WithCancel(r.p.a.ctx)
	}
	return r.aiCtx
}

// stopAI cancels the session's AI work, as it goes, and forgets unfinished
// runs, so coming back starts them again; the menu is read again then too.
// What the session still starts runs cancelled.
func (r *reader) stopAI() {
	if r.aiStop == nil {
		r.aiCtx, r.aiStop = context.WithCancel(r.p.a.ctx)
	}
	r.aiStop()
	for _, s := range r.ai {
		if s.summary != nil && s.summary.running {
			s.summary, s.sumShown = nil, nil // the next Summary click runs it again
		}
		if s.translation != nil && s.translation.running {
			s.translation, s.showTr = nil, false
		}
		if s.result != nil && s.result.run.running {
			s.result = nil
		}
	}
	r.skills.done, r.actions.done = false, false
}

// startFor starts what an expanded message shows by itself: its summary
// (Settings.SummaryMode with a model; the newest only, the one a thread shows)
// and its plugin cards. Each runs once.
func (r *reader) startFor(id int64) {
	st := r.state(id)
	if last, _ := r.last(); id == last.ID && r.taskReady("summarize") && summaryOnOpen(r.p.a.settings) && st.summary == nil {
		st.summary = r.summarize(id)
	}
	r.loadCards(id, false)
	r.loadTags(id, false)
}

func (r *reader) loadCards(id int64, force bool) {
	get := r.cardsFn
	fetchInto(r, &r.state(id).cards, force, func(ctx context.Context) ([]core.Card, error) { return get(ctx, id) }, nil)
}

func (r *reader) loadTags(id int64, force bool) {
	get := r.tagsFn
	fetchInto(r, &r.state(id).tags, force, func(ctx context.Context) ([]core.Tag, error) { return get(ctx, id) }, nil)
}

// reloadPluginParts reads the open messages' cards and tags again, as a
// plugin was switched, installed or removed.
func (r *reader) reloadPluginParts() {
	ids := maps.Clone(r.open)
	if m, ok := r.last(); ok {
		ids[m.ID] = true // its tags follow the subject even while it is folded
	}
	for id := range ids {
		if st := r.ai[id]; st != nil {
			st.cards.restart()
			st.tags.restart()
		}
		r.loadCards(id, true)
		r.loadTags(id, true)
	}
}

// gist is a folded message's one-line gist, asked for as its row shows (the
// small model, under Settings.SummaryMode): "" until it comes, and when it
// fails or there is no model, so the row keeps the start of its text.
func (r *reader) gist(id int64) string {
	if !r.taskReady("") || !summaryOnOpen(r.p.a.settings) {
		return ""
	}
	st, get := r.state(id), r.gistFn
	fetchInto(r, &st.gist, false, func(ctx context.Context) (string, error) { return get(ctx, id) }, nil)
	return st.gist.v
}

func (r *reader) loadQuick(id int64, force bool) {
	get := r.quickFn
	fetchInto(r, &r.state(id).quick, force, func(ctx context.Context) ([]core.QuickReply, error) { return get(ctx, id) }, nil)
}

// startAI, once the thread is read, starts the AI of the expanded messages,
// the reply target's quick replies, and reads the skill menu's two sources.
func (r *reader) startAI() {
	m, ok := r.last()
	if !ok {
		return
	}
	// A summary kept from the message read alone is not its thread's, nor the
	// other way round: it runs again on what the reader shows now.
	if st := r.ai[m.ID]; st != nil && st.summary != nil && st.summary.target != r.summaryTarget(m.ID) {
		st.summary = nil
	}
	for id := range r.open {
		r.startFor(id)
	}
	if target, ok := r.replyTarget(); ok && r.taskReady("") && r.p.a.settings.QuickReplies {
		r.loadQuick(target.ID, false)
	}
	r.loadSkills(false)
	a, actions := r.p.a, r.actionsFn
	fetchInto(r, &r.actions, false, func(ctx context.Context) ([]core.ActionInfo, error) {
		return actions(ctx, "message")
	}, a.toastErr)
}

func (r *reader) loadSkills(force bool) {
	skills := r.skillsFn
	fetchInto(r, &r.skills, force, func(ctx context.Context) ([]core.SkillInfo, error) {
		sks, err := skills(ctx)
		return slices.DeleteFunc(sks, func(s core.SkillInfo) bool {
			return !s.Enabled || !slices.Contains(s.On, "message") || s.Name == "summarize" || s.Name == "translate"
		}), err
	}, r.p.a.toastErr)
}

// stream runs skill on a message; its text streams into the run returned,
// labelled with the model the run reports in its context event.
func (r *reader) stream(id int64, skill string) *aiRun {
	return r.streamOn(core.Target{Kind: "message", ID: id, PreserveHTML: skill == "translate"}, skill)
}

// summarize runs the summary the newest message id shows (summaryTarget).
func (r *reader) summarize(id int64) *aiRun { return r.streamOn(r.summaryTarget(id), "summarize") }

// summaryTarget is what the newest message id's summary is of: in a thread of
// more than one, the thread (its digest, ParseThreadDigest), else the message.
func (r *reader) summaryTarget(id int64) core.Target {
	if len(r.msgs) > 1 {
		return core.Target{Kind: "thread", ID: r.key[0]}
	}
	return core.Target{Kind: "message", ID: id}
}

// streamOn runs skill on t, its output streaming into the run it returns.
func (r *reader) streamOn(t core.Target, skill string) *aiRun {
	a, ctx, start := r.p.a, r.aiContext(), r.runSkill
	run := &aiRun{running: true, lang: r.readingLang(), markdown: &markdown.Options{OnLink: a.openLink}, target: t}
	if skill == "translate" {
		run.markdown = nil
	}
	a.do(func(context.Context) error {
		ch, err := start(ctx, skill, t)
		if err != nil {
			return err
		}
		for ev := range ch {
			switch ev.Kind {
			case "context":
				model := modelOf(ev.Model)
				a.onUI(func() { run.model = model })
			case "text":
				s := ev.Text
				translations := ev.Translations
				a.onUI(func() {
					run.text += s
					if translations != nil {
						run.translations = translations
					}
				})
			case "error":
				if ev.Err != nil {
					return ev.Err
				}
				return errors.New(skill + " failed")
			}
		}
		return ctx.Err()
	}, func(err error) {
		run.running, run.err, run.done = false, err, err == nil
	})
	return run
}

// toggleSummary shows or hides the newest message's summary, running it
// when it has none.
func (r *reader) toggleSummary() {
	m, ok := r.last()
	if !ok {
		return
	}
	st := r.state(m.ID)
	on := !r.summaryShown(st)
	st.sumShown = &on
	if on && (st.summary == nil || st.summary.err != nil) {
		st.summary = r.summarize(m.ID)
	}
}

// toggleTranslate shows a message translated into the reading language
// (translating it again when that changed), or its original again.
func (r *reader) toggleTranslate(id int64) {
	st := r.state(id)
	if r.trShown(st) {
		st.showTr = false
		return
	}
	st.showTr = true
	if tr := st.translation; tr == nil || tr.err != nil || tr.lang != r.readingLang() {
		st.translation = r.stream(id, "translate")
	}
}

// 菜单中的 Skill 按声明的输出方式交给 Wit，或在阅读器内显示。
func (r *reader) runMenuSkill(sk core.SkillInfo) {
	if m, ok := r.last(); ok {
		if sk.Output == "wit" {
			r.p.a.askWit("/"+sk.Name, m)
			return
		}
		r.state(m.ID).result = &aiResult{title: sk.Label(), run: r.stream(m.ID, sk.Name)}
	}
}

// runAction runs a plugin action on a message. A plugin that may send data
// out asks first; its result shows in the result card. A draft it returns
// opens in a compose window even when the reader has moved on since: an
// action is a command, so switching mail does not cancel it as it does the
// reader's AI work.
func (r *reader) runAction(id, title string, msgID int64, approve bool) {
	a, s, ctx := r.p.a, r.session, r.p.a.ctx
	st := r.state(msgID)
	res := &aiResult{title: title, run: &aiRun{running: true}}
	st.result = res
	var out core.ActionResult
	var doc richtext.Doc
	a.do(func(context.Context) (err error) {
		out, err = a.svc.RunAction(ctx, id, core.Target{Kind: "message", ID: msgID}, core.RunActionOptions{ApproveEgress: approve})
		if err == nil && out.HTML != "" {
			doc, _ = richtext.FromMailHTML(out.HTML, richtext.DefaultLimits) // the Service sanitized it
		}
		return err
	}, func(err error) {
		a.mailWritten() // an action may flag or move mail
		run := res.run
		run.running = false
		current := r.has(s) && st.result == res

		if err == nil && out.DraftID != 0 {
			if current {
				st.result = nil
			}
			a.plat.OpenCompose(out.DraftID)
			return
		}
		if !current {
			return
		}
		var ask *core.EgressApprovalRequired
		switch {
		case errors.As(err, &ask):
			st.result = nil
			r.egress, r.egressDlg = egressAsk{id: id, title: title, msgID: msgID, plugin: ask.Plugin, hosts: ask.Hosts}, true
		case err != nil:
			run.err = err
		case out.Text == "" && out.HTML == "":
			st.result = nil
		default:
			run.text, run.doc, run.done = out.Text, doc, true
		}
	})
}

// quickReply opens a reply draft starting with q in a compose window, even
// when the reader has moved on since.
func (r *reader) quickReply(msgID int64, q core.QuickReply) {
	a := r.p.a
	var id int64
	a.do(func(ctx context.Context) error {
		d, err := a.svc.DraftFromQuickReply(ctx, msgID, q)
		id = d.ID
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.plat.OpenCompose(id)
	})
}

// aiTools are the header's Summary, Translate and skill menu, for the newest
// message.
func (r *reader) aiTools(c *ui.Context) {
	out := kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}
	m, _ := r.last()
	st := r.state(m.ID)
	t := theme.Of(c)
	// aiButton is a small ghost; on, it keeps the hover fill. It shows icon
	// before label; a menu's shows a chevron after it.
	aiButton := func(icon, label string, on, menu bool) ui.Element {
		b := kit.ButtonFrame(c, out).Label(label)
		if on {
			b.Background(t.HoverTint)
		}
		return b.Children(func() {
			if icon != "" {
				ui.Icon(c, icons.Get(icon)).Size(theme.IconSm, theme.IconSm)
			}
			ui.Text(c, label)
			if menu {
				ui.Icon(c, icons.Get("chevron-down")).Size(theme.IconSm, theme.IconSm).TextColor(t.Muted)
			}
		})
	}
	if r.taskReady("summarize") {
		aiButton("file-text", i18n.T("reader.ai.summarize"), r.summaryShown(st) && st.summary != nil, false).OnClick(r.toggleSummary)
	}
	if r.taskReady("translate") {
		aiButton("languages", i18n.T("reader.ai.translate"), r.trShown(st), false).OnClick(func() { r.toggleTranslate(m.ID) })
	}
	var skills []core.SkillInfo
	if r.aiReady() {
		skills = r.skills.v
	}
	actions := r.actions.v
	if len(skills) == 0 && len(actions) == 0 {
		return
	}
	aiButton("", i18n.T("reader.ai.more_skills"), false, true).Menu(func(menu *ui.Menu) {
		for _, sk := range skills {
			if menu.Item(sk.Label()).Icon(menuIcon(cmp.Or(sk.Icon, "sparkles"))).Chosen() {
				r.runMenuSkill(sk)
			}
		}
		if len(skills) > 0 && len(actions) > 0 {
			menu.Separator()
		}
		for _, act := range actions {
			label := cmp.Or(act.Label.For(i18n.Language()), act.ID)
			if menu.Item(label).Chosen() {
				r.runAction(act.ID, label, m.ID, false)
			}
		}
	})
}

// aiArea shows above a message's body: its summary, the menu's result and
// the translation's notice.
func (r *reader) aiArea(c *ui.Context, m core.MessageSummary) {
	st := r.ai[m.ID]
	if st == nil {
		return
	}
	t, th := theme.Of(c), c.Theme()
	if len(r.msgs) == 1 { // a thread's shows under its subject (summaryPanel)
		r.summaryPanel(c, m)
	}
	if res := st.result; res != nil {
		hasContent := strings.TrimSpace(res.run.text) != "" || (res.run.done && len(res.run.doc.Blocks) > 0)
		r.panel(c, res.title, res.run, hasContent, func() { st.result = nil }, func() {
			r.output(c, res.run)
			r.aiBodyState(c, res.run, hasContent, nil)
		})
	}
	if tr := st.translation; r.trShown(st) && !(tr.done && strings.TrimSpace(tr.text) == "") {
		ui.Row(c).Wrap().Gap(th.Space(2)).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Get("languages")).Size(theme.IconSm, theme.IconSm).TextColor(t.Muted)
			kit.Text(c, modelLabel(i18n.Tf("reader.ai.translated", shortLang(tr.lang), tr.model)), t.Text.Xs).TextColor(t.Muted)
			kit.Button(c, i18n.T("reader.ai.show_original"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).OnClick(func() { r.toggleTranslate(m.ID) })
		})
	}
}

// summaryOn reports whether a message's summary panel shows.
func (r *reader) summaryOn(st *msgAI) bool {
	return st != nil && st.summary != nil && r.summaryShown(st)
}

// summaryPanel is m's summary while shown: under the sender of a message
// read alone, under the subject of a thread (which summarizes its newest).
func (r *reader) summaryPanel(c *ui.Context, m core.MessageSummary) {
	st := r.ai[m.ID]
	if st == nil {
		return
	}
	if sum := st.summary; r.summaryOn(st) {
		t, th := theme.Of(c), c.Theme()
		meta := sum.model
		if len(r.msgs) > 1 {
			meta = strings.Join(slices.DeleteFunc([]string{meta, i18n.Tf("reader.ai.based_on", i18n.Tf("reader.thread.count", len(r.msgs)))},
				func(s string) bool { return s == "" }), " · ")
		}
		hasContent := len(r.msgs) < 2 && (strings.TrimSpace(sum.text) != "" || (sum.done && len(sum.doc.Blocks) > 0))
		kit.Block(c, ui.Column(c), kit.ToneCard).Radius(t.Radius.Xl).FillWidth().
			Padding(th.Space(3), th.Space(4)).Gap(th.Space(1.5)).Children(func() {
			ui.Row(c).FillWidth().Gap(th.Space(1.5)).AlignItems(ui.Center).Children(func() {
				r.aiIcon(c, sum.running)
				kit.Text(c, cmp.Or(meta, i18n.T("reader.ai.summary")), t.Text.Xs).TextColor(t.Muted).SingleLine().Shrink(1)
				if status := r.aiStatus(sum, hasContent); status != "" {
					kit.Text(c, "·", t.Text.Xs).TextColor(t.Muted).Shrink(0)
					kit.Text(c, status, t.Text.Xs).TextColor(t.Muted).SingleLine().Shrink(0)
				}
			})
			ui.Column(c).FillWidth().Gap(th.Space(2)).Children(func() {
				digested := false // a digest carries the 回复日期 in its own 等你处理 line
				switch {
				case len(r.msgs) < 2:
					r.output(c, sum)
				case sum.done: // a digest, else (unreadable) its text as written
					var d core.ThreadDigest
					if d, digested = core.ParseThreadDigest(sum.text, r.threadIDs); digested {
						r.digest(c, d)
					} else {
						r.output(c, sum)
					}
				}
				r.aiBodyState(c, sum, hasContent, func() { st.summary = r.summarize(m.ID) })
				if r.todoShown() && !digested {
					r.todoRow(c, true, func() { r.replyDate(c, false) })
				}
			})
		})
	}
}

// digest is a thread's summary: its steps, numbered, citing their messages,
// and below a hairline what waits on the user.
func (r *reader) digest(c *ui.Context, d core.ThreadDigest) {
	t, th := theme.Of(c), c.Theme()
	if len(d.Progress) > 0 {
		ui.Column(c).FillWidth().Gap(th.Space(1.5)).Role(ui.RoleList).Children(func() {
			for i, step := range d.Progress {
				ui.Row(c.Key(i)).Gap(th.Space(2)).AlignItems(ui.Start).Role(ui.RoleListItem).Children(func() {
					// the step's own size and line, and one width for every number: steps start in line
					ui.Text(c, strconv.Itoa(i+1)+".").LineHeight(theme.LineReading).TextColor(t.Muted).MinWidth(th.Space(4)).Shrink(0)
					r.digestLine(c, step)
				})
			}
		})
	}
	if d.Todo != nil || r.todoShown() {
		todo := d.Todo != nil && !r.dated() // a 回复日期 says what waits in the to-do's place
		r.todoRow(c, len(d.Progress) > 0, func() {
			if todo {
				r.digestLine(c, d.Todo)
			}
			r.replyDate(c, todo)
		})
	}
}

// todoRow is the 等你处理 line: what waits on the user, under a hairline when
// rule (something is above it), and at its right end the dateButton.
func (r *reader) todoRow(c *ui.Context, rule bool, body func()) {
	t, th := theme.Of(c), c.Theme()
	row := ui.Row(c).FillWidth().Gap(th.Space(3)).AlignItems(ui.Start)
	if rule {
		row.Margin(th.Space(0.5), 0, 0, 0).Padding(th.Space(3), 0, 0, 0).
			BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(t.Border)
	}
	row.Children(func() {
		kit.Badge(c, i18n.T("reader.ai.todo")).Shrink(0).Margin(th.Space(0.5), 0, 0, 0)
		ui.Column(c).Grow(1).Shrink(1).Gap(th.Space(1)).Children(body)
		r.dateButton(c)
	})
}

// digestLine is a line of a digest, its cites inline as Wit's answers show
// theirs: a chip with the message's place in the thread, which shows the
// message's card on hover and opens it.
//
// A chip is an inline object it paints itself, centred on the text's middle
// with even room around its number: a span's tint hugs its glyphs and hangs
// below a small number's middle.
func (r *reader) digestLine(c *ui.Context, l core.DigestLine) {
	t, th := theme.Of(c), c.Theme()
	type chip struct {
		num    *ui.TextLayout
		fg, bg ui.Color
	}
	chips := map[int]chip{} // by its object's rune in the line
	font := ui.Font{Size: t.Text.Xs, Weight: 500, Features: "tnum"}
	mid := textMiddle * t.FontSize // the chip's middle above the baseline, the text's
	up, down := theme.CiteChip/2+mid, theme.CiteChip/2-mid
	ui.RichText(c).LineHeight(theme.LineReading).TextColor(t.Foreground).Shrink(1).DrawObjects(func(p *ui.Painter, at int, box ui.Rect) {
		ch, ok := chips[at]
		if !ok {
			return // a gap
		}
		p.Fill(box, ch.bg, t.Radius.Sm)
		w, _ := ch.num.Size()
		base := ch.num.Lines()[0].Baseline
		p.TextLayout(ch.num, box.X+(box.W-w)/2, box.Y+box.H/2+textMiddle*font.Size-base, ch.fg)
	}).Children(func() {
		runes, cited := 0, false // runes so far; the run before was a cite
		inline := func(spans ...ui.Span) {
			for _, sp := range spans {
				runes += utf8.RuneCountInString(sp.Text)
			}
			ui.RichText(c, spans...)
		}
		for _, run := range l {
			n := slices.IndexFunc(r.msgs, func(m core.MessageSummary) bool { return m.ID == run.Message })
			if run.Message == 0 || n < 0 {
				inline(ui.Span{Text: run.Text})
				cited = false
				continue
			}
			m := r.msgs[n]
			// a token from the text, half from a cite before it; word joiners keep the line from
			// breaking around the gap: a cite stays with what it cites
			gap := th.Space(1)
			if cited {
				gap = th.Space(0.5)
			}
			inline(ui.Span{Text: "\u2060"}, ui.Span{Text: "\ufffc", ObjectWidth: gap, ObjectHeight: theme.Stroke}, ui.Span{Text: "\u2060"})
			cited = true
			// a link without Link's hover underline, which would run under the chip
			ch := chip{num: ui.ShapeText(strconv.Itoa(n+1), font, 0), fg: t.Muted, bg: t.Border} // a step darker than the summary's Card fill
			w, _ := ch.num.Size()
			at := runes
			runes++
			link := ui.RichText(c, ui.Span{Text: "\ufffc", ObjectWidth: max(theme.CiteChip, w+2*th.Space(1)), ObjectHeight: up, ObjectDescent: down}).
				Role(ui.RoleLink).Label(r.sourceLabel(m)).Focusable().Cursor(ui.CursorPointer)
			if link.Hovered() {
				ch.fg, ch.bg = t.Foreground, t.DividerHover
			}
			chips[at] = ch
			r.citeCard(c, link, m)
			if link.Clicked() {
				r.reveal(m.ID)
			}
		}
	})
}

// textMiddle is how far above the baseline the middle of capitals and
// ideographs is, in ems: where a chip in a line centres.
const textMiddle = 0.36

// citeCard shows message m by anchor on hover, as Wit's cites show theirs:
// its sender, when, and the start of its text.
func (r *reader) citeCard(c *ui.Context, anchor ui.Element, m core.MessageSummary) {
	t, th := theme.Of(c), c.Theme()
	name, addr := senderOf(m)
	kit.HoverCard(c, anchor, theme.CiteCardWidth, func() {
		ui.Row(c).Gap(th.Space(2.5)).AlignItems(ui.Center).Children(func() {
			kit.AvatarImage(c, name, r.shownAvatar(m))
			ui.Column(c).Grow(1).Shrink(1).Children(func() {
				ui.Row(c).Gap(th.Space(2)).AlignItems(ui.Center).Children(func() { // when, on the name's line
					ui.Text(c, name).FontWeight(500).SingleLine().Grow(1).Shrink(1)
					kit.Text(c, senderDate(r.p.a.clock.Now(), m.Date), t.Text.Xs).TextColor(t.Muted).Shrink(0)
				})
				if addr != "" && addr != name {
					kit.Text(c, addr, t.Text.Xs).TextColor(t.Muted).SingleLine()
				}
			})
		})
		if m.Snippet != "" {
			kit.Text(c, m.Snippet, t.Text.Xs).TextColor(t.Muted).MaxLines(3)
		}
	})
}

func (r *reader) replyName(m core.MessageSummary) string {
	orig := &gomail.Parsed{From: m.From, To: m.To}
	if body := r.bodies[m.ID]; body != nil && body.ready {
		orig.ReplyTo = body.msg.ReplyTo
	}
	var more []string // the account's identities are the user's too
	if f, ok := r.p.folder(m.FolderID); ok {
		more = r.p.a.identityAddresses(f.AccountID)
	}
	if to, _ := gomail.ReplyRecipients(orig, r.accountOf(m), false, more...); len(to) > 0 {
		name, _ := sender(to[0])
		return name
	}
	name, _ := senderOf(m)
	return name
}

// sourceLabel names a message a digest cites: its day and its
// sender (the user's sidebar name, else "我").
func (r *reader) sourceLabel(m core.MessageSummary) string {
	who, addr := senderOf(m)
	for _, acc := range r.p.a.accounts {
		if strings.EqualFold(acc.Email, addr) {
			who = cmp.Or(acc.Alias, i18n.T("reader.me"))
			break
		}
	}
	return listTime(r.p.a.clock.Now(), m.Date) + " · " + who
}

// reveal opens message id, from the history if it is there, and scrolls to it.
func (r *reader) reveal(id int64) {
	r.historyShown = true
	if !r.open[id] {
		r.toggle(id)
	}
	r.revealID = id
}

// translationState keeps the original body visible while translating or on failure.
func (r *reader) translationState(c *ui.Context, m core.MessageSummary) {
	st := r.ai[m.ID]
	b := r.bodies[m.ID]
	var shown *aiRun
	if st != nil && r.trShown(st) && st.translation.done && len(st.translation.translations) > 0 {
		shown = st.translation
	}
	if b != nil && b.view != nil && b.translation != shown {
		var texts map[string]string
		if shown != nil {
			texts = shown.translations
		}
		b.translation = shown
		r.p.a.plat.TranslateBody(m.ID, texts)
	}
	if st == nil || !r.trShown(st) {
		return
	}
	tr := st.translation
	if tr.done && strings.TrimSpace(tr.text) == "" { // it is in the reading language already
		kit.Text(c, i18n.Tf("reader.ai.no_translation", shortLang(tr.lang)), theme.Of(c).Text.Xs).TextColor(theme.Of(c).Muted)
		return
	}
	r.runState(c, tr, func() { st.translation = r.stream(m.ID, "translate") })
}

// output renders skills as Markdown and keeps plugin action HTML and text.
func (r *reader) output(c *ui.Context, run *aiRun) {
	if run.done && len(run.doc.Blocks) > 0 {
		richtext.Render(c, run.doc, richtext.RenderOptions{OnLink: r.p.a.openLink})
	} else if run.markdown != nil && run.text != "" {
		run.markdown.Theme = &markdown.Theme{FontSize: theme.Of(c).BodyFontSize, CodeFont: theme.Mono, LineHeight: theme.LineReading}
		if run.running {
			run.markdown.Block = r.streamCursorBlock
			markdown.Stream(c, run.text, run.markdown)
		} else {
			run.markdown.Block = nil
			markdown.View(c, run.text, run.markdown)
		}
	} else if run.text != "" {
		if run.running {
			r.renderWithStreamCursor(c, []ui.Span{{Text: run.text, Size: theme.Of(c).BodyFontSize}}, theme.Of(c).BodyFontSize)
		} else {
			ui.Text(c, run.text).LineHeight(theme.LineReading)
		}
	}
}

// lastStreamBlock returns the index of the last non-empty prose leaf block
// eligible for an inline streaming typing cursor, or -1 if the document ends
// in a non-prose block (e.g. a code fence or table).
func lastStreamBlock(d *parser.Document) int {
	for i := d.Len() - 1; i >= 1; i-- {
		b := d.Block(i)
		switch b.Kind {
		case parser.Root, parser.List, parser.Item, parser.Quote:
			continue
		case parser.Paragraph:
			if d.LineCount(i) == 0 {
				continue
			}
			in := d.Inlines(i)
			if len(in) == 0 || isImagesOnly(in) {
				return -1
			}
			return i
		case parser.Heading:
			return i
		default:
			return -1
		}
	}
	return -1
}

func isImagesOnly(in []parser.Inline) bool {
	hasImg := false
	for k := 0; k < len(in); k = in[k].Next {
		switch in[k].Kind {
		case parser.Image:
			hasImg = true
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(in[k].Text) != "" {
				return false
			}
		default:
			return false
		}
	}
	return hasImg
}

// streamCursorBlock renders the last revealed paragraph or heading of a
// streaming Markdown document with an inline pulsing block cursor right after
// the final glyph. All earlier blocks keep markdown.Stream's default rendering.
func (r *reader) streamCursorBlock(c *ui.Context, d *parser.Document, i int) bool {
	if i != lastStreamBlock(d) {
		return false
	}
	t := theme.Of(c)
	def := markdown.DefaultTheme(c.Theme())
	b := d.Block(i)
	base := ui.Span{Size: t.BodyFontSize, Color: t.Foreground}
	for p := b.Parent; p > 0; p = d.Block(p).Parent {
		if d.Block(p).Kind == parser.Quote {
			base.Color = def.QuoteText
			break
		}
	}
	var headingRule bool
	if b.Kind == parser.Heading && b.Level >= 1 && b.Level <= len(def.Headings) {
		h := def.Headings[b.Level-1]
		base.Size = t.BodyFontSize * h.Size
		base.Weight = h.Weight
		if h.Color.A > 0 {
			base.Color = h.Color
		}
		headingRule = h.Rule
	}

	inlines := d.Inlines(i)
	var spans []ui.Span
	var collect func(from, to int, cur ui.Span)
	collect = func(from, to int, cur ui.Span) {
		for k := from; k < to; k = inlines[k].Next {
			n := &inlines[k]
			switch n.Kind {
			case parser.Text, parser.Mention, parser.Reference:
				if n.Text != "" {
					sp := cur
					sp.Text = n.Text
					spans = append(spans, sp)
				}
			case parser.SoftBreak:
				sp := cur
				sp.Text = " "
				spans = append(spans, sp)
			case parser.LineBreak:
				sp := cur
				sp.Text = "\n"
				spans = append(spans, sp)
			case parser.Strong:
				cs := cur
				cs.Weight = def.StrongWeight
				collect(k+1, n.Next, cs)
			case parser.Emphasis:
				cs := cur
				cs.Italic = true
				collect(k+1, n.Next, cs)
			case parser.Strikethrough:
				cs := cur
				cs.Strikethrough = true
				collect(k+1, n.Next, cs)
			case parser.Code:
				sp := cur
				sp.Text = n.Text
				sp.Font = theme.Mono
				sp.Size = cur.Size * def.CodeSize
				sp.Background = def.CodeBackground
				sp.Radius = max(3, sp.Size/4)
				if sp.Color != def.Link {
					sp.Color = def.Code
				}
				spans = append(spans, sp)
			case parser.Link:
				cs := cur
				cs.Color = def.Link
				collect(k+1, n.Next, cs)
			case parser.Image:
				sp := cur
				sp.Text = "[" + cmp.Or(parser.PlainText(inlines[k+1:n.Next]), "image") + "]"
				sp.Color = t.Muted
				spans = append(spans, sp)
			case parser.Math:
				sp := cur
				sp.Text = n.Text
				sp.Font = theme.Mono
				sp.Color = t.Muted
				spans = append(spans, sp)
			case parser.FootnoteRef:
				sp := cur
				sp.Text = "[" + n.Text + "]"
				sp.Color = def.Link
				spans = append(spans, sp)
			}
		}
	}
	collect(0, len(inlines), base)
	if len(spans) == 0 {
		return false
	}

	el := r.renderWithStreamCursor(c, spans, base.Size)
	if b.Kind == parser.Heading {
		el.Role(ui.RoleHeading).Level(b.Level)
		if headingRule {
			el.BorderWidth(0, 0, theme.Stroke, 0).BorderColor(def.Rule).Padding(0, 0, c.Theme().Space(1), 0)
		}
	}
	return true
}

// renderWithStreamCursor builds a RichText paragraph with a pulsing rounded
// block cursor inline right after the last glyph.
func (r *reader) renderWithStreamCursor(c *ui.Context, spans []ui.Span, size float32) ui.Element {
	t, th := theme.Of(c), c.Theme()
	runes := 0
	for _, sp := range spans {
		runes += utf8.RuneCountInString(sp.Text)
	}
	curW := size * 0.48
	curH := size * 1.02
	mid := textMiddle * size
	up, down := curH/2+mid, max(float32(0), curH/2-mid)
	// Word joiners keep the cursor glued to the final glyph; tiny spacer gives breathing room.
	spans = append(spans,
		ui.Span{Text: "\u2060"},
		ui.Span{Text: "\ufffc", ObjectWidth: th.Space(0.75), ObjectHeight: theme.Stroke},
		ui.Span{Text: "\u2060"},
		ui.Span{Text: "\ufffc", ObjectWidth: curW, ObjectHeight: up, ObjectDescent: down},
	)
	cursorAt := runes + 3

	el := ui.RichText(c, spans...).LineHeight(theme.LineReading)
	alpha := float32(0.75)
	if !c.Preferences().ReduceMotion {
		alpha = 0.25 + 0.65*el.Loop("cursor", theme.CursorBlink, ui.Bounce(ui.EaseInOut))
	}
	return el.DrawObjects(func(p *ui.Painter, at int, box ui.Rect) {
		if at == cursorAt {
			p.Fill(box, t.Foreground.Alpha(alpha), t.Radius.Xs)
		}
	})
}

const chatGPTUsageURL = "https://chatgpt.com/settings/usage"

func isChatGPTUsage(err error) bool {
	var aiErr *ai.Error
	return errors.As(err, &aiErr) && aiErr.Detail == ai.DetailChatGPTUsage
}

// aiIcon draws the sparkles mark, softly pulsing while an AI run is active.
func (r *reader) aiIcon(c *ui.Context, running bool) {
	t := theme.Of(c)
	ic := ui.Icon(c, icons.Get("sparkles")).Size(theme.IconSm, theme.IconSm).TextColor(t.Foreground)
	if running && !c.Preferences().ReduceMotion {
		ic.Opacity(0.35 + 0.65*ic.Loop("pulse", theme.ThinkingPulse, ui.Bounce(ui.EaseInOut)))
	}
}

// aiStatus names the active phase of an AI run: thinking before visible output,
// generating while streaming, and empty once finished.
func (r *reader) aiStatus(run *aiRun, hasContent bool) string {
	if run == nil || !run.running {
		return ""
	}
	if hasContent {
		return i18n.T("reader.ai.generating")
	}
	return i18n.T("reader.ai.thinking")
}

// aiBodyState shows pulsing dots while waiting for visible output, nothing
// while text is already streaming (so completion causes zero vertical shift),
// and an error alert with Retry when failed.
func (r *reader) aiBodyState(c *ui.Context, run *aiRun, hasContent bool, retry func()) {
	switch {
	case run.running:
		if !hasContent {
			kit.ThinkingDots(c).Label(i18n.T("reader.ai.thinking"))
		}
	case run.err != nil:
		r.runError(c, run.err, retry)
	}
}

// runState shows a spinner while run runs, its error with Retry when it failed.
func (r *reader) runState(c *ui.Context, run *aiRun, retry func()) {
	switch {
	case run.running:
		kit.Spinner(c)
	case run.err != nil:
		r.runError(c, run.err, retry)
	}
}

func (r *reader) runError(c *ui.Context, err error, retry func()) {
	kit.Alert(c, kit.ToneDanger, humanize(err), func() {
		if isChatGPTUsage(err) {
			a := r.p.a
			kit.Button(c, i18n.T("settings.models.manage_usage"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Shrink(0).
				OnClick(func() { a.do(func(context.Context) error { return a.plat.OpenURL(chatGPTUsageURL) }, a.toastErr) })
		}
		if retry != nil {
			kit.Button(c, i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Shrink(0).OnClick(retry)
		}
		r.p.a.reportButton(c, err, kit.ToneDanger)
	})
}

// fetchErr shows a failed read with Retry.
func (r *reader) fetchErr(c *ui.Context, err error, loading bool, retry func()) {
	if msg := humanize(err); msg != "" && !loading {
		kit.Alert(c, kit.ToneDanger, msg, func() {
			if isChatGPTUsage(err) {
				a := r.p.a
				kit.Button(c, i18n.T("settings.models.manage_usage"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Shrink(0).
					OnClick(func() { a.do(func(context.Context) error { return a.plat.OpenURL(chatGPTUsageURL) }, a.toastErr) })
			}
			kit.Button(c, i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Shrink(0).OnClick(retry)
			r.p.a.reportButton(c, err, kit.ToneDanger)
		})
	}
}

// panel is the AI's box: a sparkle (pulsing while active), a title, active
// phase status, an optional close button, and the body.
func (r *reader) panel(c *ui.Context, title string, run *aiRun, hasContent bool, close func(), body func()) {
	t, th := theme.Of(c), c.Theme()
	p := ui.Column(c).Gap(th.Space(2)).Padding(th.Space(3), th.Space(3.5)).Radius(t.Radius.Xl).Clip().
		Background(t.GlassBg).
		Border(theme.Hairline, t.GlassBorder)
	kit.Elevate(c, p, theme.ShadowSm).Children(func() {
		ui.Row(c).Gap(th.Space(2)).AlignItems(ui.Center).Children(func() {
			r.aiIcon(c, run != nil && run.running)
			ui.Text(c, title).FontWeight(500).SingleLine().Shrink(1)
			if status := r.aiStatus(run, hasContent); status != "" {
				kit.Text(c, status, t.Text.Xs).TextColor(t.Muted).SingleLine().Shrink(0)
			}
			ui.Spacer(c)
			if close != nil {
				kit.IconButton(c, "x", i18n.T("reader.ai.close_result"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(close)
			}
		})
		body()
	})
}

// cards are the plugins' cards on a message; a failure to read them shows
// with Retry.
func (r *reader) cards(c *ui.Context, m core.MessageSummary) {
	st := r.ai[m.ID]
	if st == nil {
		return
	}
	t, th := theme.Of(c), c.Theme()
	r.fetchErr(c, st.cards.err, st.cards.loading, func() { r.loadCards(m.ID, true) })
	for _, card := range st.cards.v {
		row := ui.Row(c).Gap(th.Space(4)).AlignItems(ui.Center).Padding(th.Space(3), th.Space(3.5)).Radius(t.Radius.Xl).Clip().
			Background(t.GlassBg).
			Border(theme.Hairline, t.GlassBorder)
		kit.Elevate(c, row, theme.ShadowXs)
		row.Children(func() {
			ui.Column(c).Grow(1).Shrink(1).Gap(th.Space(0.5)).Children(func() {
				kit.Text(c, i18n.Tf("reader.ai.card_from", card.Title, card.Plugin), t.Text.Xs).TextColor(t.Muted)
				if len(card.Fields) == 0 {
					return
				}
				ui.Text(c, card.Fields[0].Value).Shrink(1).Font(theme.Mono).FontSize(t.Text.Xl).LetterSpacing(theme.CardTracking)
				if hint := cardHint(card.Fields[1:]); hint != "" {
					kit.Text(c, hint, t.Text.Xs).TextColor(t.Muted)
				}
			})
			if len(card.Buttons) == 0 {
				return
			}
			ui.Row(c).Wrap().Gap(th.Space(2)).Shrink(0).Children(func() {
				for i, b := range card.Buttons {
					o := kit.ButtonOpts{Variant: kit.Outline} // one height for all; the first stands out by colour
					if i == 0 {
						o = kit.ButtonOpts{Variant: kit.Default}
					}
					key := fmt.Sprintf("%d/%s/%d", m.ID, card.Plugin, i)
					label := b.Label
					if b.Kind == "copy" && r.copiedCard == key { // the click shows on the button itself, stepping back to secondary
						label, o.Icon, o.Variant = i18n.T("codes.copied"), "check", kit.Secondary
					}
					var alts []string // a copy button turns into Copied; size it for both
					if b.Kind == "copy" {
						alts = append(alts, i18n.T("codes.copied"))
					}
					if !kit.SwapButton(c, label, o, alts...).Clicked() {
						continue
					}
					switch b.Kind {
					case "copy":
						c.WriteClipboard(b.Value)
						r.copiedCard = key
						r.p.a.after(1500*time.Millisecond, func() {
							if r.copiedCard == key {
								r.copiedCard = ""
							}
						})
					case "open-url":
						r.p.a.openLink(b.Value)
					case "run-action":
						r.runAction(b.Value, b.Label, m.ID, false)
					}
				}
			})
		})
	}
}

// hasTags reports whether the newest message has plugin tags to show.
func (r *reader) hasTags() bool {
	m, ok := r.last()
	st := r.ai[m.ID]
	return ok && st != nil && len(st.tags.v) > 0
}

// tagChips are the plugins' tags for the newest message, as small buttons
// after the subject: a copy tag shows its text and turns into Copied in
// place; a link tag names what it opens and where, and asks first, as a
// link in the body does.
func (r *reader) tagChips(c *ui.Context) {
	m, ok := r.last()
	st := r.ai[m.ID]
	if !ok || st == nil {
		return
	}
	t := theme.Of(c)
	a := r.p.a
	for i, tag := range st.tags.v {
		key := fmt.Sprintf("tag/%d/%s/%d", m.ID, tag.Plugin, i)
		switch tag.Kind {
		case "copy":
			label, o := tag.Text, kit.ButtonOpts{Variant: kit.Secondary, Size: kit.SizeXs, Icon: "copy"}
			if r.copiedCard == key {
				label, o.Icon = i18n.T("codes.copied"), "check"
			}
			e := kit.SwapButton(c, label, o, tag.Text, i18n.T("codes.copied")).Shrink(0)
			if r.copiedCard != key {
				e.Font(theme.Mono)
			}
			if e.Clicked() {
				c.WriteClipboard(tag.Value)
				r.copiedCard = key
				a.after(1500*time.Millisecond, func() {
					if r.copiedCard == key {
						r.copiedCard = ""
					}
				})
			}
		case "open-url":
			name, link := tag.Label, tag.Value
			if tag.Builtin {
				name = i18n.T("codes.card." + tag.Label)
			}
			e := kit.ButtonFrame(c, kit.ButtonOpts{Variant: kit.Secondary, Size: kit.SizeXs}).Shrink(0).Label(name).Children(func() {
				ui.Icon(c, icons.Get("external-link")).Size(theme.IconXs, theme.IconXs)
				ui.Text(c, name)
				ui.Text(c, tag.Text).TextColor(t.Muted) // where it goes, before it opens
			})
			if e.Clicked() {
				a.openLink(link)
			}
		}
	}
}

// replyBar floats as a card at the reading pane's foot: an optional program
// draft strip, the Wit reply input, quick replies underneath, and a circular
// primary send button anchored at the bottom-right corner.
func (r *reader) replyBar(c *ui.Context) ui.Element {
	th := c.Theme()
	target, _ := r.replyTarget()
	bar := ui.Column(c).Padding(0, th.Space(7), th.Space(4))
	return bar.Children(func() {
		card := kit.FloatCard(c, r.column(c)).Padding(th.Space(1.5), th.Space(2), th.Space(2), th.Space(3)).Gap(th.Space(1))
		st := r.ai[target.ID]
		quickEnabled := st != nil && r.taskReady("") && r.p.a.settings.QuickReplies
		hasQuick := quickEnabled && (len(st.quick.v) > 0 || (st.quick.err != nil && !st.quick.loading))
		card.Children(func() {
			r.programReplyRow(c)
			inPadR := float32(0)
			if !hasQuick {
				inPadR = th.Space(9) // keep single-row text clear of the circular send button
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(0, inPadR, 0, 0).Children(func() {
				in := kit.Input(c, &r.replyAsk, kit.InputOpts{Bare: true, Placeholder: i18n.Tf("reader.reply_wit", r.replyName(target))}).
					Grow(1).Shrink(1).MinWidth(0).Label(i18n.T("reader.ask_wit"))
				if in.Submitted() {
					r.askReply()
				}
			})
			if quickEnabled {
				if st.quick.err != nil && !st.quick.loading {
					ui.Column(c).FillWidth().Padding(0, th.Space(9), 0, 0).Children(func() {
						r.fetchErr(c, st.quick.err, st.quick.loading, func() { r.loadQuick(target.ID, true) })
					})
				}
				if len(st.quick.v) > 0 {
					availW := r.p.a.readerMaxWidth()
					if r.pane.W > 0 {
						availW = min(r.p.a.readerMaxWidth(), r.pane.W-2*th.Space(7))
					}
					availW -= th.Space(3) + th.Space(2) + th.Space(9) // card horizontal padding + send button clearance
					labels := fitQuickLabels(c, st.quick.v, availW)
					ui.Row(c).FillWidth().Padding(0, th.Space(9), 0, 0).Gap(th.Space(1)).AlignItems(ui.Center).
						Role(ui.RoleGroup).Label(i18n.T("reader.ai.quick")).Children(func() {
						for i, q := range st.quick.v {
							lbl := labels[i]
							chip := kit.ButtonFrame(c, kit.ButtonOpts{Variant: kit.Secondary, Size: kit.SizeXs}).Shrink(1).MinWidth(0).Label(q.Preview).
								OnClick(func() { r.quickReply(target.ID, q) })
							chip.Children(func() { ui.Text(c, lbl).SingleLine().Shrink(1) })
							kit.TooltipLabelled(c, chip, q.Preview)
						}
					})
				}
			}
			kit.IconButton(c, "arrow-up", i18n.T("reader.ask_wit"), kit.ButtonOpts{Variant: kit.Default, Size: kit.SizeSm, Round: true}).
				Absolute().Right(th.Space(2)).Bottom(th.Space(2)).OnClick(r.askReply)
		})
		if b := card.LayoutBounds(); b != r.replyCard {
			r.replyCard = b
			c.Invalidate()
		}
		r.replyRadius = theme.Of(c).Radius.X2l
		kit.ToastBar(c, bar, card)
	})
}

// quickLabel is a quick reply's short label: the model's, else the extracted
// core clause from its preview text.
func quickLabel(q core.QuickReply) string {
	if q.Label != "" && len([]rune(q.Label)) <= core.QuickLabelMaxRunes && q.Label != q.Preview {
		return q.Label
	}
	return core.ExtractQuickLabel(q.Preview)
}

// fitQuickLabels finds the optimal per-reply cap allocation such that all quick reply
// chips fit into availWidth in a single row without wrapping.
// If all replies fit naturally, none are truncated. When space is constrained, each reply's
// cap is adjusted individually (independent water-filling) rather than forcing a single
// global uniform cap. This ensures that when space changes, replies expand or shrink
// independently, utilizing every available pixel without holding other replies back.
func fitQuickLabels(c *ui.Context, replies []core.QuickReply, availWidth float32) []string {
	if len(replies) == 0 {
		return nil
	}
	t, th := theme.Of(c), c.Theme()
	f := ui.Font{Size: t.Text.Xs}

	textW := func(s string) float32 {
		w, _ := ui.ShapeText(s, f, 0).Size()
		return w
	}

	n := len(replies)
	baseLabels := make([]string, n)
	baseLengths := make([]int, n)
	caps := make([]int, n)
	for i, q := range replies {
		l := quickLabel(q)
		baseLabels[i] = l
		baseLengths[i] = len([]rune(l))
		caps[i] = baseLengths[i]
	}

	// Each chip has PaddingX(th.Space(2)) on left and right, plus gap th.Space(1) between chips.
	overhead := float32(n)*2*th.Space(2) + float32(max(0, n-1))*th.Space(1)
	netW := availWidth - overhead
	if netW <= 0 {
		netW = 200
	}

	// Precompute lookup table for each reply and cap k in [minK, baseLength]
	type entry struct {
		label string
		width float32
	}
	table := make([]map[int]entry, n)
	for i := range baseLabels {
		table[i] = make(map[int]entry)
		minK := min(4, baseLengths[i])
		for k := minK; k <= baseLengths[i]; k++ {
			lbl := applyQuickLabelCap(baseLabels[i], k)
			table[i][k] = entry{label: lbl, width: textW(lbl)}
		}
	}

	calcTotalW := func() float32 {
		var sum float32
		for i := 0; i < n; i++ {
			sum += table[i][caps[i]].width
		}
		return sum
	}

	// Check if all fit at full length without any truncation
	if calcTotalW() <= netW {
		res := make([]string, n)
		for i := 0; i < n; i++ {
			res[i] = baseLabels[i]
		}
		return res
	}

	// Individually decrement caps starting from the current longest reply.
	// On ties, shrink from right to left, allowing left-hand replies to expand/stay full first.
	for calcTotalW() > netW {
		maxCap := -1
		bestIdx := -1
		for i := 0; i < n; i++ {
			minK := min(4, baseLengths[i])
			if caps[i] > minK {
				if caps[i] >= maxCap {
					maxCap = caps[i]
					bestIdx = i
				}
			}
		}
		if bestIdx == -1 {
			break
		}
		caps[bestIdx]--
	}

	res := make([]string, n)
	for i := 0; i < n; i++ {
		res[i] = table[i][caps[i]].label
	}
	return res
}

func applyQuickLabelCap(s string, k int) string {
	runes := []rune(s)
	if len(runes) <= k {
		return s
	}
	if k <= 1 {
		return "…"
	}
	cut := k - 1
	sub := string(runes[:cut])
	if lastSpace := strings.LastIndex(sub, " "); lastSpace >= 3 {
		sub = sub[:lastSpace]
	}
	sub = strings.TrimRight(sub, ",-—:;.")
	return sub + "…"
}

// askReply hands the reply bar's question to Wit, quoting the reply target.
func (r *reader) askReply() {
	q := strings.TrimSpace(r.replyAsk)
	m, ok := r.replyTarget()
	if q == "" || !ok {
		return
	}
	r.replyAsk = ""
	r.p.a.askWit(q, m)
}

// egressDialog asks before an action's plugin sends data out: the plugin
// and its hosts; Allow once runs it approved.
func (r *reader) egressDialog(c *ui.Context) {
	if !r.egressDlg {
		return
	}
	ask := r.egress
	t, th := theme.Of(c), c.Theme()
	opts := kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.Tf("reader.egress.body", ask.plugin), Close: i18n.T("common.close")}
	kit.Dialog(c, &r.egressDlg, i18n.T("reader.egress.title"), opts, func() {
		ui.Column(c).Gap(th.Space(1)).Children(func() {
			for _, h := range ask.hosts {
				kit.Text(c, h, t.Text.Xs).Font(theme.Mono)
			}
		})
	}, func() {
		if kit.Button(c, i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).Clicked() {
			r.egressDlg = false
		}
		if kit.Button(c, i18n.T("reader.egress.allow"), kit.ButtonOpts{}).Clicked() {
			r.egressDlg = false
			r.runAction(ask.id, ask.title, ask.msgID, true)
		}
	})
}

// cardHint is a card's fields after the first on one line: "label value"
// (the value alone without a label), joined by " · ".
func cardHint(fs []core.CardField) string {
	var out []string
	for _, f := range fs {
		out = append(out, strings.TrimSpace(f.Label+" "+f.Value))
	}
	return strings.Join(out, " · ")
}
