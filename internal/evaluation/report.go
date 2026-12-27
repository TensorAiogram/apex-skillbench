package evaluation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"
)

// resultDiskV2 is the persisted schema-v2 evaluation layout. Derived coverage
// and eligibility views are exposed in reports but are not duplicated on disk.
type resultDiskV2 struct {
	SchemaVersion          int                    `json:"schema_version"`
	EvaluationID           string                 `json:"evaluation_id"`
	BenchmarkID            string                 `json:"benchmark_id"`
	BenchmarkVersion       string                 `json:"benchmark_version,omitempty"`
	TaskID                 string                 `json:"task_id"`
	DefinitionHash         string                 `json:"definition_hash"`
	StructuralHash         string                 `json:"structural_hash,omitempty"`
	EvidenceHash           string                 `json:"evidence_hash,omitempty"`
	RunID                  string                 `json:"run_id"`
	Agent                  Identity               `json:"agent"`
	Model                  string                 `json:"model,omitempty"`
	Skills                 []SkillEvidence        `json:"skills,omitempty"`
	FixtureManifestHash    string                 `json:"fixture_manifest_hash"`
	SubmissionManifestHash string                 `json:"submission_manifest_hash,omitempty"`
	EvaluatedAt            time.Time              `json:"evaluated_at"`
	Status                 string                 `json:"status"`
	Task                   TaskResult             `json:"task"`
	Aggregate              Aggregate              `json:"aggregate"`
	Categories             []CategoryResult       `json:"categories"`
	Measurements           map[string]Measurement `json:"measurements"`
	Findings               []Finding              `json:"findings"`
	DeterministicHash      string                 `json:"deterministic_hash"`
}

func diskResult(r *Result) resultDiskV2 {
	return resultDiskV2{
		SchemaVersion: r.SchemaVersion, EvaluationID: r.EvaluationID, BenchmarkID: r.BenchmarkID,
		BenchmarkVersion: r.BenchmarkVersion, TaskID: r.TaskID, DefinitionHash: r.DefinitionHash,
		StructuralHash: r.StructuralHash, EvidenceHash: r.EvidenceHash, RunID: r.RunID,
		Agent: r.Agent, Model: r.Model, Skills: r.Skills, FixtureManifestHash: r.FixtureManifestHash,
		SubmissionManifestHash: r.SubmissionManifestHash, EvaluatedAt: r.EvaluatedAt,
		Status: r.Status, Task: r.Task, Aggregate: r.Aggregate, Categories: r.Categories,
		Measurements: r.Measurements, Findings: r.Findings, DeterministicHash: r.DeterministicHash,
	}
}

// MarshalJSON writes bounded, deterministic-indented JSON including derived
// evidence coverage and analysis eligibility views.
func MarshalJSON(r *Result) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("evaluation result is nil")
	}
	if err := ValidateResult(r); err != nil {
		return nil, err
	}
	view := *r
	ComputeDerivedEvidence(&view)
	return encodeResultJSON(&view)
}

// marshalResultDiskJSON writes the bounded, deterministic persisted v2 layout.
// Derived report views are intentionally excluded so existing artifact
// serialization and canonical hashes remain unchanged.
func marshalResultDiskJSON(r *Result) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("evaluation result is nil")
	}
	if err := ValidateResult(r); err != nil {
		return nil, err
	}
	disk := diskResult(r)
	return encodeResultJSON(&disk)
}

func encodeResultJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if buf.Len() > MaxReportBytes {
		return nil, fmt.Errorf("evaluation report exceeds %d bytes", MaxReportBytes)
	}
	return buf.Bytes(), nil
}

// MarshalComparisonJSON writes a bounded comparison result.
func MarshalComparisonJSON(r *ComparisonResult) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("comparison result is nil")
	}
	if err := ValidateComparison(r); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	if buf.Len() > MaxReportBytes {
		return nil, fmt.Errorf("comparison report exceeds %d bytes", MaxReportBytes)
	}
	return buf.Bytes(), nil
}

