// Package findings defines the structured validation results shared by every
// APEX-SkillBench validator: findings, severities, and overall statuses.
package findings

import "sort"

// Severity classifies a Finding.
type Severity string

// Finding severities.
const SeverityError Severity = "error"
const SeverityWarning Severity = "warning"
const SeverityInfo Severity = "info"

// Status is the overall outcome of validation. It describes format and
// structure only. It is never a claim that the subject is safe to run.
type Status string

// Validation statuses.
const StatusValid Status = "valid"
const StatusValidWarnings Status = "valid_with_warnings"
const StatusInvalid Status = "invalid"

// Finding is one structured validation result.
type Finding struct {
	RuleID      string   `json:"rule_id"`
	Severity    Severity `json:"severity"`
	Path        string   `json:"path"`
	Line        int      `json:"line,omitempty"`
	Field       string   `json:"field,omitempty"`
	Message     string   `json:"message"`
	Remediation string   `json:"remediation,omitempty"`
}

// Counts returns the number of error and warning findings.
func Counts(fs []Finding) (errorCount, warningCount int) {
	for _, f := range fs {
		switch f.Severity {
		case SeverityError:
			errorCount++
		case SeverityWarning:
			warningCount++
		}
	}
	return errorCount, warningCount
}

// Sort orders findings by path, line, field, rule ID and message so that output
// is stable across runs.
func Sort(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Field != b.Field {
			return a.Field < b.Field
		}
		if a.RuleID != b.RuleID {
			return a.RuleID < b.RuleID
		}
		return a.Message < b.Message
	})
}

// DeriveStatus returns invalid when any error is present, valid_with_warnings
// when only warnings are present, and valid otherwise.
func DeriveStatus(fs []Finding) Status {
	status := StatusValid
	for _, f := range fs {
		if f.Severity == SeverityError {
			return StatusInvalid
		}
		if f.Severity == SeverityWarning {
			status = StatusValidWarnings
		}
	}
	return status
}
