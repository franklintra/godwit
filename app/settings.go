package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/assets"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/mcpclients"
	"github.com/godwit-email/godwit/internal/theme"
	"github.com/godwit-email/godwit/rpc"
)

// Version is the app's version; cmd/godwit sets it from the packaged app.
var Version = "dev"

const (
	siteURL = "https://godwit.email"
	repoURL = "https://github.com/godwit-email/godwit"
)

var logo = ui.MustParseSVG(assets.Logo)

// settingsPage is the Settings section: the accounts and the app's pages,
// chosen by Route.Settings ("account:<id>", "addressbook:<id>", and the keys
// of settingsNav; "signature:<id>" and "masklog" are subpages of
// "signatures" and "masking"). The old "extensions" and "privacy" open their
// first page (legacySettingsRoutes).
type settingsPage struct {
	a *App

	diagnostics string // 复制诊断信息's text, read off the UI thread, for the next frame to copy

	// accounts
	accountOrder  ui.ListState // the sidebar's accounts, dragged to reorder them
	forms         map[int64]*accountForm
	usage         map[int64]int64    // attachment cache bytes per account; absent until read
	boxes         map[int64]*mailbox // 邮箱行为 per account; absent until read
	dialog        string             // the open dialog: "password", "client", "servers", "remove", "cache", "identity", "identity_remove"; "" none
	dlgAcc        int64              // the account the dialog is about
	dlgGen        uint64             // bumped per dialog opened; an older dialog's result leaves it alone
	open          bool               // the dialog shows; Escape or a click outside clears it
	busy          bool               // the dialog's action runs
	dlgErr        error              // the dialog action's failure
	secret        string             // the password dialog's field
	client        clientForm         // the client dialog's OAuth client
	showSecret    bool
	iconSelected  string                                                                         // the icon dialog's chosen icon: '' or label:<name>
	iconUpload    []byte                                                                         // the icon dialog's uploaded image, over iconSelected
	iconPreview   ui.ImageSource                                                                 // iconUpload decoded
	servers       serverForm                                                                     // the servers dialog's fields
	identity      identityForm                                                                   // the identity dialogs' fields (ADR 0045)
	reauth        map[int64]bool                                                                 // a browser sign-in runs for the account
	rechecking    map[int64]bool                                                                 // a receive-only account's sending check runs
	toGraph       map[int64]bool                                                                 // a switch to Microsoft Graph runs, or waits for the sign-in it asked for
	exporting     bool                                                                           // ExportAccounts runs
	importing     bool                                                                           // OpenFiles + PreviewAccountImport runs
	importOpen    bool                                                                           // the import confirmation dialog shows
	importBusy    bool                                                                           // ImportAccounts runs
	importGen     uint64                                                                         // bumped per import dialog opened
	importPath    string                                                                         // the file waiting for confirmation
	importPreview core.AccountImportPreview                                                      // the preview shown in the dialog
	importErr     error                                                                          // ImportAccounts's failure
	update        func(ctx context.Context, id int64, p core.AccountPatch) (core.Account, error) // tests swap it

	openpgp openpgpView // the account pages' OpenPGP section

	clients   map[string]mcpclients.State // 接入 AI 应用: how each AI app stands, as last read
	logFilter maskLogFilter               // what 脱敏记录 lists

	// general
	st, shown   core.Settings         // what the controls are bound to, and what they showed last frame
	noTrans     bool                  // the no-translate language list is open
	translators []core.TranslatorInfo // the 翻译方式 choices, read on opening General
	mask        maskDraft             // 隐私脱敏's text fields
	proxy       proxyDraft            // 网络代理's mode and custom fields
	agentMail   agentMailDraft        // agent mail's msgvault and ledger fields
	maskLog     []core.MaskRecord     // 脱敏记录, newest first, as last read
	recognition recognitionModelState // 识别模型's row

	keychain    error // the keychain probe's result
	keychainSet bool  // the probe finished
	imgSize     int64 // the remote image cache's bytes; -1 until read
	appDates    int   // reply dates other apps and Wit set (AI 功能); -1 until read
	backfillN   int   // 总结最近 30 天要回的邮件's count, asked about while backfillAsk
	backfillAsk bool
	arriveAsk   bool // 收到就总结 picked: asks first, naming where mail would go

	// The signature page, made once (NewSignatureView), and the signature
	// it shows; sigPosted is a switch queued.
	sigView   ui.NativeWebView
	sigShow   func(account int64)
	sigFlush  func(done func(ok bool))
	sigClose  func()
	sigErr    error
	sigShown  int64
	sigPosted bool
	sigCode   *sigCode // the shown signature in the HTML mode: a native editor in the page's place

	sigForm   sigForm          // the shown signature's name
	sigDelete bool             // its delete confirmation is open
	sigDocs   map[int64]sigDoc // the account pages' signature previews
	sigLink   *sigLink         // the signature page's link dialog, while it asks

	// The About page's bird, made as the page shows and closed as it goes
	// (setRoute); birdPosted is its making queued.
	birdView   ui.NativeWebView
	birdClose  func()
	birdErr    error
	birdPosted bool
	gh         bool // the GitHub CLI is signed in: the star button stars, else it opens the repository
	starred    bool // the user starred Godwit, by gh
	starring   bool // StarRepo runs

	query string // the sidebar's search

	models       *modelsView
	ext          *extView
	labels       *labelsView
	rules        *rulesView
	addressBooks *addressBooksView

	// security rescan
	secDays     int
	secMode     int
	secStarted  bool
	secTotal    int
	secPending  int
	secPoll     func()
	secLoaded   bool
	secBusy     bool
	secStarting bool
	secStopping bool
	secChecking bool
	secRevision uint64
}