// DecodeStrictJSON decodes exactly one evaluation report.
func DecodeStrictJSON(data []byte, r *Result) error {
	if len(data) > MaxReportBytes {
		return fmt.Errorf("evaluation report exceeds %d bytes", MaxReportBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(r); err != nil {
		return err
	}
	var extra struct{}
	if err := dec.Decode(&extra); err == nil {
		return fmt.Errorf("trailing JSON data")
	} else if err != io.EOF {
		return err
	}
	if err := ValidateResult(r); err != nil {
		return err
	}
	if err := VerifyResultHashes(*r); err != nil {
		return err
	}
	ComputeDerivedEvidence(r)
	return nil
}

// ValidateResult validates report boundaries and evidence consistency.
func ValidateResult(r *Result) error {
	if r == nil {
		return fmt.Errorf("evaluation result is nil")
	}
	if r.SchemaVersion == LegacySchemaVersion {
		return fmt.Errorf("legacy evaluation schema_version 1 is read-only and requires migration; unsupported for new writes")
	}
	if r.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported evaluation schema_version %d", r.SchemaVersion)
	}
	if r.EvaluationID == "" || r.RunID == "" || r.BenchmarkID == "" || r.TaskID == "" || r.DefinitionHash == "" {
		return fmt.Errorf("evaluation identity is incomplete")
	}
	if r.Status != StatusPassed && r.Status != StatusFailed && r.Status != StatusSkipped && r.Status != StatusError && r.Status != StatusUnavailable {
		return fmt.Errorf("invalid evaluation status %q", r.Status)
	}
	if r.FixtureManifestHash == "" || len(r.FixtureManifestHash) != 64 {
		return fmt.Errorf("fixture manifest hash is required")
	}
	if r.DefinitionHash == "" || len(r.DefinitionHash) != 64 {
		return fmt.Errorf("definition hash is required")
	}
	for _, hash := range []string{r.FixtureManifestHash, r.DefinitionHash} {
		for _, c := range hash {
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return fmt.Errorf("SHA-256 hash is malformed")
			}
		}
	}
	if r.EvaluatedAt.IsZero() {
		return fmt.Errorf("evaluation timestamp is required")
	}
	if r.Task.Score < 0 || r.Task.Score > 100 {
		return fmt.Errorf("task score is outside 0..100")
	}
	if r.Task.MaximumScore < 0 || r.Task.MaximumScore > 100000000 {
		return fmt.Errorf("maximum task score is invalid")
	}
	for key, measurement := range r.Measurements {
		if measurement.Available && measurement.Value == nil {
			return fmt.Errorf("measurement %q is available but has no value", key)
		}
		if !measurement.Available && measurement.Value != nil {
			return fmt.Errorf("measurement %q is unavailable but has a value", key)
		}
		if measurement.Value != nil {
			v := *measurement.Value
			if v < 0 || v != v || v > 1.7976931348623157e308 {
				return fmt.Errorf("measurement %q is invalid", key)
			}
		}
	}
	return nil
}

// ValidateComparison validates a comparison result without requiring provider data.
func ValidateComparison(r *ComparisonResult) error {
	if r == nil {
		return fmt.Errorf("comparison result is nil")
	}
	if r.SchemaVersion == LegacyComparisonSchemaVersion {
		return fmt.Errorf("legacy comparison schema_version 1 is read-only and requires migration; unsupported for new writes")
	}
	if r.SchemaVersion != ComparisonSchemaVersion {
		return fmt.Errorf("unsupported comparison schema_version %d", r.SchemaVersion)
	}
	if r.ComparisonID == "" || r.BenchmarkID == "" || r.TaskID == "" || r.DefinitionHash == "" {
		return fmt.Errorf("comparison identity is incomplete")
	}
	if r.ComparedAt.IsZero() {
		return fmt.Errorf("comparison timestamp is required")
	}
	if r.SampleCount < 1 {
		return fmt.Errorf("comparison sample count must be at least 1")
	}
	if len(r.BaselineRunIDs) == 0 || len(r.SkillRunIDs) == 0 {
		return fmt.Errorf("comparison requires baseline and Skill-enabled run IDs")
	}
	for key, metric := range r.Metrics {
		if metric.Available {
			for _, value := range []*float64{metric.Baseline, metric.Skill} {
				if value != nil && *value < 0 {
					return fmt.Errorf("comparison metric %q has invalid negative absolute value", key)
				}
			}
			if metric.Difference != nil {
				if math.IsNaN(*metric.Difference) || math.IsInf(*metric.Difference, 0) {
					return fmt.Errorf("comparison metric %q has invalid difference", key)
				}
			}
			if metric.RelativePercent != nil {
				if math.IsNaN(*metric.RelativePercent) || math.IsInf(*metric.RelativePercent, 0) {
					return fmt.Errorf("comparison metric %q has invalid relative percent", key)
				}
			}
		}
	}
	return nil
}

