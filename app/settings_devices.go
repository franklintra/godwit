package app

// The set-up of the user's iPhone or iPad from this computer
// (docs/adr/0074-set-up-another-device.md): a dialog with the QR code, what
// it hands over, how the other device reaches an account whose server is on
// this computer (core.DeviceRoute), and the user's server that tells it about
// new mail (core.PushRelay).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/qr"
	"github.com/godwit-email/godwit/internal/theme"
)

// deviceDialog is the dialog's state. An offer lives only while it shows.
type deviceDialog struct {
	a     *App
	open  bool
	gen   uint64 // bumped per offer asked for and as the dialog closes; an older answer leaves it alone
	busy  bool   // an offer is being made
	err   error  // it could not be
	offer core.DeviceTransfer
	state core.DeviceTransferState
	code  ui.ImageSource // the offer's QR code
	side  float32        // its size
	tick  func()         // stops the countdown's timer
	reads uint64         // bumped per state asked for: an older answer that comes late is not shown
	asked bool           // the user's answer to the device that asks is on its way

	routes  map[int64]core.DeviceRoute
	form    deviceRouteForm
	relay   string // the push relay's address, "" for none
	archive bool   // an archive is set, which goes along (ADR 0075)
	wit     bool   // and a Wit server (ADR 0077)
	synced  bool   // this device has a Godwit account, which the code joins (ADR 0078)
	push    pushRelayForm
}

// pushRelayForm is the push relay being typed.
type pushRelayForm struct {
	open       bool
	url, key   string
	show, busy bool
	err        error
}

// deviceRouteForm is the address of one account being typed.
type deviceRouteForm struct {
	account            int64 // 0: none is
	host, recv, send   string
	security           core.Security
	username, password string
	show, busy         bool
	err                error
}

// deviceCodeMax is the largest side of the code, in DIP: a phone reads it
// from half a metre.
const deviceCodeMax = 264

// deviceWrites runs the dialog's calls in order: a dialog opened again right
// after it closed must not have its offer taken back by that close.
const deviceWrites = "device_transfer"

func (d *deviceDialog) show() {
	if d.open {
		return
	}
	d.open, d.form, d.push = true, deviceRouteForm{}, pushRelayForm{}
	d.start()
}

// start offers the accounts as they are now, in place of the offer before.
func (d *deviceDialog) start() {
	d.gen++
	gen := d.gen
	d.asked = false
	d.busy, d.err, d.code, d.offer, d.state = true, nil, nil, core.DeviceTransfer{}, core.DeviceTransferState{}
	var offer core.DeviceTransfer
	var state core.DeviceTransferState
	var routes []core.DeviceRoute
	var relay core.PushRelay
	var archive core.ArchiveServer
	var wit core.WitServer
	var account core.SyncAccount
	var code qr.Code
	svc := d.a.svc
	d.a.writes.Chain(deviceWrites, func(ctx context.Context) (err error) {
		if offer, err = svc.StartDeviceTransfer(ctx, ""); err != nil {
			return err
		}
		if code, err = qr.Encode([]byte(offer.URL)); err != nil {
			return err
		}
		if routes, err = svc.DeviceRoutes(ctx); err != nil {
			return err
		}
		if relay, err = svc.PushRelay(ctx); err != nil {
			return err
		}
		if archive, err = svc.GetArchiveServer(ctx); err != nil {
			return err
		}
		if wit, err = svc.GetWitServer(ctx); err != nil {
			return err
		}
		if account, err = svc.GetSyncAccount(ctx); err != nil {
			return err
		}
		state, err = svc.DeviceTransferStatus(ctx)
		return err
	}, func(err error) {
		if gen != d.gen {
			if !d.open { // closed meanwhile: nobody sees the code
				d.stop()
			}
			return
		}
		d.busy, d.err = false, err
		if err != nil {
			d.stop()
			return
		}
		d.offer, d.state, d.relay, d.routes = offer, state, relay.URL, map[int64]core.DeviceRoute{}
		for _, r := range routes {
			d.routes[r.AccountID] = r
		}
		d.archive, d.wit, d.synced = archive.KeySet, wit.KeySet, account.On
		modules := code.Size + 2*qr.QuietZone
		px := max(3, deviceCodeMax/modules) // whole DIPs a module: its edges stay sharp
		d.code, d.side = ui.NewBitmap(code.Image(4*px)), float32(px*modules)
		d.countdown()
	})
}