func newSettingsPage(a *App) *settingsPage {
	return &settingsPage{a: a, forms: map[int64]*accountForm{}, usage: map[int64]int64{}, imgSize: -1, appDates: -1, boxes: map[int64]*mailbox{}, reauth: map[int64]bool{}, rechecking: map[int64]bool{}, toGraph: map[int64]bool{}, sigDocs: map[int64]sigDoc{},
		secDays: 30,
		update:  a.svc.UpdateAccount, models: &modelsView{a: a, checkService: a.svc.CheckModelService, testService: a.svc.TestCapability, testPlugin: a.svc.TestPluginModel, serviceAvatar: a.svc.ModelServiceAvatar}, ext: &extView{a: a}, labels: newLabelsView(a), rules: &rulesView{a: a}, addressBooks: newAddressBooksView(a)}
}

// section is the page shown: an unknown or missing account or address book
// falls back to the first account, then to General.
func (p *settingsPage) section() (sec string, acc *core.Account) {
	a := p.a
	sec = a.route.Settings
	if first, ok := legacySettingsRoutes[sec]; ok {
		sec = first
	}
	if rest, ok := strings.CutPrefix(sec, "addressbook:"); ok {
		if id, _ := strconv.ParseInt(rest, 10, 64); id > 0 {
			if _, ok := a.standaloneBook(id); ok {
				return sec, nil
			}
		}
		sec = ""
	}
	if rest, ok := strings.CutPrefix(sec, "account:"); ok || sec == "" {
		id, _ := strconv.ParseInt(rest, 10, 64)
		for i := range a.accounts {
			if a.accounts[i].ID == id {
				return sec, &a.accounts[i]
			}
		}
		if len(a.accounts) == 0 {
			return "general", nil
		}
		return accountRoute(a.accounts[0].ID), &a.accounts[0]
	}
	return sec, nil
}

func accountRoute(id int64) string { return "account:" + strconv.FormatInt(id, 10) }

func (p *settingsPage) refresh(hints []events.Event) {
	a := p.a
	if hints == nil {
		p.closeDialog()
		p.addressBooks.close()
		p.commitSignatureName() // another page now
		p.sigDelete = false
		p.closeCode() // the page shows the signature again when it is back
		if l := p.sigLink; l != nil {
			p.sigLink = nil
			l.answer("", false)
		}
	}
	switch sec, acc := p.section(); {
	case acc != nil:
		p.readUsage(acc.ID)
		p.readMailbox(acc.ID)
	case sec == "models" || sec == "features" || sec == "mcp" || sec == "clients":
		if sec == "features" && hints == nil {
			p.readAppDates()
		}
		if hints == nil || slices.ContainsFunc(hints, func(ev events.Event) bool { return extChange(ev) || ev.Type == events.ModelsChanged }) { // a plugin's models come and go with it
			p.models.load()
		}
		if hints != nil && !slices.ContainsFunc(hints, extChange) {
			break
		}
		p.ext.load() // the MCP page's servers, and the registry naming the translators
		if hints == nil {
			p.readClients()
		}
		var list []core.TranslatorInfo
		a.query(func(ctx context.Context) (err error) { list, err = a.svc.ListTranslators(ctx); return err },
			func(err error) {
				if err == nil {
					p.translators = list
				}
			})
	case sec == "skills": // its own list only: the plugin directory is 插件's to refresh
		if hints == nil || slices.ContainsFunc(hints, func(ev events.Event) bool { return ev.Type == events.SkillsChanged }) {
			p.ext.loadSkills()
		}
	case sec == "plugins":
		if hints == nil || slices.ContainsFunc(hints, extChange) {
			p.ext.load()
		} else if slices.ContainsFunc(hints, func(ev events.Event) bool { return ev.Type == events.SkillsChanged }) {
			p.ext.loadSkills()
		}
		if hints == nil { // opened: the directory may have changed since
			p.ext.onDirectory = false // 插件 is its way back
			// off in 网络隐私, only the directory's 立即更新 fetches it
			if a.settings.PluginRegistry {
				p.ext.refreshRegistry()
			}
		}
	case sec == "about" && hints == nil:
		a.readLatest()
		var starred, ok bool
		a.query(func(ctx context.Context) error { starred, ok = a.plat.RepoStarred(ctx); return nil },
			func(error) { p.gh, p.starred = ok, starred })
	case isPrivacyPage(sec) && hints == nil:
		p.readSecurityProgress()
		var err error
		a.query(func(ctx context.Context) error { err = a.svc.KeychainStatus(ctx); return nil },
			func(error) { p.keychain, p.keychainSet = err, true })
		p.readImageCache()
		p.readMaskLog()
		var here bool
		a.query(func(context.Context) error { here = a.svc.RecognitionModelInstalled(); return nil }, func(error) { p.recognition.installed = here })
		p.readRecognitionModel()
	case isPrivacyPage(sec):
		p.readSecurityProgress()
		if slices.ContainsFunc(hints, func(ev events.Event) bool { return ev.Type == events.SettingsChanged }) {
			p.readRecognitionModel() // 识别模型 may have been turned on or off
		}
	case sec == "masklog" && hints == nil:
		p.readMaskLog()
	case sec == "rules" && hints == nil:
		p.rules.closeEditor()
		p.rules.load()
		if m := p.rules.pending; m != nil { // 为类似邮件创建规则
			p.rules.pending = nil
			p.rules.fromMail(*m)
		}
		if w := p.rules.witRule; w != nil { // Wit's 在编辑器里修改
			p.rules.witRule = nil
			p.rules.fromWit(*w)
		}
	case sec == "rules" && slices.ContainsFunc(hints, func(ev events.Event) bool { return ev.Type == events.LabelsChanged }):
		p.rules.load() // a run publishes it: the hit counts
	case sec == "rules" && slices.ContainsFunc(hints, func(ev events.Event) bool { return ev.Type == events.SyncFinished }):
		p.rules.loadFolders() // a sync may have added, renamed or removed folders
	}
}

