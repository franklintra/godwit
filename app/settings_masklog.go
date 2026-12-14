package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// maskLogFilter is what 脱敏记录 lists: the result picked by its tiles
// (maskAll, MaskBlock: the blocked requests, MaskWarn: the sent ones that
// held a value sent as it was, MaskMask: the sent ones that masked one),
// a category ("" all, maskOwn the user's own) and a feature ("" all).
type maskLogFilter struct {
	result, cat, feature string
	open                 map[string]bool // the requests shown open, by maskRequest.key
	clearing             bool            // 清空记录's confirmation is open
	pages                int             // 显示更多 pressed: how many pages past the first are shown
}

// maskLogPage is how many requests show at a time; the tiles count them all.
const maskLogPage = 50

const (
	maskAll = ""
	maskOwn = "own"
)

// maskRequest is one request's records, newest first as the log is.
type maskRequest struct {
	key     string
	at      time.Time
	feature string
	values  []core.MaskRecord
}

// maskRequests groups log by request. A record kept from before requests
// were numbered goes with the others of its second and feature.
func maskRequests(log []core.MaskRecord) []maskRequest {
	var out []maskRequest
	at := map[string]int{}
	for _, r := range log {
		key := strconv.FormatInt(r.Request, 10)
		if r.Request == 0 {
			key = fmt.Sprintf("0:%d:%s", r.At.Unix(), r.Feature)
		}
		if i, ok := at[key]; ok {
			out[i].values = append(out[i].values, r)
			continue
		}
		at[key] = len(out)
		out = append(out, maskRequest{key: key, at: r.At, feature: r.Feature, values: []core.MaskRecord{r}})
	}
	for i := range out {
		slices.Reverse(out[i].values) // in the order the request held them
	}
	return out
}

// blocked: a value blocked the request, so none of its values was sent.
func (q maskRequest) blocked() bool {
	return slices.ContainsFunc(q.values, func(r core.MaskRecord) bool { return r.Action == core.MaskBlock })
}

// sent counts the values a sent request held that were done with as action.
func (q maskRequest) sent(action string) int {
	if q.blocked() {
		return 0
	}
	n := 0
	for _, r := range q.values {
		if r.Action == action {
			n++
		}
	}
	return n
}

func (q maskRequest) holds(cat string) bool {
	if cat == maskOwn {
		cat = ""
	}
	return slices.ContainsFunc(q.values, func(r core.MaskRecord) bool { return r.Category == cat })
}

func (q maskRequest) shows(f maskLogFilter) bool {
	switch f.result {
	case core.MaskBlock:
		if !q.blocked() {
			return false
		}
	case core.MaskWarn, core.MaskMask:
		if q.sent(f.result) == 0 {
			return false
		}
	}
	return (f.cat == "" || q.holds(f.cat)) && (f.feature == "" || q.feature == f.feature)
}

// maskLogSummary is the entry row's line under 查看脱敏记录.
func maskLogSummary(reqs []maskRequest) string {
	if len(reqs) == 0 {
		return i18n.T("settings.masking.log.empty")
	}
	blocked, warned := 0, 0
	for _, q := range reqs {
		if q.blocked() {
			blocked++
		}
		warned += q.sent(core.MaskWarn)
	}
	return i18n.Tf("settings.masking.log.summary", len(reqs), blocked, warned)
}

