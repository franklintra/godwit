package app

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// clientForm asks for the user's own OAuth client: the client_secret_….json
// Google Cloud offers, dropped or chosen, or its ID and secret typed in.
type clientForm struct {
	id, secret string
	savedID    string // the account's, which 换一个 puts back; "" adding one
	imported   bool   // id and secret came from a file
	err        error  // the last file's failure
	manual     bool   // the typed-in fields show
	public     bool   // the provider's public client (auth.PublicClient) instead
	showSecret bool
	read       latest // the import's file read; change drops it
}

// client is pub when chosen, else the typed or imported client, trimmed.
func (f *clientForm) client(pub *auth.PublicClient) core.OAuthClient {
	if !f.ownChosen(pub) {
		return core.OAuthClient{ID: pub.ID, Secret: pub.Secret}
	}
	return core.OAuthClient{ID: strings.TrimSpace(f.id), Secret: strings.TrimSpace(f.secret)}
}

// ownChosen: the user's own client is asked for, pub not chosen.
func (f *clientForm) ownChosen(pub *auth.PublicClient) bool { return pub == nil || !f.public }

// publicClient is p's public client, or nil.
func publicClient(p auth.Provider) *auth.PublicClient {
	if p.OAuth == nil {
		return nil
	}
	return p.OAuth.Public
}

// choice picks the user's own client or pub; nothing without pub.
func (f *clientForm) choice(pub *auth.PublicClient) {
	c := ui.Current()
	if pub == nil {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(s.Gap(th.Space(4)), s.Align(s.Center), s.Wrap(true)).Children(func() {
		kit.Text(i18n.T("onboarding.own_client.choice"), t.Text.Xs).Style(s.TextColor(t.Muted))
		kit.Radio(live.SigChoice(&f.public), false, i18n.T("onboarding.own_client.choice.own"))
		kit.Radio(live.SigChoice(&f.public), true, i18n.T("onboarding.own_client.choice.public"))
	})
}

// change drops the imported file, or a failed one's message, for another;
// what was typed stays.
func (f *clientForm) change() {
	f.read.Stop()
	if f.imported {
		f.id, f.secret, f.imported = f.savedID, "", false
	}
	f.err = nil
}

// clientFileMax bounds a client file read: Google's are well under 1 KB.
const clientFileMax = 64 << 10

// importFile reads path, or a file the user chooses for "", off the UI thread.
func (f *clientForm) importFile(a *App, path string) {
	plat := a.plat
	var id, secret string
	f.read.Run(a, func(context.Context) error {
		if path == "" {
			paths, err := plat.OpenFiles(false)
			if err != nil || len(paths) == 0 {
				return err // canceled: nothing changes
			}
			path = paths[0]
		}
		fh, err := os.Open(path)
		if err != nil {
			return err
		}
		defer fh.Close()
		data, err := io.ReadAll(io.LimitReader(fh, clientFileMax))
		if err != nil {
			return err
		}
		id, secret, err = auth.ParseClientFile(data)
		return err
	}, func(err error) {
		if err == nil && id == "" {
			return
		}
		f.err = err
		if err == nil {
			f.id, f.secret, f.imported = id, secret, true
		}
	})
}

// view is pub's notice when chosen, else the file's row and, unless a file is
// imported, the typed-in fields under a disclosure.
func (f *clientForm) view(a *App, secretHelp string, pub *auth.PublicClient) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if !f.ownChosen(pub) {
		kit.Alert(kit.ToneWarning, i18n.T("onboarding.own_client.public.notice"), nil)
		return
	}
	change := func() {
		kit.Button(i18n.T("onboarding.own_client.file.change"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(live.H(f.change))
	}
	switch {
	case f.err != nil:
		ui.Column().Style(s.Gap(th.Space(1.5))).Children(func() {
			msg, why := i18n.T("onboarding.own_client.file.unreadable"), ""
			switch {
			case errors.Is(f.err, auth.ErrWebClient):
				msg, why = i18n.T("onboarding.own_client.file.web"), i18n.T("onboarding.own_client.file.web.why")
			case errors.Is(f.err, auth.ErrNotClientFile):
				msg = i18n.T("onboarding.own_client.file.not_client")
			}
			f.row(a, t.Danger, false, func() {
				ui.Icon(icons.Get("triangle-alert")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm)).Style(s.TextColor(t.Danger))
				kit.Text(msg, t.Text.Xs).Style(s.TextColor(t.Danger)).Style(s.Grow(1)).Style(s.Shrink(1))
				change()
			})
			if why != "" {
				kit.Text(why, t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.LineHeight(theme.LineProse))
			}
		})
	case f.imported:
		f.row(a, t.Border, false, func() {
			ui.Icon(icons.Get("check")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm)).Style(s.TextColor(t.Success))
			kit.Text(i18n.T("onboarding.own_client.file.imported"), t.Text.Xs)
			kit.Text(f.id, t.Text.Xs).Style(s.Font(theme.Mono)).Style(s.TextColor(t.Muted)).Style(s.MaxLines(1)).Style(s.Grow(1)).Style(s.Shrink(1))
			change()
		})
	default:
		f.row(a, t.Border, true, func() {
			ui.Icon(icons.Get("file-text")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm)).Style(s.TextColor(t.Muted))
			kit.Text(i18n.T("onboarding.own_client.file.drop"), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.Grow(1)).Style(s.Shrink(1))
			kit.Button(i18n.T("onboarding.own_client.file.choose"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); f.importFile(a, "") })
		})
	}
	if !f.imported {
		// Pulled left by its padding, so the chevron lines up with the fields (as manualView).
		kit.Collapsible(live.Sig(&f.manual), func() { lineText(i18n.T("onboarding.own_client.manual"), t.Text.Xs) }, func() {
			ui.Column().Style(s.Gap(th.Space(4))).Children(func() {
				ui.Field(i18n.T("onboarding.own_client.id"), func() {
					kit.Input(live.Sig(&f.id), kit.InputOpts{Placeholder: "….apps.googleusercontent.com", Size: kit.SizeLg})
				})
				label := i18n.T("onboarding.own_client.secret")
				ui.Field(label, func() { secretInput(&f.secret, &f.showSecret) }).Description(secretHelp)
			})
		}).Style(s.AlignSelf(s.Start)).Style(s.Margin(0, 0, 0, -th.Space(2)))
	}
}

// row is one line of the file's state, in a border of color (dashed while
// waiting for a file), taking a file dropped on it in any state.
func (f *clientForm) row(a *App, color s.Color, dashed bool, children func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	r := ui.Row().Style(s.Gap(th.Space(2.5)), s.Align(s.Center), s.MinHeight(th.Space(11)), s.Padding(th.Space(1.5), th.Space(1.5), th.Space(1.5), th.Space(3)), s.Radius(t.Radius.Lg), s.BorderWidth(theme.Stroke), s.BorderColor(color))
	if dashed {
		r.Style(s.BorderStyle(s.Dashed))
	}
	over := ui.NewSignal(false)
	r.OnFileDragOver(over.Set).Style(s.When(over, s.BorderColor(t.Ring), s.Background(t.Sidebar)))
	r.OnFileDrop(func(files []string) {
		defer live.Bump()
		over.Set(false)
		if len(files) > 0 {
			f.importFile(a, files[0])
		}
	})
	r.Children(children)
}
