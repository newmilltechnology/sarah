//go:build !assembly || m_scheduling

package main

import (
	"context"
	"newmill-platform/client/coreclient"

	"net/http"
	"strings"
)

// The scheduling module's part of the window: the schedule and the
// appointment actions. It registers from a package-level variable, as the
// customers module does, so that Schedule stays second in the nav.
var _ = registerSchedulingWindow()

func registerSchedulingWindow() bool {
	registerWindow(windowModule{
		Name: "scheduling", Show: notPropertyBuild,
		Nav: []navLink{{Key: "schedule", Label: "Schedule", Href: "/schedule"}},
		Match: func(path string) bool {
			return path == "/schedule" || strings.HasPrefix(path, "/appointments/")
		},
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) {
			switch path := r.URL.Path; {
			case path == "/schedule":
				h.schedulePage(w, r)
			case strings.HasPrefix(path, "/appointments/") && r.Method == http.MethodPost:
				h.appointmentAction(w, r, strings.TrimPrefix(path, "/appointments/"))
			default:
				writePlain(w, http.StatusNotFound, "not found\n")
			}
		},
	})
	return true
}

// neutralScheduleWords are scheduling's own words, used when the server
// does not say (an older server, or a failed call).
var neutralScheduleWords = map[string]string{
	"staff": "Staff member", "staff_plural": "Staff", "customer": "Customer", "customer_plural": "Customers",
	"bookable_type": "Booking type", "appointment": "Appointment",
}

// scheduleWordsAPI is the server's words call (coreclient.ScheduleWords).
type scheduleWordsAPI interface {
	ScheduleWords(ctx context.Context) (map[string]string, error)
}

// scheduleWords is the build's words for scheduling's things: the
// server's (the industry layer's, such as the clinic's "Clinician"), each
// missing one neutral.
func (h *liveHandler) scheduleWords(ctx context.Context) map[string]string {
	out := map[string]string{}
	for k, v := range neutralScheduleWords {
		out[k] = v
	}
	if api, ok := h.api.(scheduleWordsAPI); ok {
		if got, err := api.ScheduleWords(ctx); err == nil {
			for k, v := range got {
				if _, known := out[k]; known && v != "" {
					out[k] = v
				}
			}
		}
	}
	return out
}

// bookable reports whether staff member s can hold appointments on the
// schedule: in a build that offers the clinician role (the clinic and the
// clinical suites) the clinicians; in any other build every staff member,
// since its roles name no one in particular.
func bookable(me coreclient.Me, s coreclient.Staff) bool {
	if clinicalBuild(me) {
		return s.Role == "clinician"
	}
	return true
}