func (p *settingsPage) Title() (string, string) {
	sec, acc := p.section()
	if acc != nil {
		return i18n.T("settings.heading"), i18n.T("settings.accounts") + " · " + accountAddr(*acc)
	}
	if sig, ok := p.shownSignature(sec); ok {
		return i18n.T("settings.heading"), i18n.T("settings.signatures") + " · " + sig.Name
	}
	if ab, ok := p.shownBook(sec); ok {
		return i18n.T("settings.heading"), i18n.T("settings.accounts") + " · " + ab.Name
	}
	if sec == "masklog" {
		return i18n.T("settings.heading"), i18n.T("settings.privacy") + " · " + i18n.T("settings.masking.log")
	}
	return i18n.T("settings.heading"), pageName(settingsParent(sec))
}

// shownBook is the standalone address book whose page sec is.
func (p *settingsPage) shownBook(sec string) (core.AddressBook, bool) {
	rest, ok := strings.CutPrefix(sec, "addressbook:")
	if !ok {
		return core.AddressBook{}, false
	}
	id, _ := strconv.ParseInt(rest, 10, 64)
	return p.a.standaloneBook(id)
}

func (p *settingsPage) Content(c *ui.Context) {
	th := c.Theme()
	sec, acc := p.section()
	kit.Panel(c, panelRadius(c)).Grow(1).Children(func() {
		if sec == "rules" && p.rules.editing {
			p.rules.editor(c)
			return
		}
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).FillWidth().Padding(th.Space(8)).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(theme.SettingsMaxWidth).AlignSelf(ui.Center).Gap(th.Space(8)).Children(func() {
					switch {
					case acc != nil:
						p.accountView(c, *acc)
					case sec == "general":
						p.generalView(c)
					case sec == "signatures" || strings.HasPrefix(sec, "signature:"):
						if sig, ok := p.shownSignature(sec); ok {
							p.signatureView(c, sig)
						} else {
							p.signaturesView(c)
						}
					case strings.HasPrefix(sec, "addressbook:"):
						if ab, ok := p.shownBook(sec); ok {
							p.addressBooks.page(c, ab)
						}
					case isPrivacyPage(sec):
						p.privacyView(c, sec)
					case sec == "masklog":
						p.maskLogPage(c)
					case sec == "models":
						p.modelsPage(c)
					case sec == "features":
						p.featuresPage(c)
					case sec == "mcp":
						p.mcpPage(c)
					case sec == "clients":
						p.clientsPage(c)
					case sec == "mcpscope":
						p.scopePage(c)
					case sec == "labels":
						p.labels.view(c, p)
					case sec == "rules":
						p.rules.view(c)
					case sec == "skills":
						p.ext.skillsPage(c)
					case sec == "plugins":
						p.ext.pluginsPage(c)
					case sec == "shortcuts":
						p.shortcutsView(c)
					case sec == "labs":
						p.labsView(c)
					case sec == "about":
						p.aboutView(c)
					default:
						pageHeading(c, pageName(sec), "")
					}
				})
			})
		})
	})
	p.dialogView(c)
	p.addressBooks.dialogView(c)
}

// pageHeading is a page's title and subtitle; action, if any, is a button
// level with the subtitle's bottom on the right.
func pageHeading(c *ui.Context, title, sub string, action ...func()) {
	t, th := theme.Of(c), c.Theme()
	ui.Row(c).AlignItems(ui.End).Gap(th.Space(4)).Children(func() {
		ui.Column(c).Grow(1).Shrink(1).Gap(theme.HeadingGap).Children(func() {
			kit.Text(c, title, t.Text.X3l).FontWeight(600)
			if sub != "" {
				kit.Text(c, sub, t.Text.Sm).TextColor(t.Muted)
			}
		})
		for _, f := range action {
			f()
		}
	})
}

// settingsSection is a titled card of rows with an optional footnote under
// it. Rows are builders (mygo cannot move built elements into a parent);
// the hairlines between them are the section's.
func settingsSection(c *ui.Context, title, footnote string, rows ...func()) {
	t := theme.Of(c)
	ui.Column(c).Gap(theme.SectionGap).Children(func() {
		if title != "" { // the page's own first section is named by the page
			sectionTitle(c, title)
		}
		settingsCard(c, rows...)
		if footnote != "" {
			kit.Text(c, footnote, t.Text.Xs).TextColor(t.Muted).PaddingX(c.Theme().Space(4))
		}
	})
}

// emptyCard is a page's empty state in a hairline frame, as the design draws it.
func emptyCard(c *ui.Context, o kit.EmptyOpts) {
	kit.Card(c, ui.Column(c).FillWidth(), kit.ToneOutline).Children(func() { kit.Empty(c, o) })
}

// sectionTitle is a settings section's title, inset as its card's rows.
func sectionTitle(c *ui.Context, title string) ui.Element {
	return kit.Text(c, title, theme.Of(c).Text.Sm).FontWeight(500).PaddingX(c.Theme().Space(4))
}

// settingsCard is a section's card of rows, with hairlines between them: a
// Card fill in a hairline border, so gray chips in its rows are drawn on Background.
func settingsCard(c *ui.Context, rows ...func()) {
	kit.Card(c, ui.Column(c), kit.ToneCard).Clip().Children(func() {
		for i, row := range rows {
			if i > 0 {
				hairline(c)
			}
			row()
		}
	})
}

