package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// viewPreviewShown is how many conversations of a group the editor's preview lists.
const viewPreviewShown = 20

// viewEditor creates or edits a view in place of the list and the
// reader: the form, with a live preview beside it. Nothing is stored until 保存.
type viewEditor struct {
	p    *mailPage
	box  core.SavedView
	note string // where a new one's conditions came from
	base string // the form as it opened: anything else is unsaved

	exceptions []core.ViewException
	templates  []core.ViewTemplate
	iconOpen   bool

	scroll kit.ScrollKeeper // the form's scrolling, as the editor is made anew

	prev       *core.ViewContents
	prevKey    string
	prevStop   func()
	prevCancel func()
}

func newViewEditor(p *mailPage) *viewEditor {
	return &viewEditor{p: p, box: core.SavedView{Icon: "folder-3", Doc: core.SavedViewDoc{Match: core.MatchAll, Conditions: []core.RuleCondition{}}}}
}

// openViewEditor shows e in place of the list and loads what it lists.
func (p *mailPage) openViewEditor(e *viewEditor) {
	if p.askToLeave(func() { p.openViewEditor(e) }) {
		return
	}
	if p.viewEdit != nil {
		p.viewEdit.stopPreview()
	}
	p.viewEdit, e.base = e, e.snapshot()
	a, id := p.a, e.box.ID
	var exceptions []core.ViewException
	var templates []core.ViewTemplate
	a.do(func(ctx context.Context) (err error) {
		if id != 0 {
			exceptions, err = a.svc.ViewExceptions(ctx, id)
			return err
		}
		templates, err = a.svc.ViewTemplates(ctx)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		e.exceptions, e.templates = exceptions, templates
	})
}

// editView opens the editor on b, showing its list when the editor closes.
func (p *mailPage) editView(b core.SavedView) {
	if p.askToLeave(func() { p.editView(b) }) {
		return
	}
	e := newViewEditor(p)
	e.box = b
	e.box.Doc = cloneViewDoc(b.Doc)
	p.a.navigate(Route{Page: PageMail, View: savedRoute(b.ID)})
	p.openViewEditor(e)
}

// cloneViewDoc is d's own copy: the form writes into it until 保存.
func cloneViewDoc(d core.SavedViewDoc) core.SavedViewDoc {
	d.Conditions = cloneConds(d.Conditions)
	d.Groups = slices.Clone(d.Groups)
	for i := range d.Groups {
		d.Groups[i].Conditions = cloneConds(d.Groups[i].Conditions)
	}
	return d
}

// snapshot is what 保存 would write, to compare.
func (e *viewEditor) snapshot() string {
	b, _ := json.Marshal(core.SavedView{Name: e.box.Name, Icon: e.box.Icon, Doc: e.box.Doc})
	return string(b)
}

// viewUnsaved reports whether the editor has changes 保存 would write.
func (p *mailPage) viewUnsaved() bool {
	return p.viewEdit != nil && p.viewEdit.snapshot() != p.viewEdit.base
}

// askToLeave asks first when the editor has unsaved changes, and reports
// whether it did; then runs once the user gives them up.
func (p *mailPage) askToLeave(then func()) bool {
	if !p.viewUnsaved() {
		return false
	}
	p.viewLeave = then
	return true
}

// viewLeaveDialog asks before giving up the editor's changes.
func (p *mailPage) viewLeaveDialog() {
	p.viewLeaveOpen = true // made while it is asked
	ui.Watch(live.F(func() bool { return p.viewLeaveOpen }), func(on, _ bool) {
		if !on { // closed: no longer asked
			p.viewLeave = nil
			live.Bump()
		}
	})
	kit.Dialog(live.Sig(&p.viewLeaveOpen), i18n.T("close.unsaved.title"), kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.T("view.leave.desc"), Close: i18n.T("common.close")}, nil, func() {
		kit.Button(i18n.T("view.leave.keep"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); p.viewLeave = nil })
		kit.Button(i18n.T("view.leave.discard"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() {
			defer live.Bump()
			then := p.viewLeave
			p.viewLeave = nil
			p.closeViewEditor()
			then()
		})
	})
}

