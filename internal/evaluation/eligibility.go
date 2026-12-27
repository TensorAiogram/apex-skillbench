package evaluation

import "math"

// Stable analysis eligibility reason codes. Reason codes describe observable
// evidence gaps only; they do not make statistical or inferential claims.
const (
	EligibilityReasonNoChecks             = "no_checks"
	EligibilityReasonNoObservedChecks     = "no_observed_checks"
	EligibilityReasonIncompleteCoverage   = "incomplete_check_coverage"
	EligibilityReasonZeroObservedWeight   = "zero_observed_weight"
	EligibilityReasonErroredChecks        = "errored_checks"
	EligibilityReasonSkippedChecks        = "skipped_checks"
	EligibilityReasonUnavailableChecks    = "unavailable_checks"
	EligibilityReasonEvaluationIncomplete = "evaluation_incomplete"
	EligibilityReasonMissingEvaluation    = "missing_evaluation"
	EligibilityReasonMissingBaseline      = "missing_baseline"
	EligibilityReasonMissingSkillResult   = "missing_skill_result"
)

// EvidenceCoverage describes observed versus expected check coverage. The
// denominators are explicit: ExpectedChecks is the number of checks defined in
// Task.Checks, and ObservedChecks counts checks with a deterministic observed
// outcome (passed or failed). Errored, skipped, and unavailable checks are
// reported separately and never silently become observed successes.
//
// ObservedWeight is the sum of recorded weights on observed checks. A zero
// recorded weight contributes zero observed weight and therefore cannot by
// itself make evidence eligible.
//
// CoveragePercent is only available when ExpectedChecks is positive. A measured
// zero percent is represented by CoverageAvailable=true with a zero value;
// an undefined denominator leaves CoveragePercent nil.
type EvidenceCoverage struct {
	ExpectedChecks    int      `json:"expected_checks"`
	ObservedChecks    int      `json:"observed_checks"`
	PassedChecks      int      `json:"passed_checks"`
	FailedChecks      int      `json:"failed_checks"`
	ErroredChecks     int      `json:"errored_checks"`
	SkippedChecks     int      `json:"skipped_checks"`
	UnavailableChecks int      `json:"unavailable_checks"`
	ObservedWeight    int64    `json:"observed_weight"`
	CoverageAvailable bool     `json:"coverage_available"`
	CoveragePercent   *float64 `json:"coverage_percent,omitempty"`
}

// AnalysisEligibility states whether evaluation evidence is complete enough
// for descriptive analysis. It is independent of compatibility/identity checks
// and does not establish statistical significance or inferential sufficiency.
type AnalysisEligibility struct {
	Eligible bool     `json:"eligible"`
	Reasons  []string `json:"reasons"`
}

// ComputeEvidenceCoverage derives check coverage from the canonical per-check
// evidence. It never treats skipped, unavailable, or errored checks as passed
// or failed observations.
func ComputeEvidenceCoverage(r *Result) EvidenceCoverage {
	var coverage EvidenceCoverage
	if r == nil {
		return coverage
	}
	coverage.ExpectedChecks = len(r.Task.Checks)
	for _, check := range r.Task.Checks {
		switch check.Status {
		case StatusPassed:
			coverage.PassedChecks++
			coverage.ObservedChecks++
			coverage.ObservedWeight = addObservedWeight(coverage.ObservedWeight, check.Weight)
		case StatusFailed:
			coverage.FailedChecks++
			coverage.ObservedChecks++
			coverage.ObservedWeight = addObservedWeight(coverage.ObservedWeight, check.Weight)
		case StatusError:
			coverage.ErroredChecks++
		case StatusSkipped:
			coverage.SkippedChecks++
		case StatusUnavailable:
			coverage.UnavailableChecks++
		default:
			coverage.UnavailableChecks++
		}
	}
	if coverage.ExpectedChecks > 0 {
		coverage.CoverageAvailable = true
		percent := float64(coverage.ObservedChecks) * 100 / float64(coverage.ExpectedChecks)
		coverage.CoveragePercent = &percent
	}
	return coverage
}

// ComputeAnalysisEligibility derives eligibility and stable reason codes from
// check coverage. Failed checks are valid observed outcomes; failure alone
// never makes evidence ineligible.
func ComputeAnalysisEligibility(r *Result) AnalysisEligibility {
	out := AnalysisEligibility{Eligible: false, Reasons: make([]string, 0)}
	if r == nil {
		out.Reasons = append(out.Reasons, EligibilityReasonMissingEvaluation)
		return out
	}
	coverage := ComputeEvidenceCoverage(r)
	if coverage.ExpectedChecks == 0 {
		out.Reasons = append(out.Reasons, EligibilityReasonNoChecks)
	}
	if coverage.ObservedChecks == 0 {
		out.Reasons = append(out.Reasons, EligibilityReasonNoObservedChecks)
	}
	if coverage.ExpectedChecks > 0 && coverage.ObservedChecks < coverage.ExpectedChecks {
		out.Reasons = append(out.Reasons, EligibilityReasonIncompleteCoverage)
	}
	if coverage.ObservedWeight == 0 {
		out.Reasons = append(out.Reasons, EligibilityReasonZeroObservedWeight)
	}
	if coverage.ErroredChecks > 0 {
		out.Reasons = append(out.Reasons, EligibilityReasonErroredChecks)
	}
	if coverage.SkippedChecks > 0 {
		out.Reasons = append(out.Reasons, EligibilityReasonSkippedChecks)
	}
	if coverage.UnavailableChecks > 0 {
		out.Reasons = append(out.Reasons, EligibilityReasonUnavailableChecks)
	}
	if r.Status == StatusError || r.Status == StatusUnavailable || r.Status == StatusSkipped {
		out.Reasons = append(out.Reasons, EligibilityReasonEvaluationIncomplete)
	}
	out.Eligible = len(out.Reasons) == 0
	return out
}

// ComputeDerivedEvidence refreshes the derived coverage and eligibility fields
// on r from its canonical check evidence.
func ComputeDerivedEvidence(r *Result) {
	if r == nil {
		return
	}
	r.EvidenceCoverage = ComputeEvidenceCoverage(r)
	r.AnalysisEligibility = ComputeAnalysisEligibility(r)
}

// ComputeComparisonEligibility derives per-side coverage and a combined
// analysis eligibility view. Compatibility/identity checks remain a separate
// concern and are not folded into these reasons.
func ComputeComparisonEligibility(baseline, skill *Result) (EvidenceCoverage, EvidenceCoverage, AnalysisEligibility) {
	baselineCoverage := ComputeEvidenceCoverage(baseline)
	skillCoverage := ComputeEvidenceCoverage(skill)
	combined := AnalysisEligibility{Eligible: false, Reasons: make([]string, 0)}
	add := func(prefix, missingReason string, result *Result) {
		if result == nil {
			combined.Reasons = append(combined.Reasons, missingReason)
			return
		}
		for _, reason := range ComputeAnalysisEligibility(result).Reasons {
			combined.Reasons = append(combined.Reasons, prefix+"_"+reason)
		}
	}
	add("baseline", EligibilityReasonMissingBaseline, baseline)
	add("skill", EligibilityReasonMissingSkillResult, skill)
	combined.Eligible = len(combined.Reasons) == 0
	return baselineCoverage, skillCoverage, combined
}

func addObservedWeight(total, weight int64) int64 {
	if weight <= 0 {
		return total
	}
	if weight > math.MaxInt64-total {
		return math.MaxInt64
	}
	return total + weight
}