// cardListRow is row i of a settings card's List of n: the card's fill,
// frosted as a drag lifts the row over the others. That material is not
// clipped to the card's corners, so the first and last rows round their own.
func cardListRow(c *ui.Context, i, n int, row func()) ui.Element {
	t := theme.Of(c)
	var top, bottom float32
	if i == 0 {
		top = t.Radius.Xl - theme.Hairline
	}
	if i == n-1 {
		bottom = t.Radius.Xl - theme.Hairline
	}
	return ui.Column(c).FillWidth().Radius(top, top, bottom, bottom).Material(kit.Frost(t.Card)).Children(func() {
		if i > 0 {
			hairline(c)
		}
		row()
	})
}

// hairline divides the rows of a settings card, inset to the rows' text as
// macOS's System Settings does.
func hairline(c *ui.Context) {
	kit.Separator(c, false).Shrink(0).MarginX(c.Theme().Space(4))
}

// settingRow is a labelled control: label and description on the left, the
// control on the right; at least 48 high. control returns the element a click
// on the label focuses, or ui.Element{} for a row that ends in a button, a
// link or plain text.
func settingRow(c *ui.Context, label, desc string, control func() ui.Element) ui.Element {
	return kit.LabelledRow(c, label, desc, "", control)
}

// iconLabel is a 32 tile (mark draws its glyph) before a title and a muted
// line under it: what the design's list rows say.
func iconLabel(c *ui.Context, mark func(), title, desc string) {
	iconLabelGap(c, 0.5, mark, title, desc)
}

// iconLabelGap is iconLabel with gap (in Space units) between title and line:
// the services' rows have 4, the others 2.
func iconLabelGap(c *ui.Context, gap float32, mark func(), title, desc string) {
	t, th := theme.Of(c), c.Theme()
	kit.Tile(c, th.Space(8), th.Space(8), kit.ToneTint).Children(mark)
	ui.Column(c).Grow(1).Shrink(1).Gap(th.Space(gap)).Children(func() {
		kit.Text(c, title, t.Text.Sm).SingleLine()
		if desc != "" {
			kit.Text(c, desc, t.Text.Xs).TextColor(t.Muted).SingleLine()
		}
	})
}

// iconRow is a card row of an iconLabel and trailing after it.
func iconRow(c *ui.Context, mark func(), title, desc string, trailing func()) ui.Element {
	return iconRowGap(c, 0.5, mark, title, desc, trailing)
}

func iconRowGap(c *ui.Context, gap float32, mark func(), title, desc string, trailing func()) ui.Element {
	th := c.Theme()
	return ui.Row(c).FillWidth().Gap(th.Space(3)).Padding(th.Space(2), th.Space(4)).MinHeight(th.Space(12)).AlignItems(ui.Center).Children(func() {
		iconLabelGap(c, gap, mark, title, desc)
		if trailing != nil {
			trailing()
		}
	})
}

// settingBlock is a card row of free content (padded like a settingRow).
func settingBlock(c *ui.Context, body func()) {
	th := c.Theme()
	ui.Column(c).FillWidth().Gap(th.Space(2)).Padding(th.Space(2), th.Space(4)).Children(body)
}

// settingButton is a button beside a settings page's title or under its rows: the default size.
func settingButton(c *ui.Context, label string, v kit.Variant, disabled bool) ui.Element {
	return kit.Button(c, label, kit.ButtonOpts{Variant: v, Disabled: disabled})
}

// rowButton is a button in a settings row: the small size, as the design's rows have it.
func rowButton(c *ui.Context, label string, v kit.Variant, disabled bool) ui.Element {
	return kit.Button(c, label, kit.ButtonOpts{Variant: v, Disabled: disabled, Size: kit.SizeSm})
}

// settingSelect is a select in a settings row.
func settingSelect[T comparable](c *ui.Context, label string, sel *T, opts []kit.Option[T]) ui.Element {
	return kit.SelectWith(c, kit.SelectOpts{MinWidth: theme.SettingsControlWidth, MaxWidth: theme.SettingsSelectMax, Flat: true}, sel, opts).Label(label)
}

// privacyView is a page of 隐私与安全: masking with its log (the keychain's
// state stands by its title), the sender security checks, remote images with
// the senders trusted to load them, 网络隐私's connections, or the blocked
// senders.
func (p *settingsPage) privacyView(c *ui.Context, sec string) {
	switch sec {
	case "masking":
		pageHeading(c, pageName(sec), i18n.T("settings.privacy.sub"), func() { p.keychainState(c) })
	case "security":
		pageHeading(c, pageName(sec), i18n.T("settings.security.sub"))
	case "images":
		pageHeading(c, pageName(sec), i18n.T("settings.remote_images.page.sub"))
	case "network":
		pageHeading(c, pageName(sec), i18n.T("settings.network.sub"))
	case "simplelogin":
		pageHeading(c, pageName(sec), i18n.T("settings.simplelogin.sub"))
	default:
		pageHeading(c, pageName(sec), i18n.T("settings.blocked.sub"))
	}
	p.syncSettings()
	defer p.syncSettings() // what the controls changed while building
	switch sec {
	case "masking":
		p.maskingView(c)
	case "security":
		p.securityView(c)
	case "images":
		p.remoteImagesView(c)
		p.trustedView(c)
	case "network":
		p.networkView(c)
	case "simplelogin":
		p.simpleLoginView(c)
		p.appleRelayView(c) // Apple's private relay (ADR 0062): the other forwarding service
	default:
		p.blockedView(c)
	}
}

