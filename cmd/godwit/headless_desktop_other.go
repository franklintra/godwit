//go:build !darwin && !windows

package main

import (
	"os"
	"runtime"
)

func hasGraphicalSession() bool {
	return runtime.GOOS == "linux" && linuxHasDisplay(os.Getenv)
}

func disableAutomaticTermination() {}

// quitEndsSession is macOS's: elsewhere MyGo reports the session's end
// itself (QuitEvent.SessionEnding), or hears of none (Linux's SIGTERM).
func quitEndsSession() bool { return false }
