package heap

import (
	"testing"
	"testing/synctest"
	"time"
)

// TestReleaseOnceABurst: calls close together free once, after the last.
func TestReleaseOnceABurst(t *testing.T) {
	was := free
	t.Cleanup(func() { free = was })
	synctest.Test(t, func(t *testing.T) {
		n := 0
		free = func() { n++ }
		for range 5 {
			Release()
			time.Sleep(settle / 2)
			synctest.Wait()
		}
		if n != 0 {
			t.Fatalf("freed %d times during the burst", n)
		}
		time.Sleep(settle)
		synctest.Wait()
		if n != 1 {
			t.Fatalf("freed %d times after the burst, want 1", n)
		}
		Release()
		time.Sleep(settle)
		synctest.Wait()
		if n != 2 {
			t.Fatalf("freed %d times after a later call, want 2", n)
		}
	})
}
