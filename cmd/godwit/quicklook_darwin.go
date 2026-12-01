package main

import (
	"errors"
	"log/slog"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// Quick Look's panel asks the responder chain for a controller that gives
// it its items. The app delegate's class gets that role (acceptsPreview
// PanelControl: and the begin and end calls); a small NSObject class is the
// data source, serving the one file ql.path holds. All of it runs on the
// main thread, where AppKit calls it too.

var ql struct {
	once   sync.Once
	err    error
	source objc.ID // a GodwitQuickLookSource, kept for the app's life
	path   string  // the file the panel shows; "" when none
}

func qlSel(name string) objc.SEL { return objc.RegisterName(name) }

func qlString(s string) objc.ID {
	str := objc.ID(objc.GetClass("NSString")).Send(qlSel("alloc"))
	str = str.Send(qlSel("initWithBytes:length:encoding:"), unsafe.StringData(s), uintptr(len(s)), uintptr(4)) // NSUTF8StringEncoding
	return str.Send(qlSel("autorelease"))
}

func qlSetup() error {
	ql.once.Do(func() {
		if _, err := purego.Dlopen("/System/Library/Frameworks/Quartz.framework/Quartz", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			ql.err = err
			return
		}
		if objc.GetClass("QLPreviewPanel") == 0 {
			ql.err = errors.New("quick look: no QLPreviewPanel")
			return
		}
		var protocols []*objc.Protocol
		if p := objc.GetProtocol("QLPreviewPanelDataSource"); p != nil {
			protocols = append(protocols, p)
		}
		class, err := objc.RegisterClass("GodwitQuickLookSource", objc.GetClass("NSObject"), protocols, nil, []objc.MethodDef{
			{Cmd: qlSel("numberOfPreviewItemsInPreviewPanel:"), Fn: func(objc.ID, objc.SEL, objc.ID) int {
				if ql.path == "" {
					return 0
				}
				return 1
			}},
			{Cmd: qlSel("previewPanel:previewItemAtIndex:"), Fn: func(objc.ID, objc.SEL, objc.ID, int) objc.ID {
				if ql.path == "" {
					return 0
				}
				return objc.ID(objc.GetClass("NSURL")).Send(qlSel("fileURLWithPath:"), qlString(ql.path))
			}},
		})
		if err != nil {
			ql.err = err
			return
		}
		ql.source = objc.ID(class).Send(qlSel("new"))
		// The controller: the end of the responder chain, so the panel finds
		// it from any of the app's windows.
		delegate := objc.ID(objc.GetClass("NSApplication")).Send(qlSel("sharedApplication")).Send(qlSel("delegate"))
		if delegate == 0 {
			return // the panel then keeps the data source quickLook sets
		}
		dc := objc.Class(objc.Send[objc.ID](delegate, qlSel("class")))
		dc.AddMethod(qlSel("acceptsPreviewPanelControl:"), objc.NewIMP(func(objc.ID, objc.SEL, objc.ID) bool { return ql.path != "" }), "c@:@")
		dc.AddMethod(qlSel("beginPreviewPanelControl:"), objc.NewIMP(func(_ objc.ID, _ objc.SEL, panel objc.ID) {
			panel.Send(qlSel("setDataSource:"), ql.source)
			panel.Send(qlSel("reloadData"))
		}), "v@:@")
		dc.AddMethod(qlSel("endPreviewPanelControl:"), objc.NewIMP(func(_ objc.ID, _ objc.SEL, panel objc.ID) {
			panel.Send(qlSel("setDataSource:"), objc.ID(0))
			ql.path = ""
		}), "v@:@")
	})
	return ql.err
}

// quickLook shows path in Quick Look's panel, as Space does in Finder, or
// closes the panel when it already shows path.
func quickLook(path string) error {
	var err error
	mygo.RunOnMain(func() {
		if err = qlSetup(); err != nil {
			return
		}
		panelClass := objc.ID(objc.GetClass("QLPreviewPanel"))
		shown := objc.Send[bool](panelClass, qlSel("sharedPreviewPanelExists")) &&
			objc.Send[bool](panelClass.Send(qlSel("sharedPreviewPanel")), qlSel("isVisible"))
		panel := panelClass.Send(qlSel("sharedPreviewPanel"))
		if shown && ql.path == path {
			panel.Send(qlSel("orderOut:"), objc.ID(0))
			ql.path = ""
			return
		}
		ql.path = path
		panel.Send(qlSel("setDataSource:"), ql.source)
		panel.Send(qlSel("reloadData"))
		panel.Send(qlSel("setCurrentPreviewItemIndex:"), 0)
		if !shown {
			panel.Send(qlSel("makeKeyAndOrderFront:"), objc.ID(0))
		}
		slog.Info("quick look", "path", path, "was_shown", shown, "visible", objc.Send[bool](panel, qlSel("isVisible")))
	})
	if err != nil {
		slog.Warn("quick look unavailable, opening instead", "err", err)
		return mygo.Shell.OpenPath(path) // no panel: the app that opens it
	}
	return nil
}
