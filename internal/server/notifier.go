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
	closed  bool
}

func NewNotifier() *Notifier {
	return &Notifier{waiters: make(map[string]chan struct{})}
}

// Close wakes every current and future waiter so HTTP shutdown cannot be
// delayed by the long-poll timeout.
func (n *Notifier) Close() {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.closed = true
	channels := n.waiters
	n.waiters = make(map[string]chan struct{})
	n.mu.Unlock()
	for _, ch := range channels {
		close(ch)
	}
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
	if n.closed {
		n.mu.Unlock()
		return false
	}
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
