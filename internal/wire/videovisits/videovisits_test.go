package videovisits

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/scheduling"
	portalw "newmill-platform/internal/wire/portal"
	"newmill-platform/internal/wire/wireutil"
)

type fakeAppts struct {
	a   scheduling.Appointment
	ok  bool
	err error
}

func (f fakeAppts) Get(ctx context.Context, tenantID, apptID string) (scheduling.Appointment, bool, error) {
	return f.a, f.ok, f.err
}

func TestVideoVisitsAppointments(t *testing.T) {
	start := time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)
	base := scheduling.Appointment{
		ID: "7777aaaa-7777-4777-8777-77777777abcd", TenantID: "11111111-1111-4111-8111-111111111111",
		StaffID: "33333333-3333-4333-8333-333333333333", CustomerRef: "66666666-6666-4666-8666-666666666666",
		Start: start, End: start.Add(50 * time.Minute), Synthetic: true,
	}
	for _, c := range []struct {
		status   scheduling.Status
		bookable bool
	}{
		{scheduling.Booked, true}, {scheduling.Confirmed, true},
		{scheduling.Cancelled, false}, {scheduling.LateCancelled, false},
		{scheduling.NoShow, false}, {scheduling.Attended, false},
	} {
		a := base
		a.Status = c.status
		got, ok, err := telehealthAppointments{fakeAppts{a: a, ok: true}}.Appointment(context.Background(), a.TenantID, a.ID)
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", c.status, ok, err)
		}
		if got.Bookable != c.bookable || got.ID != a.ID || got.TenantID != a.TenantID || got.HostID != a.StaffID ||
			got.GuestRef != a.CustomerRef || !got.Start.Equal(a.Start) || !got.End.Equal(a.End) || !got.Synthetic {
			t.Fatalf("%s: mapped wrong", c.status)
		}
	}
	if _, ok, err := (telehealthAppointments{fakeAppts{}}).Appointment(context.Background(), "", ""); ok || err != nil {
		t.Fatal("missing appointment should be not found, no error")
	}
	boom := errors.New("store failed")
	if _, ok, err := (telehealthAppointments{fakeAppts{ok: true, err: boom}}).Appointment(context.Background(), "", ""); ok || !errors.Is(err, boom) {
		t.Fatal("store error should pass through, not found")
	}
}

func TestClinicalVideoWordsAreValid(t *testing.T) {
	if !clinicalVideoWords.Valid() {
		t.Fatal("the clinical words would fall back to the neutral ones")
	}
}

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "videovisits" || len(m.Requires) != 1 || m.Requires[0] != "scheduling" ||
		m.Migrations == nil || m.Settings == nil {
		t.Fatalf("videovisits module %+v", m)
	}
	// Telehealth needs the build's settings; without them it refuses.
	if _, _, err := Telehealth(nil, fakeAppts{}, "https://127.0.0.1:8444", nil, nil); err == nil {
		t.Fatal("Telehealth built without settings")
	}
}

// mapEnv reads a configuration map as an Env function.
func mapEnv(m map[string]string) func(string) string {
	return func(key string) string { return m[key] }
}

func TestTurnConfig(t *testing.T) {
	if cfg, err := TurnConfig(mapEnv(map[string]string{})); cfg != nil || err != nil {
		t.Fatalf("none set = %v, %v; want off", cfg, err)
	}
	good := map[string]string{wireutil.EnvTurnListen: "0.0.0.0:3478", wireutil.EnvTurnPublicIP: "203.0.113.10", wireutil.EnvTurnPorts: "49160-49200"}
	cfg, err := TurnConfig(mapEnv(good))
	if err != nil || cfg == nil || cfg.PortMin != 49160 || cfg.PortMax != 49200 {
		t.Fatalf("all set = %+v, %v", cfg, err)
	}
	for _, drop := range []string{wireutil.EnvTurnListen, wireutil.EnvTurnPublicIP, wireutil.EnvTurnPorts} {
		env := map[string]string{}
		for k, v := range good {
			if k != drop {
				env[k] = v
			}
		}
		if _, err := TurnConfig(mapEnv(env)); !errors.Is(err, ErrTurnConfig) {
			t.Errorf("without %s: %v", drop, err)
		}
	}
	for k, bad := range map[string]string{wireutil.EnvTurnPublicIP: "SYNTH-not-an-ip", wireutil.EnvTurnPorts: "SYNTH-ports"} {
		env := map[string]string{}
		for kk, v := range good {
			env[kk] = v
		}
		env[k] = bad
		_, err := TurnConfig(mapEnv(env))
		if !errors.Is(err, ErrTurnConfig) {
			t.Errorf("bad %s: %v", k, err)
		} else if strings.Contains(err.Error(), bad) {
			t.Errorf("error echoes the value of %s", k)
		}
	}
}

// The module hands the portal its pages, and they refuse a half-set TURN
// relay before building anything, which stops the server's start.
func TestPagesRefuseHalfTurn(t *testing.T) {
	c := &module.Context{Env: mapEnv(map[string]string{"NEWMILL_TURN_LISTEN": "0.0.0.0:3478"})}
	if err := Module().Data(c); err != nil {
		t.Fatal(err)
	}
	p, ok := module.Get[portalw.Pages](c, portalw.ServicePagesVideoVisits)
	if !ok {
		t.Fatal("video visits published no portal pages")
	}
	if _, err := p(context.Background(), c, portalw.PagesIn{PublicBaseURL: "https://127.0.0.1:8444"}); err == nil {
		t.Fatal("half a relay accepted")
	}
}
