package core

// What a device transfer hands over, and how the receiving device applies it
// (ADR 0074). The payload names accounts, signatures, labels and folders by
// the sender's ids; the receiver maps every one of them to its own.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/internal/sysproxy"
	"github.com/zalando/go-keyring"
)

// deviceIconMax is the largest uploaded account icon handed over; a larger
// one (up to AccountIconMax) stays behind.
const deviceIconMax = 1 << 20

// phoneMonths is the most mail a phone keeps of each account.
const phoneMonths = 6

// Tests replace them.
var (
	onPhone        = runtime.GOOS == "ios"
	deviceLoopback = sysproxy.OnThisComputer // a host only this device reaches
)

// devicePayload is what the sender hands over. A field this build does not
// know is ignored, and one it misses is empty; a change neither can live
// with is a new deviceTransferVersion.
type devicePayload struct {
	From           string                     `json:"from"`
	Accounts       []deviceAccount            `json:"accounts"`
	Folders        []deviceFolder             `json:"folders,omitempty"`
	Signatures     []deviceSignature          `json:"signatures,omitempty"`
	Labels         []deviceLabel              `json:"labels,omitempty"`
	Views          []deviceView               `json:"views,omitempty"`
	Settings       map[string]json.RawMessage `json:"settings,omitempty"` // of deviceSettingNames, and the proxy's
	ProxyPassword  string                     `json:"proxy_password,omitempty"`
	TrustedSenders []string                   `json:"trusted_senders,omitempty"`
	BlockedSenders []string                   `json:"blocked_senders,omitempty"`
	AppleRelay     string                     `json:"apple_relay,omitempty"` // how its mailbox shows
	SimpleLogin    *deviceSimpleLogin         `json:"simplelogin,omitempty"`
	Push           *PushRelay                 `json:"push,omitempty"`
	Archive        *deviceArchive             `json:"archive,omitempty"`
	Wit            *deviceWit                 `json:"wit,omitempty"`
	Sync           *deviceSync                `json:"sync,omitempty"`
}

// deviceAccount is an account and its credentials. One with a Problem has
// only its address, name and host.
type deviceAccount struct {
	ID      int64           `json:"id"`
	Account ExportedAccount `json:"account"` // its Signature is SignatureID's
	Problem string          `json:"problem,omitempty"`

	Secret       string `json:"secret,omitempty"`        // the password, the API token or the refresh token
	SendPassword string `json:"send_password,omitempty"` // the sending server's own
	ClientSecret string `json:"client_secret,omitempty"` // the user's own OAuth client's

	Parent        int64            `json:"parent,omitempty"`
	SignatureID   int64            `json:"signature_id,omitempty"`
	Icon          string           `json:"icon,omitempty"`
	IconImage     []byte           `json:"icon_image,omitempty"`
	ComposeFormat string           `json:"compose_format,omitempty"`
	Muted         bool             `json:"muted,omitempty"` // no notification for its new mail
	Identities    []deviceIdentity `json:"identities,omitempty"`
}

type deviceIdentity struct {
	Name        string `json:"name,omitempty"`
	Email       string `json:"email"`
	ReplyTo     string `json:"reply_to,omitempty"`
	SignatureID int64  `json:"signature_id,omitempty"`
	IsDefault   bool   `json:"is_default,omitempty"`
	Mailbox     string `json:"mailbox,omitempty"`
}

// deviceFolder is a folder something else refers to: a view's condition, or
// the role the user gave it.
type deviceFolder struct {
	ID        int64  `json:"id"`
	AccountID int64  `json:"account_id"`
	Ref       string `json:"ref,omitempty"` // server_ref; "" a local one, known by its name
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	Override  string `json:"role_override,omitempty"`
	Delim     string `json:"delim,omitempty"`
}

type deviceSignature struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	HTML string `json:"html"` // its images as data: URLs
}

type deviceLabel struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color"`
	Icon        string `json:"icon"`
	Builtin     bool   `json:"builtin,omitempty"`
}

type deviceView struct {
	Name string       `json:"name"`
	Icon string       `json:"icon"`
	Doc  SavedViewDoc `json:"doc"`
}

type deviceSimpleLogin struct {
	BaseURL string `json:"base_url"`
	Key     string `json:"key"`
	Mailbox string `json:"mailbox,omitempty"`
}

// deviceArchive is the user's mail archive (ADR 0075).
type deviceArchive struct {
	URL string `json:"url"`
	Key string `json:"key"`
}

// deviceSync lets the other device into the Godwit account (ADR 0078): a key of
// its own, good once and for a quarter of an hour.
type deviceSync struct {
	URL string `json:"url"`
	Key string `json:"key"`
}

func (a deviceArchive) server() ArchiveServer { return ArchiveServer{URL: a.URL, Key: a.Key} }

// deviceSettingNames are the settings a phone takes over: how mail is read,
// written, announced and loaded. The rest are the computer's own (its
// windows, its Local API, its models, agents and plugins). The proxy goes
// apart (deviceProxyNames): only the user's own, and only if a phone reaches it.
var (
	deviceSettingNames = []string{"UILanguage", "ReadingLanguage", "ThreadView", "ThreadCollapse", "ThreadCollapseThreshold", "CollapseQuotes",
		"LabelDisplay", "ListRowOrder", "NotifyNewMail", "NotifyPreview", "RemoteImages", "ImageRetentionDays", "Gravatar", "Favicons", "BIMI",
		"SecurityWarnings", "VerifiedBadge", "SignatureDelimiter", "ComposeFormat", "ReplyInKind",
		"NoTranslate", "TranslateTo", "TranslateMode"}
	deviceProxyNames = []string{"ProxyMode", "ProxyURL", "ProxyBypass", "ProxyUser"}
)

// portableSetting is the value of a setting as another device takes it: an AI
// feature that runs unasked is only ever turned on by hand (ADR 0010), so mail
// translated as it opens is offered there.
func portableSetting(name string, v json.RawMessage) json.RawMessage {
	if name == "TranslateMode" && string(v) == `"`+TranslateAuto+`"` {
		return json.RawMessage(`"` + TranslateOffer + `"`)
	}
	return v
}