// closeViewEditor goes back to the list.
func (p *mailPage) closeViewEditor() {
	if p.viewEdit != nil {
		p.viewEdit.stopPreview()
		p.viewEdit = nil
	}
}

var viewDateNames = []string{core.ViewDateToday, core.ViewDateYesterday, core.ViewDateThisWeek, core.ViewDateLastWeek, core.ViewDateThisMonth, core.ViewDateLastMonth}

// viewDeadlineNames are 回复日期's choices other than a number of days.
var viewDeadlineNames = []string{core.RuleYes, core.RuleNo, core.ViewDeadlineOverdue}

// docProblem says what keeps the document from being a view, "" for nothing.
func (e *viewEditor) docProblem() string {
	d := e.box.Doc
	check := func(conds []core.RuleCondition) string {
		for _, cd := range (core.RuleDoc{Conditions: conds}).Rows() {
			switch {
			case strings.TrimSpace(cd.Value) == "":
				return i18n.T("view.problem.value")
			case cd.Field == core.FieldLabel && !slices.ContainsFunc(e.p.a.labels, func(l core.Label) bool { return l.Slug == cd.Value }):
				return i18n.T("view.problem.label") // deleted since
			case cd.Field == core.FieldDate && !slices.Contains(viewDateNames, cd.Value):
				if n, err := strconv.Atoi(cd.Value); err != nil || n < 1 || n > core.MaxViewDateDays {
					return i18n.Tf("view.problem.days", core.MaxViewDateDays)
				}
			case cd.Field == core.FieldDeadline && !slices.Contains(viewDeadlineNames, cd.Value):
				if n, err := strconv.Atoi(cd.Value); err != nil || n < 1 || n > core.MaxViewDateDays {
					return i18n.Tf("view.problem.days", core.MaxViewDateDays)
				}
			case cd.Field == core.FieldReply && cd.Op == core.OpOlderThan:
				if n, err := strconv.Atoi(cd.Value); err != nil || n < 1 || n > core.MaxViewWaitDays {
					return i18n.Tf("view.problem.days", core.MaxViewWaitDays)
				}
			}
		}
		return ""
	}
	if p := check(d.Conditions); p != "" {
		return p
	}
	for _, g := range d.Groups {
		if strings.TrimSpace(g.Name) == "" {
			return i18n.T("view.problem.group_name")
		}
		if p := check(g.Conditions); p != "" {
			return p
		}
	}
	return ""
}

// problem is why it can't be saved yet, "" when it can.
func (e *viewEditor) problem() string {
	if strings.TrimSpace(e.box.Name) == "" {
		return i18n.T("view.problem.name")
	}
	return e.docProblem()
}

// schedulePreview reads, once typing pauses, what the document shows; a change
// meanwhile cancels the read under way.
func (e *viewEditor) schedulePreview() {
	d := e.box.Doc
	b, _ := json.Marshal(d)
	if string(b) == e.prevKey {
		return
	}
	e.stopPreview()
	e.prevKey, e.prev = string(b), nil
	if e.docProblem() != "" {
		return
	}
	doc := cloneViewDoc(d) // the form writes its own while the read runs
	a, key, id := e.p.a, e.prevKey, e.box.ID
	e.prevStop = a.after(debounce, func() {
		e.prevStop = nil
		ctx, cancel := context.WithCancel(a.ctx)
		e.prevCancel = cancel
		var got core.ViewContents
		a.query(func(context.Context) (err error) {
			got, err = a.svc.PreviewView(ctx, doc, id, viewPreviewShown)
			return err
		}, func(err error) {
			cancel()
			if key != e.prevKey {
				return // a newer one is coming
			}
			e.prevCancel = nil
			if err == nil {
				e.prev = &got
			}
		})
	})
}

func (e *viewEditor) stopPreview() {
	if e.prevStop != nil {
		e.prevStop()
		e.prevStop = nil
	}
	if e.prevCancel != nil {
		e.prevCancel()
		e.prevCancel = nil
	}
}