// stop takes the offer back; an offer already over loses only its state.
func (d *deviceDialog) stop() {
	d.a.writes.Chain(deviceWrites, func(ctx context.Context) error { return d.a.svc.StopDeviceTransfer(ctx) }, func(err error) {
		if err != nil {
			d.a.toastErr(err)
		}
	})
}

func (d *deviceDialog) close() { d.open = false }

// closed forgets the code and takes the offer back, however the dialog went.
func (d *deviceDialog) closed() {
	d.gen++
	if d.tick != nil {
		d.tick()
		d.tick = nil
	}
	d.busy, d.err, d.code, d.offer, d.state, d.form = false, nil, nil, core.DeviceTransfer{}, core.DeviceTransferState{}, deviceRouteForm{}
	d.push = pushRelayForm{}
	d.stop()
}

// load reads where the offer is, at each device_transfer.changed.
func (d *deviceDialog) load() {
	if !d.open || d.busy {
		return // start reads it too
	}
	d.reads++
	gen, read := d.gen, d.reads
	var st core.DeviceTransferState
	d.a.do(func(ctx context.Context) (err error) {
		st, err = d.a.svc.DeviceTransferStatus(ctx)
		return err
	}, func(err error) {
		if gen == d.gen && read == d.reads && err == nil {
			d.state = st
		}
	})
}

// allow hands everything to the device that asks, once the system has checked
// that the computer's user is there: an unlocked computer is not enough to
// take every password with a phone.
func (d *deviceDialog) allow() {
	check, gen := d.state.Check, d.gen
	d.answer(func(ctx context.Context) error {
		ok, err := d.a.plat.Authenticate(i18n.T("settings.device.auth"))
		if err != nil || !ok {
			return err
		}
		err = d.a.svc.ApproveDeviceTransfer(ctx, check)
		if errors.Is(err, core.ErrDeviceTransferCode) {
			return nil // it went away meanwhile, or the time is over: so is the code, and the dialog says it
		}
		return err
	}, gen)
}

// refuse ends the offer: who scanned the code is not who should.
func (d *deviceDialog) refuse() { d.answer(d.a.svc.RefuseDeviceTransfer, d.gen) }

func (d *deviceDialog) answer(call func(context.Context) error, gen uint64) {
	d.asked = true
	d.a.do(call, func(err error) {
		if gen != d.gen {
			return
		}
		d.asked = false
		if err != nil {
			d.a.toastErr(err)
		}
		d.load()
	})
}

// countdown has the time left drawn again each second. The rest of the
// dialog stays, with what is being typed in it.
func (d *deviceDialog) countdown() {
	if d.tick != nil {
		d.tick()
	}
	d.tick = d.a.after(time.Second, func() {
		d.tick = nil
		if d.open && d.state.Phase == core.DevicePhaseWaiting {
			d.countdown()
		}
		live.Typed()
	})
}

// left is the time the offer has left, as 2:59.
func (d *deviceDialog) left() string {
	s := max(0, int(d.offer.ExpiresAt.Sub(d.a.clock.Now()).Round(time.Second)/time.Second))
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// page is the settings page 「iPhone 和 iPad」, whose button opens the dialog.
// It is a page of its own: at the foot of each account's, nobody found it.
func (d *deviceDialog) page() {
	pageHeading(pageName("devices"), i18n.T("settings.device.help"))
	settingsSection("", "",
		func() {
			settingRow(i18n.T("settings.device.row"), "", func() ui.Element {
				rowButton(i18n.T("settings.device.button"), kit.Outline, d.open).OnClick(live.H(d.show))
				return ui.Element{}
			})
		})
}

// dialog is made as it opens; closed in any way, it takes the offer back.
func (d *deviceDialog) dialog() {
	ui.Watch(live.F(func() bool { return d.open }), func(on, was bool) {
		if was && !on {
			d.closed()
			live.Bump()
		}
	})
	live.Show(func() bool { return d.open }, func() {
		kit.Dialog(live.Sig(&d.open), i18n.T("settings.device.title"), kit.DialogOpts{Size: kit.DialogLg, Close: i18n.T("common.close"), KeepOnOutside: true},
			func() { live.Page(d.body) }, func() {
				live.On(func() bool { return d.state.Phase == core.DevicePhaseTaken }, func(taken bool) {
					text, o := i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}
					if taken {
						text, o = i18n.T("common.done"), kit.ButtonOpts{}
					}
					kit.Button(text, o).OnClick(live.H(d.close))
				})
			})
	})
}

