package core

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

func sysPhysicalMemory() uint64 {
	n, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return n
}

// quarantined reports the quarantine flag macOS refuses to load libraries with.
func quarantined(path string) bool {
	_, err := unix.Getxattr(path, "com.apple.quarantine", nil)
	return err == nil
}

// markFromInternet quarantines path, so Gatekeeper checks it before it runs.
func markFromInternet(path string) error {
	return unix.Setxattr(path, "com.apple.quarantine", fmt.Appendf(nil, "0081;%x;Godwit;", time.Now().Unix()), 0)
}
