package evaluation

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

// RunStatus is the lifecycle state used by the neutral build input.
type RunStatus string

type CheckInput struct {
	ID         string
	Name       string
	Type       benchmark.CheckType
	Status     string
	DurationMS int64
	ExitCode   *int
	Message    string
	Error      string
}

// TaskInput is the neutral snapshot needed to derive evidence.
type TaskInput struct {
	BenchmarkID            string
	BenchmarkVersion       string
	TaskID                 string
	DefinitionHash         string
	Category               string
	FixtureManifestHash    string
	SubmissionManifestHash string
	RunStatus              RunStatus
	ResultsStatus          string
	RunID                  string
	Agent                  Identity
	Model                  string
	StartedAt              time.Time
	CompletedAt            time.Time
	Checks                 []CheckInput
	CheckDefinitions       []benchmark.Check
	Skills                 []SkillEvidence
	AgentDurationMS        *int64
	AgentUsage             *agent.Usage
}

// Options controls deterministic report construction from neutral run evidence.
type Options struct {
	Input        TaskInput
	Now          func() time.Time
	RandomSource interface{ Read([]byte) (int, error) }
}

// Build derives a versioned evaluation report without executing Agent or
// benchmark commands.
func Build(opts Options) (*Result, error) {
	in := opts.Input
	if in.BenchmarkID == "" || in.TaskID == "" || in.RunID == "" {
		return nil, fmt.Errorf("evaluation identity is incomplete")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if in.RunStatus != "COMPLETED" && in.RunStatus != "FAILED" && in.RunStatus != "TIMED_OUT" && in.RunStatus != "CANCELLED" {
		return nil, fmt.Errorf("evaluation is incomplete: run status %s", in.RunStatus)
	}

	checkResults := make([]CheckResult, 0, len(in.CheckDefinitions))
	passed, failed, skipped, unavailable, evalErrors := 0, 0, 0, 0, 0

	seenResults := make(map[string]int, len(in.Checks))
	for i, original := range in.Checks {
		if original.ID == "" {
			return nil, fmt.Errorf("check result at index %d has no stable ID", i)
		}
		if _, duplicate := seenResults[original.ID]; duplicate {
			return nil, fmt.Errorf("duplicate check result ID %q", original.ID)
		}
		seenResults[original.ID] = i
	}
	seenDefinitions := make(map[string]bool, len(in.CheckDefinitions))
	for i, c := range in.CheckDefinitions {
		stableID := c.Name
		if stableID == "" {
			stableID = fmt.Sprintf("check-%d", i+1)
		}
		if seenDefinitions[stableID] {
			return nil, fmt.Errorf("duplicate check definition ID %q", stableID)
		}
		seenDefinitions[stableID] = true
		if _, ok := seenResults[stableID]; !ok {
			return nil, fmt.Errorf("missing check result for %q", stableID)
		}
		original := in.Checks[seenResults[stableID]]
		status := CheckToStatus(original.Status)
		weight := int64(c.EffectiveWeight())
		var explanation, expected, actual, errText string
		switch c.Type {
		case benchmark.CheckCommand:
			expected = fmt.Sprintf("exit %d", c.ExpectExitCode)
			if c.ExpectStdoutContains != "" {
				expected += "; stdout contains requested text"
			}
			if original.ExitCode != nil {
				actual = fmt.Sprintf("exit %d", *original.ExitCode)
			}
		case benchmark.CheckFileExists:
			expected = "path exists"
			if original.Message != "" {
				actual = original.Message
			}
		case benchmark.CheckFileContains:
			expected = "file contains requested text"
			if original.Message != "" {
				actual = original.Message
			}
		case benchmark.CheckJSONEquals:
			expected = "JSON value matches"
			if original.Message != "" {
				actual = original.Message
			}
		}
		if original.Message != "" {
			explanation = original.Message
		}
		if original.Error != "" {
			errText = "an evaluator error occurred"
		}
		duration := original.DurationMS
		checkResults = append(checkResults, CheckResult{ID: original.ID, Type: string(original.Type), Status: status, Severity: severityForStatus(status), Weight: weight, Explanation: boundedText(explanation, 1024), Expected: boundedText(expected, 1024), Actual: boundedText(actual, 2048), DurationMS: &duration, Error: boundedText(errText, 1024)})
		switch status {
		case StatusPassed:
			passed++
		case StatusFailed:
			failed++
		case StatusSkipped:
			skipped++
		case StatusUnavailable:
			unavailable++
		case StatusError:
			evalErrors++
		}
	}
	for id := range seenResults {
		if !seenDefinitions[id] {
			return nil, fmt.Errorf("unexpected check result ID %q", id)
		}
	}

	score, maximum, taskStatus, err := ScoreTask(checkResults)
	if err != nil {
		return nil, err
	}
	if in.RunStatus != "COMPLETED" || in.ResultsStatus != string(in.RunStatus) || evalErrors > 0 {
		if taskStatus == StatusPassed || taskStatus == StatusFailed || taskStatus == StatusSkipped {
			taskStatus = StatusError
		}
	}
	task := TaskResult{TaskID: in.TaskID, Category: in.Category, Status: taskStatus, Score: score, MaximumScore: maximum, Checks: checkResults, Passed: passed, Failed: failed, Skipped: skipped, Unavailable: unavailable, Errors: evalErrors}

	measurements := map[string]Measurement{MetricPassedChecks: {Available: true, Source: "evaluator", Value: Float64Pointer(float64(passed)), Unit: "checks"}}
	if in.AgentUsage != nil {
		putTokenMeasurement(measurements, MetricInputTokens, in.AgentUsage.InputTokens)
		putTokenMeasurement(measurements, MetricOutputTokens, in.AgentUsage.OutputTokens)
		if in.AgentUsage.InputTokens < 0 || in.AgentUsage.OutputTokens < 0 {
			return nil, fmt.Errorf("invalid negative token measurement")
		}
		if in.AgentUsage.InputTokens > math.MaxInt64-in.AgentUsage.OutputTokens {
			return nil, fmt.Errorf("token measurement overflow")
		}
		putTokenMeasurement(measurements, MetricTotalTokens, in.AgentUsage.InputTokens+in.AgentUsage.OutputTokens)
		if in.AgentUsage.TotalCostUSD != nil {
			if cost, err := FloatPointer(*in.AgentUsage.TotalCostUSD); err == nil {
				measurements[MetricCostUSD] = Measurement{Available: true, Source: "agent adapter", Value: cost, Unit: "USD"}
			}
		}
	}
	for _, key := range []string{MetricInputTokens, MetricOutputTokens, MetricTotalTokens, MetricCostUSD} {
		if _, ok := measurements[key]; !ok {
			measurements[key] = Measurement{Available: false, Source: "agent adapter", Unit: measurementUnit(key)}
		}
	}
	if in.AgentDurationMS != nil && *in.AgentDurationMS >= 0 {
		v := float64(*in.AgentDurationMS)
		measurements[MetricAgentDuration] = Measurement{Available: true, Source: "agent adapter process timer", Value: &v, Unit: "ms"}
	}
	if !in.CompletedAt.Before(in.StartedAt) {
		d := in.CompletedAt.Sub(in.StartedAt).Milliseconds()
		if d >= 0 {
			v := float64(d)
			measurements[MetricEvaluationDuration] = Measurement{Available: true, Source: "evaluator process timer", Value: &v, Unit: "ms"}
		}
	}
	if measurement, ok := measurements[MetricAgentDuration]; ok && measurement.Available && measurements[MetricEvaluationDuration].Available {
		agentMS := *measurement.Value
		evalMS := *measurements[MetricEvaluationDuration].Value
		v := agentMS + evalMS
		measurements[MetricTotalDuration] = Measurement{Available: true, Source: "derived from agent and evaluator timers", Value: &v, Unit: "ms"}
	}

	completed := in.RunStatus == "COMPLETED"
	aggregate := Aggregate{TotalTasks: 1, CompletedTasks: boolToInt(completed), PassedTasks: boolToInt(taskStatus == StatusPassed), FailedTasks: boolToInt(taskStatus == StatusFailed), IncompleteTasks: boolToInt(!completed || taskStatus == StatusError || taskStatus == StatusUnavailable), AverageTaskScore: score, CheckPassRate: percentage(passed, passed+failed+unavailable+evalErrors+skipped), TaskSuccessRate: boolFloat(completed && taskStatus == StatusPassed), TotalChecks: len(checkResults), PassedChecks: passed, FailedChecks: failed, SkippedChecks: skipped, UnavailableChecks: unavailable, EvaluationErrors: evalErrors}
	categoryResult := CategoryResult{Category: in.Category, Tasks: 1, PassedTasks: aggregate.PassedTasks, FailedTasks: aggregate.FailedTasks, IncompleteTasks: aggregate.IncompleteTasks, AverageScore: score, SuccessRate: boolFloat(completed && taskStatus == StatusPassed)}
	findings := make([]Finding, 0)
	if in.RunStatus != "COMPLETED" {
		findings = append(findings, Finding{Code: "incomplete_evaluation", Severity: SeverityHigh, Message: "the run lifecycle is not completed"})
	}
	if evalErrors > 0 {
		findings = append(findings, Finding{Code: "evaluation_errors", Severity: SeverityCritical, Message: "one or more checks were evaluator errors"})
	}
	if unavailable > 0 {
		findings = append(findings, Finding{Code: "unavailable_checks", Severity: SeverityMedium, Message: "one or more checks are unavailable and are not counted as passed"})
	}

	buf := make([]byte, 8)
	source := opts.RandomSource
	var errRead error
	if source != nil {
		_, errRead = source.Read(buf)
	} else {
		_, errRead = rand.Read(buf)
	}
	if errRead != nil {
		return nil, errRead
	}
	out := &Result{SchemaVersion: SchemaVersion, EvaluationID: "eval-" + hex.EncodeToString(buf), BenchmarkID: in.BenchmarkID, BenchmarkVersion: in.BenchmarkVersion, TaskID: in.TaskID, DefinitionHash: in.DefinitionHash, RunID: in.RunID, Agent: in.Agent, Model: in.Model, Skills: in.Skills, FixtureManifestHash: in.FixtureManifestHash, SubmissionManifestHash: in.SubmissionManifestHash, EvaluatedAt: opts.Now().UTC(), Status: taskStatus, Task: task, Aggregate: aggregate, Categories: []CategoryResult{categoryResult}, Measurements: measurements, Findings: findings}
	legacy, err := DeterministicHash(*out)
	if err != nil {
		return nil, err
	}
	out.DeterministicHash = legacy
	out.StructuralHash, err = StructuralHash(*out)
	if err != nil {
		return nil, err
	}
	out.EvidenceHash, err = EvidenceHash(*out)
	if err != nil {
		return nil, err
	}
	ComputeDerivedEvidence(out)
	return out, nil
}

func putTokenMeasurement(measurements map[string]Measurement, key string, value int64) {
	if value < 0 {
		return
	}
	v := float64(value)
	measurements[key] = Measurement{Available: true, Source: "agent adapter", Value: &v, Unit: "tokens"}
}
func boundedText(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
func severityForStatus(status string) string {
	switch status {
	case StatusPassed:
		return SeverityInfo
	case StatusFailed:
		return SeverityMedium
	case StatusError:
		return SeverityCritical
	case StatusUnavailable:
		return SeverityLow
	default:
		return SeverityLow
	}
}
func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
func boolFloat(v bool) float64 {
	if v {
		return 100
	}
	return 0
}
func percentage(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) * 100 / float64(d)
}
func Float64Pointer(v float64) *float64 { return &v }
func measurementUnit(key string) string {
	if strings.Contains(key, "cost") {
		return "USD"
	}
	if strings.Contains(key, "token") {
		return "tokens"
	}
	return ""
}
