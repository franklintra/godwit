package app

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestNotificationClaimsConcurrent(t *testing.T) {
	var claims NotificationClaims
	var won atomic.Int64
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			if claims.Claim(7) {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if got := won.Load(); got != 1 {
		t.Fatalf("claims = %d, want 1", got)
	}
	if !claims.Claim(8) {
		t.Fatal("another message was suppressed")
	}
}
