package estimates

import "newmill-platform/internal/modules/estimates/estapi"

// Due is when a Good Faith Estimate must be given, and the rule that sets it.
type Due struct {
	Required bool
	By       estapi.Date
	Rule     string
}

// The rules, named by their paragraph of 45 CFR 149.610.
const (
	RuleScheduled3   = "149.610(b)(1)(vi)(A)"
	RuleScheduled10  = "149.610(b)(1)(vi)(B)"
	RuleRequested    = "149.610(b)(1)(vi)(C)"
	RuleScopeChanged = "149.610(b)(1)(vii)"
	RuleUnder3       = "under 3 business days: no deadline set by 149.610(b)(1)(vi)"
)

// DueOnScheduling applies 45 CFR 149.610(b)(1)(vi)(A) and (B): a service
// scheduled at least 10 business days ahead needs the estimate within 3
// business days of scheduling; at least 3 business days ahead, within 1
// business day. The lead time counts the business days strictly between the
// scheduling date and the service date (S: the rule does not say whether the
// end days count; this reading is the stricter one for the clinic). Under 3
// business days the paragraph sets no deadline.
func DueOnScheduling(c Calendar, scheduledOn, serviceOn estapi.Date) Due {
	if !serviceOn.After(scheduledOn) {
		return Due{Rule: RuleUnder3}
	}
	lead := c.BusinessDaysBetween(scheduledOn, serviceOn)
	switch {
	case lead >= 10:
		return Due{Required: true, By: c.AddBusinessDays(scheduledOn, 3), Rule: RuleScheduled10}
	case lead >= 3:
		return Due{Required: true, By: c.AddBusinessDays(scheduledOn, 1), Rule: RuleScheduled3}
	}
	return Due{Rule: RuleUnder3}
}

// DueOnRequest applies 45 CFR 149.610(b)(1)(vi)(C): within 3 business days
// of the request. Any question about cost counts as a request (CMS).
func DueOnRequest(c Calendar, requestedOn estapi.Date) Due {
	return Due{Required: true, By: c.AddBusinessDays(requestedOn, 3), Rule: RuleRequested}
}

// DueOnChange applies 45 CFR 149.610(b)(1)(vii): when the scope changes, a
// new estimate no later than 1 business day before the service.
func DueOnChange(c Calendar, serviceOn estapi.Date) Due {
	return Due{Required: true, By: c.PreviousBusinessDay(serviceOn), Rule: RuleScopeChanged}
}