// redact has Redact hide every secret of p.
func (p *devicePayload) redact() {
	add := func(v ...string) {
		for _, s := range v {
			if s != "" {
				keychainValues.Add(s)
			}
		}
	}
	for _, a := range p.Accounts {
		add(a.Secret, a.SendPassword, a.ClientSecret)
	}
	add(p.ProxyPassword)
	if p.SimpleLogin != nil {
		add(p.SimpleLogin.Key)
	}
	if p.Push != nil {
		add(p.Push.Key)
	}
	if p.Archive != nil {
		add(p.Archive.Key)
	}
	if p.Wit != nil {
		add(p.Wit.Key)
	}
	if p.Sync != nil {
		add(p.Sync.Key)
	}
}

// folderIDs are the folder ids doc's conditions name, their groups included.
func folderIDs(doc SavedViewDoc) []int64 {
	var out []int64
	mapViewDoc(doc, nil, func(id int64) (int64, bool) { out = append(out, id); return id, true }, nil)
	return out
}

// mapViewDoc is doc with its account, folder ids and label slugs replaced;
// ok is false when one has no counterpart. A nil function keeps them.
func mapViewDoc(doc SavedViewDoc, account, folder func(int64) (int64, bool), label func(string) (string, bool)) (SavedViewDoc, bool) {
	ok := true
	if doc.Account != 0 && account != nil {
		doc.Account, ok = account(doc.Account)
	}
	var conds func([]RuleCondition) []RuleCondition
	conds = func(in []RuleCondition) []RuleCondition {
		out := slices.Clone(in)
		for i := range out {
			c := &out[i]
			if c.Group != nil {
				c.Group = conds(c.Group)
				continue
			}
			found := true
			switch {
			case c.Field == FieldFolder && folder != nil:
				if id, err := strconv.ParseInt(c.Value, 10, 64); err == nil { // else a role
					id, found = folder(id)
					c.Value = strconv.FormatInt(id, 10)
				}
			case c.Field == FieldLabel && label != nil:
				c.Value, found = label(c.Value)
			}
			ok = ok && found
		}
		return out
	}
	doc.Conditions = conds(doc.Conditions)
	doc.Groups = slices.Clone(doc.Groups)
	for i := range doc.Groups {
		doc.Groups[i].Conditions = conds(doc.Groups[i].Conditions)
	}
	return doc, ok
}

// portableSignature is a stored signature with its images inside it.
func (s *Service) portableSignature(ctx context.Context, html string) (string, error) {
	rest, ok := strings.CutPrefix(html, SignatureHTMLPrefix)
	if !ok {
		return html, nil
	}
	rest, err := s.InlineSignatureImages(ctx, rest)
	return SignatureHTMLPrefix + rest, err
}

// gatherDevicePayload is what this device hands over now, and its accounts
// as the user is shown them. Local archives stay: their mail is only here.
func (s *Service) gatherDevicePayload(ctx context.Context) (devicePayload, []DeviceTransferAccount, error) {
	p := devicePayload{From: deviceHostname()}
	shown := []DeviceTransferAccount{}
	fail := func(err error) (devicePayload, []DeviceTransferAccount, error) { return devicePayload{}, nil, err }

	st, err := s.storedSettings(ctx)
	if err != nil {
		return fail(err)
	}
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		return fail(err)
	}
	routes, err := s.deviceRoutes(ctx)
	if err != nil {
		return fail(err)
	}
	ids, err := s.ListIdentities(ctx, 0)
	if err != nil {
		return fail(err)
	}
	for _, acc := range accs {
		if acc.Kind == KindLocalArchive {
			continue
		}
		da, err := s.gatherDeviceAccount(ctx, acc, routes[acc.ID])
		if err != nil {
			return fail(err)
		}
		if da.Problem == "" {
			da.Muted = st.NotifyNewMailDisabledAccounts[acc.ID]
			for _, i := range ids {
				if i.AccountID == acc.ID {
					da.Identities = append(da.Identities, deviceIdentity{Name: i.Name, Email: i.Email, ReplyTo: i.ReplyTo, SignatureID: i.SignatureID, IsDefault: i.IsDefault, Mailbox: i.Mailbox})
				}
			}
		}
		p.Accounts = append(p.Accounts, da)
		shown = append(shown, da.shown(acc.ID))
	}

	sigs, err := s.ListSignatures(ctx)
	if err != nil {
		return fail(err)
	}
	for _, sig := range sigs {
		html, err := s.portableSignature(ctx, sig.HTML)
		if err != nil {
			return fail(err)
		}
		p.Signatures = append(p.Signatures, deviceSignature{ID: sig.ID, Name: sig.Name, HTML: html})
	}
	labels, err := s.listLabels(ctx)
	if err != nil {
		return fail(err)
	}
	for _, l := range labels {
		p.Labels = append(p.Labels, deviceLabel{Slug: l.Slug, Name: l.Name, Description: l.Description, Color: l.Color, Icon: l.Icon, Builtin: l.Builtin})
	}
	views, err := s.savedViews(ctx, "")
	if err != nil {
		return fail(err)
	}
	var named []int64
	for _, v := range views {
		p.Views = append(p.Views, deviceView{Name: v.Name, Icon: v.Icon, Doc: v.Doc})
		named = append(named, folderIDs(v.Doc)...)
	}
	rows, err := s.db.Query(ctx, `SELECT id, account_id, server_ref, name, role, role_override, delim FROM folders
		WHERE (role_override != '' OR id IN (SELECT value FROM json_each(?))) AND account_id IN (SELECT id FROM accounts WHERE kind != ?) ORDER BY id`, intList(named), KindLocalArchive)
	if err != nil {
		return fail(err)
	}
	for _, r := range rows.Values {
		p.Folders = append(p.Folders, deviceFolder{ID: store.Int(r[0]), AccountID: store.Int(r[1]), Ref: store.Str(r[2]), Name: store.Str(r[3]),
			Role: store.Str(r[4]), Override: store.Str(r[5]), Delim: store.Str(r[6])})
	}

	all, err := settingsMap(st)
	if err != nil {
		return fail(err)
	}
	p.Settings = map[string]json.RawMessage{}
	take := func(names []string) {
		for _, n := range names {
			p.Settings[n] = portableSetting(n, all[n])
		}
	}
	take(deviceSettingNames)
	if u, err := ParseProxyURL(st.ProxyURL); err == nil && st.ProxyMode == ProxyCustom && !deviceLoopback(u.Hostname()) {
		take(deviceProxyNames)
		if st.ProxyPasswordSet {
			if p.ProxyPassword, err = keychainGet(s.proxyKeyringUser()); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				return fail(err)
			}
		}
	}
	if p.TrustedSenders, err = s.readList(ctx, trustedSenders); err != nil {
		return fail(err)
	}
	if p.BlockedSenders, err = s.readList(ctx, blockedSenders); err != nil {
		return fail(err)
	}
	if p.AppleRelay, err = s.appleRelayMode(ctx); err != nil {
		return fail(err)
	}
	sl, err := s.simpleLoginRow(ctx)
	if err != nil {
		return fail(err)
	}
	if u, err := url.Parse(sl.BaseURL); err == nil && sl.Enabled && sl.KeySet && !deviceLoopback(u.Hostname()) {
		switch key, err := keychainGet(s.simpleLoginKeyUser()); {
		case err == nil:
			p.SimpleLogin = &deviceSimpleLogin{BaseURL: sl.BaseURL, Key: key, Mailbox: sl.Mailbox}
		case !errors.Is(err, keyring.ErrNotFound):
			return fail(err)
		}
	}
	push, err := s.pushRelay(ctx)
	if err != nil {
		return fail(err)
	}
	if push != (PushRelay{}) {
		p.Push = &push
	}
	archive, err := s.archiveServer(ctx)
	if err != nil {
		return fail(err)
	}
	if u, err := url.Parse(archive.URL); err == nil && archive.KeySet && !deviceLoopback(u.Hostname()) {
		p.Archive = &deviceArchive{URL: archive.URL, Key: archive.Key}
	}
	if p.Wit, err = s.gatherWit(ctx, st, p.Accounts); err != nil {
		return fail(err)
	}
	return p, shown, nil
}