// maskLogEntry is 隐私脱敏's way into 脱敏记录.
func (p *settingsPage) maskLogEntry() {
	c := ui.Current()
	t, th, a := theme.Of(), ui.Untrack(c.Theme), p.a
	settingsSection(i18n.T("settings.masking.log"), "", func() {
		b := kit.Pressable(kit.PressableOpts{OnClick: func() { defer live.Bump(); a.navigate(Route{Page: PageSettings, Settings: "masklog"}) }}).
			Style(s.Width(s.Fill)).Style(s.MinHeight(th.Space(12))).Style(s.Padding(th.Space(2), th.Space(4))).Style(s.Gap(th.Space(6))).Style(s.Align(s.Center)).Style(s.Radius(0)).Label(i18n.T("settings.masking.log.open"))
		b.Children(func() {
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.Gap(th.Space(0.5))).Children(func() {
				kit.Text(i18n.T("settings.masking.log.open"), t.Text.Sm)
				kit.Text(maskLogSummary(maskRequests(p.maskLog)), t.Text.Xs).Style(s.TextColor(t.Muted))
			})
			ui.Icon(icons.Get("chevron-right")).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(t.Muted))
		})
	})
}

// maskLogPage is 脱敏记录, a subpage of 隐私脱敏: tiles that count and
// pick the requests by what was done, the category and feature filters, and
// the requests by day, each opening on the values it held.
func (p *settingsPage) maskLogPage() {
	c := ui.Current()
	t, th, a := theme.Of(), ui.Untrack(c.Theme), p.a
	f := &p.logFilter
	reqs := maskRequests(p.maskLog)
	pageHeading(i18n.T("settings.masking.log"), i18n.T("settings.masking.log.foot"), func() {
		kit.Button(i18n.T("settings.masking.log.clear"), kit.ButtonOpts{Variant: kit.Outline, Icon: "trash-2", Disabled: len(reqs) == 0}).OnClick(func() { defer live.Bump(); f.clearing = true })
	})

	blocked, warned, masked := 0, 0, 0
	for _, q := range reqs {
		if q.blocked() {
			blocked++
		}
		warned += q.sent(core.MaskWarn)
		masked += q.sent(core.MaskMask)
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(th.Space(3))).Children(func() { // the tiles and the filters under them, one group
		ui.Row().Style(s.Width(s.Fill), s.Gap(th.Space(2))).Children(func() {
			for _, tile := range []struct {
				result, key string
				n           int
				color       s.Color
			}{{maskAll, "all", len(reqs), t.Foreground}, {core.MaskBlock, "blocked", blocked, t.DangerText}, {core.MaskWarn, "warned", warned, t.WarningText}, {core.MaskMask, "masked", masked, t.Foreground}} {
				label := i18n.T("settings.masking.log." + tile.key)
				kit.ChoiceCard(kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); f.result = tile.result }}).
					Style(s.Grow(1)).Style(s.Shrink(1)).Style(s.Basis(0)).Style(s.Padding(th.Space(4))).Style(s.Radius(t.Radius.Xl)).Label(label), kit.ChoiceCardOpts{Selected: f.result == tile.result, Look: kit.ChoiceOnCard}, func() {
					ui.Column().Style(s.Gap(th.Space(0.5))).Children(func() {
						kit.Text(label, t.Text.Xs).Style(s.TextColor(t.Muted))
						color := tile.color
						if tile.n == 0 {
							color = t.Muted
						}
						kit.Text(strconv.Itoa(tile.n), t.Text.Xl).Style(s.FontWeight(600)).Style(s.TextColor(color))
						kit.Text(i18n.T("settings.masking.log."+tile.key+".help"), t.Text.Xs).Style(s.TextColor(t.Muted))
					})
				})
			}
		})

		cats := []kit.Option[string]{{Value: "", Label: i18n.T("settings.masking.log.cat.all")}}
		for name := range (&core.MaskCategories{}).All() {
			cats = append(cats, kit.Option[string]{Value: name, Label: maskCategoryName(name)})
		}
		cats = append(cats, kit.Option[string]{Value: maskOwn, Label: maskCategoryName("")})
		features := []kit.Option[string]{{Value: "", Label: i18n.T("settings.masking.log.feature.all")}}
		for _, name := range maskFeatures {
			if slices.ContainsFunc(reqs, func(q maskRequest) bool { return q.feature == name }) {
				features = append(features, kit.Option[string]{Value: name, Label: maskFeatureName(name)})
			}
		}
		ui.Row().Style(s.Gap(th.Space(2))).Children(func() {
			settingSelect(i18n.T("settings.masking.log.cat.all"), &f.cat, cats)
			settingSelect(i18n.T("settings.masking.log.feature.all"), &f.feature, features)
		})
	})

	now := a.clock.Now()
	var day string
	var rows []func()
	flush := func() {
		if len(rows) == 0 {
			return
		}
		title, rs := day, rows
		ui.Column().Style(s.Gap(theme.SectionGap)).Children(func() {
			kit.Text(title, t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.PaddingX(th.Space(4)))
			settingsCard(rs...)
		})
		rows = nil
	}
	shown, limit := 0, maskLogPage*(f.pages+1)
	for _, q := range reqs {
		if !q.shows(*f) {
			continue
		}
		if shown++; shown > limit {
			continue
		}
		if d := maskLogDay(now, q.at); d != day {
			flush()
			day = d
		}
		rows = append(rows, func() {
			p.maskRequestRow(q)
		})
	}
	flush()
	if shown > limit {
		ui.Row().Style(s.Justify(s.Center)).Children(func() {
			kit.Button(i18n.T("settings.masking.log.more"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline}).OnClick(func() { defer live.Bump(); f.pages++ })
		})
	}
	if shown == 0 {
		msg := i18n.T("settings.masking.log.empty")
		if len(reqs) > 0 {
			msg = i18n.T("settings.masking.log.none")
		}
		settingsCard(func() {
			settingBlock(func() {
				ui.Text(msg).Style(s.TextColor(t.Muted))
			})
		})
	}
	kit.Text(i18n.T("settings.masking.log.short"), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.PaddingX(th.Space(4)))

	if f.clearing {
		dismiss := func() { f.clearing = false }
		kit.Dialog(live.Sig(&f.clearing), i18n.T("settings.masking.log.clear.title"), kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.T("settings.masking.log.clear.body"), Close: i18n.T("common.close")}, nil, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(dismiss))
			kit.Button(i18n.T("settings.masking.log.clear"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() {
				defer live.Bump()
				dismiss()
				a.do(func(ctx context.Context) error { return a.svc.ClearMaskingLog(ctx) }, func(err error) {
					if err != nil {
						a.toastErr(err)
					}
					p.readMaskLog()
				})
			})
		})
	}
}

