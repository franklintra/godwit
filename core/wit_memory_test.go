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
// JavaScript engine included, stays under 150 MB (measured: about 80).
func TestWitRunStaysSmall(t *testing.T) {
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
	stop, top := make(chan struct{}), make(chan uint64)
	go func() {
		var most uint64
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				top <- most
				return
			case <-time.After(5 * time.Millisecond):
				runtime.ReadMemStats(&m)
				most = max(most, m.HeapInuse+m.StackInuse)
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
	t.Logf("%d MB at most, %v for %d requests, the last of %d KB", most>>20, took, len(reqs), len(reqs[len(reqs)-1].Body)>>10)
	require.Greater(t, len(reqs[len(reqs)-1].Body), 300<<10, "the run is a long one")
	require.Less(t, most, uint64(150<<20))
}