func (d *deviceDialog) body() {
	th := ui.Untrack(ui.Current().Theme)
	again := func(text string) func() {
		return func() {
			kit.Button(text, kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(live.H(d.start))
		}
	}
	switch {
	case d.busy:
		ui.Row().Style(style.Justify(style.Center), style.Padding(th.Space(12))).Children(func() { kit.Spinner() })
		return
	case d.err != nil:
		kit.Alert(kit.ToneDanger, humanize(d.err), again(i18n.T("common.retry")))
		return
	case d.state.Phase == core.DevicePhaseAsking:
		d.askView()
		return
	case d.state.Phase == core.DevicePhaseSending:
		ui.Column().Style(style.Gap(th.Space(3)), style.Align(style.Center), style.Padding(th.Space(12))).Children(func() {
			kit.Spinner()
			ui.Text(i18n.T("settings.device.sending"))
		})
		return
	case d.state.Phase == core.DevicePhaseTaken:
		who := d.who()
		if d.state.Confirmed {
			kit.Alert(kit.ToneInfo, i18n.Tf("settings.device.taken", who), nil)
		} else {
			kit.Alert(kit.ToneWarning, i18n.Tf("settings.device.unconfirmed", who), again(i18n.T("settings.device.new")))
		}
	case d.state.Phase == core.DevicePhaseWaiting:
		d.offerView()
	default:
		text := i18n.T("settings.device.stopped")
		switch {
		case d.state.Phase == core.DevicePhaseExpired:
			text = i18n.T("settings.device.expired")
		case d.state.Error == core.DeviceFailedAttempts:
			text = i18n.T("settings.device.failed")
		case d.state.Error == core.DeviceFailedRefused:
			text = i18n.Tf("settings.device.refused", d.who())
		case d.state.Error == core.DeviceFailedGone:
			text = i18n.Tf("settings.device.gone", d.who())
		}
		kit.Alert(kit.ToneWarning, text, again(i18n.T("settings.device.new")))
	}
	d.accounts()
	d.notifications()
}

// who is the device that asks or took everything, as it names itself, with
// its address.
func (d *deviceDialog) who() string {
	if d.state.Device == "" {
		return d.state.Address
	}
	return d.state.Device + " (" + d.state.Address + ")"
}

// askView names the device that scanned the code, with the number that it
// shows too: anyone can give their phone the user's phone's name.
func (d *deviceDialog) askView() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	check := d.state.Check
	if len(check) == 6 {
		check = check[:3] + " " + check[3:]
	}
	ui.Column().Style(style.Gap(th.Space(4)), style.Align(style.Center), style.Padding(th.Space(8), th.Space(4))).Children(func() {
		ui.Text(i18n.Tf("settings.device.asks", d.who())).Style(style.FontWeight(600), style.TextAlign(style.Center))
		ui.Text(check).Style(style.Font(theme.Mono), style.FontSize(t.Text.X3l), style.FontWeight(600))
		ui.Text(i18n.T("settings.device.compare")).Style(style.TextColor(t.Muted), style.TextAlign(style.Center))
		busy := live.F(func() bool { return d.asked })
		ui.Row().Style(style.Gap(th.Space(3)), style.Padding(th.Space(2), 0, 0)).Children(func() {
			kit.Button(i18n.T("settings.device.refuse"), kit.ButtonOpts{Variant: kit.Outline, Tone: kit.ToneDanger}).Disabled(busy).OnClick(live.H(d.refuse))
			kit.Button(i18n.T("settings.device.allow"), kit.ButtonOpts{}).Disabled(busy).OnClick(live.H(d.allow))
		})
	})
}