// keychainState is whether the system keychain holds the passwords: a dot
// and a line, beside the privacy page's title.
func (p *settingsPage) keychainState(c *ui.Context) {
	t, th := theme.Of(c), c.Theme()
	ui.Row(c).Gap(th.Space(2)).AlignItems(ui.Center).Children(func() {
		switch {
		case !p.keychainSet:
			kit.Spinner(c)
			kit.Text(c, i18n.T("settings.keychain.checking"), t.Text.Xs).TextColor(t.Muted)
		case p.keychain != nil:
			kit.StatusDot(c, kit.Error)
			kit.Text(c, humanize(p.keychain), t.Text.Xs)
		default:
			kit.StatusDot(c, kit.OK)
			kit.Text(c, i18n.T("settings.keychain.ok"), t.Text.Xs).TextColor(t.Muted)
		}
	})
}

// localAPIPath is the socket external clients reach while the backend serves
// them, as the setting or the user's own --headless asks; "" while it does not.
func (a *App) localAPIPath() string {
	if !a.settings.LocalAPI && !a.externalAlways {
		return ""
	}
	dir, _ := a.plat.DataDir()
	return filepath.Join(dir, rpc.SocketName)
}

// localAPIView is the Local API (本机 API), the 接入 AI 应用 page: its
// switch, what godwit mcp may send and read, and the socket to copy while it runs;
// then the AI apps and the MCP client config. What it can reach is the
// section's footnote.
func (p *settingsPage) localAPIView(c *ui.Context) {
	a := p.a
	p.syncSettings()
	defer p.syncSettings() // what the switch changed while building
	copied := func(text string) {
		c.WriteClipboard(text)
		a.toastAs(kit.ToastSuccess, i18n.T("settings.local_api.copied"))
	}
	rows := []func(){func() {
		if a.externalAlways { // the switch would say off while clients connect
			settingBlock(c, func() { kit.Alert(c, kit.ToneInfo, i18n.T("settings.local_api.always"), nil) })
			return
		}
		kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &p.st.LocalAPI}, i18n.T("settings.local_api.on"), i18n.T("settings.local_api.help"), "", nil)
	}, func() {
		settingRow(c, i18n.T("settings.local_api.send"), i18n.T("settings.local_api.send.help"), func() ui.Element {
			level := p.st.MCPSend
			if level == "" {
				level = core.MCPSendConfirm
			}
			sel := settingSelect(c, i18n.T("settings.local_api.send"), &level, []kit.Option[string]{
				{Value: core.MCPSendOff, Label: i18n.T("settings.local_api.send.off")},
				{Value: core.MCPSendConfirm, Label: i18n.T("settings.local_api.send.confirm")},
				{Value: core.MCPSendDirect, Label: i18n.T("settings.local_api.send.direct")},
			})
			p.st.MCPSend = level
			return sel
		})
		if p.st.MCPSend == core.MCPSendDirect {
			settingBlock(c, func() { kit.Alert(c, kit.ToneWarning, i18n.T("settings.local_api.send.risk"), nil) })
		}
	}, func() {
		p.scopeLink(c, i18n.T("settings.mcp_scope"), i18n.T("settings.mcp_scope.help"), scopeSummary(p.a.mcpScope))
	}}
	rows = append(rows, p.mcpHTTPRows(c, copied)...)
	path := a.localAPIPath()
	if path != "" {
		rows = append(rows, func() {
			settingRow(c, i18n.T("settings.local_api.path"), path, func() ui.Element {
				if rowButton(c, i18n.T("settings.local_api.copy_path"), kit.Outline, false).Clicked() {
					copied(path)
				}
				return ui.Element{}
			})
		})
	}
	settingsSection(c, i18n.T("settings.local_api"), i18n.T("settings.local_api.foot"), rows...)
	if path != "" {
		p.clientsSection(c, copied)
	}
}

// modelsPage is 模型: the model services and the models the features use.
func (p *settingsPage) modelsPage(c *ui.Context) {
	m := p.models
	pageHeading(c, pageName("models"), i18n.T("settings.models.desc"), func() {
		kit.Button(c, i18n.T("settings.models.add"), kit.ButtonOpts{Icon: "plus"}).OnClick(m.add)
	})
	m.view(c)
}

// featuresPage is AI 功能: the features that use the models, and the
// languages and translation they use (aiFeaturesView).
func (p *settingsPage) featuresPage(c *ui.Context) {
	pageHeading(c, pageName("features"), i18n.T("settings.ai.sub"))
	p.aiFeaturesView(c)
}

// mcpPage is MCP: the servers Wit uses.
func (p *settingsPage) mcpPage(c *ui.Context) {
	e := p.ext
	pageHeading(c, pageName("mcp"), i18n.T("settings.mcp.sub"), func() {
		kit.Button(c, i18n.T("settings.ext.mcp.add"), kit.ButtonOpts{Icon: "plus"}).OnClick(func() { e.mform = &mcpForm{transport: "stdio"} })
	})
	p.ext.mcpView(c)
	p.ext.confirmView(c)
}

// clientsPage is 接入 AI 应用: the AI apps that use Godwit through the Local
// API (localAPIView).
func (p *settingsPage) clientsPage(c *ui.Context) {
	pageHeading(c, pageName("clients"), i18n.T("settings.clients.sub"))
	p.localAPIView(c)
	p.agentMailView(c)
	p.syncSettings() // what agent mail's fields changed
}

