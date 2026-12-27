package main

import (
	"testing"

	"github.com/ebitengine/purego/objc"
)

// setEngineDark sets the private preference where WebKit has it, and says no
// without calling it on an older WebKit, where it would crash.
func TestSetEngineDark(t *testing.T) {
	self := func(self objc.ID, _ objc.SEL) objc.ID { return self }
	web := []objc.MethodDef{
		{Cmd: objc.RegisterName("configuration"), Fn: self},
		{Cmd: objc.RegisterName("preferences"), Fn: self},
	}
	set := false
	setter := objc.MethodDef{
		Cmd: objc.RegisterName("_setAXCustomColorModeEnabled:"),
		Fn:  func(_ objc.ID, _ objc.SEL, on bool) { set = on },
	}
	probe := func(name string, methods []objc.MethodDef) bool {
		t.Helper()
		cls := objc.GetClass(name)
		if cls == 0 {
			var err error
			if cls, err = objc.RegisterClass(name, objc.GetClass("NSObject"), nil, nil, methods); err != nil {
				t.Fatal(err)
			}
		}
		obj := noteSend(objc.ID(cls), "new")
		defer noteSend(obj, "release")
		return setEngineDark(obj)
	}
	if setEngineDark(0) || probe("GodwitOldWebProbe", web) || set {
		t.Error("an older WebKit was taken to darken pages")
	}
	if !probe("GodwitNewWebProbe", append(web, setter)) || !set {
		t.Error("WebKit's own darkening was not turned on")
	}
}
