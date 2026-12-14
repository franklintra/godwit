package main

import "golang.org/x/sys/windows"

// windowsBuild is the running Windows build number.
func windowsBuild() uint32 { return windows.RtlGetVersion().BuildNumber }
