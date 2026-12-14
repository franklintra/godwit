//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestReadSQL(t *testing.T) {
	ms := func(n int64) int64 { return 1_000_000_000_000 + n*1_000_000 }
	line := func(s, e int64, kind, tag, stmt string) string {
		return strconv.FormatInt(ms(s), 10) + "\t" + strconv.FormatInt(ms(e), 10) + "\t" + kind + "\t" + tag + "\t" + stmt + "\n"
	}
	trace := line(0, 10, "x", "", "UPDATE sync") + // the backend's own, 0-10
		line(2, 12, "q", "godwit-ui/GetThread#1", "SELECT queued") + // waits 2-10
		line(11, 13, "t2", "godwit-ui/SetFlags#2", "UPDATE flag") + // waits 11-12
		line(0, 3, "q@R:i", "godwit-ui/ListThreads#3", "SELECT other") // another connection: no wait
	path := filepath.Join(t.TempDir(), "sql.tsv")
	if err := os.WriteFile(path, []byte(trace), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := readSQL(path)
	if len(calls) != 4 {
		t.Fatalf("calls %d", len(calls))
	}
	by := map[string]sqlCall{}
	for _, c := range calls {
		by[c.Stmt] = c
	}
	if c := by["SELECT queued"]; c.Lane != "W" || c.Wait != 8*time.Millisecond || c.Exec != 2*time.Millisecond || c.Client != "godwit-ui" || c.Method != "GetThread" {
		t.Errorf("queued: %+v", c)
	}
	if c := by["UPDATE flag"]; c.Wait != time.Millisecond {
		t.Errorf("flag: %+v", c)
	}
	if c := by["SELECT other"]; c.Lane != "R" || c.Class != "i" || c.Wait != 0 {
		t.Errorf("other connection: %+v", c)
	}
	from, to := time.Unix(0, ms(0)), time.Unix(0, ms(20))
	conns := busyShare(calls, from, to)
	if b := conns["W"]; b.All < 0.64 || b.All > 0.66 || b.Background < 0.49 || b.Background > 0.51 { // W ran 0-13 of 20 ms, 0-10 for the backend
		t.Errorf("W busy %+v", b)
	}
	if got := lanesIn(calls); len(got) != 2 || got[0] != "R" || got[1] != "W" {
		t.Errorf("connections %v", got)
	}
}
