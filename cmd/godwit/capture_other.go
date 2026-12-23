//go:build !darwin

package main

import (
	"github.com/egoist/mygo"
	"github.com/godwit-email/godwit/internal/kit"
)

// captureVisible screenshots v's page, all of it: its system's web view takes
// no part of one.
func captureVisible(v *mygo.WebView) ([]byte, kit.Rows, error) {
	png, err := v.CapturePage()
	return png, kit.Rows{}, err
}
