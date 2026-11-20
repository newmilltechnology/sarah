package telehealth

import (
	"context"
	"strconv"
	"time"

	"newmill-platform/internal/settings"
)

// The keys of the telehealth settings. The core stores, shows, locks and
// audits the values; this module only declares them and reads them.
const (
	KeyEnabled     = "telehealth.enabled"
	KeyOpenEarly   = "telehealth.open_early_minutes"
	KeyWaitingRoom = "telehealth.waiting_room"
)

// Settings declares the telehealth settings for the core's Settings page, in
// a fixed order. Serverwire registers it with the core. Each call returns a
// fresh slice.
func Settings() []settings.Def {
	return []settings.Def{
		{
			Key:     KeyEnabled,
			Label:   "Video visits",
			Help:    "Lets clinicians hold video visits for scheduled appointments.",
			Kind:    settings.Bool,
			Default: "false",
		},
		{
			Key:     KeyOpenEarly,
			Label:   "Open a visit early by (minutes)",
			Help:    "How long before an appointment starts the clinician can open its video visit.",
			Kind:    settings.Int,
			Min:     0,
			Max:     60,
			Default: strconv.Itoa(int(DefaultEarly / time.Minute)),
		},
		{
			Key:     KeyWaitingRoom,
			Label:   "Waiting room",
			Help:    "The client waits until the clinician admits them.",
			Kind:    settings.Bool,
			Default: "true",
		},
	}
}

// OpenEarly reads how early a clinic lets a visit open. On any error it
// returns DefaultEarly with the error.
func OpenEarly(ctx context.Context, s *settings.Settings, tenantID string) (time.Duration, error) {
	v, err := s.Get(ctx, tenantID, KeyOpenEarly)
	if err != nil {
		return DefaultEarly, err
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return DefaultEarly, err
	}
	return time.Duration(n) * time.Minute, nil
}
