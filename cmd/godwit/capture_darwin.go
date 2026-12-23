package main

import (
	"errors"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"github.com/godwit-email/godwit/internal/kit"
)

// nsRect is an NSRect: x, y, width and height, in points.
type nsRect struct{ X, Y, W, H float64 }

var errCapture = errors.New("cannot screenshot the page")

// captureVisible screenshots the rows of v's page its scroller shows, and
// captureMargin around them. WebKit renders the whole view otherwise, which
// for a mail's body is as tall as the mail: 100 MB of pixels and more, held
// several times over on their way to a bitmap. Not on the main thread, which
// it waits for.
func captureVisible(v *mygo.WebView) (png []byte, rows kit.Rows, err error) {
	type shot struct {
		png  []byte
		rows kit.Rows
	}
	got := make(chan shot, 1)
	mygo.RunOnMain(func() {
		web := objc.ID(v.Page().NativeHandle())
		if web == 0 {
			got <- shot{}
			return
		}
		bounds := objc.Send[nsRect](web, objc.RegisterName("bounds"))
		shown := objc.Send[nsRect](web, objc.RegisterName("visibleRect"))
		rows := kit.VisibleRows(float32(shown.Y), float32(shown.H), float32(bounds.H))
		if rows.H <= 0 || bounds.W <= 0 {
			got <- shot{}
			return
		}
		conf := objc.ID(objc.GetClass("WKSnapshotConfiguration")).Send(objc.RegisterName("new"))
		defer conf.Send(objc.RegisterName("release"))
		conf.Send(objc.RegisterName("setRect:"), nsRect{0, float64(rows.Y), bounds.W, float64(rows.H)})
		done := objc.NewBlock(func(_ objc.Block, img, _ objc.ID) {
			got <- shot{pngOf(img), rows}
		})
		defer done.Release() // WebKit keeps its own copy
		web.Send(objc.RegisterName("takeSnapshotWithConfiguration:completionHandler:"), conf, done)
	})
	select {
	case s := <-got:
		if len(s.png) == 0 {
			return nil, kit.Rows{}, errCapture
		}
		return s.png, s.rows, nil
	case <-time.After(10 * time.Second): // the page closed, or the app is quitting
		return nil, kit.Rows{}, errCapture
	}
}

// pngOf encodes an NSImage as PNG, nil for none. Main thread only.
func pngOf(img objc.ID) []byte {
	if img == 0 {
		return nil
	}
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))
	tiff := img.Send(objc.RegisterName("TIFFRepresentation"))
	if tiff == 0 {
		return nil
	}
	rep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(objc.RegisterName("imageRepWithData:"), tiff)
	if rep == 0 {
		return nil
	}
	none := objc.ID(objc.GetClass("NSDictionary")).Send(objc.RegisterName("dictionary"))
	data := rep.Send(objc.RegisterName("representationUsingType:properties:"), uintptr(4), none) // NSBitmapImageFileTypePNG
	if data == 0 {
		return nil
	}
	png := make([]byte, objc.Send[uintptr](data, objc.RegisterName("length")))
	if len(png) > 0 {
		data.Send(objc.RegisterName("getBytes:length:"), &png[0], uintptr(len(png)))
	}
	return png
}
