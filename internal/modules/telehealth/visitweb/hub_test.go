package visitweb

import (
	"errors"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/modules/telehealth"
)

const visitID = "99999999-9999-4999-8999-999999999999"

func TestHubReplaceAndLeave(t *testing.T) {
	h := NewHub()
	if err := h.Send(tenantA, visitID, telehealth.ClientRole, Message{Type: TypeICE}); !errors.Is(err, ErrNoPeer) {
		t.Fatalf("got %v", err)
	}
	old, _ := h.Subscribe(tenantA, visitID, telehealth.ClinicianRole)
	cur, leave := h.Subscribe(tenantA, visitID, telehealth.ClinicianRole)
	if _, open := <-old; open {
		t.Fatal("replaced connection still open")
	}
	if err := h.Send(tenantA, visitID, telehealth.ClientRole, Message{Type: TypeICE}); err != nil {
		t.Fatal(err)
	}
	if m := <-cur; m.Type != TypeICE {
		t.Fatalf("got %+v", m)
	}
	if err := h.Send("other-tenant", visitID, telehealth.ClientRole, Message{Type: TypeICE}); !errors.Is(err, ErrNoPeer) {
		t.Fatal("a message crossed tenants")
	}
	leave()
	leave()
	if err := h.Send(tenantA, visitID, telehealth.ClientRole, Message{Type: TypeICE}); !errors.Is(err, ErrNoPeer) {
		t.Fatal("left side still reachable")
	}
}

func TestHubSlowReader(t *testing.T) {
	h := NewHub()
	_, leave := h.Subscribe(tenantA, visitID, telehealth.ClinicianRole)
	defer leave()
	var err error
	for range hubBuffer + 1 {
		err = h.Send(tenantA, visitID, telehealth.ClientRole, Message{Type: TypeICE})
	}
	if !errors.Is(err, ErrSlow) {
		t.Fatalf("got %v", err)
	}
}

func TestHubConcurrent(t *testing.T) {
	h := NewHub()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(2)
		role := telehealth.ClientRole
		if i%2 == 0 {
			role = telehealth.ClinicianRole
		}
		go func() {
			defer wg.Done()
			ch, leave := h.Subscribe(tenantA, visitID, role)
			go func() {
				for range ch {
				}
			}()
			time.Sleep(time.Millisecond)
			leave()
		}()
		go func() {
			defer wg.Done()
			_ = h.Send(tenantA, visitID, role, Message{Type: TypeICE})
		}()
	}
	wg.Wait()
}

func TestSessionsExpire(t *testing.T) {
	s := newSessions()
	now := start
	v, err := s.add(session{tenantID: tenantA, visitID: visitID, role: telehealth.ClientRole, expires: now.Add(time.Hour)}, now)
	if err != nil || len(v) != 43 {
		t.Fatal("no session")
	}
	if _, ok := s.get(v, now.Add(59*time.Minute)); !ok {
		t.Fatal("live session refused")
	}
	if _, ok := s.get(v, now.Add(time.Hour)); ok {
		t.Fatal("expired session accepted")
	}
	if _, ok := s.get(v, now); ok {
		t.Fatal("expired session not removed")
	}
	if _, ok := s.get("short", now); ok {
		t.Fatal("bad value accepted")
	}
}
