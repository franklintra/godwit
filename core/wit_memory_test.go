package core

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/godwit-email/godwit/core/internal/testllm"
	"github.com/godwit-email/godwit/core/wittest"
)

// A phone has little memory for an app that is not in front: a long run, its
// JavaScript engine included, stays under 150 MB. Go's collector lets the heap
// grow to twice what is in use, so that is what is measured (about 30 MB; on
// its own, a run takes 70 to 86 MB in all).
func TestWitRunStaysSmall(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector has a memory of its own")
	}
	p := newWitPhone(t)
	for i := range 12 {
		p.door.AddTool(wittest.Tool{Name: fmt.Sprint("tool_", i), Arg: "q", Description: strings.Repeat("what it does ", 40)})
	}
	body := strings.Repeat("Lorem ipsum dolor sit amet, consectetur. ", 1500)
	for i := range 18 {
		addMessage(t, p.s, fmt.Sprint("Long ", i), "Bob <bob@example.com>", body+"harbour", "", int64(1_700_000_200+i))
	}
	p.door.LLM.Script(testllm.Turn{Calls: []testllm.Call{{Name: "search_mail", Args: `{"query":"harbour"}`}}})
	for i := range 8 {
		p.door.LLM.Script(testllm.Turn{Calls: []testllm.Call{{Name: "get_message", Args: fmt.Sprintf(`{"id":%d}`, i+1)}, {Name: "get_message", Args: fmt.Sprintf(`{"id":%d}`, i+9)}}})
	}
	inUse := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := inUse()
	stop, top := make(chan struct{}), make(chan uint64)
	go func() {
		most := before
		for {
			select {
			case <-stop:
				top <- most - before
				return
			case <-time.After(20 * time.Millisecond):
				most = max(most, inUse())
			}
		}
	}()
	start := time.Now()
	evs := p.ask(t, p.conv(t).ID, "read it all")
	took := time.Since(start)
	close(stop)
	most := <-top
	require.Equal(t, "done", evs[len(evs)-1].Kind, "%+v", evs[len(evs)-1].Err)
	reqs := p.door.LLM.Requests()
	t.Logf("%d MB in use at most, %v for %d requests, the last of %d KB", most>>20, took, len(reqs), len(reqs[len(reqs)-1].Body)>>10)
	require.Greater(t, len(reqs[len(reqs)-1].Body), 300<<10, "the run is a long one")
	require.Less(t, most, uint64(75<<20))
}