// save stores the view and shows it.
func (e *viewEditor) save() {
	p, a, box := e.p, e.p.a, e.box
	box.Name = strings.TrimSpace(box.Name)
	var id int64
	a.writes.Chain("saved", func(ctx context.Context) (err error) {
		id, err = a.svc.SaveView(ctx, box)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.closeViewEditor()
		if _, ok := p.savedView(id); !ok { // the route to it must not look gone
			box.ID = id
			p.views = append(p.views, box)
		}
		a.navigate(Route{Page: PageMail, View: savedRoute(id)})
	})
}

// view is the page: its heading, buttons and form, which scroll, and the
// live preview the panel's height at its end, as the list it previews.
func (e *viewEditor) view() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	title, sub, primary := i18n.T("view.new"), i18n.T("view.editor.sub.new"), i18n.T("view.editor.create")
	if e.box.ID != 0 {
		title, sub, primary = i18n.Tf("view.editor.edit", e.box.Name), i18n.T("view.editor.sub.edit"), i18n.T("common.save")
	}
	live.Prepare(e.schedulePreview) // typing too: the preview follows as it pauses
	problem := live.F(e.problem)
	ui.Row().Style(style.Grow(1), style.Width(style.Fill), style.Align(style.Stretch)).Children(func() {
		e.scroll.Track(ui.ScrollView().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)), e.box.ID).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(theme.ContentMaxWidth), style.Padding(th.Space(8)), style.Gap(th.Space(6))).Children(func() {
				pageHeading(title, sub, func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(2))).Children(func() {
						ui.Show(func() bool { return problem() != "" }, func() { kit.Text(problem, t.Text.Xs).Style(style.TextColor(t.Muted)) })
						settingButton(i18n.T("common.cancel"), kit.Outline, false).OnClick(live.H(e.p.closeViewEditor))
						settingButton(primary, kit.Default, false).Disabled(live.F(func() bool { return problem() != "" })).OnClick(live.H(e.save))
					})
				})
				e.form()
			})
		})
		ui.Column().Style(style.Width(theme.RuleAsideWidth), style.NoShrink(true)).Label(i18n.T("view.preview")).Children(func() { e.preview() })
	})
}

// form is 名称, 图标 and 账户, then 条件, 分组, 从模板创建, 例外 and the rest.
func (e *viewEditor) form() {
	c := ui.Current()
	a := e.p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	d := &e.box.Doc
	if e.note != "" {
		kit.Block(ui.Row(), kit.ToneTint).Style(style.Width(style.Fill)).Style(style.Align(style.Center)).Style(style.Gap(th.Space(2.5))).Style(style.Padding(th.Space(2.5), th.Space(3.5))).Children(func() {
			ui.Icon(icons.Get("mail")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Muted), style.NoShrink(true))
			kit.Text(e.note, t.Text.Sm).Style(style.Grow(1)).Style(style.Shrink(1))
		})
	}
	settingsCard(func() { // the icon and the name, in one row as a label's
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(2)), style.Padding(th.Space(2), th.Space(4)), style.MinHeight(th.Space(12))).Children(func() {
			e.iconButton()
			kit.Input(live.Sig(&e.box.Name), kit.InputOpts{Placeholder: i18n.T("view.editor.name.placeholder")}).Label(i18n.T("view.editor.name")).Style(style.Grow(1))
		})
	}, func() {
		settingRow(i18n.T("view.editor.account"), "", func() ui.Element {
			accts := []kit.Option[int64]{{Value: 0, Label: i18n.T("settings.rules.account.all")}}
			for _, acc := range a.accounts {
				accts = append(accts, kit.Option[int64]{Value: acc.ID, Label: accountName(acc)})
			}
			return settingSelect(i18n.T("view.editor.account"), &d.Account, accts)
		})
	})
	condEditor(&d.Conditions, &d.Match, condEditorOpts{
		title:     i18n.T("view.editor.conditions"),
		emptyText: i18n.T("view.editor.conditions.empty"),
		footnote:  e.conditionsNote(),
		row:       func(cd *core.RuleCondition) { e.condRow(cd) },
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(theme.SectionGap)).Children(func() {
		sectionTitle(i18n.T("view.editor.groups"))
		for i := range d.Groups {
			e.groupCard(i)
		}
		kit.Button(i18n.T("view.editor.group.add"), kit.ButtonOpts{Variant: kit.Outline, Flat: true, Icon: "plus", Disabled: len(d.Groups) >= core.MaxViewGroups}).
			Style(style.AlignSelf(style.Start)).OnClick(live.H(e.addGroup))
		kit.Text(e.groupsNote(), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.PaddingX(th.Space(4)))
	})
	if len(e.templates) > 0 {
		ui.Column().Style(style.Width(style.Fill), style.Gap(theme.SectionGap)).Children(func() {
			sectionTitle(i18n.T("view.editor.templates"))
			ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(th.Space(2))).Children(func() {
				for _, tpl := range e.templates {
					kit.Button(tpl.Name, kit.ButtonOpts{Variant: kit.Outline, Flat: true, Icon: labelIcon(tpl.Icon)}).OnClick(func() { defer live.Bump(); e.useTemplate(tpl) })
				}
			})
		})
	}
	if len(e.exceptions) > 0 {
		e.exceptionsCard()
	}
	if e.box.ID != 0 {
		ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2))).Children(func() {
			kit.Button(i18n.T("common.delete"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() { defer live.Bump(); b := e.box; e.p.viewDelete = &b })
		})
	}
}

