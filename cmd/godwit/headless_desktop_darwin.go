//go:build darwin

package main

import (
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var loadSessionCheck = sync.OnceValue(func() func() bool {
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW)
	if err != nil {
		return nil
	}
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
	if err != nil {
		return nil
	}
	var copySession func() uintptr
	var release func(uintptr)
	purego.RegisterLibFunc(&copySession, cg, "CGSessionCopyCurrentDictionary")
	purego.RegisterLibFunc(&release, cf, "CFRelease")
	return func() bool {
		dict := copySession()
		if dict == 0 {
			return false
		}
		release(dict)
		return true
	}
})

func hasGraphicalSession() bool {
	check := loadSessionCheck()
	return check != nil && check()
}

// disableAutomaticTermination keeps macOS TAL / loginwindow from terminating
// the windowless headless NSApplication process as idle.
func disableAutomaticTermination() {
	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
		return
	}
	cls := objc.GetClass("NSProcessInfo")
	if cls == 0 {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := noteSend(objc.ID(objc.GetClass("NSAutoreleasePool")), "new")
	defer noteSend(pool, "drain")
	info := noteSend(objc.ID(cls), "processInfo")
	if info == 0 {
		return
	}
	noteSend(info, "disableAutomaticTermination:", noteString("Godwit headless backend"))
}

// fourCC is an Apple Event four-character code.
func fourCC(s string) uint32 {
	return uint32(s[0])<<24 | uint32(s[1])<<16 | uint32(s[2])<<8 | uint32(s[3])
}

// quitEndsSession reports whether the quit Apple Event being handled is the
// system ending the session: loginwindow quits every app for a logout,
// restart or shutdown with the same event as AppleScript's quit, giving the
// reason (kAEQuitReason) only. MyGo handles that event itself and tells its
// listeners nothing of the reason (QuitEvent.SessionEnding stays unset), so
// a listener that held the quit would answer it "canceled" and stop the
// logout. Main thread, from an OnBeforeQuit listener.
func quitEndsSession() bool {
	aem := objc.ID(objc.GetClass("NSAppleEventManager"))
	if aem == 0 {
		return false
	}
	ev := noteSend(noteSend(aem, "sharedAppleEventManager"), "currentAppleEvent")
	if ev == 0 || objc.Send[uint32](ev, objc.RegisterName("eventClass")) != fourCC("aevt") ||
		objc.Send[uint32](ev, objc.RegisterName("eventID")) != fourCC("quit") {
		return false
	}
	why := noteSend(ev, "attributeDescriptorForKeyword:", fourCC("why?"))
	if why == 0 {
		why = noteSend(ev, "paramDescriptorForKeyword:", fourCC("why?"))
	}
	if why == 0 {
		return false
	}
	return sessionEndReason(objc.Send[uint32](why, objc.RegisterName("typeCodeValue"))) ||
		sessionEndReason(objc.Send[uint32](why, objc.RegisterName("enumCodeValue")))
}

// sessionEndReason reports whether a quit Apple Event's reason ends the
// session: kAELogOut, kAEReallyLogOut, kAERestart, kAEShutDown.
func sessionEndReason(why uint32) bool {
	switch why {
	case fourCC("logo"), fourCC("rlgo"), fourCC("rest"), fourCC("shut"):
		return true
	}
	return false
}