func (p *settingsPage) securityView(c *ui.Context) {
	settingsSection(c, "", "",
		func() {
			kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &p.st.SecurityWarnings}, i18n.T("settings.security.warnings"), i18n.T("settings.security.warnings.help"), "", nil)
		},
		func() {
			kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &p.st.VerifiedBadge}, i18n.T("settings.security.verified"), i18n.T("settings.security.verified.help"), "", nil)
		},
		func() {
			kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &p.st.SecurityAI}, i18n.T("settings.security.ai"), i18n.T("settings.security.ai.help"), "", nil)
		},
	)
	if p.st.SecurityWarnings || p.st.VerifiedBadge || p.st.SecurityAI {
		p.securityRescanView(c)
	}
}

var secRescanDays = []int{7, 30, 90, 0}

func (p *settingsPage) securityRescanView(c *ui.Context) {
	t, th := theme.Of(c), c.Theme()
	opts := make([]kit.Option[int], len(secRescanDays))
	for i, d := range secRescanDays {
		opts[i] = kit.Option[int]{Value: d, Label: i18n.Tf("settings.security.rescan.days", d)}
		if d == 0 {
			opts[i].Label = i18n.T("settings.security.rescan.all_range")
		}
	}
	help := i18n.T("settings.security.rescan.redo.help")
	if p.secMode == 1 {
		help = i18n.T("settings.security.rescan.missing.help")
	}
	settingsSection(c, i18n.T("settings.security.rescan"), i18n.T("settings.security.rescan.sub"),
		func() {
			settingRow(c, i18n.T("settings.security.rescan.range"), "", func() ui.Element {
				return settingSelect(c, i18n.T("settings.security.rescan.range"), &p.secDays, opts).Disabled(p.securityRescanBlocked())
			})
		},
		func() {
			settingRow(c, i18n.T("settings.security.rescan.mode"), help, func() ui.Element {
				return kit.Tabs(c, &p.secMode, kit.TabsOpts{}, kit.TabLabels(i18n.T("settings.security.rescan.redo"), i18n.T("settings.security.rescan.missing"))).Disabled(p.securityRescanBlocked())
			})
		},
		func() {
			settingBlock(c, func() {
				if !p.secStarted {
					if p.securityRescanBlocked() {
						key := "settings.security.rescan.busy"
						if !p.secLoaded || p.secStarting {
							key = "settings.security.rescan.checking"
						}
						kit.Text(c, i18n.T(key), t.Text.Xs).TextColor(t.Muted)
					}
					ui.Row(c).Gap(th.Space(6)).AlignItems(ui.Center).Children(func() {
						ui.Spacer(c)
						settingButton(c, i18n.T("settings.security.rescan.start"), kit.Default, p.securityRescanBlocked()).OnClick(p.startSecurityRescan)
					})
					return
				}
				done := p.secTotal - p.secPending
				ui.Row(c).Gap(th.Space(6)).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).Shrink(1).Gap(th.Space(1.5)).Children(func() {
						kit.Text(c, i18n.Tf("settings.security.rescan.running", done, p.secTotal), t.Text.Xs)
						kit.Progress(c, float32(done), float32(done+p.secPending), i18n.T("settings.security.rescan.progress"))
					})
					settingButton(c, i18n.T("settings.security.rescan.stop"), kit.Outline, p.secStopping).OnClick(p.stopSecurityRescan)
				})
			})
		},
	)
}

func (p *settingsPage) securityRescanBlocked() bool {
	return !p.secLoaded || p.secBusy || p.secStarted || p.secStarting || p.secStopping || len(p.a.syncing) > 0
}

func (p *settingsPage) startSecurityRescan() {
	if p.securityRescanBlocked() {
		return
	}
	a := p.a
	days, all := p.secDays, p.secMode == 0
	p.secStarting = true // synchronous: a second click cannot race the async write
	p.secRevision++
	p.secChecking = false
	if p.secPoll != nil {
		p.secPoll()
	}
	var n int
	a.do(func(ctx context.Context) (err error) { n, err = a.svc.RescanSecurity(ctx, days, all); return err }, func(err error) {
		p.secStarting = false
		if err != nil {
			a.toastErr(err)
		} else if n > 0 {
			p.secStarted, p.secBusy, p.secTotal, p.secPending = true, true, n, n
		}
		p.readSecurityProgress()
	})
}

func (p *settingsPage) readSecurityProgress() {
	if p.secChecking || p.secStarting || p.secStopping {
		return
	}
	p.secChecking = true
	revision := p.secRevision
	var progress core.SecurityScanProgress
	p.a.do(func(ctx context.Context) (err error) { progress, err = p.a.svc.SecurityProgress(ctx); return err }, func(err error) {
		if revision != p.secRevision {
			return
		}
		p.secChecking = false
		p.secLoaded = err == nil // a failed status lookup must not enable Start
		if err == nil {
			p.secBusy = progress.Busy
			p.secTotal, p.secPending = progress.Total, progress.Pending
			p.secStarted = progress.Total > 0 && progress.Pending > 0
		}
		p.scheduleSecurityRescan()
	})
}

func (p *settingsPage) scheduleSecurityRescan() {
	if p.secPoll != nil {
		p.secPoll()
	}
	p.secPoll = p.a.after(time.Second, func() {
		if sec, _ := p.section(); p.a.route.Page == PageSettings && isPrivacyPage(sec) {
			p.readSecurityProgress()
		}
	})
}

func (p *settingsPage) stopSecurityRescan() {
	if p.secStopping || p.secStarting {
		return
	}
	p.secStopping = true
	p.secRevision++
	p.secChecking = false
	if p.secPoll != nil {
		p.secPoll()
	}
	p.a.do(p.a.svc.StopSecurityRescan, func(err error) {
		p.secStopping = false
		if err != nil {
			p.a.toastErr(err)
		}
		p.readSecurityProgress()
	})
}