// settingsMap is st by field name.
func settingsMap(st Settings) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	return m, json.Unmarshal(b, &m)
}

// gatherDeviceAccount is acc as another device adds it, by its route when it
// has one.
func (s *Service) gatherDeviceAccount(ctx context.Context, acc Account, route *DeviceRoute) (deviceAccount, error) {
	da := deviceAccount{ID: acc.ID, Account: exportedAccount(acc)}
	ea := &da.Account
	if route != nil {
		*ea = route.apply(*ea)
	}
	// Only what the user is shown: an account that cannot work there leaves
	// neither its settings nor its credentials.
	problem := func(why string) (deviceAccount, error) {
		return deviceAccount{ID: acc.ID, Problem: why, Account: ExportedAccount{Email: acc.Email, Name: acc.Name, Receiving: ExportedServer{Host: ea.Receiving.Host}}}, nil
	}
	if deviceLoopback(ea.Receiving.Host) || !sendsViaReceiving(ea.Receiving.Protocol) && !ea.ReceiveOnly && deviceLoopback(ea.Sending.Host) {
		return problem(DeviceProblemLoopback)
	}
	read := func(user string, optional bool) (string, bool) {
		v, err := keychainGet(user)
		if err != nil && !(optional && errors.Is(err, keyring.ErrNotFound)) {
			slog.Warn("device transfer: credentials not read", "account", acc.ID, "err", err)
			return "", false
		}
		return v, true
	}
	ok := true
	if route != nil && route.PasswordSet {
		da.Secret, ok = read(s.routeUser(acc.ID), false) // the sending server takes it too
	} else {
		if da.Secret, ok = read(s.keyringUser(acc.ID), false); ok {
			da.SendPassword, ok = read(s.sendUser(acc.ID), true)
		}
	}
	if ok && acc.OAuthClientID != "" {
		da.ClientSecret, ok = read(s.oauthClientUser(acc.ID), false)
	}
	if !ok || da.Secret == "" {
		return problem(DeviceProblemCredentials)
	}
	da.Parent, da.SignatureID, da.ComposeFormat = acc.ParentID, acc.SignatureID, acc.ComposeFormat
	if !strings.HasPrefix(acc.Icon, "image:") {
		da.Icon = acc.Icon
	} else if img, err := s.AccountIcon(ctx, acc.ID); err == nil && len(img.Data) <= deviceIconMax {
		da.IconImage = img.Data
	} else if err != nil && !errors.Is(err, ErrAccountNotFound) {
		return deviceAccount{}, err
	}
	return da, nil
}

// shown is a as the user reads it; id is the account's on this device.
func (a deviceAccount) shown(id int64) DeviceTransferAccount {
	out := DeviceTransferAccount{AccountID: id, Email: a.Account.Email, Name: a.Account.Name, Host: a.Account.Receiving.Host, Problem: a.Problem}
	if h := a.Account.Sending.Host; h != out.Host && !a.Account.ReceiveOnly {
		out.SendHost = h
	}
	return out
}

