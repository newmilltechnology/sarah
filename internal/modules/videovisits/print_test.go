package videovisits

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestNothingSecretIsPrinted(t *testing.T) {
	secret, hash, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	now := time.Date(2026, 3, 2, 15, 0, 0, 0, time.UTC)
	tok := JoinToken{ID: "11111111-1111-4111-8111-111111111111", TenantID: "22222222-2222-4222-8222-222222222222",
		VisitID: "33333333-3333-4333-8333-333333333333", Role: GuestRole, Hash: hash, ExpiresAt: now, Synthetic: true}
	room := "fake-room-SYNTH-secret-room"
	visit := Visit{ID: "44444444-4444-4444-8444-444444444444", TenantID: tok.TenantID, Provider: "fake",
		ProviderRoom: room, Status: Scheduled, Synthetic: true}

	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		fmt.Fprintf(&out, verb+"\n", tok)
		fmt.Fprintf(&out, verb+"\n", visit)
		fmt.Fprintf(&out, verb+"\n", &tok)
		fmt.Fprintf(&out, verb+"\n", &visit)
	}
	out.WriteString(tok.String() + visit.String() + tok.GoString() + visit.GoString())
	log := slog.New(slog.NewJSONHandler(&out, nil))
	log.Info("x", "token", tok, "visit", visit)

	text := out.String()
	bad := []string{secret, hex.EncodeToString(hash[:]), fmt.Sprint(hash[:]), room}
	for _, b := range bad {
		if strings.Contains(text, b) {
			t.Fatal("printed output carries a secret, hash or room id")
		}
	}
	if !strings.Contains(text, tok.ID) || !strings.Contains(text, visit.ID) {
		t.Fatal("printed output lost the ids")
	}
}