// offerView is the code, how to use it and how long it lasts.
func (d *deviceDialog) offerView() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	ui.Row().Style(style.Gap(th.Space(5)), style.Align(style.Center)).Children(func() {
		// Black on white in either appearance: a reader wants a light border.
		ui.Box().Style(style.Width(d.side), style.Height(d.side), style.NoShrink(true), style.Radius(t.Radius.Lg), style.Overflow(style.Clip)).
			Label(i18n.T("settings.device.code")).Children(func() {
			img := d.code
			ui.Image(func() ui.ImageSource { return img }).Style(style.Width(d.side), style.Height(d.side))
		})
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(4))).Children(func() {
			ui.Text(i18n.T("settings.device.scan"))
			ui.Column().Style(style.Gap(th.Space(1))).Children(func() {
				ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
					kit.StatusDot(kit.Attention)
					ui.Text(i18n.T("settings.device.waiting"))
				})
				ui.Text(live.F(func() string { return i18n.Tf("settings.device.left", d.left()) })).Style(style.TextColor(t.Muted))
			})
		})
	})
	kit.Alert(kit.ToneInfo, i18n.T("settings.device.warning"), nil)
}

// accounts is what the code hands over, each account with what it still needs.
func (d *deviceDialog) accounts() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	ui.Column().Style(style.Gap(th.Space(2))).Children(func() {
		kit.Text(i18n.T("settings.device.accounts"), t.Text.Sm).Style(style.FontWeight(500))
		kit.Block(ui.Column(), kit.ToneOutline).Style(style.Overflow(style.Clip)).Children(func() {
			for i, acc := range d.offer.Accounts {
				if i > 0 {
					hairline()
				}
				d.accountRow(acc)
			}
		})
		kit.Text(i18n.T("settings.device.also"), t.Text.Xs).Style(style.TextColor(t.Muted))
		if d.archive {
			kit.Text(i18n.T("settings.device.archive"), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
		if d.wit {
			kit.Text(i18n.T("settings.device.wit.also"), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
		if d.offer.SyncProblem != "" {
			kit.Text(i18n.T("settings.device.sync.problem"), t.Text.Xs).Style(style.TextColor(t.Muted))
		} else if d.synced {
			kit.Text(i18n.T("settings.device.sync"), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
}

func (d *deviceDialog) accountRow(acc core.DeviceTransferAccount) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	_, routed := d.routes[acc.AccountID]
	ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(3), th.Space(3.5)), style.Gap(th.Space(3))).Children(func() {
		ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1))).Children(func() {
				ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center), style.Wrap(true)).Children(func() {
					kit.Text(acc.Email, t.Text.Sm)
					if acc.Problem != "" {
						kit.Badge(i18n.T("settings.device.left_out"))
					}
				})
				switch acc.Problem {
				case core.DeviceProblemLoopback:
					kit.Text(i18n.T("settings.device.loopback"), t.Text.Xs).Style(style.TextColor(t.Muted))
				case core.DeviceProblemCredentials:
					kit.Text(i18n.T("settings.device.credentials"), t.Text.Xs).Style(style.TextColor(t.Muted))
				default:
					kit.Text(acc.Host, t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted))
				}
			})
			if (acc.Problem == core.DeviceProblemLoopback || routed) && d.form.account != acc.AccountID && d.state.Phase != core.DevicePhaseTaken {
				text := i18n.T("settings.device.route")
				if routed {
					text = i18n.T("settings.account.edit_servers")
				}
				kit.Button(text, kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).Style(style.NoShrink(true)).
					Label(text + " " + acc.Email).OnClick(func() { defer live.Bump(); d.edit(acc.AccountID) })
			}
		})
		if d.form.account == acc.AccountID {
			d.routeForm(routed)
		}
	})
}

// edit opens the form for account id, with its route or what one usually is.
func (d *deviceDialog) edit(id int64) {
	acc, ok := d.a.accountByID(id)
	if !ok {
		return
	}
	f := deviceRouteForm{account: id, recv: strconv.Itoa(deviceRoutePort(acc.Receiving.Protocol)), send: "465", security: core.SecurityTLS, username: acc.Username}
	if r, ok := d.routes[id]; ok {
		f.host, f.recv, f.security, f.username = r.Receiving.Host, strconv.Itoa(r.Receiving.Port), r.Receiving.Security, cmp.Or(r.Username, acc.Username)
		if r.Sending.Port != 0 {
			f.send = strconv.Itoa(r.Sending.Port)
		}
	}
	d.form = f
}

