package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"time"

	"github.com/godwit-email/godwit/internal/live"
)

// memLog, for a diagnostic build only, appends the Go runtime's memory
// counters to <dataDir>/memlog/<role>-<pid>.tsv every 10 s, and writes a heap
// profile there when the heap grows a lot, or each hour. It does nothing
// unless that folder exists. A file named "free" in it asks for one
// debug.FreeOSMemory, logged before and after. Profiles hold function names
// and sizes, never mail.
func memLog(dataDir, role string) {
	dir := filepath.Join(dataDir, "memlog")
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return
	}
	base := filepath.Join(dir, fmt.Sprintf("%s-%d", role, os.Getpid()))
	f, err := os.OpenFile(base+".tsv", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	const mb = 1 << 20
	line := func(note string) runtime.MemStats {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		held := m.HeapSys - m.HeapReleased
		fmt.Fprintf(f, "%s\talloc=%d\tinuse=%d\tidle=%d\treleased=%d\theld=%d\tnext=%d\ttotal=%d\tstacks=%d\tothersys=%d\tgc=%d\tforced=%d\tgoroutines=%d\t%s\n",
			time.Now().Format(time.RFC3339), m.HeapAlloc/mb, m.HeapInuse/mb, m.HeapIdle/mb, m.HeapReleased/mb, held/mb, m.NextGC/mb,
			m.TotalAlloc/mb, m.StackInuse/mb, (m.GCSys+m.OtherSys+m.MSpanSys+m.MCacheSys+m.BuckHashSys)/mb, m.NumGC, m.NumForcedGC, runtime.NumGoroutine(), note+" "+live.HiddenBumps())
		return m
	}
	profile := func(why string) {
		p, err := os.OpenFile(fmt.Sprintf("%s-%s-%s.pprof", base, time.Now().Format("0102-150405"), why), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return
		}
		defer p.Close()
		_ = pprof.Lookup("heap").WriteTo(p, 0)
	}
	go func() {
		defer f.Close()
		var peak, lastTotal uint64
		var lastProfile time.Time
		for {
			m := line("")
			grew := m.HeapInuse > peak+peak/4+32*mb
			burst := lastTotal != 0 && m.TotalAlloc-lastTotal > 256*mb
			switch {
			case grew:
				peak = m.HeapInuse
				profile("grew")
				lastProfile = time.Now()
			case burst && time.Since(lastProfile) > time.Minute:
				profile("burst")
				lastProfile = time.Now()
			case time.Since(lastProfile) > time.Hour:
				profile("hourly")
				lastProfile = time.Now()
			}
			lastTotal = m.TotalAlloc
			if ask := filepath.Join(dir, "free"); os.Remove(ask) == nil {
				line("before-free")
				debug.FreeOSMemory()
				line("after-free")
				profile("after-free")
			}
			time.Sleep(10 * time.Second)
		}
	}()
}
