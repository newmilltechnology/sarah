package customerweb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DevSender is the only Sender until Nicky picks an email and text vendor:
// it appends each message to <dir>/<tenant>.txt (folder and file owner-only)
// on this machine, for local testing with synthetic customers. It sends
// nothing anywhere and logs nothing.
type DevSender struct {
	dir string
	mu  sync.Mutex
	now func() time.Time
}

// NewDevSender returns a DevSender writing under dir.
func NewDevSender(dir string, now func() time.Time) (*DevSender, error) {
	if dir == "" {
		return nil, errors.New("customerweb: dev outbox folder")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.New("customerweb: dev outbox folder")
	}
	if now == nil {
		now = time.Now
	}
	return &DevSender{dir: dir, now: now}, nil
}

// Send implements Sender.
func (d *DevSender) Send(ctx context.Context, tenantID, channel, address, text string) error {
	if strings.ContainsAny(tenantID, `/\.`) || strings.ContainsAny(address+channel, "\r\n") {
		return errors.New("customerweb: bad message")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := os.OpenFile(filepath.Join(d.dir, tenantID+".txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.New("customerweb: dev outbox")
	}
	defer f.Close()
	line := d.now().UTC().Format(time.RFC3339) + " " + channel + " " + address + ": " + text + "\n"
	if _, err := f.WriteString(line); err != nil {
		return errors.New("customerweb: dev outbox")
	}
	return nil
}
