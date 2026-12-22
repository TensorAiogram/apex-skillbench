// Package evaluation computes versioned, deterministic benchmark evidence
// from runner results. It does not execute benchmarks or call Agent adapters.
package evaluation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"time"
)

const SchemaVersion = 2
const LegacySchemaVersion = 1
const ComparisonSchemaVersion = 2
const LegacyComparisonSchemaVersion = 1
const MaxReportBytes = 8 << 20

const (
	StatusPassed      = "passed"
	StatusFailed      = "failed"
	StatusSkipped     = "skipped"
	StatusError       = "error"
	StatusUnavailable = "unavailable"
)

const (
	SeverityInfo     = "info"
	SeverityLow      = "low"
	SeverityMedium   = "medium"
	SeverityHigh     = "high"
	SeverityCritical = "critical"
)

const (
	MetricAgentDuration      = "agent_duration_ms"
	MetricEvaluationDuration = "evaluation_duration_ms"
	MetricTotalDuration      = "total_duration_ms"
	MetricInputTokens        = "input_tokens"
	MetricOutputTokens       = "output_tokens"
	MetricTotalTokens        = "total_tokens"
	MetricCostUSD            = "cost_usd"
	MetricPassedChecks       = "passed_checks"
)

// Identity is a provider-neutral identity plus optional version.
type Identity struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
}

// Measurement is an available or unavailable numeric evidence point.
// Available is false for every unavailable measurement and Value remains nil.
type Measurement struct {
	Available bool     `json:"available"`
	Source    string   `json:"source,omitempty"`
	Value     *float64 `json:"value,omitempty"`
	Unit      string   `json:"unit,omitempty"`
}

// Finding is one stable, factual evaluation explanation.
type Finding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// CheckResult is the versioned, bounded view of one deterministic check.
type CheckResult struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	Severity    string `json:"severity"`
	Weight      int64  `json:"weight"`
	Explanation string `json:"explanation,omitempty"`
	Expected    string `json:"expected,omitempty"`
	Actual      string `json:"actual,omitempty"`
	DurationMS  *int64 `json:"duration_ms,omitempty"`
	Error       string `json:"error,omitempty"`
}

// TaskResult contains task-level evidence and weighted score.
type TaskResult struct {
	TaskID       string        `json:"task_id"`
	Category     string        `json:"category,omitempty"`
	Status       string        `json:"status"`
	Score        float64       `json:"score"`
	MaximumScore float64       `json:"maximum_score"`
	Checks       []CheckResult `json:"checks"`
	Passed       int           `json:"passed"`
	Failed       int           `json:"failed"`
	Skipped      int           `json:"skipped"`
	Unavailable  int           `json:"unavailable"`
	Errors       int           `json:"errors"`
}

// CategoryResult contains one category aggregate.
type CategoryResult struct {
	Category        string  `json:"category"`
	Tasks           int     `json:"tasks"`
	PassedTasks     int     `json:"passed_tasks"`
	FailedTasks     int     `json:"failed_tasks"`
	IncompleteTasks int     `json:"incomplete_tasks"`
	AverageScore    float64 `json:"average_score"`
	SuccessRate     float64 `json:"success_rate"`
}

// Aggregate contains benchmark-level task and check totals.
type Aggregate struct {
	TotalTasks        int     `json:"total_tasks"`
	CompletedTasks    int     `json:"completed_tasks"`
	PassedTasks       int     `json:"passed_tasks"`
	FailedTasks       int     `json:"failed_tasks"`
	IncompleteTasks   int     `json:"incomplete_tasks"`
	AverageTaskScore  float64 `json:"average_task_score"`
	CheckPassRate     float64 `json:"check_pass_rate"`
	TaskSuccessRate   float64 `json:"task_success_rate"`
	TotalChecks       int     `json:"total_checks"`
	PassedChecks      int     `json:"passed_checks"`
	FailedChecks      int     `json:"failed_checks"`
	SkippedChecks     int     `json:"skipped_checks"`
	UnavailableChecks int     `json:"unavailable_checks"`
	EvaluationErrors  int     `json:"evaluation_errors"`
}

// SkillEvidence captures availability, discovery, invocation and hash facts.
type SkillEvidence struct {
	ID          string `json:"id"`
	ContentHash string `json:"content_hash"`
	Supplied    bool   `json:"supplied"`
	Available   bool   `json:"available"`
	Discovered  *bool  `json:"discovered,omitempty"`
	Invocation  string `json:"invocation,omitempty"`
}

// Result is a versioned evaluation report derived from one run.
type Result struct {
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

// DeterministicHash computes the legacy-compatible deterministic value for
// callers that have not migrated to the v2 structural/evidence hashes.
// New v2 artifacts use StructuralHash and EvidenceHash instead.
func DeterministicHash(r Result) (string, error) {
	copyResult := r
	copyResult.EvaluatedAt = time.Time{}
	copyResult.EvaluationID = ""
	copyResult.DeterministicHash = ""
	copyResult.StructuralHash = ""
	copyResult.EvidenceHash = ""
	copyResult.Measurements = nil
	data, err := json.Marshal(copyResult)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}

// StructuralHashData is the deterministic definition/configuration portion of
// a v2 result. It intentionally excludes runtime timestamps, IDs, durations,
// and measurements.
func StructuralHash(r Result) (string, error) {
	type structuralData struct {
		BenchmarkID      string
		BenchmarkVersion string
		TaskID           string
		DefinitionHash   string
		FixtureHash      string
		Category         string
		Checks           []CheckResult
	}
	checks := make([]CheckResult, len(r.Task.Checks))
	copy(checks, r.Task.Checks)
	for i := range checks {
		checks[i].Explanation = ""
		checks[i].Actual = ""
		checks[i].Expected = ""
		checks[i].Error = ""
		checks[i].DurationMS = nil
		checks[i].Status = ""
	}
	v := structuralData{r.BenchmarkID, r.BenchmarkVersion, r.TaskID, r.DefinitionHash, r.FixtureManifestHash, r.Task.Category, checks}
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}

// EvidenceHashData is the runtime evidence portion of a v2 result. It covers
// statuses, durations, measurements, findings, skills, and outcome summaries.
func EvidenceHash(r Result) (string, error) {
	type evidenceData struct {
		Status       string
		Task         TaskResult
		Aggregate    Aggregate
		Categories   []CategoryResult
		Measurements map[string]Measurement
		Findings     []Finding
		Skills       []SkillEvidence
		Submission   string
	}
	v := evidenceData{r.Status, r.Task, r.Aggregate, r.Categories, r.Measurements, r.Findings, r.Skills, r.SubmissionManifestHash}
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}

// FloatPointer returns a pointer for a finite, non-negative float.
func FloatPointer(value float64) (*float64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return nil, &InvalidMetricError{Message: "measurement must be finite and non-negative"}
	}
	copyValue := value
	return &copyValue, nil
}

// InvalidMetricError describes an invalid numeric measurement.
type InvalidMetricError struct{ Message string }

func (e *InvalidMetricError) Error() string { return e.Message }
