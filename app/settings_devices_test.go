package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
)

// deviceHarness is the settings page of an account whose server is on this
// computer, as every test server is. The phone is the same engine: what it
// receives is only held in memory.
func deviceHarness(t *testing.T) (*harness, core.Account, *core.Service) {
	t.Helper()
	core.SetDeviceHostsForTest(t)
	h, acc := quietAccount(t)
	h.openSettings("devices")
	return h, acc, h.env.Svc
}

func (h *harness) device() *deviceDialog { return &h.app.pages[PageSettings].(*settingsPage).device }

func (h *harness) deviceState() core.DeviceTransferState {
	st, err := h.env.Svc.DeviceTransferStatus(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return st
}

func TestSettingsDeviceTransfer(t *testing.T) {
	h, acc, phone := deviceHarness(t)
	h.click(i18n.T("settings.device.button"))
	h.see(i18n.T("settings.device.warning"))
	h.see(i18n.T("settings.device.scan"))
	if _, ok := h.tt.Find(i18n.T("settings.device.code")); !ok {
		t.Fatal("no QR code")
	}
	h.see(i18n.T("settings.device.loopback")) // the account's server is on this computer: it is not sent
	h.see(i18n.T("settings.device.left_out"))

	// Its address for the other devices is given in the dialog.
	first := h.device().offer.URL
	h.click(i18n.T("settings.device.route") + " " + acc.Email)
	h.until("the form", func() bool { return h.device().form.account == acc.ID })
	h.see(i18n.T("settings.device.route.password"))
	h.post(func() {
		f := &h.device().form
		if f.recv != "993" || f.send != "465" || f.username != acc.Username {
			t.Errorf("the form starts from %+v", *f)
		}
		f.host = "127.0.0.1"
	})
	h.drain()
	h.clickEnabled(i18n.T("common.save"))
	h.see(i18n.T("error.device_route")) // still this computer
	h.post(func() { h.device().form.host, h.device().form.password = "mail.tail.example", "bridge-password" })
	h.drain()
	h.clickEnabled(i18n.T("common.save"))
	h.see("mail.tail.example")
	h.until("a new code", func() bool { u := h.device().offer.URL; return u != "" && u != first })
	if h.tt.HasText(i18n.T("settings.device.left_out")) {
		t.Error("the account is still left out")
	}

	// The device that scans it waits for the user, who compares the numbers.
	p, done := core.DeviceTransferPreview{}, make(chan error, 1)
	go func() {
		var err error
		p, err = phone.ReceiveDeviceTransfer(context.Background(), h.device().offer.URL, "iPhone de test")
		done <- err
	}()
	h.see(i18n.Tf("settings.device.asks", "iPhone de test (127.0.0.1)"))
	check := h.deviceState().Check
	h.see(check[:3] + " " + check[3:])
	if h.tt.HasText(i18n.T("settings.device.warning")) {
		t.Error("the code still shows")
	}

	// Who cannot unlock the computer cannot allow it.
	h.plat.stranger.Store(true)
	h.click(i18n.T("settings.device.allow"))
	h.until("the system asked", func() bool { return h.callArg("Authenticate") != "" && !h.device().asked })
	if st := h.deviceState(); st.Phase != core.DevicePhaseAsking {
		t.Errorf("allowed without the user: %+v", st)
	}
	h.plat.stranger.Store(false)
	h.click(i18n.T("settings.device.allow"))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(p.Accounts) != 1 || p.Accounts[0].Host != "mail.tail.example" || p.Accounts[0].Problem != "" {
		t.Errorf("the phone got %+v", p.Accounts)
	}
	h.see(i18n.Tf("settings.device.taken", "iPhone de test (127.0.0.1)"))
	h.click(i18n.T("common.done"))
	h.until("the dialog closed", func() bool { return !h.device().open && h.deviceState() == core.DeviceTransferState{} })
	if d := h.device(); d.offer.URL != "" || d.code != nil {
		t.Error("the closed dialog keeps the code")
	}
}

func TestSettingsDeviceTransferEnds(t *testing.T) {
	h, _, phone := deviceHarness(t)
	h.click(i18n.T("settings.device.button"))
	h.see(i18n.T("settings.device.waiting"))
	url := h.device().offer.URL
	left := h.device().left()
	h.advance(time.Second)
	h.until("the countdown", func() bool {
		return h.device().left() != left && h.tt.HasText(i18n.Tf("settings.device.left", h.device().left()))
	})

	// Closing takes the code back.
	h.click(i18n.T("common.cancel"))
	h.until("no offer", func() bool { return h.deviceState() == core.DeviceTransferState{} })
	if _, err := phone.ReceiveDeviceTransfer(context.Background(), url, "late"); err == nil {
		t.Error("a closed dialog still hands the accounts over")
	}

	// Opened again at once, the new offer outlives the close before it.
	h.post(func() { h.device().show(); h.device().closed(); h.device().open = false; h.device().show() })
	h.see(i18n.T("settings.device.waiting"))
	if st := h.deviceState(); st.Phase != core.DevicePhaseWaiting {
		t.Errorf("the reopened dialog's offer is %+v", st)
	}
	h.post(func() { h.device().state = core.DeviceTransferState{Phase: core.DevicePhaseExpired} })
	h.see(i18n.T("settings.device.expired"))
	h.click(i18n.T("settings.device.new"))
	h.see(i18n.T("settings.device.waiting"))
}

func TestSettingsDeviceTransferRefused(t *testing.T) {
	h, _, phone := deviceHarness(t)
	h.click(i18n.T("settings.device.button"))
	h.see(i18n.T("settings.device.waiting"))
	done := make(chan error, 1)
	url := h.device().offer.URL
	go func() {
		_, err := phone.ReceiveDeviceTransfer(context.Background(), url, "iPhone de test")
		done <- err
	}()
	h.see(i18n.Tf("settings.device.asks", "iPhone de test (127.0.0.1)"))
	h.click(i18n.T("settings.device.refuse"))
	if err := <-done; !errors.Is(err, core.ErrDeviceTransferRefused) {
		t.Errorf("the phone got %v", err)
	}
	h.see(i18n.Tf("settings.device.refused", "iPhone de test (127.0.0.1)"))
	h.click(i18n.T("settings.device.new"))
	h.see(i18n.T("settings.device.waiting"))
}

// The device goes away while the user is at the system's prompt: nothing is
// handed over, and no other device takes its place on screen.
func TestSettingsDeviceTransferGone(t *testing.T) {
	h, _, phone := deviceHarness(t)
	h.click(i18n.T("settings.device.button"))
	h.see(i18n.T("settings.device.waiting"))
	url := h.device().offer.URL
	ctx, leave := context.WithCancel(context.Background())
	done := make(chan error, 2)
	go func() {
		_, err := phone.ReceiveDeviceTransfer(ctx, url, "iPhone de test")
		done <- err
	}()
	h.see(i18n.Tf("settings.device.asks", "iPhone de test (127.0.0.1)"))
	h.plat.onAuthenticate = func() {
		leave()
		if err := <-done; err == nil {
			t.Error("the phone did not leave")
		}
	}
	h.click(i18n.T("settings.device.allow"))
	h.see(i18n.Tf("settings.device.gone", "iPhone de test (127.0.0.1)"))
	if h.tt.HasText(i18n.T("settings.device.allow")) {
		t.Error("it still asks")
	}
}

// A device that took everything and did not say so: the user reads which one.
func TestSettingsDeviceTransferUnconfirmed(t *testing.T) {
	h, _, _ := deviceHarness(t)
	h.click(i18n.T("settings.device.button"))
	h.see(i18n.T("settings.device.waiting"))
	h.post(func() {
		h.device().state = core.DeviceTransferState{Phase: core.DevicePhaseTaken, Address: "192.168.1.9"}
	})
	h.see(i18n.Tf("settings.device.unconfirmed", "192.168.1.9"))
	h.click(i18n.T("settings.device.new"))
	h.see(i18n.T("settings.device.waiting"))
}

func TestSettingsPushRelay(t *testing.T) {
	h, _, _ := deviceHarness(t)
	relay := func() core.PushRelay {
		r, err := h.env.Svc.PushRelay(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	save := func(url, key string) {
		h.post(func() { h.device().push.url, h.device().push.key = url, key })
		h.drain()
		h.clickEnabled(i18n.T("common.save"))
	}
	h.click(i18n.T("settings.device.button"))
	h.see(i18n.T("settings.device.push.none"))
	first := h.device().offer.URL
	h.click(i18n.T("settings.device.push.set") + " " + i18n.T("settings.device.push"))
	save("http://push.example", "relay-key-0123456789")
	h.see(i18n.T("error.push_relay"))
	save("https://push.example", "relay-key-0123456789")
	h.see("https://push.example")
	h.until("a new code", func() bool { u := h.device().offer.URL; return u != "" && u != first })
	if got := relay(); got != (core.PushRelay{URL: "https://push.example", Key: "relay-key-0123456789"}) {
		t.Errorf("saved %q", got.URL)
	}

	// An empty key keeps the saved one.
	edit := i18n.T("settings.account.edit_servers") + " " + i18n.T("settings.device.push")
	h.click(edit)
	h.see(i18n.T("settings.device.push.key_kept"))
	save("https://new.example", "")
	h.see("https://new.example")
	if got := relay(); got != (core.PushRelay{URL: "https://new.example", Key: "relay-key-0123456789"}) {
		t.Errorf("saved %q", got.URL)
	}
	h.click(edit)
	h.click(i18n.T("settings.device.push.remove"))
	h.see(i18n.T("settings.device.push.none"))
	if relay() != (core.PushRelay{}) {
		t.Error("the relay is still there")
	}
}