// fitDevicePayload checks p's shared parts and leaves in it only those this
// device takes over, so that the user is shown all that ApplyDeviceTransfer
// does, and nothing is refused halfway. lowered is DeviceTransferPreview's.
func (s *Service) fitDevicePayload(ctx context.Context, p *devicePayload) (lowered []string, err error) {
	bad := func(err error) error { return fmt.Errorf("%w: %w", ErrDeviceTransferVersion, err) }
	fresh, err := s.noAccounts(ctx)
	if err != nil {
		return nil, err
	}
	if !fresh { // it keeps its own
		p.Settings, p.ProxyPassword, p.TrustedSenders, p.BlockedSenders, p.AppleRelay = nil, "", nil, nil, ""
	}
	if string(p.Settings["ProxyMode"]) != `"`+ProxyCustom+`"` { // only the user's own proxy is handed over
		for _, n := range deviceProxyNames {
			delete(p.Settings, n)
		}
		p.ProxyPassword = ""
	}
	cur, next, err := s.deviceSettings(ctx, *p)
	if err != nil {
		return nil, bad(err)
	}
	if err := next.validate(cur.MaskRules); err != nil {
		return nil, bad(err)
	}
	if cur.SecurityWarnings && !next.SecurityWarnings {
		lowered = append(lowered, "SecurityWarnings")
	}
	images := []string{"ask", "trusted"} // then "auto", or ""
	if was, is := slices.Index(images, cur.RemoteImages), slices.Index(images, next.RemoteImages); was >= 0 && (is < 0 || is > was) {
		lowered = append(lowered, "RemoteImages")
	}
	if p.AppleRelay != "" {
		if p.AppleRelay, err = cleanMailbox(p.AppleRelay); err != nil {
			return nil, bad(err)
		}
	}
	if sl := p.SimpleLogin; sl != nil {
		if sl.BaseURL, err = cleanSimpleLoginURL(sl.BaseURL); err != nil {
			return nil, bad(err)
		}
		if sl.Mailbox != "" {
			if sl.Mailbox, err = cleanMailbox(sl.Mailbox); err != nil {
				return nil, bad(err)
			}
		}
		if row, err := s.simpleLoginRow(ctx); err != nil {
			return nil, err
		} else if row.KeySet || sl.Key == "" {
			p.SimpleLogin = nil
		}
	}
	if p.Push != nil {
		if *p.Push, err = cleanPushRelay(*p.Push); err != nil {
			return nil, bad(err)
		}
		if have, err := s.pushRelay(ctx); err != nil {
			return nil, err
		} else if have == *p.Push {
			p.Push = nil
		}
	}
	if p.Archive != nil {
		a, err := cleanArchiveServer(p.Archive.server())
		if err != nil {
			return nil, bad(err)
		}
		p.Archive.URL, p.Archive.Key = a.URL, a.Key
		if have, err := s.archiveServer(ctx); err != nil {
			return nil, err
		} else if have == a {
			p.Archive = nil
		}
	}
	if p.Wit != nil {
		var less []string
		if p.Wit, less, err = s.fitWit(ctx, p.Wit); err != nil {
			return nil, bad(err)
		}
		lowered = append(lowered, less...)
	}
	if p.Sync != nil {
		if p.Sync.URL, err = cleanArchiveURL(p.Sync.URL); err != nil {
			return nil, bad(err)
		}
		if _, err := parseJoinKey(p.Sync.Key); err != nil {
			return nil, bad(err)
		}
		if cfg, _, _, err := s.syncIdentity(); err == nil && cfg.URL == p.Sync.URL { // in it already
			p.Sync = nil
		}
	}
	return lowered, nil
}

// noAccounts is whether the device has none. A local archive counts: its
// mail has labels.
func (s *Service) noAccounts(ctx context.Context) (bool, error) {
	rows, err := s.db.Query(ctx, "SELECT 1 FROM accounts LIMIT 1")
	if err != nil {
		return false, err
	}
	return len(rows.Values) == 0, nil
}

// proxyHost is where p's proxy is, "" for none.
func (p *devicePayload) proxyHost() string {
	var raw string
	if json.Unmarshal(p.Settings["ProxyURL"], &raw) != nil {
		return ""
	}
	return urlHost(raw)
}

// urlHost is the host of raw, with its port if it names one.
func urlHost(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}

// previewDevicePayload is r as the user is shown it before they accept.
func (s *Service) previewDevicePayload(ctx context.Context, r *receivedTransfer, lowered []string) (DeviceTransferPreview, error) {
	have, _, err := s.existingAccountProtocols(ctx)
	if err != nil {
		return DeviceTransferPreview{}, err
	}
	p := r.payload
	out := DeviceTransferPreview{ID: r.id, From: cleanDeviceName(p.From), Accounts: []DeviceTransferAccount{},
		Signatures: len(p.Signatures), Views: len(p.Views), Labels: len(p.Labels), ProxyHost: p.proxyHost(), Lowered: lowered}
	if p.SimpleLogin != nil {
		out.SimpleLoginHost = urlHost(p.SimpleLogin.BaseURL)
	}
	if p.Push != nil {
		cur, err := s.pushRelay(ctx)
		if err != nil {
			return DeviceTransferPreview{}, err
		}
		out.PushHost, out.PushReplaces = urlHost(p.Push.URL), urlHost(cur.URL)
	}
	if p.Archive != nil {
		cur, err := s.archiveServer(ctx)
		if err != nil {
			return DeviceTransferPreview{}, err
		}
		out.ArchiveHost, out.ArchiveReplaces = urlHost(p.Archive.URL), urlHost(cur.URL)
	}
	if p.Wit != nil {
		cur, err := s.witStored(ctx)
		if err != nil {
			return DeviceTransferPreview{}, err
		}
		out.WitHost, out.WitReplaces = urlHost(p.Wit.URL), urlHost(cur.URL)
		out.WitInstructions, out.WitSkills = p.Wit.Instructions != "", len(p.Wit.Skills)
	}
	if p.Sync != nil {
		out.SyncHost = urlHost(p.Sync.URL)
		if cfg, _, _, err := s.syncIdentity(); err == nil {
			out.SyncReplaces = urlHost(cfg.URL)
		}
	}
	for _, a := range p.Accounts {
		acc := a.shown(0)
		_, acc.Exists = have[emailKey(a.Account.Email)]
		out.Accounts = append(out.Accounts, acc)
	}
	return out, nil
}