// deviceRoutePort is the usual port of protocol over TLS.
func deviceRoutePort(protocol string) int {
	switch protocol {
	case auth.IMAP:
		return 993
	case auth.POP3:
		return 995
	}
	return 443
}

// sendsApart is whether acc sends through a server of its own, SMTP.
func sendsApart(acc core.Account) bool { return acc.Sending.Protocol == auth.SMTP }

func (d *deviceDialog) routeForm(routed bool) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	f := &d.form
	acc, ok := d.a.accountByID(f.account)
	if !ok {
		return
	}
	text := func(label string, v *string, o kit.InputOpts) {
		formRow(label, func() ui.Element { return kit.Input(live.Sig(v), o).Element }, nil)
	}
	ui.Column().Style(style.Gap(th.Space(3))).Children(func() {
		text(i18n.T("settings.account.servers.host"), &f.host, kit.InputOpts{Placeholder: "mail.example.ts.net"})
		text(i18n.Tf("settings.device.port", strings.ToUpper(acc.Receiving.Protocol)), &f.recv, kit.InputOpts{})
		if sendsApart(acc) {
			text(i18n.Tf("settings.device.port", "SMTP"), &f.send, kit.InputOpts{})
		}
		formRow(i18n.T("settings.account.servers.security"), func() ui.Element {
			opts := []kit.Option[core.Security]{{Value: core.SecurityTLS, Label: i18n.T("onboarding.security.tls")}}
			if sendsApart(acc) { // IMAP, POP3 and SMTP; the others are HTTPS
				opts = append(opts, kit.Option[core.Security]{Value: core.SecurityStartTLS, Label: i18n.T("onboarding.security.starttls")})
			}
			return kit.Select(live.SigChoice(&f.security), opts)
		}, nil)
		text(i18n.T("onboarding.username"), &f.username, kit.InputOpts{})
		formRow(i18n.T("onboarding.login.password"), func() ui.Element { return secretInput(&f.password, &f.show).Element }, func() {
			help := i18n.T("settings.device.route.password")
			if d.routes[f.account].PasswordSet {
				help = i18n.T("settings.device.route.password_kept")
			}
			kit.Text(help, t.Text.Xs).Style(style.TextColor(t.Muted))
		})
		secretWhitespaceHint(&f.password)
		if f.err != nil {
			kit.Alert(kit.ToneDanger, humanize(f.err), nil)
		}
		ui.Row().Style(style.Gap(th.Space(2)), style.Justify(style.End)).Children(func() {
			if routed {
				kit.Button(i18n.T("settings.device.route.remove"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Tone: kit.ToneDanger, Disabled: f.busy}).
					OnClick(func() { defer live.Bump(); d.save(core.DeviceRoute{AccountID: f.account}) })
			}
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Disabled: f.busy}).OnClick(func() { defer live.Bump(); d.form = deviceRouteForm{} })
			kit.Button(i18n.T("common.save"), kit.ButtonOpts{Size: kit.SizeSm}).Disabled(live.F(func() bool { return f.busy || strings.TrimSpace(f.host) == "" })).
				OnClick(func() { live.Sync(); defer live.Bump(); d.save(d.route(acc)) })
		})
	})
}

// route is what the form says of acc.
func (d *deviceDialog) route(acc core.Account) core.DeviceRoute {
	f, host := &d.form, strings.TrimSpace(d.form.host)
	port := func(s string) int { n, _ := strconv.Atoi(strings.TrimSpace(s)); return n } // invalid, 0 is refused
	r := core.DeviceRoute{AccountID: acc.ID, Username: strings.TrimSpace(f.username), Password: f.password, PasswordSet: d.routes[acc.ID].PasswordSet,
		Receiving: core.Server{Host: host, Port: port(f.recv), Security: f.security, Path: acc.Receiving.Path}}
	if sendsApart(acc) {
		r.Sending = core.Server{Host: host, Port: port(f.send), Security: f.security}
	}
	return r
}

