package app

import (
	"context"
	"errors"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
)

func TestSettingsAccountNotificationToggle(t *testing.T) {
	h, acc := withAccount(t)
	h.openSettings(accountRoute(acc.ID))
	row := i18n.T("settings.notify_new_mail")
	h.see(row)
	h.click(row)
	h.until("account muted", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.NotifyNewMail && st.NotifyNewMailDisabledAccounts[acc.ID]
	})
	h.click(row)
	h.until("account enabled", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && !st.NotifyNewMailDisabledAccounts[acc.ID]
	})
	h.app.saveSettings = func(context.Context, core.Settings) (core.Settings, error) {
		return core.Settings{}, errors.New("save failed")
	}
	h.click(row)
	h.until("failed save rolled back", func() bool {
		return h.app.writes.keys["settings"] == nil && !h.app.settings.NotifyNewMailDisabledAccounts[acc.ID]
	})
	st, err := h.env.Svc.GetSettings(context.Background())
	if err != nil || st.NotifyNewMailDisabledAccounts[acc.ID] {
		t.Fatalf("failed save changed storage: %+v, %v", st, err)
	}
}
