package evaluation

import (
	"fmt"
	"math"
)

// MaxScorePerCheck is deliberately integer to keep weighted calculations
// overflow-safe and avoid floating-point weighting during aggregation.
const MaxScorePerCheck int64 = 1_000_000

// CheckToStatus maps runner evidence to evaluation status. A timed-out or error
// check is not a pass or a low-level assertion failure.
func CheckToStatus(status string) string {
	switch status {
	case "passed":
		return StatusPassed
	case "failed":
		return StatusFailed
	case "skipped":
		return StatusSkipped
	case "timed_out", "error":
		return StatusError
	default:
		return StatusUnavailable
	}
}

// ScoreTask calculates weighted task evidence.
// Passed weight is earned; failed weight earns zero. Skipped checks are excluded
// only in the sense that they contribute neither weight nor denominator. This
// implementation has no per-check opt-in semantics; benchmark skipped remains
// explicit but is not treated as a pass.
func ScoreTask(checks []CheckResult) (score, maximum float64, status string, err error) {
	if len(checks) == 0 {
		return 0, 0, StatusUnavailable, fmt.Errorf("task has no checks")
	}
	var earned, total int64
	for _, check := range checks {
		if check.Weight < 0 || check.Weight > MaxScorePerCheck {
			return 0, 0, StatusError, fmt.Errorf("invalid weight %d for check %q", check.Weight, check.ID)
		}
		weight := check.Weight
		if weight == 0 {
			weight = 1
		}
		if weight > math.MaxInt64-earned || weight > math.MaxInt64-total {
			return 0, 0, StatusError, fmt.Errorf("check weight overflow")
		}
		switch check.Status {
		case StatusPassed:
			if weight > math.MaxInt64-earned {
				return 0, 0, StatusError, fmt.Errorf("score overflow")
			}
			earned += weight
			total += weight
		case StatusFailed:
			total += weight
		case StatusSkipped, StatusUnavailable:
			// Neither earned nor in denominator.
		case StatusError:
			// Errors do not count passed, but preserve the task weight for visibility;
			// they force an incomplete task status.
			total += weight
		default:
			return 0, 0, StatusError, fmt.Errorf("unknown check status %q", check.Status)
		}
	}
	if total == 0 {
		hasUnavailable := false
		for _, check := range checks {
			if check.Status == StatusUnavailable {
				hasUnavailable = true
			}
		}
		if hasUnavailable {
			return 0, 0, StatusUnavailable, nil
		}
		return 0, 0, StatusSkipped, nil
	}
	percent := float64(earned) * 100 / float64(total)
	if math.IsNaN(percent) || math.IsInf(percent, 0) {
		return 0, 0, StatusError, fmt.Errorf("score overflow")
	}
	status = StatusPassed
	for _, check := range checks {
		switch check.Status {
		case StatusError:
			return percent, float64(total), StatusError, nil
		case StatusFailed:
			status = StatusFailed
		case StatusUnavailable:
			if status == StatusPassed {
				status = StatusUnavailable
			}
		case StatusSkipped:
			if status == StatusPassed {
				status = StatusSkipped
			}
		}
	}
	return percent, float64(total), status, nil
}

// SafeRatio returns a value only when denominator is positive and finite.
func SafeRatio(numerator, denominator float64) (float64, bool) {
	if denominator == 0 || math.IsNaN(numerator) || math.IsNaN(denominator) || math.IsInf(numerator, 0) || math.IsInf(denominator, 0) {
		return 0, false
	}
	value := numerator / denominator
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}
