package notify

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"newmill-platform/internal/ids"
)

// DevSender is the Sender until Nicky picks an email and text vendor: it
// appends each message to <dir>/<tenant>.txt (folder and file owner-only)
// on this machine, for local testing. It sends nothing anywhere and logs
// nothing. Like FakeSender it takes synthetic addresses only.
type DevSender struct {
	dir string
	now func() time.Time
	mu  sync.Mutex
	seq int
}

// NewDevSender returns a DevSender writing under dir.
func NewDevSender(dir string, now func() time.Time) (*DevSender, error) {
	if dir == "" {
		return nil, ErrInvalidMessage
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, ErrSendFailed
	}
	if now == nil {
		now = time.Now
	}
	return &DevSender{dir: dir, now: now}, nil
}

// Send implements Sender.
func (d *DevSender) Send(ctx context.Context, m Message) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if !ids.IsUUID(m.TenantID) || m.TemplateID == "" || m.Body == "" || !m.Channel.Valid() ||
		(m.Channel == ChannelSMS && m.Subject != "") || strings.ContainsAny(m.To+m.Subject, "\r\n") {
		return Receipt{}, ErrInvalidMessage
	}
	if !IsSyntheticAddress(m.Channel, m.To) {
		return Receipt{}, ErrNotSynthetic
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := os.OpenFile(filepath.Join(d.dir, m.TenantID+".txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return Receipt{}, ErrSendFailed
	}
	defer f.Close()
	d.seq++
	entry := "---- " + d.now().UTC().Format(time.RFC3339) + " " + string(m.Channel) + " to " + m.To + " (" + m.TemplateID + ")\n"
	if m.Subject != "" {
		entry += "Subject: " + m.Subject + "\n"
	}
	entry += m.Body + "\n"
	if _, err := f.WriteString(entry); err != nil {
		return Receipt{}, ErrSendFailed
	}
	return Receipt{ProviderMessageID: "dev-" + strconv.Itoa(d.seq)}, nil
}
