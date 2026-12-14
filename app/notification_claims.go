package app

import (
	"sync"
	"time"
)

// NotificationClaims coordinates ordinary notifications and sign-in banners.
// Claim before calling the platform: the mutex never covers a platform call,
// which may wait for notification authorization. The zero value is ready to use.
// Claims outlive the fifteen-minute recent-code window and are pruned lazily.
type NotificationClaims struct {
	mu   sync.Mutex
	sent map[int64]time.Time
}

// Release lets another alert path retry a failed platform delivery.
func (c *NotificationClaims) Release(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sent, id)
}

// Claim returns true for the first alert path to claim a message.
func (c *NotificationClaims) Claim(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for id, at := range c.sent {
		if now.Sub(at) > 30*time.Minute {
			delete(c.sent, id)
		}
	}
	if _, ok := c.sent[id]; ok {
		return false
	}
	if c.sent == nil {
		c.sent = make(map[int64]time.Time)
	}
	c.sent[id] = now
	return true
}
