//go:build darwin

package main

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// dispatchQuit hands a quit Apple Event to this process's own handler, as
// AppKit does with one another process sent, and reports what
// quitEndsSession said while it ran. reason is kAEQuitReason's value, put
// as an attribute (as loginwindow does) or a parameter; "" sends none.
func dispatchQuit(t *testing.T, class, id, reason string, asParam bool) bool {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
		t.Skip(err)
	}
	pool := noteSend(objc.ID(objc.GetClass("NSAutoreleasePool")), "new")
	defer noteSend(pool, "drain")

	var got, ran bool
	cls := objc.GetClass("GodwitQuitProbe")
	if cls == 0 {
		var err error
		cls, err = objc.RegisterClass("GodwitQuitProbe", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{{
			Cmd: objc.RegisterName("handle:withReply:"),
			Fn: func(self objc.ID, _ objc.SEL, event, reply objc.ID) {
				probe(quitEndsSession())
			},
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	probe = func(v bool) { got, ran = v, true }
	handler := noteSend(objc.ID(cls), "new")
	defer noteSend(handler, "release")
	aem := noteSend(objc.ID(objc.GetClass("NSAppleEventManager")), "sharedAppleEventManager")
	noteSend(aem, "setEventHandler:andSelector:forEventClass:andEventID:", handler, objc.RegisterName("handle:withReply:"), fourCC(class), fourCC(id))
	defer noteSend(aem, "removeEventHandlerForEventClass:andEventID:", fourCC(class), fourCC(id))

	desc := objc.ID(objc.GetClass("NSAppleEventDescriptor"))
	ev := noteSend(desc, "appleEventWithEventClass:eventID:targetDescriptor:returnID:transactionID:",
		fourCC(class), fourCC(id), noteSend(desc, "currentProcessDescriptor"), int16(-1), int32(0))
	if reason != "" {
		why := noteSend(desc, "descriptorWithTypeCode:", fourCC(reason))
		if asParam {
			noteSend(ev, "setParamDescriptor:forKeyword:", why, fourCC("why?"))
		} else {
			noteSend(ev, "setAttributeDescriptor:forKeyword:", why, fourCC("why?"))
		}
	}
	raw := objc.Send[uintptr](ev, objc.RegisterName("aeDesc"))
	var reply [2]uintptr // a null AEDesc
	noteSend(aem, "dispatchRawAppleEvent:withRawReply:handlerRefCon:", raw, uintptr(unsafe.Pointer(&reply)), uintptr(0))
	if !ran {
		t.Fatalf("the %s/%s event never reached its handler", class, id)
	}
	return got
}

var probe func(bool)

// quitEndsSession tells the system's quit for a logout, restart or shutdown
// (kAEQuitReason) from any other quit Apple Event, and says no outside one.
func TestQuitEndsSession(t *testing.T) {
	for _, tc := range []struct {
		name, class, id, reason string
		param                   bool
		want                    bool
	}{
		{"logout", "aevt", "quit", "logo", false, true},
		{"logout confirmed", "aevt", "quit", "rlgo", false, true},
		{"restart", "aevt", "quit", "rest", false, true},
		{"shutdown", "aevt", "quit", "shut", false, true},
		{"shutdown as a parameter", "aevt", "quit", "shut", true, true},
		{"AppleScript's quit", "aevt", "quit", "", false, false},
		{"another reason", "aevt", "quit", "rrst", false, false},
		{"another event", "aevt", "oapp", "shut", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := dispatchQuit(t, tc.class, tc.id, tc.reason, tc.param); got != tc.want {
				t.Errorf("quitEndsSession() = %v, want %v", got, tc.want)
			}
		})
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if quitEndsSession() {
		t.Error("quitEndsSession() outside any Apple Event")
	}
}
