package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/plugins"
	"github.com/godwit-email/godwit/internal/kit"
)

// offersTranslator opens AI 功能 and waits until 翻译方式 offers label: the
// translators and the directory's titles load after the page opens, and the
// select's menu is made from what has loaded when it is clicked.
func (h *harness) offersTranslator(label string) {
	h.t.Helper()
	p := h.aiTab(aiFeatures)
	h.until("翻译方式 offering "+label, func() bool {
		return slices.ContainsFunc(p.translatorOptions(""), func(o kit.Option[string]) bool { return o.Label == label })
	})
}

// withNativeTranslator installs, grants and (if on) enables the native fixture dlx.
func withNativeTranslator(t *testing.T, on bool) func(*coretest.Env) {
	return func(e *coretest.Env) {
		ctx := context.Background()
		if _, err := e.Svc.InstallPlugin(ctx, coretest.NativePluginFixture(t, "dlx", "0.1.0", nil, nil)); err != nil {
			t.Fatal(err)
		}
		if err := e.Svc.GrantPermission(ctx, "dlx"); err != nil {
			t.Fatal(err)
		}
		if on {
			if err := e.Svc.SetPluginEnabled(ctx, "dlx", true); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestReaderTranslatesWithPlugin(t *testing.T) {
	h, acc, _ := aiHarness(t, false, func(st *core.Settings) { st.Translator = "plugin/dlx" }, withNativeTranslator(t, true))
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Hi", "the original words"))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.click("翻译")
	h.seeTranslation(m.ID, "[zh-CN] the original words")
	h.see("已翻译为中文 · dlx")
}

func TestReaderTranslatorOff(t *testing.T) {
	h, acc, _ := aiHarness(t, false, func(st *core.Settings) { st.Translator = "plugin/dlx" }, withNativeTranslator(t, false))
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Hi", "the original words"))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.click("翻译")
	h.see("翻译插件没有运行")
}

func TestTranslatorSetting(t *testing.T) {
	h := newHarness(t, func(e *coretest.Env) { e.AddAccount(t, "alice@example.com") }, withNativeTranslator(t, true))
	h.until("initial load", func() bool { return h.app.loaded })
	h.offersTranslator("dlx")
	h.click("模型（默认）")
	h.click("dlx")
	h.until("saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.Translator == "plugin/dlx"
	})
	if err := h.env.Svc.SetPluginEnabled(context.Background(), "dlx", false); err != nil {
		t.Fatal(err)
	}
	h.openSettings("plugins")
	h.aiTab(aiFeatures)
	h.see("dlx（已停用）")
}

func TestTranslatorSettingUsesRegistryTitle(t *testing.T) {
	h, rs, dlx := registryHarness(t)
	en := regPlugin("dlx", dlx)
	en["title"] = map[string]string{"default": "DLX", "zh-CN": "DLX 翻译"}
	rs.Publish(t, coretest.Registry(regT0.Add(time.Hour), en))
	ctx := context.Background()
	if err := h.env.Svc.RefreshPluginRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.env.Svc.InstallPluginFromRegistry(ctx, "dlx"); err != nil {
		t.Fatal(err)
	}
	h.offersTranslator("DLX 翻译")
	h.click("模型（默认）")
	h.click("DLX 翻译")
	h.until("saved with the stable ID", func() bool {
		st, err := h.env.Svc.GetSettings(ctx)
		return err == nil && st.Translator == "plugin/dlx"
	})
	if err := h.env.Svc.SetPluginEnabled(ctx, "dlx", false); err != nil {
		t.Fatal(err)
	}
	h.openSettings("plugins")
	h.aiTab(aiFeatures)
	h.see("DLX 翻译（已停用）")
}

func TestScriptTranslatorPermissionLine(t *testing.T) {
	h, _ := withAccount(t)
	if _, err := h.env.Svc.InstallPlugin(context.Background(), coretest.PluginFixture(t, "translate-demo")); err != nil {
		t.Fatal(err)
	}
	h.openSettings("plugins")
	h.see("待授权")
	h.see("会收到你要翻译的邮件内容")
}

// A native plugin's crash, timeout or broken answer reads as Godwit's own
// words, not the plugin's stderr.
func TestHumanizeNativeFailures(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("translation plugin dlx: %w: panic: secret stack", plugins.ErrNativeExited): "插件意外退出，请重试。",
		fmt.Errorf("translation plugin dlx: %w (translate after 1m0s)", plugins.ErrTimeout):    "插件没有在时限内响应，请重试。",
		fmt.Errorf("translation plugin dlx: %w: rc=-1", plugins.ErrNativeABI):                  "插件的应答不合规范，请联系插件作者。",
	} {
		if got := humanize(err); got != want {
			t.Errorf("humanize(%v) = %q, want %q", err, got, want)
		}
	}
}

// A native plugin's failure that reached the reader as Wit's internal error
// reads in the same words, and every internal error with a cause is reported.
func TestHumanizeInternalErrors(t *testing.T) {
	for err, want := range map[*ai.Error]string{
		{Code: ai.CodeInternal, Detail: "plugin_exited", Msg: "panic: secret stack"}: "插件意外退出，请重试。",
		{Code: ai.CodeInternal, Detail: "plugin_timeout", Msg: "x"}:                  "插件没有在时限内响应，请重试。",
		{Code: ai.CodeInternal, Msg: "dlx: model file missing"}:                      "Wit 内部出错：dlx: model file missing",
		{Code: ai.CodeInternal}: "Wit 内部出错。",
	} {
		if got := humanize(err); got != want {
			t.Errorf("humanize(%+v) = %q, want %q", *err, got, want)
		}
		if reportable(err) != (err.Msg != "") {
			t.Errorf("reportable(%+v) = %v", *err, reportable(err))
		}
	}
	for _, err := range []error{core.ErrTooLarge, &ai.Error{Code: ai.CodeUnauthorized, Msg: "401"}, &ai.Error{Code: ai.CodeCanceled, Msg: "x"}, nil} {
		if reportable(err) {
			t.Errorf("reportable(%v)", err)
		}
	}
	if !reportable(errors.New("disk on fire")) {
		t.Error("an unknown error is not reportable")
	}
}