// emailKey is an account's address as existingAccountProtocols keys it.
func emailKey(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

var (
	errDeviceLoopback    = errors.New("the account's server is only on the other device")
	errDeviceCredentials = errors.New("the account's credentials could not be read on the other device")
)

// ApplyDeviceTransfer adds the accounts of emails and the settings of the
// transfer id. One account's failure does not stop the others: Failed says
// why, in English. No server is asked, so an account whose server is out of
// reach now is added all the same and connects later. An address this device
// has already is skipped. A device with no account yet takes over the other
// one's labels, views and settings; one that has accounts keeps its own and
// only gets the labels, views and SimpleLogin it does not have. The other
// one's push relay, mail archive and Wit server replace this one's, and what
// Wit follows there (deviceWit) comes with its server. When any of what accounts share
// cannot be saved, no account is added and the settings are as they were.
// An id that is gone (ten minutes after ReceiveDeviceTransfer, or once
// everything asked for was added) is ErrDeviceTransferCode.
func (s *Service) ApplyDeviceTransfer(ctx context.Context, id string, emails []string) (DeviceTransferResult, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return DeviceTransferResult{}, err
	}
	defer end()
	d := &s.devices
	d.applyMu.Lock()
	defer d.applyMu.Unlock()
	d.mu.Lock()
	r := d.received
	d.mu.Unlock()
	if r == nil || r.id != id {
		return DeviceTransferResult{}, ErrDeviceTransferCode
	}
	if err := s.KeychainStatus(ctx); err != nil {
		return DeviceTransferResult{}, err
	}
	p := r.payload
	res := DeviceTransferResult{Added: []Account{}, Skipped: []string{}, Failed: []DeviceTransferFailure{}}
	have, _, err := s.existingAccountProtocols(ctx)
	if err != nil {
		return res, err
	}
	want := map[string]bool{}
	for _, e := range emails {
		want[emailKey(e)] = true
	}
	fresh, err := s.noAccounts(ctx)
	if err != nil {
		return res, err
	}
	var chosen []deviceAccount
	hosts := []string{}
	for _, a := range p.Accounts { // in the user's order
		key := emailKey(a.Account.Email)
		if !want[key] {
			continue
		}
		delete(want, key)
		if _, ok := have[key]; ok {
			res.Skipped = append(res.Skipped, a.Account.Email)
			continue
		}
		if code, err := a.clean(); err != nil {
			res.Failed = append(res.Failed, DeviceTransferFailure{a.Account.Email, code, err.Error()})
			continue
		}
		chosen = append(chosen, a)
		hosts = append(hosts, a.Account.Receiving.Host, a.Account.Sending.Host)
	}
	for _, e := range emails {
		if want[emailKey(e)] {
			delete(want, emailKey(e))
			res.Failed = append(res.Failed, DeviceTransferFailure{Email: e, Error: ErrAccountNotFound.Error()})
		}
	}
	if p.SimpleLogin != nil {
		hosts = append(hosts, urlHost(p.SimpleLogin.BaseURL))
	}
	if h := p.proxyHost(); h != "" {
		hosts = append(hosts, h)
	}
	if p.Push != nil {
		hosts = append(hosts, p.Push.URL)
	}
	if p.Archive != nil {
		hosts = append(hosts, p.Archive.URL)
	}
	if p.Wit != nil {
		hosts = append(hosts, p.Wit.URL)
	}
	if p.Sync != nil {
		hosts = append(hosts, p.Sync.URL)
	}
	slices.Sort(hosts)
	// From now on this device signs in to them by itself (ADR 0003).
	if err := s.auditAPI(ctx, "ApplyDeviceTransfer", 0, slices.Compact(hosts)...); err != nil {
		return res, err
	}
	// Everything below is local and short: a caller that goes, as an app sent
	// to the background does, must not leave half of it.
	ctx = context.WithoutCancel(ctx)

	m := deviceMap{s: s, fresh: fresh, accounts: map[int64]int64{}, folders: map[int64]int64{}, signatures: map[int64]int64{}, labels: map[string]string{}}
	if err := m.shared(ctx, p, chosen); err != nil {
		return res, err
	}
	var added []int64
	for _, a := range chosen {
		aid, err := m.add(ctx, p, a)
		if err != nil {
			slog.Warn("device transfer: account not added", "err", s.Redact(err.Error()))
			f := DeviceTransferFailure{Email: a.Account.Email, Error: s.Redact(err.Error())}
			if errors.Is(err, ErrKeychainUnavailable) {
				f.Code = DeviceFailureKeychain
			}
			res.Failed = append(res.Failed, f)
			continue
		}
		added = append(added, aid)
	}
	err = m.link(ctx, p, added)
	s.accountsChanged(0)
	for _, t := range []string{events.IdentitiesChanged, events.SignaturesChanged, events.FoldersChanged, events.LabelsChanged} {
		s.bus.Publish(events.Event{Type: t})
	}
	for _, aid := range added {
		s.startWorker(aid)
	}
	if err != nil {
		return res, err
	}
	for _, aid := range added {
		acc, err := s.account(ctx, aid)
		if err != nil {
			return res, err
		}
		res.Added = append(res.Added, acc)
	}
	if p.Sync != nil { // last: what the account has is matched with what was just added
		res.SyncJoined, res.SyncProblem = s.joinFromTransfer(ctx, *p.Sync, r.name)
	}
	if len(res.Failed) == 0 {
		s.forgetReceived(r)
	}
	return res, nil
}

// clean checks a, as an import does, and fits it to this device. code is
// DeviceTransferFailure's.
func (a *deviceAccount) clean() (code string, err error) {
	if a.Problem != DeviceProblemLoopback && (a.Problem != "" || a.Secret == "") {
		return DeviceProblemCredentials, errDeviceCredentials
	}
	if h := a.Account; a.Problem != "" || deviceLoopback(h.Receiving.Host) || !h.ReceiveOnly && deviceLoopback(h.Sending.Host) {
		return DeviceProblemLoopback, errDeviceLoopback
	}
	ea, _, err := cleanExportedAccount(a.Account)
	if err != nil {
		return DeviceFailureSettings, err
	}
	if onPhone {
		ea.Sync = phoneRange(ea.Sync)
	}
	a.Account = ea
	return "", nil
}

// phoneRange is r, or the last phoneMonths months when r may reach further
// back. A count may: the newest 2000 messages of a quiet folder go back years.
func phoneRange(r ExportedSyncRange) ExportedSyncRange {
	if r.Limit == 0 && r.Months > 0 && r.Months <= phoneMonths {
		return r
	}
	return ExportedSyncRange{Months: phoneMonths}
}

// deviceMap applies a payload: what the sender's ids are here.
type deviceMap struct {
	s                             *Service
	fresh                         bool // the device had no account
	accounts, folders, signatures map[int64]int64
	labels                        map[string]string // slugs
}

// shared adds what accounts share, before them: settings, SimpleLogin, the
// push relay, the archive, Wit, signatures and labels. When it fails, the
// settings and the four services are as they were.
func (m *deviceMap) shared(ctx context.Context, p devicePayload, chosen []deviceAccount) (err error) {
	s := m.s
	undo, err := s.keepShared(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, undo())
		}
	}()
	if m.fresh {
		if err := m.settings(ctx, p); err != nil {
			return err
		}
	}
	if p.SimpleLogin != nil {
		if err := s.adoptSimpleLogin(ctx, *p.SimpleLogin); err != nil {
			return err
		}
	}
	if p.Push != nil {
		if err := s.savePushRelay(ctx, *p.Push); err != nil {
			return err
		}
	}
	if p.Archive != nil {
		if err := s.saveArchiveServer(ctx, p.Archive.server()); err != nil {
			return err
		}
	}
	if p.Wit != nil {
		if err := s.adoptWit(ctx, *p.Wit); err != nil {
			return err
		}
	}
	if err := m.addSignatures(ctx, p, chosen); err != nil {
		return err
	}
	if err := m.addLabels(ctx, p.Labels); err != nil {
		return err
	}
	if p.SimpleLogin != nil {
		s.readSimpleLogin()
	}
	return nil
}