func usesField(conds []core.RuleCondition, fields ...string) bool {
	return slices.ContainsFunc(core.RuleDoc{Conditions: conds}.Rows(), func(cd core.RuleCondition) bool { return slices.Contains(fields, cd.Field) })
}

// conditionsNote says what the view's conditions take in.
func (e *viewEditor) conditionsNote() string {
	conds := e.box.Doc.Conditions
	switch {
	case usesField(conds, core.FieldReply):
		return i18n.T("view.editor.groups.days")
	case usesField(conds, core.FieldRead, core.FieldDeadline): // state that changes: they don't stay
		return ""
	}
	return i18n.T("view.editor.conditions.note")
}

// groupsNote says where conversations go with these groups.
func (e *viewEditor) groupsNote() string {
	d := e.box.Doc
	if len(d.Groups) == 0 {
		return i18n.T("view.editor.groups.none")
	}
	parts := []string{i18n.T("view.editor.groups.first"), i18n.T("view.editor.groups.other")}
	if !usesField(d.Conditions, core.FieldReply) && slices.ContainsFunc(d.Groups, func(g core.ViewGroup) bool { return usesField(g.Conditions, core.FieldReply) }) {
		parts = append(parts, i18n.T("view.editor.groups.days"))
	}
	return strings.Join(parts, " ")
}

// iconButton is the icon chosen, opening the grid of the icons labels use.
func (e *viewEditor) iconButton() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := kit.IconButton(labelIcon(e.box.Icon), i18n.T("view.editor.icon"), kit.ButtonOpts{Variant: kit.Outline, Flat: true}).
		OnClick(func() { defer live.Bump(); e.iconOpen = !e.iconOpen })
	if !e.iconOpen {
		return
	}
	const perRow = 8
	kit.MenuAt(b, live.Sig(&e.iconOpen), kit.Below(style.End), i18n.T("view.editor.icon"), func() {
		ui.Column().Style(style.Gap(th.Space(1))).Children(func() {
			for start := 0; start < len(core.LabelIcons); start += perRow {
				ui.Row().Key(start).Style(style.Gap(th.Space(1))).Children(func() {
					for _, name := range core.LabelIcons[start:min(start+perRow, len(core.LabelIcons))] {
						on := name == e.box.Icon
						cell := kit.Pressable(kit.PressableOpts{Bare: true, Selected: on, OnClick: func() { defer live.Bump(); e.box.Icon, e.iconOpen = name, false }}).
							Label(name).Checked(on).Style(style.Width(theme.LabelIconCell), style.Height(theme.LabelIconCell)).Style(style.Radius(t.Radius.Lg)).Style(style.Justify(style.Center)).Style(style.Align(style.Center)).Style(style.TextColor(t.Foreground))
						if on {
							cell.Style(style.Background(t.Hover))
						}
						cell.Children(func() { ui.Icon(icons.Get("label-"+name)).Style(style.Width(theme.IconLg), style.Height(theme.IconLg)) })
					}
				})
			}
		})
	})
}