// save stores r, then offers the accounts again, this one among them.
func (d *deviceDialog) save(r core.DeviceRoute) {
	f := &d.form
	f.busy, f.err = true, nil
	gen := d.gen
	d.a.writes.Chain(deviceWrites, func(ctx context.Context) error { return d.a.svc.SetDeviceRoute(ctx, r) }, func(err error) {
		if gen != d.gen || d.form.account != r.AccountID {
			return
		}
		f.busy, f.err = false, err
		if err != nil {
			return
		}
		d.form = deviceRouteForm{}
		d.start()
	})
}

// notifications is the server that tells the phone about new mail: the code
// hands it over too.
func (d *deviceDialog) notifications() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	title := i18n.T("settings.device.push")
	ui.Column().Style(style.Gap(th.Space(2))).Children(func() {
		kit.Text(title, t.Text.Sm).Style(style.FontWeight(500))
		kit.Block(ui.Column(), kit.ToneOutline).Style(style.Overflow(style.Clip)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(3), th.Space(3.5)), style.Gap(th.Space(3))).Children(func() {
				ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
					ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
						if d.relay == "" {
							kit.Text(i18n.T("settings.device.push.none"), t.Text.Xs).Style(style.TextColor(t.Muted))
						} else {
							kit.Text(d.relay, t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted))
						}
					})
					if !d.push.open && d.state.Phase != core.DevicePhaseTaken {
						text := i18n.T("settings.device.push.set")
						if d.relay != "" {
							text = i18n.T("settings.account.edit_servers")
						}
						kit.Button(text, kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).Style(style.NoShrink(true)).
							Label(text + " " + title).OnClick(func() { defer live.Bump(); d.push = pushRelayForm{open: true, url: d.relay} })
					}
				})
				if d.push.open {
					d.pushForm()
				}
			})
		})
	})
}

func (d *deviceDialog) pushForm() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	f, saved := &d.push, d.relay != ""
	ui.Column().Style(style.Gap(th.Space(3))).Children(func() {
		formRow(i18n.T("settings.device.push.url"), func() ui.Element {
			return kit.Input(live.Sig(&f.url), kit.InputOpts{Placeholder: "https://push.example.com"}).Element
		}, nil)
		var help func()
		if saved {
			help = func() {
				kit.Text(i18n.T("settings.device.push.key_kept"), t.Text.Xs).Style(style.TextColor(t.Muted))
			}
		}
		formRow(i18n.T("settings.device.push.key"), func() ui.Element { return secretInput(&f.key, &f.show).Element }, help)
		if f.err != nil {
			kit.Alert(kit.ToneDanger, humanize(f.err), nil)
		}
		ui.Row().Style(style.Gap(th.Space(2)), style.Justify(style.End)).Children(func() {
			if saved {
				kit.Button(i18n.T("settings.device.push.remove"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Tone: kit.ToneDanger, Disabled: f.busy}).
					OnClick(func() { defer live.Bump(); d.savePush(core.PushRelay{}) })
			}
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Disabled: f.busy}).OnClick(func() { defer live.Bump(); d.push = pushRelayForm{} })
			kit.Button(i18n.T("common.save"), kit.ButtonOpts{Size: kit.SizeSm}).
				Disabled(live.F(func() bool {
					return f.busy || strings.TrimSpace(f.url) == "" || !saved && strings.TrimSpace(f.key) == ""
				})).
				OnClick(func() { live.Sync(); defer live.Bump(); d.savePush(core.PushRelay{URL: f.url, Key: f.key}) })
		})
	})
}

// savePush stores r, a zero one to forget the relay, then makes the offer
// again with it. An empty key keeps the saved one.
func (d *deviceDialog) savePush(r core.PushRelay) {
	f := &d.push
	f.busy, f.err = true, nil
	gen, svc := d.gen, d.a.svc
	d.a.writes.Chain(deviceWrites, func(ctx context.Context) error {
		if r.URL != "" && strings.TrimSpace(r.Key) == "" {
			cur, err := svc.PushRelay(ctx)
			if err != nil {
				return err
			}
			r.Key = cur.Key
		}
		return svc.SetPushRelay(ctx, r)
	}, func(err error) {
		if gen != d.gen {
			return
		}
		f.busy, f.err = false, err
		if err != nil {
			return
		}
		d.push = pushRelayForm{}
		d.start()
	})
}
