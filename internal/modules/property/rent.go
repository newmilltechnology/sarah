package property

import (
	"fmt"
	"strconv"
	"time"

	"newmill-platform/internal/modules/payments"
)

// ValidPeriod reports whether p is a month written "YYYY-MM", years 2000 to
// 2199.
func ValidPeriod(p string) bool {
	_, err := periodStart(p)
	return err == nil
}

func periodStart(p string) (time.Time, error) {
	if len(p) != 7 || p[4] != '-' {
		return time.Time{}, fmt.Errorf("property: bad period")
	}
	y, err1 := strconv.Atoi(p[:4])
	m, err2 := strconv.Atoi(p[5:])
	if err1 != nil || err2 != nil || y < 2000 || y > 2199 || m < 1 || m > 12 || p[0] == '+' || p[5] == '+' {
		return time.Time{}, fmt.Errorf("property: bad period")
	}
	return time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC), nil
}

// PeriodOf returns the period of the calendar date d.
func PeriodOf(d time.Time) string {
	return fmt.Sprintf("%04d-%02d", d.Year(), int(d.Month()))
}

// DueOn returns the date rent for period falls due on a lease with dueDay.
func DueOn(period string, dueDay int) (time.Time, error) {
	start, err := periodStart(period)
	if err != nil || dueDay < 1 || dueDay > 28 {
		return time.Time{}, fieldErr("period")
	}
	return start.AddDate(0, 0, dueDay-1), nil
}

// Covers reports whether lease l runs for any part of period: it starts on
// or before the period's last day and has not ended (by its End date)
// before the period's first day.
func (l Lease) Covers(period string) bool {
	first, err := periodStart(period)
	if err != nil {
		return false
	}
	last := first.AddDate(0, 1, -1)
	if l.Start.After(last) {
		return false
	}
	if l.End != nil && l.End.Before(first) {
		return false
	}
	return true
}

// RentFor says whether an active lease owes rent for period, and returns
// the charge with its ID left for the caller. The whole month's rent is
// charged for any month the lease covers: there is no proration in this
// version.
func RentFor(l Lease, period string, now time.Time) (Charge, bool) {
	if l.Status != Active || !l.Covers(period) {
		return Charge{}, false
	}
	due, err := DueOn(period, l.DueDay)
	if err != nil {
		return Charge{}, false
	}
	return Charge{
		TenantID: l.TenantID, LeaseID: l.ID, Kind: RentCharge, Period: period,
		Amount: l.Rent, DueOn: due, Synthetic: l.Synthetic, CreatedAt: now,
	}, true
}

// LateFeeFor says whether an active lease owes the late fee for period:
// the business has a late fee set, something is still owed on
// the lease, and today is after the due date plus the grace days. It
// returns the charge with its ID left for the caller.
func LateFeeFor(cfg Config, l Lease, period string, owed payments.Money, today, now time.Time) (Charge, bool) {
	if !cfg.Enabled || cfg.LateFee.Cents <= 0 || owed.Cents <= 0 || l.Status != Active || !l.Covers(period) {
		return Charge{}, false
	}
	due, err := DueOn(period, l.DueDay)
	if err != nil {
		return Charge{}, false
	}
	if !today.After(due.AddDate(0, 0, cfg.GraceDays)) {
		return Charge{}, false
	}
	return Charge{
		TenantID: l.TenantID, LeaseID: l.ID, Kind: LateFee, Period: period,
		Amount: cfg.LateFee, DueOn: today, Synthetic: l.Synthetic, CreatedAt: now,
	}, true
}
