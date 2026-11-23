package notify

import (
	"context"
	"sync"
)

// DeferredSender is the Sender the notifications module publishes while the
// server is wired, before the real one can be built (the dev outbox needs
// the data folder, which is known only once the server's dependencies are
// complete). Until Set is called every Send fails, so nothing is sent and
// the send log lets the message be tried again.
type DeferredSender struct {
	mu sync.RWMutex
	s  Sender
}

// Set gives d its Sender, once. A nil Sender, or a second Set, is refused.
func (d *DeferredSender) Set(s Sender) error {
	if s == nil {
		return ErrMissingDependency
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.s != nil {
		return ErrMissingDependency
	}
	d.s = s
	return nil
}

// Ready reports whether d has its Sender.
func (d *DeferredSender) Ready() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.s != nil
}

// Send implements Sender.
func (d *DeferredSender) Send(ctx context.Context, m Message) (Receipt, error) {
	d.mu.RLock()
	s := d.s
	d.mu.RUnlock()
	if s == nil {
		return Receipt{}, ErrSendFailed
	}
	return s.Send(ctx, m)
}
