package leave

import (
	"errors"
	"fmt"
	"math"

	"github.com/yourorg/hr-api/internal/civil"
)

// Balance transitions (FR-5.5). Every method returns the new balance and leaves the receiver alone,
// so the service can compute all years first and write them only when every year is valid.
//
//	submit   Reserve:  pending += n   (needs remaining >= n)
//	approve  Commit:   pending -= n, used += n
//	reject / cancel pending   Release:  pending -= n
//	HR cancels approved       Restore:  used -= n

// ErrInsufficientBalance is returned by Reserve when the remaining days are not enough.
var ErrInsufficientBalance = errors.New("insufficient leave balance")

// ErrBalanceDrift is returned when a release, commit or restore would make a counter negative,
// meaning the balance was edited inconsistently with the request being processed.
var ErrBalanceDrift = errors.New("leave balance is inconsistent with the request")

// ProRateQuota is the yearly quota of an employee for the allocation year: the full quota when they
// joined before it, nothing when they join after it, and for the join year the whole months from the
// join month (13 - month, over 12) rounded down to a half day.
func ProRateQuota(quota float64, join civil.Date, year int) float64 {
	switch {
	case join.IsZero() || join.Year < year:
		return quota
	case join.Year > year:
		return 0
	}
	months := float64(13 - int(join.Month))
	return math.Floor(quota*months/12*2) / 2
}

// CarryOverDays is the part of the previous year's remaining days that moves into the new year:
// never negative, never above the cap.
func CarryOverDays(prev Balance, max float64) float64 {
	return round2(math.Max(0, math.Min(prev.Remaining(), max)))
}

// Reserve holds n days for a pending request.
func (b Balance) Reserve(n float64) (Balance, error) {
	if n > b.Remaining()+epsilon {
		return b, fmt.Errorf("%w: %.2f requested, %.2f remaining", ErrInsufficientBalance, n, b.Remaining())
	}
	b.Pending = round2(b.Pending + n)
	return b, nil
}

// Commit turns n reserved days into used days (approval).
func (b Balance) Commit(n float64) (Balance, error) {
	if b.Pending+epsilon < n {
		return b, fmt.Errorf("%w: pending %.2f < %.2f", ErrBalanceDrift, b.Pending, n)
	}
	b.Pending, b.Used = round2(b.Pending-n), round2(b.Used+n)
	return b, nil
}

// Release returns n reserved days (reject, or cancel of a pending request).
func (b Balance) Release(n float64) (Balance, error) {
	if b.Pending+epsilon < n {
		return b, fmt.Errorf("%w: pending %.2f < %.2f", ErrBalanceDrift, b.Pending, n)
	}
	b.Pending = round2(b.Pending - n)
	return b, nil
}

// Restore gives n used days back (cancel of an approved request).
func (b Balance) Restore(n float64) (Balance, error) {
	if b.Used+epsilon < n {
		return b, fmt.Errorf("%w: used %.2f < %.2f", ErrBalanceDrift, b.Used, n)
	}
	b.Used = round2(b.Used - n)
	return b, nil
}
