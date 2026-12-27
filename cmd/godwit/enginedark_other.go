//go:build !darwin

package main

import "github.com/egoist/mygo"

// enableEngineDark: only macOS's WebKit darkens light pages itself.
func enableEngineDark(*mygo.Page) bool { return false }