// viewTextField reports whether a condition on f compares typed text.
func viewTextField(f string) bool { return textField(f) || f == core.FieldAny }

// fieldChanged resets cd's comparison and value for its new field, keeping
// typed text between text fields.
func (e *viewEditor) fieldChanged(cd *core.RuleCondition, was string) {
	switch {
	case viewTextField(cd.Field) && viewTextField(was):
		if cd.Field == core.FieldAny && cd.Op == core.OpIs {
			cd.Op = core.OpContains
		}
	case viewTextField(cd.Field):
		cd.Op, cd.Value = core.OpContains, ""
	case cd.Field == core.FieldAttachments:
		cd.Op, cd.Value = core.OpIs, core.RuleYes
	case cd.Field == core.FieldLabel:
		cd.Op, cd.Value = core.OpIs, ""
		if ls := e.p.a.labels; len(ls) > 0 {
			cd.Value = ls[0].Slug
		}
	case cd.Field == core.FieldFolder:
		cd.Op, cd.Value = core.OpIs, ruleRoles[0]
	case cd.Field == core.FieldReply:
		cd.Op, cd.Value = core.OpIs, core.ViewReplyUnreplied
	case cd.Field == core.FieldRead:
		cd.Op, cd.Value = core.OpIs, core.ViewReadUnread
	case cd.Field == core.FieldDate:
		cd.Op, cd.Value = core.OpIs, core.ViewDateThisWeek
	case cd.Field == core.FieldStarred || cd.Field == core.FieldWrote || cd.Field == core.FieldDeadline:
		cd.Op, cd.Value = core.OpIs, core.RuleYes
	}
}