// readImageCache reads the remote image cache's size for the privacy page.
func (p *settingsPage) readImageCache() {
	a := p.a
	var n int64
	a.query(func(ctx context.Context) error { n = a.svc.ImageCacheSize(); return nil }, func(error) { p.imgSize = n })
}

// remoteImagesView is when remote images load (RemoteImages) and the cache
// of the ones loaded, which can be cleared.
func (p *settingsPage) remoteImagesView(c *ui.Context) {
	t, th, a := theme.Of(c), c.Theme(), p.a
	size := "…"
	if p.imgSize >= 0 {
		size = formatBytes(p.imgSize)
	}
	settingsSection(c, "", i18n.T("settings.remote_images.sub")+"\n"+i18n.T("settings.remote_images.avatars"),
		func() {
			settingRow(c, i18n.T("settings.remote_images.mode"), i18n.T("settings.remote_images.mode.help"), func() ui.Element {
				mode := p.st.RemoteImages
				if mode == "" {
					mode = "auto"
				}
				sel := settingSelect(c, i18n.T("settings.remote_images.mode"), &mode, []kit.Option[string]{
					{Value: "auto", Label: i18n.T("settings.remote_images.auto")},
					{Value: "trusted", Label: i18n.T("settings.remote_images.trusted")},
					{Value: "ask", Label: i18n.T("settings.remote_images.ask")},
				})
				p.st.RemoteImages = mode
				return sel
			})
		},
		func() {
			settingRow(c, i18n.T("settings.remote_images.cache"), i18n.T("settings.remote_images.cache.help"), func() ui.Element {
				ui.Row(c).Gap(th.Space(3)).AlignItems(ui.Center).Children(func() {
					ui.Text(c, size).TextColor(t.Muted)
					if rowButton(c, i18n.T("settings.remote_images.clear"), kit.Outline, false).Clicked() {
						a.do(func(context.Context) error { return a.svc.ClearImageCache() }, func(err error) {
							if err != nil {
								a.toastErr(err)
							}
							p.readImageCache()
						})
					}
				})
				return ui.Element{}
			})
		},
		func() {
			settingRow(c, i18n.T("settings.remote_images.keep"), i18n.T("settings.remote_images.keep.help"), func() ui.Element {
				opts := []kit.Option[int]{{Value: 0, Label: i18n.T("settings.remote_images.keep.forever")}}
				for _, days := range []int{7, 14, 30, 90} {
					opts = append(opts, kit.Option[int]{Value: days, Label: i18n.Tf("settings.remote_images.keep.days", days)})
				}
				return settingSelect(c, i18n.T("settings.remote_images.keep"), &p.st.ImageRetentionDays, opts)
			})
		})
}

// trustedView lists the senders whose remote images load at once, each
// with a remove (始终信任此发件人 adds them).
func (p *settingsPage) trustedView(c *ui.Context) {
	t, a := theme.Of(c), p.a
	var rows []func()
	for _, addr := range a.trusted {
		rows = append(rows, func() {
			senderRow(c, addr, i18n.T("settings.trusted.remove"), i18n.Tf("settings.trusted.remove.label", addr), func() {
				a.do(func(ctx context.Context) error { return a.svc.UntrustImageSender(ctx, addr) }, a.toastErr)
			})
		})
	}
	if len(rows) == 0 {
		rows = append(rows, func() {
			settingBlock(c, func() { ui.Text(c, i18n.T("settings.trusted.none")).TextColor(t.Muted) })
		})
	}
	settingsSection(c, i18n.T("settings.trusted"), i18n.T("settings.trusted.sub"), rows...)
}

// senderRow is a card row of a sender: its avatar, its address and a button
// that does what label says to it.
func senderRow(c *ui.Context, addr, button, label string, do func()) {
	th := c.Theme()
	ui.Row(c).FillWidth().Gap(th.Space(3)).Padding(th.Space(2), th.Space(4)).MinHeight(th.Space(12)).AlignItems(ui.Center).Label(addr).Children(func() {
		kit.Avatar(c, addr)
		ui.Text(c, addr).Grow(1).Shrink(1).SingleLine()
		if rowButton(c, button, kit.Outline, false).Label(label).Clicked() {
			do()
		}
	})
}

// blockedView lists the senders the user blocked, each with an unblock button.
func (p *settingsPage) blockedView(c *ui.Context) {
	t, a := theme.Of(c), p.a
	var rows []func()
	for _, addr := range a.blocked {
		rows = append(rows, func() {
			senderRow(c, addr, i18n.T("settings.blocked.remove"), i18n.Tf("settings.blocked.remove.label", addr), func() { a.setBlocked(addr, false, nil) })
		})
	}
	if len(rows) == 0 {
		rows = append(rows, func() {
			settingBlock(c, func() { ui.Text(c, i18n.T("settings.blocked.none")).TextColor(t.Muted) })
		})
	}
	settingsSection(c, "", i18n.T("settings.blocked.foot"), rows...)
}

// godwitExe is this executable's absolute path.
var godwitExe = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return "godwit" // found on PATH, if at all
	}
	return exe
})

// mcpConfig is the MCP client entry that runs godwit mcp on this data
// directory, for an app to copy (接入 AI 应用 writes it for the ones it knows).
func (a *App) mcpConfig() string {
	s := a.mcpServer()
	exe, _ := json.Marshal(s.Command)
	as, _ := json.Marshal(s.Args)
	return `{"command": ` + string(exe) + `, "args": ` + string(as) + `}`
}

