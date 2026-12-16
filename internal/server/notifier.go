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
	waiters map[string]map[chan struct{}]struct{}
	closed  bool
}

func NewNotifier() *Notifier {
	return &Notifier{waiters: make(map[string]map[chan struct{}]struct{})}
}

func (n *Notifier) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = true
	for userID, channels := range n.waiters {
		for ch := range channels {
			close(ch)
		}
		delete(n.waiters, userID)
	}
}

func (n *Notifier) Notify(userID string) {
	n.mu.Lock()
	channels := n.waiters[userID]
	delete(n.waiters, userID)
	n.mu.Unlock()
	for ch := range channels {
		close(ch)
	}
}

// Register creates an independent channel for every waiter. The caller must
// recheck state after registration and always call Unregister.
func (n *Notifier) Register(userID string) (chan struct{}, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, false
	}
	ch := make(chan struct{})
	channels := n.waiters[userID]
	if channels == nil {
		channels = make(map[chan struct{}]struct{})
		n.waiters[userID] = channels
	}
	channels[ch] = struct{}{}
	return ch, true
}

func (n *Notifier) Unregister(userID string, ch chan struct{}) {
	n.mu.Lock()
	defer n.mu.Unlock()
	channels := n.waiters[userID]
	delete(channels, ch)
	if len(channels) == 0 {
		delete(n.waiters, userID)
	}
}

func (n *Notifier) Wait(ctx context.Context, ch <-chan struct{}, d time.Duration) bool {
	if d <= 0 {
		return false
	}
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