// maskRequestRow is a request: its time, feature and the categories it
// held, flagged when it was blocked or sent a value as it was; open, the
// values under it.
func (p *settingsPage) maskRequestRow(q maskRequest) {
	c := ui.Current()
	t, th, f := theme.Of(), ui.Untrack(c.Theme), &p.logFilter
	open := f.open[q.key]
	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		feature := maskFeatureName(q.feature)
		b := kit.Pressable(kit.PressableOpts{OnClick: func() {
			defer live.Bump()
			if f.open == nil {
				f.open = map[string]bool{}
			}
			f.open[q.key] = !open
		}}).Style(s.Width(s.Fill)).Style(s.MinHeight(th.Space(12))).Style(s.Padding(th.Space(2), th.Space(4))).Style(s.Gap(th.Space(3))).Style(s.Align(s.Center)).Style(s.Radius(0)).Label(feature)
		b.Children(func() {
			per := map[string]int{}
			var order []string
			for _, r := range q.values {
				if per[r.Category] == 0 {
					order = append(order, r.Category)
				}
				per[r.Category]++
			}
			sub := []string{i18n.FormatTime(q.at.In(p.a.clock.Now().Location()))}
			var held []string
			for _, cat := range order {
				held = append(held, maskCategoryName(cat)+" ×"+strconv.Itoa(per[cat]))
			}
			if len(held) > 0 {
				sub = append(sub, strings.Join(held, i18n.T("mail.list_sep")))
			}
			icon := maskFeatureIcons[q.feature]
			if icon == "" {
				icon = "shield"
			}
			iconLabel(func() {
				ui.Icon(icons.Get(icon)).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(t.Foreground))
			}, feature, strings.Join(sub, " · "))
			switch {
			case q.blocked():
				ui.Row().Style(s.Gap(th.Space(1.5)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					kit.StatusDot(kit.Error)
					kit.Text(i18n.T("settings.masking.log.flag.blocked"), t.Text.Xs).Style(s.TextColor(t.Muted))
				})
			case q.sent(core.MaskWarn) > 0:
				statusLine(line{i18n.T("settings.masking.log.flag.warned"), lookUntested})
			}
			turn := float32(0)
			if open {
				turn = 180
			}
			ui.Icon(icons.Get("chevron-down")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm)).Style(s.NoShrink(true), s.TextColor(t.Muted)).Style(s.Rotate(turn))
		})
		if !open {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, th.Space(4), th.Space(2), th.Space(15))).Children(func() { // under the row's text
			for _, r := range q.values {
				p.maskValueRow(r, q.blocked())
			}
		})
	})
}