// condRow is one condition's controls.
func (e *viewEditor) condRow(cd *core.RuleCondition) {
	c := ui.Current()
	a := e.p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	var fields []kit.Option[string]
	for _, f := range []string{core.FieldFrom, core.FieldTo, core.FieldSubject, core.FieldBody, core.FieldAny, core.FieldAttachments, core.FieldLabel, core.FieldFolder, core.FieldDate, core.FieldStarred, core.FieldWrote, core.FieldReply, core.FieldDeadline, core.FieldRead} {
		fields = append(fields, kit.Option[string]{Value: f, Label: i18n.T("settings.rules.field." + f)})
	}
	contains := kit.Option[string]{Value: core.OpContains, Label: i18n.T("settings.rules.op.contains")}
	notContains := kit.Option[string]{Value: core.OpNotContains, Label: i18n.T("settings.rules.op.not_contains")}
	is := kit.Option[string]{Value: core.OpIs, Label: i18n.T("settings.rules.op.is")}
	labels := make([]kit.Option[string], len(a.labels))
	for i, l := range a.labels {
		labels[i] = kit.Option[string]{Value: l.Slug, Label: l.Name}
	}
	roles := folderOptions(a, e.p.folders, e.box.Doc.Account)
	was := cd.Field
	ruleSelect(i18n.T("settings.rules.field"), &cd.Field, fields, theme.RuleFieldWidth).OnChange(func() {
		live.Sync()
		defer live.Bump()
		e.fieldChanged(cd, was)
	})
	switch cd.Field {
	case core.FieldAttachments:
		ruleSelect(i18n.T("settings.rules.value"), &cd.Value, []kit.Option[string]{
			{Value: core.RuleYes, Label: i18n.T("settings.rules.attachments.yes")}, {Value: core.RuleNo, Label: i18n.T("settings.rules.attachments.no")}}, 0)
	case core.FieldLabel:
		ruleSelect(i18n.T("settings.rules.op"), &cd.Op, []kit.Option[string]{is, notContains}, theme.RuleOpWidth)
		ruleSelect(i18n.T("settings.rules.label"), &cd.Value, labels, 0)
	case core.FieldFolder:
		ruleSelect(i18n.T("settings.rules.op"), &cd.Op, []kit.Option[string]{is, notContains}, theme.RuleOpWidth)
		ruleSelect(i18n.T("settings.rules.folder"), &cd.Value, roles, 0)
	case core.FieldReply:
		ruleSelect(i18n.T("settings.rules.field.reply"), &cd.Op, []kit.Option[string]{
			{Value: core.OpIs, Label: i18n.T("view.field.reply.unreplied")}, {Value: core.OpOlderThan, Label: i18n.T("view.field.reply.waiting")}}, 0).OnChange(func() {
			live.Sync() // the choice in cd.Op
			defer live.Bump()
			cd.Value = core.ViewReplyUnreplied // the value each kind wants
			if cd.Op == core.OpOlderThan {
				cd.Value = "3"
			}
		})
		if cd.Op == core.OpOlderThan {
			kit.Input(live.Sig(&cd.Value), kit.InputOpts{Placeholder: "3"}).Label(i18n.T("settings.rules.days")).Style(style.Width(th.Space(16)))
			kit.Text(i18n.T("view.field.reply.days"), t.Text.Xs).Style(style.NoShrink(true))
		}
	case core.FieldDate:
		ruleSelect(i18n.T("settings.rules.op"), &cd.Op, []kit.Option[string]{is, {Value: core.OpNotContains, Label: i18n.T("view.op.not")}}, theme.RuleOpWidth)
		days := cd.Value // the 最近几天 option is whatever number is there
		var dates []kit.Option[string]
		for _, d := range viewDateNames {
			dates = append(dates, kit.Option[string]{Value: d, Label: i18n.T("view.date." + d)})
			if cd.Value == d {
				days = "7"
			}
		}
		dates = append(dates, kit.Option[string]{Value: days, Label: i18n.T("view.date.days")})
		ruleSelect(i18n.T("settings.rules.field.date"), &cd.Value, dates, 0)
		if days == cd.Value {
			kit.Input(live.Sig(&cd.Value), kit.InputOpts{Placeholder: "7"}).Label(i18n.T("settings.rules.days")).Style(style.Width(th.Space(16)))
			kit.Text(i18n.T("view.field.reply.days"), t.Text.Xs).Style(style.NoShrink(true))
		}
	case core.FieldDeadline:
		days := cd.Value // the N 天内到期 option is whatever number is there
		if slices.Contains(viewDeadlineNames, cd.Value) {
			days = "7"
		}
		ruleSelect(i18n.T("settings.rules.field.deadline"), &cd.Value, []kit.Option[string]{
			{Value: core.RuleYes, Label: i18n.T("view.deadline.yes")}, {Value: core.RuleNo, Label: i18n.T("view.deadline.no")},
			{Value: days, Label: i18n.T("view.deadline.days")}, {Value: core.ViewDeadlineOverdue, Label: i18n.T("view.deadline.overdue")}}, 0)
		if days == cd.Value {
			kit.Input(live.Sig(&cd.Value), kit.InputOpts{Placeholder: "7"}).Label(i18n.T("settings.rules.days")).Style(style.Width(th.Space(16)))
			kit.Text(i18n.T("view.deadline.unit"), t.Text.Xs).Style(style.NoShrink(true))
		}
	case core.FieldStarred:
		ruleSelect(i18n.T("settings.rules.field.starred"), &cd.Value, []kit.Option[string]{
			{Value: core.RuleYes, Label: i18n.T("view.starred.yes")}, {Value: core.RuleNo, Label: i18n.T("view.starred.no")}}, 0)
	case core.FieldWrote:
		ruleSelect(i18n.T("settings.rules.field.wrote"), &cd.Value, []kit.Option[string]{
			{Value: core.RuleYes, Label: i18n.T("view.wrote.yes")}, {Value: core.RuleNo, Label: i18n.T("view.wrote.no")}}, 0)
	case core.FieldRead:
		ruleSelect(i18n.T("settings.rules.field.read"), &cd.Value, []kit.Option[string]{
			{Value: core.ViewReadUnread, Label: i18n.T("view.field.read.unread")}, {Value: core.ViewReadRead, Label: i18n.T("view.field.read.read")}}, 0)
	default:
		ops := []kit.Option[string]{contains, notContains, is}
		if cd.Field == core.FieldAny {
			ops = ops[:2]
		}
		ruleSelect(i18n.T("settings.rules.op"), &cd.Op, ops, theme.RuleOpWidth)
		ph := "settings.rules.value.text"
		if cd.Field == core.FieldFrom || cd.Field == core.FieldTo {
			ph = "settings.rules.value.addr"
		}
		kit.Input(live.Sig(&cd.Value), kit.InputOpts{Placeholder: i18n.T(ph)}).Label(i18n.T("settings.rules.value")).Style(style.Grow(1)).Style(style.Shrink(1)).Style(style.Basis(0)).Style(style.MinWidth(0))
	}
}

