package notify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newmill-platform/internal/ids"
)

func TestDevSenderWritesLocally(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "outbox")
	d, err := NewDevSender(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := ids.NewUUID()
	m := Message{TenantID: tenant, Channel: ChannelEmail, To: "synth.resident@example.test", TemplateID: string(TemplatePropertyEntryNotice),
		Subject: "Notice of entry", Body: "SYNTH body"}
	if _, err := d.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, tenant+".txt"))
	if err != nil || !strings.Contains(string(b), "SYNTH body") {
		t.Fatalf("outbox = %q, %v", b, err)
	}
	m.To = "someone@gmail.com"
	if _, err := d.Send(context.Background(), m); !errors.Is(err, ErrNotSynthetic) {
		t.Errorf("a real-looking address = %v", err)
	}
	m.To, m.TenantID = "synth.resident@example.test", "../x"
	if _, err := d.Send(context.Background(), m); !errors.Is(err, ErrInvalidMessage) {
		t.Errorf("a path tenant = %v", err)
	}
}