// keepShared remembers the settings, SimpleLogin, the push relay, the archive
// and Wit, with their secrets. undo puts them back.
func (s *Service) keepShared(ctx context.Context) (undo func() error, err error) {
	st, err := s.storedSettings(ctx)
	if err != nil {
		return nil, err
	}
	const keys = "(?, ?, 'apple_relay', 'simplelogin', 'push_relay', 'archive_server', 'wit_server', '" + witInstructionsRow + "')"
	rows, err := s.db.Query(ctx, "SELECT key, value FROM settings WHERE key IN "+keys, trustedSenders, blockedSenders)
	if err != nil {
		return nil, err
	}
	secrets := map[string]string{} // "" is none
	for _, user := range []string{s.proxyKeyringUser(), s.simpleLoginKeyUser(), s.pushRelayUser(), s.archiveUser(), s.witUser()} {
		if secrets[user], err = keychainGet(user); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return nil, err
		}
	}
	return func() error {
		st.ProxyPassword = secrets[s.proxyKeyringUser()]
		_, err := s.SetSettings(ctx, st)
		s.sl.mu.Lock()
		defer s.sl.mu.Unlock()
		s.devices.routeMu.Lock()
		defer s.devices.routeMu.Unlock()
		stmts := []sqlite.Statement{{SQL: "DELETE FROM settings WHERE key IN " + keys, Args: []any{trustedSenders, blockedSenders}}}
		for _, r := range rows.Values {
			stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO settings(key, value) VALUES (?, ?)", Args: r})
		}
		_, terr := s.db.Transaction(ctx, stmts)
		err = errors.Join(err, terr)
		for user, secret := range secrets {
			if secret == "" {
				err = errors.Join(err, deleteSecret(user))
			} else {
				err = errors.Join(err, keychainSet(user, secret))
			}
		}
		s.publishSimpleLogin()
		return errors.Join(err, s.restoreWit(ctx))
	}, nil
}

// deviceSettings are the device's settings now, and with p's.
func (s *Service) deviceSettings(ctx context.Context, p devicePayload) (cur, next Settings, err error) {
	if cur, err = s.storedSettings(ctx); err != nil {
		return cur, next, err
	}
	if next, err = mergeSettings(cur, p.Settings, slices.Concat(deviceSettingNames, deviceProxyNames)); err != nil {
		return cur, next, err
	}
	if p.Settings["ProxyURL"] != nil { // never this device's password to the other one's proxy
		next.ProxyPassword, next.ProxyPasswordSet = p.ProxyPassword, p.ProxyPassword != ""
	}
	return cur, next, nil
}

// mergeSettings is cur with the settings of names that from holds.
func mergeSettings(cur Settings, from map[string]json.RawMessage, names []string) (Settings, error) {
	all, err := settingsMap(cur)
	if err != nil {
		return cur, err
	}
	for _, n := range names {
		if v, ok := from[n]; ok {
			all[n] = portableSetting(n, v)
		}
	}
	b, err := json.Marshal(all)
	if err != nil {
		return cur, err
	}
	next := cur
	// Else Unmarshal writes into cur's own lists.
	next.NoTranslate, next.MaskAllow, next.MaskRules, next.MaskWords = nil, nil, nil, nil
	if err := json.Unmarshal(b, &next); err != nil {
		return cur, fmt.Errorf("settings of the other device: %w", err)
	}
	return next, nil
}

func (m *deviceMap) settings(ctx context.Context, p devicePayload) error {
	s := m.s
	_, next, err := s.deviceSettings(ctx, p)
	if err != nil {
		return err
	}
	if _, err := s.SetSettings(ctx, next); err != nil {
		return err
	}
	for key, l := range map[string][]string{trustedSenders: p.TrustedSenders, blockedSenders: p.BlockedSenders} {
		if len(l) > 0 {
			if err := s.writeList(ctx, key, l[:min(len(l), maxTrustedSenders)]); err != nil {
				return err
			}
		}
	}
	if p.AppleRelay != "" {
		_, err = s.SetAppleRelayMailbox(ctx, p.AppleRelay)
	}
	return err
}

// adoptSimpleLogin turns the integration on with another device's key,
// unless this one has it already.
func (s *Service) adoptSimpleLogin(ctx context.Context, in deviceSimpleLogin) error {
	s.sl.mu.Lock()
	defer s.sl.mu.Unlock()
	r, err := s.simpleLoginRow(ctx)
	if err != nil || r.KeySet {
		return err
	}
	err = s.writeSecret(s.simpleLoginKeyUser(), in.Key, false, func() error {
		return s.exec(ctx, simpleLoginRowStmt(simpleLoginRow{Enabled: true, BaseURL: in.BaseURL, KeySet: true, Mailbox: in.Mailbox}))
	})
	if err == nil {
		s.publishSimpleLogin()
	}
	return err
}

// readSimpleLogin reads the mailboxes and aliases in the background. When it
// fails, the hourly refresh does.
func (s *Service) readSimpleLogin() {
	bg, end, err := s.begin(context.Background(), 0)
	if err != nil {
		return // closing: the next start refreshes
	}
	go func() {
		defer end()
		if err := s.refreshSimpleLogin(bg); err != nil && bg.Err() == nil {
			slog.Warn("simplelogin: refresh failed", "err", s.Redact(err.Error()))
		}
	}()
}

