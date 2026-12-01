//go:build !darwin

package main

import "github.com/egoist/mygo"

// quickLook opens path: only macOS has a system preview to show it in.
func quickLook(path string) error { return mygo.Shell.OpenPath(path) }
