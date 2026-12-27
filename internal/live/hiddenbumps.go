package live

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
)

// Diagnostic build only: who Bumps directly while every window is hidden.
var (
	hiddenBumpsMu sync.Mutex
	hiddenBumps   = map[string]int{}
)

func noteHiddenBump() {
	var pcs [6]uintptr
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs[:])])
	var who []string
	for {
		f, more := frames.Next()
		who = append(who, fmt.Sprintf("%s:%d", f.Function[strings.LastIndex(f.Function, "/")+1:], f.Line))
		if !more || len(who) == 4 {
			break
		}
	}
	hiddenBumpsMu.Lock()
	hiddenBumps[strings.Join(who, " < ")]++
	hiddenBumpsMu.Unlock()
}

// HiddenBumps is the count of those Bumps, by caller.
func HiddenBumps() string {
	hiddenBumpsMu.Lock()
	defer hiddenBumpsMu.Unlock()
	return fmt.Sprint(hiddenBumps)
}