// addSignatures adds the signatures, one the device has already (the same
// name and text) kept as it is. A device with accounts gets only those the
// chosen ones use.
func (m *deviceMap) addSignatures(ctx context.Context, p devicePayload, chosen []deviceAccount) error {
	s := m.s
	used := map[int64]bool{}
	for _, a := range chosen {
		used[a.SignatureID] = true
		for _, i := range a.Identities {
			used[i.SignatureID] = true
		}
	}
	s.sigMu.Lock()
	defer s.sigMu.Unlock()
	have, err := s.ListSignatures(ctx)
	if err != nil {
		return err
	}
	type key struct{ name, html string }
	known := map[key]int64{}
	for _, sig := range have {
		html, err := s.portableSignature(ctx, sig.HTML)
		if err != nil {
			return err
		}
		known[key{sig.Name, html}] = sig.ID
	}
	rows, err := s.db.Query(ctx, `SELECT max(COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'signatures'), 0),
		COALESCE((SELECT max(id) FROM signatures), 0)) + 1`)
	if err != nil {
		return err
	}
	next := store.Int(rows.Values[0][0])
	var stmts []sqlite.Statement
	for _, sig := range p.Signatures {
		if !m.fresh && !used[sig.ID] {
			continue
		}
		if id, ok := known[key{sig.Name, sig.HTML}]; ok {
			m.signatures[sig.ID] = id
			continue
		}
		name, err := cleanSignatureName(sig.Name)
		if err != nil {
			name = "Signature"
		}
		w, err := s.signatureWrite(ctx, next, sig.HTML)
		if err != nil { // an image this build does not take: the accounts write without it
			slog.Warn("device transfer: signature not added", "err", err)
			continue
		}
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO signatures(id, name) VALUES (?, ?)", Args: []any{next, name}})
		stmts = append(stmts, w...)
		m.signatures[sig.ID] = next
		next++
	}
	if len(stmts) == 0 {
		return nil
	}
	_, err = s.db.Transaction(ctx, stmts)
	return err
}

// sharedSlug is whether slug is the same on every device: a built-in
// label's, or one a server keyword named (ADR 0035). CreateLabel's own come
// from the row's id and mean another label elsewhere (localSlug).
func sharedSlug(slug string) bool { return !localSlug.MatchString(slug) }

// addLabels makes the device's labels the other's when it is fresh, else
// adds those it does not have.
func (m *deviceMap) addLabels(ctx context.Context, labels []deviceLabel) error {
	s := m.s
	s.labelsMu.Lock()
	defer s.labelsMu.Unlock()
	if m.fresh { // no mail yet, so nothing wears one; the built-in ones the user deleted go too
		if _, err := s.db.Transaction(ctx, []sqlite.Statement{
			{SQL: "DELETE FROM labels"},
			{SQL: "INSERT OR IGNORE INTO meta(key, value) VALUES ('labels_seeded', '1')"},
		}); err != nil {
			return err
		}
	}
	rows, err := s.db.Query(ctx, "SELECT slug, name FROM labels")
	if err != nil {
		return err
	}
	byName, slugs := map[string]string{}, map[string]bool{}
	fold := func(name string) string { return strings.ToLower(strings.TrimSpace(name)) }
	for _, r := range rows.Values {
		byName[fold(store.Str(r[1]))], slugs[store.Str(r[0])] = store.Str(r[0]), true
	}
	for _, l := range labels {
		if sharedSlug(l.Slug) && slugs[l.Slug] {
			m.labels[l.Slug] = l.Slug
			continue
		}
		if slug, ok := byName[fold(l.Name)]; ok {
			m.labels[l.Slug] = slug
			continue
		}
		in, err := s.cleanLabel(ctx, LabelInput{Name: l.Name, Description: l.Description, Color: l.Color, Icon: l.Icon}, 0)
		if err != nil {
			slog.Warn("device transfer: label not added", "err", err)
			continue
		}
		slug := l.Slug
		stmts := []sqlite.Statement{{SQL: `INSERT INTO labels(slug, name, description, color, icon, builtin, position)
			VALUES (?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position) + 1, 0) FROM labels))`,
			Args: []any{slug, in.Name, in.Description, in.Color, in.Icon, b2i(l.Builtin)}}}
		if !sharedSlug(slug) {
			stmts[0].Args[0] = "tmp-" + slug
			stmts = append(stmts, sqlite.Statement{SQL: "UPDATE labels SET slug = 'u' || id WHERE id = last_insert_rowid()"})
		}
		res, err := s.db.Transaction(ctx, stmts)
		if err != nil {
			return err
		}
		if !sharedSlug(slug) {
			slug = "u" + strconv.FormatInt(res[0].LastInsertID, 10)
		}
		m.labels[l.Slug], byName[fold(in.Name)], slugs[slug] = slug, slug, true
	}
	return nil
}

