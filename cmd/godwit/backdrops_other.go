//go:build !windows

package main

// windowsBuild is the running Windows build number: none off Windows.
func windowsBuild() uint32 { return 0 }
