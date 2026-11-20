package notify

import (
	"context"
	"strconv"
	"sync"
)

// FakeSender is a Sender that keeps messages in memory and sends nothing. It
// accepts synthetic addresses only (IsSyntheticAddress). It writes nothing to
// stdout, stderr or any log, and is safe for concurrent use.
type FakeSender struct {
	mu       sync.Mutex
	sent     []Message
	seq      int
	failNext bool
}

// NewFakeSender returns an empty FakeSender.
func NewFakeSender() *FakeSender { return &FakeSender{} }

// Send checks m and keeps a copy of it.
func (f *FakeSender) Send(ctx context.Context, m Message) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if m.TenantID == "" || m.TemplateID == "" || m.Body == "" || !m.Channel.Valid() ||
		(m.Channel == ChannelSMS && m.Subject != "") {
		return Receipt{}, ErrInvalidMessage
	}
	if !IsSyntheticAddress(m.Channel, m.To) {
		return Receipt{}, ErrNotSynthetic
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNext {
		f.failNext = false
		return Receipt{}, ErrSendFailed
	}
	f.seq++
	f.sent = append(f.sent, m)
	return Receipt{ProviderMessageID: "fake-" + strconv.Itoa(f.seq)}, nil
}

// FailNext makes the next Send that passes its checks fail with ErrSendFailed.
func (f *FakeSender) FailNext() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext = true
}

// Sent returns copies of the messages kept, in send order.
func (f *FakeSender) Sent() []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Message, len(f.sent))
	copy(out, f.sent)
	return out
}

// Reset forgets every message kept. The receipt sequence keeps counting.
func (f *FakeSender) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = nil
	f.failNext = false
}
