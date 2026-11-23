package videovisits

import "time"

// DefaultEarly is how long before an appointment starts its visit may be
// opened, when the clinic has set nothing.
const DefaultEarly = 15 * time.Minute

// CanOpen reports whether a visit for an appointment from apptStart to apptEnd
// may be opened at now: from early before apptStart up to, but not including,
// apptEnd. now == apptStart-early is allowed; now == apptEnd is refused. A
// negative early is treated as zero. Times are compared as instants.
func CanOpen(apptStart, apptEnd, now time.Time, early time.Duration) bool {
	if early < 0 {
		early = 0
	}
	return !now.Before(apptStart.Add(-early)) && now.Before(apptEnd)
}