// add stores one account with its identities, icon and named folders, and
// its credentials: all of it or nothing.
func (m *deviceMap) add(ctx context.Context, p devicePayload, a deviceAccount) (int64, error) {
	s, ea := m.s, a.Account
	server := func(e ExportedServer) Server {
		return Server{Protocol: e.Protocol, Host: e.Host, Port: e.Port, Security: e.Security, Path: e.Path, Auth: e.Auth}
	}
	n := newAccount{
		in: AccountInput{Email: ea.Email, Name: ea.Name, Alias: ea.Alias, Username: ea.Username, SendUsername: ea.SendUsername, SendPassword: a.SendPassword,
			IsDefault: ea.IsDefault && m.fresh, Receiving: server(ea.Receiving), Sending: server(ea.Sending), Provider: ea.Provider, oauthClientID: ea.OAuthClientID},
		sync:     SyncRange{Limit: ea.Sync.Limit, Months: ea.Sync.Months},
		recvAuth: ea.Receiving.Auth, sendAuth: ea.Sending.Auth,
		receiveOnly: ea.ReceiveOnly, secret: a.Secret,
	}
	if ea.OAuthClientID != "" {
		n.client = OAuthClient{ID: ea.OAuthClientID, Secret: a.ClientSecret}
	}
	const self = "(SELECT id FROM accounts WHERE email = ?)"
	icon := a.Icon
	if !validAccountIcon(icon) {
		icon = ""
	}
	if ct, err := accountIconType(a.IconImage); err == nil {
		icon = "image:" + strconv.FormatInt(time.Now().UnixNano(), 36)
		n.more = append(n.more, sqlite.Statement{SQL: "INSERT INTO account_icons(account_id, content_type, data) VALUES (" + self + ", ?, ?)", Args: []any{ea.Email, ct, a.IconImage}})
	}
	format := a.ComposeFormat
	if !draftFormats[format] {
		format = ""
	}
	n.more = append(n.more, sqlite.Statement{SQL: `UPDATE accounts SET ai_instructions = ?, label_keywords = ?, server_drafts = ?, imap_poll_minutes = ?,
		compose_format = ?, icon = ?, signature_id = ? WHERE email = ?`,
		Args: []any{ea.AIInstructions, b2i(ea.LabelKeywords), b2i(ea.ServerDrafts), ea.IMAPPollMinutes, format, icon, nullID(m.signatures[a.SignatureID]), ea.Email}})
	hasDefault := false
	for _, i := range a.Identities {
		in, err := s.cleanIdentity(ctx, IdentityInput{Name: i.Name, Email: i.Email, ReplyTo: i.ReplyTo, SignatureID: m.signatures[i.SignatureID], IsDefault: i.IsDefault && !hasDefault, Mailbox: i.Mailbox})
		if err != nil {
			slog.Warn("device transfer: identity not added", "err", err)
			continue
		}
		hasDefault = hasDefault || in.IsDefault
		n.more = append(n.more, sqlite.Statement{SQL: `INSERT OR IGNORE INTO identities(account_id, name, email, reply_to, signature_id, is_default, mailbox)
			VALUES (` + self + `, ?, ?, ?, ?, ?, ?)`, Args: []any{ea.Email, in.Name, in.Email, in.ReplyTo, nullID(in.SignatureID), b2i(in.IsDefault), in.Mailbox}})
	}
	// The folders named elsewhere exist before the first sync, which finds
	// them by their server_ref and fills them, or drops those that are gone.
	for _, f := range p.Folders {
		if f.AccountID != a.ID {
			continue
		}
		var ref any
		if f.Ref != "" {
			ref = f.Ref
		}
		n.more = append(n.more, sqlite.Statement{SQL: "INSERT OR IGNORE INTO folders(account_id, server_ref, name, role, delim, role_since) VALUES (" + self + ", ?, ?, ?, ?, unixepoch())",
			Args: []any{ea.Email, ref, f.Name, f.Role, f.Delim}})
		if f.Override == "none" || slices.Contains(mailsync.Roles, f.Override) {
			n.more = append(n.more, sqlite.Statement{SQL: "UPDATE folders SET role_override = ? WHERE account_id = " + self + " AND name = ?", Args: []any{f.Override, ea.Email, f.Name}})
		}
	}
	id, _, err := s.insertAccount(ctx, n)
	return id, err
}

// link sets what refers to accounts and folders, once they exist: the parent
// accounts, the views, the accounts whose mail is not announced and what Wit
// knows of their user.
func (m *deviceMap) link(ctx context.Context, p devicePayload, added []int64) error {
	s := m.s
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		return err
	}
	byEmail := map[string]Account{}
	for _, acc := range accs {
		if acc.Kind != KindLocalArchive {
			byEmail[emailKey(acc.Email)] = acc
		}
	}
	for _, a := range p.Accounts {
		if acc, ok := byEmail[emailKey(a.Account.Email)]; ok {
			m.accounts[a.ID] = acc.ID
		}
	}

	var muted []int64
	s.parentMu.Lock()
	for _, a := range p.Accounts {
		id := m.accounts[a.ID]
		if !slices.Contains(added, id) {
			continue
		}
		if a.Muted {
			muted = append(muted, id)
		}
		parent, ok := m.accounts[a.Parent]
		if a.Parent == 0 || !ok {
			continue // its parent stayed behind: it is on its own
		}
		err := s.checkParent(ctx, Account{ID: id}, parent)
		if err == nil {
			_, err = s.db.Execute(ctx, "UPDATE accounts SET parent_id = ? WHERE id = ?", parent, id)
		}
		if err != nil && !errors.Is(err, ErrAccountParent) {
			s.parentMu.Unlock()
			return err
		}
	}
	s.parentMu.Unlock()

	if len(muted) > 0 {
		st, err := s.storedSettings(ctx)
		if err != nil {
			return err
		}
		if st.NotifyNewMailDisabledAccounts == nil {
			st.NotifyNewMailDisabledAccounts = map[int64]bool{}
		}
		for _, id := range muted {
			st.NotifyNewMailDisabledAccounts[id] = true
		}
		if _, err := s.SetSettings(ctx, st); err != nil {
			return err
		}
	}
	for _, f := range p.Folders {
		aid, ok := m.accounts[f.AccountID]
		if !ok {
			continue
		}
		id, err := s.deviceFolderHere(ctx, aid, f)
		if err != nil {
			return err
		}
		if id != 0 {
			m.folders[f.ID] = id
		}
	}
	return errors.Join(m.addViews(ctx, p.Views), m.witParts(ctx, p, added))
}

// addViews makes the device's views the other's when it is fresh, else adds
// those whose name it does not have. A view on an account or a folder that
// is not here stays behind: it would show nothing, or something else.
func (m *deviceMap) addViews(ctx context.Context, views []deviceView) error {
	s := m.s
	have := map[string]bool{}
	var stmts []sqlite.Statement
	if m.fresh {
		stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM saved_views"},
			sqlite.Statement{SQL: "INSERT OR IGNORE INTO meta(key, value) VALUES ('saved_views_seeded', '1')"})
	} else {
		cur, err := s.savedViews(ctx, "")
		if err != nil {
			return err
		}
		for _, v := range cur {
			have[v.Name] = true
		}
	}
	lookup := func(ids map[int64]int64) func(int64) (int64, bool) {
		return func(id int64) (int64, bool) { v, ok := ids[id]; return v, ok }
	}
	for _, v := range views {
		doc, ok := mapViewDoc(v.Doc, lookup(m.accounts), lookup(m.folders), func(slug string) (string, bool) { to, ok := m.labels[slug]; return to, ok })
		if !ok || have[v.Name] {
			continue
		}
		if err := s.validSavedView(ctx, v.Name, v.Icon, doc); err != nil {
			slog.Warn("device transfer: view not added", "err", err)
			continue
		}
		doc.Version = SavedViewVersion
		b, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO saved_views(name, icon, doc, position)
			VALUES (?, ?, ?, (SELECT COALESCE(max(position), 0) + 1 FROM saved_views))`, Args: []any{v.Name, v.Icon, string(b)}})
	}
	if len(stmts) == 0 {
		return nil
	}
	_, err := s.db.Transaction(ctx, stmts)
	return err
}