// maskValueRow is a value a request held: its category and kind, its shape
// (first character and length; only the length when short), what found it
// (a rule or 识别模型) and what was done with it. In a blocked request the
// values not blocked were not sent.
func (p *settingsPage) maskValueRow(r core.MaskRecord, blocked bool) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	shape := i18n.Tf("settings.masking.log.length", r.Len)
	if r.First != "" {
		shape = i18n.Tf("settings.masking.log.value", r.First, r.Len)
	}
	act, color := i18n.T("settings.masking.action."+r.Action), t.Muted
	switch {
	case blocked && r.Action != core.MaskBlock:
		act = i18n.T("settings.masking.log.unsent")
	case r.Action == core.MaskBlock:
		color = t.DangerText
	case r.Action == core.MaskWarn:
		color = t.WarningText
	}
	row := ui.Row().Style(s.Width(s.Fill), s.MinHeight(th.Space(9)), s.Padding(th.Space(1), 0), s.Gap(th.Space(2)), s.Align(s.Center))
	row.Style(s.BorderWidth(theme.Hairline, 0, 0, 0)).Style(s.BorderColor(t.Border)).Children(func() {
		kit.Text(maskCategoryName(r.Category), t.Text.Sm).Style(s.NoShrink(true))
		kit.Text(r.Kind, t.Text.Xs).Style(s.Font(theme.Mono)).Style(s.TextColor(t.Muted)).Style(s.NoShrink(true))
		kit.Text(shape, t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.Grow(1)).Style(s.Shrink(1))
		kit.Text(i18n.T("settings.masking.log.source."+r.Source), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.NoShrink(true))
		kit.Text(act, t.Text.Xs).Style(s.TextColor(color)).Style(s.NoShrink(true))
	})
}

// maskFeatureIcons are the icons of the features' rows; one not named has a shield.
var maskFeatureIcons = map[string]string{"wit": "sparkles", "compose": "quill-pen", "skill": "file-text", "quick_replies": "sparkles", "translate": "languages", "labels": "tag", "compact": "list", "plugin": "puzzle", "rules": "filter"}

// maskFeatures are the features the masking log names (core's
// MaskRecord.Feature), in the order the filter offers them.
var maskFeatures = []string{"wit", "compose", "skill", "quick_replies", "translate", "labels", "compact", "plugin", "rules"}

func maskFeatureName(feature string) string {
	if !slices.Contains(maskFeatures, feature) {
		feature = "other"
	}
	return i18n.T("settings.masking.feature." + feature)
}

// maskLogDay is the heading a request sits under: today, yesterday, else its date.
func maskLogDay(now, at time.Time) string {
	at = at.In(now.Location())
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !at.Before(today):
		return i18n.T("mail.group.today")
	case !at.Before(today.AddDate(0, 0, -1)):
		return i18n.T("mail.group.yesterday")
	}
	return i18n.FormatDate(at, now)
}
