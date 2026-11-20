package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"

	"newmill-platform/internal/phiguard"
)

const (
	synthTenant = "00000000-0000-4000-8000-000000000001"
	synthAppt   = "00000000-0000-4000-8000-0000000000a1"
	synthEmail  = "synth.client@example.com"
	synthPhone  = "+12025550123"
	secretBody  = "SYNTH body marker 7c1e"
	secretSubj  = "SYNTH subject marker 9d2f"
)

func synthMessage(c Channel) Message {
	m := Message{TenantID: synthTenant, Channel: c, TemplateID: string(TemplateAppointmentReminder), RefID: synthAppt, Body: secretBody}
	if c == ChannelEmail {
		m.To = synthEmail
		m.Subject = secretSubj
	} else {
		m.To = synthPhone
	}
	return m
}

func TestChannelValid(t *testing.T) {
	if !ChannelEmail.Valid() || !ChannelSMS.Valid() {
		t.Fatal("known channels must be valid")
	}
	for _, c := range []Channel{"", "fax", "EMAIL"} {
		if c.Valid() {
			t.Errorf("channel %q must not be valid", c)
		}
	}
}

func TestMessageNeverPrintsPHI(t *testing.T) {
	m := synthMessage(ChannelEmail)
	for _, verb := range []string{"%v", "%+v", "%s", "%#v"} {
		out := fmt.Sprintf(verb, m)
		for _, secret := range []string{m.To, m.Subject, m.Body} {
			if strings.Contains(out, secret) {
				t.Errorf("%s of a Message shows PHI", verb)
			}
		}
		if !strings.Contains(out, synthAppt) {
			t.Errorf("%s of a Message should show its ref id", verb)
		}
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("sent", slog.Any("msg", m))
	for _, secret := range []string{m.To, m.Subject, m.Body} {
		if strings.Contains(buf.String(), secret) {
			t.Error("slog output of a Message shows PHI")
		}
	}
	for _, key := range []string{"tenant_id", "channel", "template_id", "ref_id"} {
		if !strings.Contains(buf.String(), `"`+key+`"`) {
			t.Errorf("slog output lacks %s", key)
		}
	}
}

func TestIsSyntheticAddress(t *testing.T) {
	cases := []struct {
		c    Channel
		to   string
		want bool
	}{
		{ChannelEmail, "synth.a@example.com", true},
		{ChannelEmail, "synth.a@EXAMPLE.org", true},
		{ChannelEmail, "synth.a@example.net", true},
		{ChannelEmail, "synth.a@clinic.invalid", true},
		{ChannelEmail, "synth.a@clinic.test", true},
		{ChannelEmail, "synth.a@example.com.evil.org", false},
		{ChannelEmail, "synth.a@gmail.com", false},
		{ChannelEmail, "synth.a@example.com ", false},
		{ChannelEmail, "synth a@example.com", false},
		{ChannelEmail, "a@b@example.com", false},
		{ChannelEmail, "@example.com", false},
		{ChannelEmail, "synth.a@", false},
		{ChannelEmail, "synth.a@.test", false},
		{ChannelEmail, "synth.a@invalid", false},
		{ChannelEmail, "", false},
		{ChannelEmail, strings.Repeat("a", 250) + "@example.com", false},
		{ChannelEmail, "synth\x00@example.com", false},
		{ChannelSMS, "+12025550100", true},
		{ChannelSMS, "+12025550199", true},
		{ChannelSMS, "+12025550200", false},
		{ChannelSMS, "+15553450100", false},
		{ChannelSMS, "+15555550100", true},
		{ChannelSMS, "+12025550123 ", false},
		{ChannelSMS, "12025550123", false},
		{ChannelSMS, "+10025550123", false},
		{ChannelSMS, "+442025550123", false},
		{ChannelSMS, synthEmail, false},
		{ChannelEmail, synthPhone, false},
		{"fax", "+12025550123", false},
	}
	for _, tc := range cases {
		if got := IsSyntheticAddress(tc.c, tc.to); got != tc.want {
			t.Errorf("IsSyntheticAddress(%s, case %q) = %v, want %v", tc.c, tc.to, got, tc.want)
		}
	}
}

func TestFakeSenderKeepsMessages(t *testing.T) {
	f := NewFakeSender()
	ctx := context.Background()
	r1, err := f.Send(ctx, synthMessage(ChannelEmail))
	if err != nil || r1.ProviderMessageID != "fake-1" {
		t.Fatalf("first send: %v %q", err, r1.ProviderMessageID)
	}
	r2, err := f.Send(ctx, synthMessage(ChannelSMS))
	if err != nil || r2.ProviderMessageID != "fake-2" {
		t.Fatalf("second send: %v %q", err, r2.ProviderMessageID)
	}
	sent := f.Sent()
	if len(sent) != 2 || sent[0].Channel != ChannelEmail || sent[1].Channel != ChannelSMS {
		t.Fatalf("Sent() = %d messages in the wrong order", len(sent))
	}
	sent[0].Body = "changed"
	if f.Sent()[0].Body != secretBody {
		t.Fatal("Sent() must return copies")
	}
	f.Reset()
	if len(f.Sent()) != 0 {
		t.Fatal("Reset must empty the sender")
	}
}

func TestFakeSenderRefuses(t *testing.T) {
	f := NewFakeSender()
	ctx := context.Background()
	bad := map[string]func(*Message){
		"no tenant":   func(m *Message) { m.TenantID = "" },
		"no template": func(m *Message) { m.TemplateID = "" },
		"no body":     func(m *Message) { m.Body = "" },
		"bad channel": func(m *Message) { m.Channel = "fax" },
		"sms subject": func(m *Message) { m.Subject = "x" },
	}
	for name, mutate := range bad {
		m := synthMessage(ChannelSMS)
		mutate(&m)
		if _, err := f.Send(ctx, m); !errors.Is(err, ErrInvalidMessage) {
			t.Errorf("%s: err = %v, want ErrInvalidMessage", name, err)
		}
	}
	m := synthMessage(ChannelEmail)
	m.To = "someone@gmail.com"
	if _, err := f.Send(ctx, m); !errors.Is(err, ErrNotSynthetic) {
		t.Errorf("real-looking address: err = %v, want ErrNotSynthetic", err)
	}
	f.FailNext()
	if _, err := f.Send(ctx, synthMessage(ChannelEmail)); !errors.Is(err, ErrSendFailed) {
		t.Errorf("FailNext: err = %v, want ErrSendFailed", err)
	}
	if _, err := f.Send(ctx, synthMessage(ChannelEmail)); err != nil {
		t.Errorf("after one failure the next send must work: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.Send(cctx, synthMessage(ChannelEmail)); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled context: err = %v", err)
	}
	if len(f.Sent()) != 1 {
		t.Fatalf("only the one good send should be kept, got %d", len(f.Sent()))
	}
	for _, err := range []error{ErrInvalidMessage, ErrNotSynthetic, ErrSendFailed} {
		ce := phiguard.ClientOf(err)
		if err.Error() != string(ce.Code) {
			t.Errorf("error text %q is not its code", err.Error())
		}
	}
}

func TestFakeSenderConcurrent(t *testing.T) {
	f := NewFakeSender()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.Send(context.Background(), synthMessage(ChannelSMS)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	sent := f.Sent()
	if len(sent) != 50 {
		t.Fatalf("kept %d, want 50", len(sent))
	}
	r, _ := f.Send(context.Background(), synthMessage(ChannelSMS))
	if r.ProviderMessageID != "fake-"+strconv.Itoa(51) {
		t.Fatalf("receipt after 50 = %q", r.ProviderMessageID)
	}
}
