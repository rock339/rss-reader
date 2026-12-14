package server

import (
	"context"
	"sync"
	"time"
)

// Notifier wakes long-poll requests for a user. It is intentionally in-process:
// the primary SQLite deployment is single-instance. A PostgreSQL deployment
// replaces this with LISTEN/NOTIFY behind the same interface.
type Notifier struct {
	mu      sync.Mutex
	waiters map[string]chan struct{}
}

func NewNotifier() *Notifier {
	return &Notifier{waiters: make(map[string]chan struct{})}
}

func (n *Notifier) Notify(userID string) {
	n.mu.Lock()
	ch := n.waiters[userID]
	delete(n.waiters, userID)
	n.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (n *Notifier) Wait(ctx context.Context, userID string, d time.Duration) bool {
	if d <= 0 {
		return false
	}
	n.mu.Lock()
	ch := n.waiters[userID]
	if ch == nil {
		ch = make(chan struct{}, 1)
		n.waiters[userID] = ch
	}
	n.mu.Unlock()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
		return false
	case <-ctx.Done():
		return false
	}
}