// viewGroupDrag is a group's index in Doc.Groups while its grip drags it.
type viewGroupDrag int

// groupCard is conversation group i: drag grip, name input, × remove, and its
// conditions rendered inline inside the card.
func (e *viewEditor) groupCard(i int) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	d := &e.box.Doc
	g := &d.Groups[i]
	wrap := ui.Column().Style(style.Width(style.Fill))
	wrap.Children(func() {
		settingsCard(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(2)), style.Padding(th.Space(2), th.Space(4), th.Space(2), th.Space(2.5))).Children(func() {
				grip := ui.Box().Style(style.Width(th.Space(5)), style.Height(th.Space(8)), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
				dragReorder[viewGroupDrag](wrap, grip, i, func(from int) { d.Groups = moveTo(d.Groups, from, i) })
				grip.Children(func() {
					ui.Icon(icons.Get("grip")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Idle))
				})
				kit.Input(live.Sig(&g.Name), kit.InputOpts{Placeholder: i18n.T("view.editor.group.name")}).Label(i18n.T("view.editor.group.name")).Style(style.Width(theme.ViewGroupNameWidth))
				ui.Spacer()
				// the grip is the pointer's; these move a group from the keyboard and screen readers
				kit.IconButton("arrow-up", i18n.T("view.editor.group.up"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeXs, Disabled: i == 0}).
					Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); d.Groups[i-1], d.Groups[i] = d.Groups[i], d.Groups[i-1] })
				kit.IconButton("arrow-down", i18n.T("view.editor.group.down"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeXs, Disabled: i == len(d.Groups)-1}).
					Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); d.Groups[i], d.Groups[i+1] = d.Groups[i+1], d.Groups[i] })
				kit.IconButton("x", i18n.T("view.editor.group.remove"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeXs}).
					Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); d.Groups = slices.Delete(slices.Clone(d.Groups), i, i+1) })
			})
		}, func() {
			condEditor(&g.Conditions, &g.Match, condEditorOpts{
				inline:    true,
				emptyText: i18n.T("view.editor.group.empty"),
				row:       func(cd *core.RuleCondition) { e.condRow(cd) },
			})
		})
	})
}

// addGroup adds a group that shows what needs a reply, the usual first one.
func (e *viewEditor) addGroup() {
	d := &e.box.Doc
	id := ""
	for n := len(d.Groups) + 1; ; n++ {
		id = fmt.Sprintf("g%d", n)
		if !slices.ContainsFunc(d.Groups, func(g core.ViewGroup) bool { return g.ID == id }) {
			break
		}
	}
	d.Groups = append(d.Groups, core.ViewGroup{ID: id, Match: core.MatchAll,
		Conditions: []core.RuleCondition{{Field: core.FieldReply, Op: core.OpIs, Value: core.ViewReplyUnreplied}}})
}