func (p *settingsPage) aboutView(c *ui.Context) {
	t, th, a := theme.Of(c), c.Theme(), p.a
	p.bird()
	ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(th.Space(3)).Children(func() {
		ui.Column(c).FillWidth().Height(theme.AboutBird).Center().Children(func() {
			if p.birdView != nil {
				kit.WebView(c, p.birdView).FillWidth().Height(theme.AboutBird) // on the panel's color (NewBirdView)
			} else { // while it is made, or without web views
				ui.Icon(c, logo).Size(theme.Logo, theme.Logo).TextColor(t.Foreground)
			}
		})
		ui.Column(c).AlignItems(ui.Center).Gap(th.Space(1)).Children(func() {
			kit.Text(c, "Godwit", t.Text.Xl).FontWeight(600)
			ui.Text(c, i18n.Tf("settings.about.version", Version+" ("+runtime.GOOS+"/"+runtime.GOARCH+")")).TextColor(t.Muted).Selectable()
		})
		// Either opens the updater's window (the Store's page): up to date, or the newer version to install.
		label, v := i18n.T("settings.about.updates.check"), kit.Outline
		if a.latest != "" {
			label, v = i18n.Tf("settings.about.upgrade", a.latest), kit.Default
		}
		if kit.Button(c, label, kit.ButtonOpts{Variant: v, Size: kit.SizeSm}).Margin(th.Space(1), 0, 0, 0).Clicked() {
			a.plat.CheckForUpdates()
		}
	})
	// value is a row's muted value on the right, a button with icon after it.
	value := func(text, icon string) bool {
		return kit.ButtonFrame(c, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).Label(text).Gap(th.Space(1)).TextColor(t.Muted).Children(func() {
			ui.Text(c, text).Role(ui.RoleNone) // the button's Label names it
			ui.Icon(c, icons.Get(icon)).Size(theme.IconSm, theme.IconSm)
		}).Clicked()
	}
	open := func(url string) {
		a.do(func(context.Context) error { return a.plat.OpenURL(url) }, a.toastErr)
	}
	rows := []func(){func() {
		settingRow(c, i18n.T("settings.about.license"), "", func() ui.Element {
			if value("Apache-2.0", "arrow-up-right") {
				open(repoURL + "/blob/main/LICENSE")
			}
			return ui.Element{}
		})
	}, func() {
		settingRow(c, i18n.T("settings.about.source"), "", func() ui.Element {
			if !p.starred {
				p.starButton(c)
			} else if value("GitHub", "arrow-up-right") {
				open(repoURL)
			}
			return ui.Element{}
		})
	}}
	for _, l := range []struct{ key, value, url string }{
		{"settings.about.site", "godwit.email", siteURL},
		{"settings.about.changelog", "GitHub Releases", repoURL + "/releases"},
		{"settings.about.feedback", "GitHub Issues", repoURL + "/issues/new/choose"}, // the forms, not the list
	} {
		rows = append(rows, func() {
			settingRow(c, i18n.T(l.key), "", func() ui.Element {
				if value(l.value, "arrow-up-right") {
					open(l.url)
				}
				return ui.Element{}
			})
		})
	}
	rows = append(rows, func() {
		settingRow(c, i18n.T("settings.about.diagnostics"), i18n.T("settings.about.diagnostics.desc"), func() ui.Element {
			if value(i18n.T("settings.about.diagnostics.copy"), "copy") {
				a.do(func(context.Context) error {
					text := diagnostics(a.svc.RecentLog())
					a.onUI(func() { p.diagnostics = text })
					return nil
				}, nil)
			}
			return ui.Element{}
		})
	})
	if p.diagnostics != "" { // the clipboard needs a frame
		c.WriteClipboard(p.diagnostics)
		a.toastAs(kit.ToastSuccess, i18n.T("settings.about.diagnostics.copied"))
		p.diagnostics = ""
	}
	settingsCard(c, rows...)
}

// starButton stars Godwit's repository with the GitHub CLI; without gh it
// opens the repository to star there.
func (p *settingsPage) starButton(c *ui.Context) {
	t, th, a := theme.Of(c), c.Theme(), p.a
	label := i18n.T("settings.about.star")
	b := kit.ButtonFrame(c, kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).Label(label).Gap(th.Space(1)).Children(func() {
		ui.Icon(c, icons.Get("star")).Size(theme.Icon, theme.Icon).TextColor(t.Foreground)
		ui.Text(c, label).Role(ui.RoleNone) // the button's Label names it
		if !p.gh {
			ui.Icon(c, icons.Get("arrow-up-right")).Size(theme.IconSm, theme.IconSm).TextColor(t.Muted)
		}
	})
	if !b.Clicked() || p.starring {
		return
	}
	if !p.gh {
		a.do(func(context.Context) error { return a.plat.OpenURL(repoURL) }, a.toastErr)
		return
	}
	p.starring = true
	a.do(a.plat.StarRepo, func(err error) {
		p.starring = false
		if err != nil {
			a.toastErr(err)
			return
		}
		p.starred = true
	})
}

// bird makes the About page's bird, once, after this frame (making a web
// view may run the event loop).
func (p *settingsPage) bird() {
	if p.birdView != nil || p.birdPosted || p.birdErr != nil {
		return
	}
	p.birdPosted = true
	p.a.onUI(func() {
		p.birdPosted = false
		if p.a.route.Page != PageSettings || p.a.route.Settings != "about" {
			return // gone before it was made
		}
		if p.birdView, p.birdClose, p.birdErr = p.a.plat.NewBirdView(); p.birdErr != nil {
			p.a.logf("the About page's bird: %v", p.birdErr)
		}
	})
}

// closeBird closes the About page's bird, if made.
func (p *settingsPage) closeBird() {
	if p.birdClose != nil {
		p.birdClose()
	}
	p.birdView, p.birdClose = nil, nil
}