// RenderMarkdown renders a factual benchmark report; it never includes raw
// command stdout/stderr or environment values.
func RenderMarkdown(r *Result) ([]byte, error) {
	if err := ValidateResult(r); err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# APEX-SkillBench Evaluation\n\n")
	fmt.Fprintf(&b, "- Evaluation: `%s`\n", escapeInline(r.EvaluationID))
	fmt.Fprintf(&b, "- Benchmark: `%s`", escapeInline(r.BenchmarkID))
	if r.BenchmarkVersion != "" {
		fmt.Fprintf(&b, " (%s)", escapeInline(r.BenchmarkVersion))
	}
	fmt.Fprintf(&b, "\n- Task: `%s`\n", escapeInline(r.TaskID))
	fmt.Fprintf(&b, "- Run: `%s`\n", escapeInline(r.RunID))
	fmt.Fprintf(&b, "- Status: **%s**\n", escapeInline(r.Status))
	fmt.Fprintf(&b, "- Score: %.2f%%\n", r.Task.Score)
	fmt.Fprintf(&b, "- Earned weight: %.0f\n", r.Task.Score*r.Task.MaximumScore/100)
	fmt.Fprintf(&b, "- Maximum weight: %.0f\n", r.Task.MaximumScore)
	fmt.Fprintf(&b, "- Agent: `%s`", escapeInline(r.Agent.ID))
	if r.Agent.Version != "" {
		fmt.Fprintf(&b, " (%s)", escapeInline(r.Agent.Version))
	}
	fmt.Fprintln(&b)
	if r.Model != "" {
		fmt.Fprintf(&b, "- Model: `%s`\n", escapeInline(r.Model))
	}
	fmt.Fprintf(&b, "\n## Check Summary\n\n")
	fmt.Fprintln(&b, "| Check | Status | Weight | Explanation |")
	fmt.Fprintln(&b, "|---|---|---:|---|")
	for _, check := range r.Task.Checks {
		fmt.Fprintf(&b, "| %s | %s | %d | %s |\n", escapeCell(check.ID), escapeCell(check.Status), check.Weight, escapeCell(check.Explanation))
	}
	coverage := ComputeEvidenceCoverage(r)
	eligibility := ComputeAnalysisEligibility(r)
	fmt.Fprintf(&b, "\n## Evidence Coverage\n\n")
	fmt.Fprintf(&b, "- Expected checks: %d\n", coverage.ExpectedChecks)
	fmt.Fprintf(&b, "- Observed checks: %d (passed: %d, failed: %d)\n", coverage.ObservedChecks, coverage.PassedChecks, coverage.FailedChecks)
	fmt.Fprintf(&b, "- Errored checks: %d\n", coverage.ErroredChecks)
	fmt.Fprintf(&b, "- Skipped checks: %d\n", coverage.SkippedChecks)
	fmt.Fprintf(&b, "- Unavailable checks: %d\n", coverage.UnavailableChecks)
	fmt.Fprintf(&b, "- Observed weight: %d\n", coverage.ObservedWeight)
	if coverage.CoverageAvailable && coverage.CoveragePercent != nil {
		fmt.Fprintf(&b, "- Observed check coverage: %.2f%% (%d/%d)\n", *coverage.CoveragePercent, coverage.ObservedChecks, coverage.ExpectedChecks)
	} else {
		fmt.Fprintln(&b, "- Observed check coverage: unavailable")
	}
	fmt.Fprintf(&b, "\n## Analysis Eligibility\n\n")
	fmt.Fprintf(&b, "- Eligible: **%t**\n", eligibility.Eligible)
	if len(eligibility.Reasons) > 0 {
		fmt.Fprintf(&b, "- Reasons: %s\n", escapeInline(strings.Join(eligibility.Reasons, ", ")))
	} else {
		fmt.Fprintln(&b, "- Reasons: none")
	}
	fmt.Fprintf(&b, "\n## Aggregate\n\n")
	fmt.Fprintf(&b, "- Tasks: %d total, %d passed, %d failed, %d incomplete\n", r.Aggregate.TotalTasks, r.Aggregate.PassedTasks, r.Aggregate.FailedTasks, r.Aggregate.IncompleteTasks)
	fmt.Fprintf(&b, "- Check pass rate: %.2f%%\n", r.Aggregate.CheckPassRate)
	fmt.Fprintf(&b, "- Task success rate: %.2f%%\n", r.Aggregate.TaskSuccessRate)
	if len(r.Findings) > 0 {
		fmt.Fprintf(&b, "\n## Findings\n\n")
		for _, finding := range r.Findings {
			fmt.Fprintf(&b, "- **%s** %s: %s\n", escapeInline(finding.Severity), escapeInline(finding.Code), escapeInline(finding.Message))
		}
	}
	fmt.Fprintf(&b, "\n## Measurement Availability\n\n")
	keys := make([]string, 0, len(r.Measurements))
	for key := range r.Measurements {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		measurement := r.Measurements[key]
		if measurement.Available && measurement.Value != nil {
			fmt.Fprintf(&b, "- %s: %.6g %s (source: %s)\n", escapeInline(key), *measurement.Value, escapeInline(measurement.Unit), escapeInline(measurement.Source))
		} else {
			fmt.Fprintf(&b, "- %s: unavailable (source: %s)\n", escapeInline(key), escapeInline(measurement.Source))
		}
	}
	fmt.Fprintf(&b, "\nAnalysis eligibility reflects observed check coverage and positive observed weight only; it does not establish statistical significance or inferential sufficiency.\n")
	fmt.Fprintf(&b, "\nThis report contains no raw command output or credential values.\n")
	data := []byte(b.String())
	if len(data) > MaxReportBytes {
		return nil, fmt.Errorf("Markdown report exceeds %d bytes", MaxReportBytes)
	}
	return data, nil
}

