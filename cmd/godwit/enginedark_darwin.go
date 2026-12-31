package main

import (
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// enableEngineDark turns on WebKit's own darkening of light pages (Safari
// 27.3's Adaptive Dark Mode) in p, and reports whether the system has it. The
// setting is private, so an older or a later WebKit may not answer to it: the
// page then adapts mail itself (web/src/reader/dark.ts). WebKit darkens
// whatever the appearance; the page's color-scheme says what it leaves alone.
func enableEngineDark(p *mygo.Page) (on bool) {
	mygo.RunOnMain(func() {
		on = setEngineDark(objc.ID(p.NativeHandle()))
	})
	return on
}

// setEngineDark is enableEngineDark on a WKWebView. Main thread.
func setEngineDark(web objc.ID) bool {
	if web == 0 {
		return false
	}
	// The view's configuration is a copy, but its preferences are the view's own.
	prefs := noteSend(noteSend(web, "configuration"), "preferences")
	const set = "_setAXCustomColorModeEnabled:"
	if prefs == 0 || !objc.Send[bool](prefs, objc.RegisterName("respondsToSelector:"), objc.RegisterName(set)) {
		return false
	}
	noteSend(prefs, set, true)
	return true
}