// useTemplate fills the form from tpl.
func (e *viewEditor) useTemplate(tpl core.ViewTemplate) {
	e.box.Name, e.box.Icon, e.box.Doc, e.note = tpl.Name, tpl.Icon, cloneViewDoc(tpl.Doc), ""
}

// exceptionsCard lists what was added or removed by hand, each to take back.
func (e *viewEditor) exceptionsCard() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	rows := make([]func(), len(e.exceptions))
	for i, x := range e.exceptions {
		rows[i] = func() {
			ui.Row().Key(x.ThreadID).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(3)), style.Padding(th.Space(2.5), th.Space(4))).Children(func() {
				word := i18n.T("view.exception.added")
				if x.Kind == core.ViewExceptionRemoved {
					word = i18n.T("view.exception.removed")
				}
				kit.Text(word, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
				kit.Text(i18n.Tf("view.exception.row", x.From, cmpSubject(x.Subject)), t.Text.Sm).Style(style.SingleLine(true)).Style(style.Grow(1)).Style(style.Shrink(1))
				settingButton(i18n.T("compose.undo"), kit.Ghost, false).OnClick(func() { defer live.Bump(); e.undoException(x.ThreadID) })
			})
		}
	}
	settingsSection(i18n.T("view.editor.exceptions"), "", rows...)
}

func cmpSubject(s string) string {
	if s == "" {
		return i18n.T("mail.no_subject")
	}
	return s
}

func (e *viewEditor) undoException(thread int64) {
	p, id := e.p, e.box.ID
	p.setViewExceptions(id, []int64{thread}, "", func() {
		e.exceptions = slices.DeleteFunc(slices.Clone(e.exceptions), func(x core.ViewException) bool { return x.ThreadID == thread })
		e.prevKey = "" // the preview applies them
	})
}

// preview is 实时预览: what the document shows, as the list will show it.
func (e *viewEditor) preview() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	total := 0
	if e.prev != nil {
		for _, g := range e.prev.Groups {
			total += g.Total
		}
	}
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Baseline), style.Gap(th.Space(2)), style.Padding(th.Space(8), th.Space(6), th.Space(2), th.Space(4))).Children(func() {
		kit.Text(i18n.T("view.preview"), t.Text.Sm).Style(style.FontWeight(500)).Style(style.Grow(1))
		if e.prev != nil {
			kit.Text(i18n.Tf("view.count", total), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
	note := func(title, desc string) {
		kit.Block(ui.Column(), kit.ToneOutline).Style(style.Margin(0, th.Space(6), 0, th.Space(4))).Style(style.Gap(th.Space(1))).Style(style.Padding(th.Space(4), th.Space(3))).
			Style(style.Align(style.Center)).Children(func() {
			kit.Text(title, t.Text.Xs).Style(style.FontWeight(500)).Style(style.TextAlign(style.Center))
			kit.Text(desc, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.TextAlign(style.Center))
		})
	}
	switch {
	case e.prev == nil && (e.prevStop != nil || e.prevCancel != nil):
		note(i18n.T("settings.rules.preview.wait"), "")
	case e.prev == nil:
		note(i18n.T("view.preview.none"), i18n.T("view.preview.none.desc"))
	case total == 0:
		note(i18n.T("view.empty"), i18n.T("view.preview.empty.desc"))
	default: // the list's own group headings and rows
		ui.ScrollView().Style(style.Grow(1)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(0, th.Space(4), th.Space(6), th.Space(2))).Children(func() {
				grouped := len(e.box.Doc.Groups) > 0
				for _, g := range e.prev.Groups {
					if grouped {
						viewHeading(listEntry{head: cmp.Or(g.Name, i18n.T("view.other")), group: g.ID, count: g.Total})
					}
					for _, r := range g.Items {
						e.p.row(viewItem(r, g.ID), nil) // a preview: no star to toggle
					}
				}
			})
		})
	}
}