func escapeInline(s string) string { return strings.ReplaceAll(s, "`", "\\`") }
func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "`", "\\`")
	return s
}

// RenderComparisonMarkdown renders a factual baseline vs Skill-enabled report.
func RenderComparisonMarkdown(r *ComparisonResult) ([]byte, error) {
	if err := ValidateComparison(r); err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# APEX-SkillBench Comparison\n\n")
	fmt.Fprintf(&b, "- Comparison: `%s`\n", escapeInline(r.ComparisonID))
	fmt.Fprintf(&b, "- Benchmark: `%s`\n", escapeInline(r.BenchmarkID))
	fmt.Fprintf(&b, "- Valid comparison: **%t**\n", r.Valid)
	fmt.Fprintf(&b, "- Sample count: %d\n", r.SampleCount)
	fmt.Fprintf(&b, "\n## Evidence Coverage and Analysis Eligibility\n\n")
	fmt.Fprintf(&b, "- Baseline observed checks: %d/%d (passed: %d, failed: %d, errored: %d, skipped: %d, unavailable: %d); observed weight: %d\n",
		r.BaselineCoverage.ObservedChecks, r.BaselineCoverage.ExpectedChecks,
		r.BaselineCoverage.PassedChecks, r.BaselineCoverage.FailedChecks,
		r.BaselineCoverage.ErroredChecks, r.BaselineCoverage.SkippedChecks,
		r.BaselineCoverage.UnavailableChecks, r.BaselineCoverage.ObservedWeight)
	fmt.Fprintf(&b, "- Skill-enabled observed checks: %d/%d (passed: %d, failed: %d, errored: %d, skipped: %d, unavailable: %d); observed weight: %d\n",
		r.SkillCoverage.ObservedChecks, r.SkillCoverage.ExpectedChecks,
		r.SkillCoverage.PassedChecks, r.SkillCoverage.FailedChecks,
		r.SkillCoverage.ErroredChecks, r.SkillCoverage.SkippedChecks,
		r.SkillCoverage.UnavailableChecks, r.SkillCoverage.ObservedWeight)
	fmt.Fprintf(&b, "- Analysis eligible: **%t**\n", r.AnalysisEligibility.Eligible)
	if len(r.AnalysisEligibility.Reasons) > 0 {
		fmt.Fprintf(&b, "- Analysis eligibility reasons: %s\n", escapeInline(strings.Join(r.AnalysisEligibility.Reasons, ", ")))
	} else {
		fmt.Fprintln(&b, "- Analysis eligibility reasons: none")
	}
	fmt.Fprintf(&b, "\nCompatibility validity and analysis eligibility are distinct: validity checks identity/configuration, while eligibility reports check coverage and observed weight only.\n")
	fmt.Fprintf(&b, "\n## Metrics\n\n")
	fmt.Fprintln(&b, "| Metric | Baseline | Skill-enabled | Difference | Relative change | Availability |")
	fmt.Fprintln(&b, "|---|---:|---:|---:|---:|---|")
	keys := make([]string, 0, len(r.Metrics))
	for key := range r.Metrics {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		metric := r.Metrics[key]
		base, skill, diff, relative := "unavailable", "unavailable", "unavailable", "unavailable"
		if metric.Baseline != nil {
			base = fmt.Sprintf("%.6g", *metric.Baseline)
		}
		if metric.Skill != nil {
			skill = fmt.Sprintf("%.6g", *metric.Skill)
		}
		if metric.Difference != nil {
			diff = fmt.Sprintf("%.6g", *metric.Difference)
		}
		if metric.RelativePercent != nil {
			relative = fmt.Sprintf("%.2f%%", *metric.RelativePercent)
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %t |\n", escapeCell(key), base, skill, diff, relative, metric.Available)
	}
	if len(r.Findings) > 0 {
		fmt.Fprintf(&b, "\n## Compatibility and Missing Data\n\n")
		for _, finding := range r.Findings {
			fmt.Fprintf(&b, "- **%s** %s: %s\n", escapeInline(finding.Severity), escapeInline(finding.Code), escapeInline(finding.Message))
		}
	}
	fmt.Fprintf(&b, "\nA low-sample comparison does not establish statistical significance. Analysis eligibility does not establish inferential sufficiency.\n")
	data := []byte(b.String())
	if len(data) > MaxReportBytes {
		return nil, fmt.Errorf("comparison Markdown report exceeds %d bytes", MaxReportBytes)
	}
	return data, nil
}
