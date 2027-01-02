package app

import (
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/wittest"
	"github.com/godwit-email/godwit/internal/i18n"
)

const testWitKey = "wit-key-0123456789"

func TestSettingsWitServer(t *testing.T) {
	h, _ := quietAccount(t)
	door := wittest.Start(t, testWitKey, wittest.Tool{Name: "search_people", Arg: "query"}, wittest.Tool{Name: "ask_hermes", Arg: "question"})
	p := h.openSettings("devices")
	f := &p.witServer
	h.see(i18n.T("settings.device.wit"))
	h.see(i18n.T("settings.device.wit.help"))
	if h.enabled(i18n.T("common.save")) {
		t.Error("an empty form can be saved")
	}
	save := func(url, key string) {
		h.post(func() { f.url, f.key = url, key })
		h.drain()
		h.clickEnabled(i18n.T("common.save"))
	}
	save("http://wit.example", testWitKey)
	h.see(i18n.T("error.wit_server"))
	save(door.URL, "wrong-key-0123456789")
	h.see(i18n.T("error.wit_key"))
	if f.key == "" {
		t.Error("what was typed is gone")
	}
	save(door.URL, testWitKey)
	h.see(i18n.T("settings.device.wit.ok"))
	h.see(i18n.Tf("settings.device.wit.models", strings.Join(wittest.Models, ", ")))
	h.see(i18n.Tf("settings.device.wit.tools", "2"))
	h.see(i18n.T("settings.device.wit.gets"))
	if f.key != "" || f.saved.Key != "" {
		t.Error("the key stays in the form")
	}
	if list, err := h.env.Svc.ListModelServices(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("this computer uses it: %+v, %v", list, err)
	}

	h.post(func() { f.url = "https://other.example" })
	h.drain()
	h.tt.Frame()
	if h.enabled(i18n.T("common.save")) {
		t.Error("the saved key can go to another address")
	}
	h.post(func() { f.url = door.URL })
	h.drain()

	door.Fail(503, "unavailable")
	h.click(i18n.T("settings.device.wit.check"))
	h.see(i18n.T("error.wit_unavailable"))
	if h.tt.HasText(i18n.T("settings.device.wit.ok")) {
		t.Error("it still says that the server answers")
	}
	door.Fail(0, "")
	h.click(i18n.T("settings.device.wit.check"))
	h.see(i18n.T("settings.device.wit.ok"))

	h.click(i18n.T("settings.device.push.remove"))
	h.see(i18n.T("settings.device.wit.help"))
	if got, err := h.env.Svc.GetWitServer(t.Context()); err != nil || got.URL != "" {
		t.Errorf("still there: %+v, %v", got, err)
	}
}

// The set-up of a phone says that Wit goes along.
func TestSettingsDeviceNamesWit(t *testing.T) {
	h, _, _ := deviceHarness(t)
	door := wittest.Start(t, testWitKey)
	if err := h.env.Svc.SetWitServer(t.Context(), core.WitServer{URL: door.URL, Key: testWitKey}); err != nil {
		t.Fatal(err)
	}
	h.click(i18n.T("settings.device.button"))
	h.see(i18n.T("settings.device.wit.also"))
}
