// Package runner implements the local benchmark execution foundation: run
// lifecycle, filesystem-backed run storage, workspace preparation, deterministic
// evaluation, and orchestration of a provider-neutral Agent Adapter for tasks
// that define an agent prompt.
//
// The package itself does not call any language model; adapters live in their
// own packages. Authorized agent executions and command checks run local code
// with the permissions of the current user. They require explicit authorization
// and are not a security sandbox.
package runner

import (
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

// Versioned on-disk format identifiers.
const (
	// RunSchemaVersion identifies the JSON layout of run.json.
	RunSchemaVersion = 1
	// ResultsSchemaVersion identifies the JSON layout of results.json.
	ResultsSchemaVersion = 1
	// DefinitionSchemaVersion identifies the JSON layout of definition.json.
	DefinitionSchemaVersion = 1
	// TraceSchemaVersion identifies the JSON layout of each trace.jsonl entry.
	TraceSchemaVersion = 1
)

// Storage file names inside a run directory.
const (
	RunFileName         = "run.json"
	ResultsFileName     = "results.json"
	ManifestFileName    = "manifest.json"
	DefinitionFileName  = "definition.json"
	TraceFileName       = "trace.jsonl"
	WorkspaceDirName    = "workspace"
	SubmissionDirName   = "submission"
	AgentResultFileName = "agent-result.json"
	EvaluationFileName  = "evaluation.json"
	ComparisonFileName  = "comparison.json"
)

// Resource bounds for evaluation metadata and command output. MaxTimeoutSeconds
// is the local runner configuration ceiling (24 hours); benchmark-authored
// task timeouts have their own, smaller ceiling in internal/benchmark.
const (
	DefaultMaxOutputBytes int64 = 1 << 20
	MaxOutputBytesLimit   int64 = 64 << 20
	MaxTimeoutSeconds           = 24 * 60 * 60
	// MaxCheckFileBytes bounds the file size read by file_contains and
	// json_equals checks.
	MaxCheckFileBytes int64 = 8 << 20
	// MaxRunMetadataBytes bounds run.json and definition.json reads.
	MaxRunMetadataBytes = 8 << 20
	// MaxTraceFileBytes bounds the total size of trace.jsonl.
	MaxTraceFileBytes int64 = 16 << 20
	// MaxTraceEvents bounds the number of ordered events in trace.jsonl.
	MaxTraceEvents = 10000
	// MaxTraceLineBytes bounds one JSON Lines trace event, including the
	// trailing newline.
	MaxTraceLineBytes = 1 << 20
)

// Sentinel errors. Callers match them with errors.Is.
var (
	ErrInvalidTransition     = errors.New("invalid run state transition")
	ErrRunExists             = errors.New("run already exists")
	ErrRunInvalid            = errors.New("invalid or corrupted run")
	ErrRunNotReady           = errors.New("run is not ready for evaluation")
	ErrCommandsUnauthorized  = errors.New("command execution is not authorized")
	ErrSuiteInvalid          = errors.New("benchmark suite is invalid")
	ErrTaskNotFound          = errors.New("benchmark task not found")
	ErrManifestMismatch      = errors.New("run manifest does not match")
	ErrDefinitionMismatch    = errors.New("task definition does not match")
	ErrResultsAlreadyPresent = errors.New("run already has results")
	ErrRunInterrupted        = errors.New("run evaluation was interrupted")
	ErrRunNotInterrupted     = errors.New("run is not an interrupted evaluation")
	ErrAgentUnauthorized     = errors.New("agent execution is not authorized")
	ErrAgentTaskMissing      = errors.New("task has no agent definition")
	ErrAgentAlreadyRun       = errors.New("run already has an agent execution state")
	ErrAgentNotCompleted     = errors.New("agent execution has not completed successfully")
	ErrAgentInterrupted      = errors.New("agent execution was interrupted")
	ErrSkillIntegrity        = errors.New("mounted Skill integrity verification failed")
)

// Agent execution states are persisted separately from the existing run
// lifecycle so READY remains the lifecycle state before evaluation.
type AgentStatus string

const (
	AgentRunning   AgentStatus = "running"
	AgentCompleted AgentStatus = "completed"
	AgentFailed    AgentStatus = "failed"
	AgentTimedOut  AgentStatus = "timed_out"
	AgentCancelled AgentStatus = "cancelled"
)

// ValidAgentStatus reports whether s is a known agent execution state.
func ValidAgentStatus(s AgentStatus) bool {
	switch s {
	case AgentRunning, AgentCompleted, AgentFailed, AgentTimedOut, AgentCancelled:
		return true
	default:
		return false
	}
}

// Status is the lifecycle state of a Run.
type Status string

// Lifecycle states.
const (
	StatusPending    Status = "PENDING"
	StatusPreparing  Status = "PREPARING"
	StatusReady      Status = "READY"
	StatusEvaluating Status = "EVALUATING"
	StatusCompleted  Status = "COMPLETED"
	StatusFailed     Status = "FAILED"
	StatusTimedOut   Status = "TIMED_OUT"
	StatusCancelled  Status = "CANCELLED"
)

// CheckStatus is the outcome of one evaluation check.
type CheckStatus string

// Check result statuses.
const (
	CheckPassed   CheckStatus = "passed"
	CheckFailed   CheckStatus = "failed"
	CheckSkipped  CheckStatus = "skipped"
	CheckTimedOut CheckStatus = "timed_out"
	CheckError    CheckStatus = "error"
)

var validTransitions = map[Status]map[Status]bool{
	StatusPending:   {StatusPreparing: true, StatusCancelled: true},
	StatusPreparing: {StatusReady: true, StatusFailed: true, StatusCancelled: true},
	StatusReady:     {StatusEvaluating: true, StatusFailed: true, StatusCancelled: true},
	StatusEvaluating: {
		StatusCompleted: true,
		StatusFailed:    true,
		StatusTimedOut:  true,
		StatusCancelled: true,
	},
	StatusCompleted: {},
	StatusFailed:    {},
	StatusTimedOut:  {},
	StatusCancelled: {},
}

// ValidStatus reports whether s is a known lifecycle state.
func ValidStatus(s Status) bool {
	_, ok := validTransitions[s]
	return ok
}

// IsTerminal reports whether s is a final lifecycle state with no outgoing
// transitions.
func IsTerminal(s Status) bool {
	next, ok := validTransitions[s]
	return ok && len(next) == 0
}

// ValidTransition reports whether moving from one lifecycle state to another is
// permitted.
func ValidTransition(from, to Status) bool {
	return validTransitions[from][to]
}

// Transition moves r to state to using the current time. Invalid and
// same-state transitions return an error wrapping ErrInvalidTransition. Terminal
// states never transition.
func (r *Run) Transition(to Status) error {
	return r.TransitionAt(to, time.Now())
}

// TransitionAt is Transition with an explicit timestamp for deterministic tests.
func (r *Run) TransitionAt(to Status, at time.Time) error {
	if !ValidTransition(r.Status, to) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, r.Status, to)
	}
	at = at.UTC()
	r.Status = to
	r.UpdatedAt = at
	if IsTerminal(to) {
		r.CompletedAt = &at
	}
	return nil
}

// SuiteIdentity identifies the benchmark suite a run was prepared from.
type SuiteIdentity struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
}

// SkillIdentity identifies an Agent Skill bound to a run and its validated
// content hash.
type SkillIdentity struct {
	ID          string `json:"id"`
	ContentHash string `json:"content_hash"`
}

// SubmissionInfo describes the editable submission workspace created for an
// Agent task. InitialManifestHash records the verified initial copy; the
// submission may change during agent execution.
type SubmissionInfo struct {
	Directory           string `json:"directory"`
	SourceFixture       string `json:"source_fixture,omitempty"`
	FileCount           int    `json:"file_count"`
	TotalBytes          int64  `json:"total_bytes"`
	InitialManifestHash string `json:"initial_manifest_hash"`
}

// AgentState is the explicit persisted state of the single agent execution for
// a run. It never changes the existing lifecycle state model.
type AgentState struct {
	Status         AgentStatus     `json:"status"`
	Adapter        string          `json:"adapter"`
	AdapterVersion string          `json:"adapter_version,omitempty"`
	StartedAt      time.Time       `json:"started_at"`
	CompletedAt    *time.Time      `json:"completed_at,omitempty"`
	ResultFile     string          `json:"result_file,omitempty"`
	ResultHash     string          `json:"result_sha256,omitempty"`
	Skills         []SkillIdentity `json:"skills,omitempty"`
	Error          *RunError       `json:"error,omitempty"`
}

// WorkspaceInfo describes the prepared workspace using relative paths.
type WorkspaceInfo struct {
	Directory     string `json:"directory"`
	SourceFixture string `json:"source_fixture,omitempty"`
	ManifestFile  string `json:"manifest_file"`
	FileCount     int    `json:"file_count"`
	TotalBytes    int64  `json:"total_bytes"`
}

// ExecutionConfig records the bounds used while evaluating a run.
type ExecutionConfig struct {
	TimeoutSeconds     int    `json:"timeout_seconds"` // Effective task deadline; legacy compatibility field.
	TaskTimeoutSeconds int    `json:"task_timeout_seconds,omitempty"`
	RunTimeoutSeconds  int    `json:"run_timeout_seconds,omitempty"`
	RunStartedAt       string `json:"run_started_at,omitempty"`
	MaxOutputBytes     int64  `json:"max_output_bytes"`
	ContinueOnFailure  bool   `json:"continue_on_failure"`
}

// RunFiles names the storage files inside a run directory.
type RunFiles struct {
	Definition  string `json:"definition"`
	Manifest    string `json:"manifest"`
	Results     string `json:"results"`
	AgentResult string `json:"agent_result,omitempty"`
	Trace       string `json:"trace"`
}

// RunError is a structured run-level error.
type RunError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Run is the versioned runtime record of one prepared benchmark task. It
// references benchmark definitions and results by stored relative file names
// instead of embedding either.
type Run struct {
	SchemaVersion       int             `json:"schema_version"`
	ID                  string          `json:"id"`
	Suite               SuiteIdentity   `json:"suite"`
	TaskID              string          `json:"task_id"`
	Skill               *SkillIdentity  `json:"skill,omitempty"`
	Skills              []SkillIdentity `json:"skills,omitempty"`
	Submission          *SubmissionInfo `json:"submission,omitempty"`
	AgentState          *AgentState     `json:"agent_state,omitempty"`
	FixtureManifestHash string          `json:"fixture_manifest_hash"`
	DefinitionHash      string          `json:"definition_hash"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
	CompletedAt         *time.Time      `json:"completed_at,omitempty"`
	Status              Status          `json:"status"`
	Workspace           WorkspaceInfo   `json:"workspace"`
	Execution           ExecutionConfig `json:"execution"`
	Files               RunFiles        `json:"files"`
	Errors              []RunError      `json:"errors,omitempty"`
}

// TaskDefinition is the benchmark task snapshot stored in definition.json,
// separate from runtime results.
type TaskDefinition struct {
	SchemaVersion int            `json:"schema_version"`
	SuiteID       string         `json:"suite_id"`
	SuiteVersion  string         `json:"suite_version,omitempty"`
	Task          benchmark.Task `json:"task"`
}

// Summary counts check results by status.
type Summary struct {
	Total    int `json:"total"`
	Passed   int `json:"passed"`
	Failed   int `json:"failed"`
	Skipped  int `json:"skipped"`
	TimedOut int `json:"timed_out"`
	Errors   int `json:"errors"`
}

// CheckResult is the structured outcome of one evaluation check. Command-only
// measurements are omitted for other check types; absent values are never
// replaced with fabricated numbers.
type CheckResult struct {
	ID              string              `json:"id"`
	Name            string              `json:"name,omitempty"`
	Type            benchmark.CheckType `json:"type"`
	Status          CheckStatus         `json:"status"`
	DurationMS      int64               `json:"duration_ms"`
	ExitCode        *int                `json:"exit_code,omitempty"`
	Stdout          string              `json:"stdout,omitempty"`
	Stderr          string              `json:"stderr,omitempty"`
	StdoutTruncated bool                `json:"stdout_truncated,omitempty"`
	StderrTruncated bool                `json:"stderr_truncated,omitempty"`
	TimeoutMS       int64               `json:"timeout_ms,omitempty"`
	Message         string              `json:"message,omitempty"`
	Error           string              `json:"error,omitempty"`
}

// Results is the versioned contents of results.json.
type Results struct {
	SchemaVersion      int           `json:"schema_version"`
	RunID              string        `json:"run_id"`
	Status             Status        `json:"status"`
	CommandsAuthorized bool          `json:"commands_authorized"`
	StartedAt          time.Time     `json:"started_at"`
	CompletedAt        time.Time     `json:"completed_at"`
	Checks             []CheckResult `json:"checks"`
	Summary            Summary       `json:"summary"`
	Errors             []RunError    `json:"errors,omitempty"`
}

// Summarize counts results by status.
func Summarize(results []CheckResult) Summary {
	s := Summary{Total: len(results)}
	for _, r := range results {
		switch r.Status {
		case CheckPassed:
			s.Passed++
		case CheckFailed:
			s.Failed++
		case CheckSkipped:
			s.Skipped++
		case CheckTimedOut:
			s.TimedOut++
		case CheckError:
			s.Errors++
		}
	}
	return s
}

var identifierPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func validIdentifier(s string, max int) bool {
	return s != "" && len(s) <= max && identifierPattern.MatchString(s)
}

func isDigest(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validRelative(s string) bool {
	return benchmark.IsSafeRelativePath(s)
}

// ValidateDefinition checks a task definition snapshot.
func ValidateDefinition(d TaskDefinition) error {
	if d.SchemaVersion != DefinitionSchemaVersion {
		return fmt.Errorf("%w: unsupported definition schema_version %d", ErrRunInvalid, d.SchemaVersion)
	}
	if !validIdentifier(d.SuiteID, benchmark.MaxIDLength) {
		return fmt.Errorf("%w: invalid suite id %q", ErrRunInvalid, d.SuiteID)
	}
	if d.Task.ID == "" || !validIdentifier(d.Task.ID, benchmark.MaxIDLength) {
		return fmt.Errorf("%w: invalid task id %q", ErrRunInvalid, d.Task.ID)
	}
	if len(d.Task.Evaluation.Checks) == 0 {
		return fmt.Errorf("%w: task has no evaluation checks", ErrRunInvalid)
	}
	if len(d.Task.Evaluation.Checks) > benchmark.MaxChecks {
		return fmt.Errorf("%w: task has too many evaluation checks", ErrRunInvalid)
	}
	for i, c := range d.Task.Evaluation.Checks {
		if err := ValidateCheckDefinition(c); err != nil {
			return fmt.Errorf("%w: checks[%d]: %v", ErrRunInvalid, i, err)
		}
	}
	if d.Task.Agent != nil {
		prompt := d.Task.Agent.Prompt
		if strings.TrimSpace(prompt) == "" {
			return fmt.Errorf("%w: agent prompt is required", ErrRunInvalid)
		}
		if len(prompt) > benchmark.MaxAgentPromptBytes {
			return fmt.Errorf("%w: agent prompt exceeds %d bytes", ErrRunInvalid, benchmark.MaxAgentPromptBytes)
		}
	}
	return nil
}

// ValidateCheckDefinition checks a single check using the benchmark schema's
// own rule set. Warnings (such as explicit shell use) are not errors here.
func ValidateCheckDefinition(c benchmark.Check) error {
	for _, f := range benchmark.ValidateCheck(c) {
		if f.Severity == "error" {
			return fmt.Errorf("%s: %s", f.Field, f.Message)
		}
	}
	return nil
}

// ValidateRun checks that r is internally consistent for persistence and use.
func ValidateRun(r Run) error {
	switch {
	case r.SchemaVersion != RunSchemaVersion:
		return fmt.Errorf("%w: unsupported schema_version %d", ErrRunInvalid, r.SchemaVersion)
	case !validIdentifier(r.ID, 96):
		return fmt.Errorf("%w: invalid run id %q", ErrRunInvalid, r.ID)
	case !validIdentifier(r.Suite.ID, benchmark.MaxIDLength):
		return fmt.Errorf("%w: invalid suite id %q", ErrRunInvalid, r.Suite.ID)
	case !validIdentifier(r.TaskID, benchmark.MaxIDLength):
		return fmt.Errorf("%w: invalid task id %q", ErrRunInvalid, r.TaskID)
	case !ValidStatus(r.Status):
		return fmt.Errorf("%w: unknown status %q", ErrRunInvalid, r.Status)
	case r.CreatedAt.IsZero():
		return fmt.Errorf("%w: created_at is required", ErrRunInvalid)
	case r.UpdatedAt.IsZero():
		return fmt.Errorf("%w: updated_at is required", ErrRunInvalid)
	case !isDigest(r.FixtureManifestHash):
		return fmt.Errorf("%w: fixture_manifest_hash is not a SHA-256 digest", ErrRunInvalid)
	case !isDigest(r.DefinitionHash):
		return fmt.Errorf("%w: definition_hash is not a SHA-256 digest", ErrRunInvalid)
	case !validRelative(r.Workspace.Directory):
		return fmt.Errorf("%w: invalid workspace directory %q", ErrRunInvalid, r.Workspace.Directory)
	case r.Workspace.Directory != WorkspaceDirName:
		return fmt.Errorf("%w: workspace directory must be %q, got %q", ErrRunInvalid, WorkspaceDirName, r.Workspace.Directory)
	case r.Workspace.SourceFixture != "" && !validRelative(r.Workspace.SourceFixture):
		return fmt.Errorf("%w: invalid source fixture %q", ErrRunInvalid, r.Workspace.SourceFixture)
	case !validRelative(r.Workspace.ManifestFile):
		return fmt.Errorf("%w: invalid manifest file %q", ErrRunInvalid, r.Workspace.ManifestFile)
	case r.Workspace.ManifestFile != ManifestFileName:
		return fmt.Errorf("%w: workspace manifest file must be %q, got %q", ErrRunInvalid, ManifestFileName, r.Workspace.ManifestFile)
	case r.Workspace.FileCount < 0 || r.Workspace.TotalBytes < 0:
		return fmt.Errorf("%w: negative workspace totals", ErrRunInvalid)
	case r.Execution.TimeoutSeconds < 1 || r.Execution.TimeoutSeconds > MaxTimeoutSeconds:
		return fmt.Errorf("%w: timeout_seconds out of range", ErrRunInvalid)
	case r.Execution.TaskTimeoutSeconds < 0 || r.Execution.TaskTimeoutSeconds > benchmark.MaxTimeoutSeconds:
		return fmt.Errorf("%w: task_timeout_seconds out of range", ErrRunInvalid)
	case r.Execution.RunTimeoutSeconds < 0 || r.Execution.RunTimeoutSeconds > MaxTimeoutSeconds:
		return fmt.Errorf("%w: run_timeout_seconds out of range", ErrRunInvalid)
	case r.Execution.RunStartedAt != "" && func() bool { _, err := time.Parse(time.RFC3339Nano, r.Execution.RunStartedAt); return err != nil }():
		return fmt.Errorf("%w: invalid run_started_at", ErrRunInvalid)
	case r.Execution.MaxOutputBytes < 1 || r.Execution.MaxOutputBytes > MaxOutputBytesLimit:
		return fmt.Errorf("%w: max_output_bytes out of range", ErrRunInvalid)
	case !validRelative(r.Files.Definition):
		return fmt.Errorf("%w: invalid definition file %q", ErrRunInvalid, r.Files.Definition)
	case r.Files.Definition != DefinitionFileName:
		return fmt.Errorf("%w: definition file must be %q, got %q", ErrRunInvalid, DefinitionFileName, r.Files.Definition)
	case !validRelative(r.Files.Manifest):
		return fmt.Errorf("%w: invalid manifest file %q", ErrRunInvalid, r.Files.Manifest)
	case r.Files.Manifest != ManifestFileName:
		return fmt.Errorf("%w: manifest file must be %q, got %q", ErrRunInvalid, ManifestFileName, r.Files.Manifest)
	case !validRelative(r.Files.Results):
		return fmt.Errorf("%w: invalid results file %q", ErrRunInvalid, r.Files.Results)
	case r.Files.Results != ResultsFileName:
		return fmt.Errorf("%w: results file must be %q, got %q", ErrRunInvalid, ResultsFileName, r.Files.Results)
	case !validRelative(r.Files.Trace):
		return fmt.Errorf("%w: invalid trace file %q", ErrRunInvalid, r.Files.Trace)
	case r.Files.Trace != TraceFileName:
		return fmt.Errorf("%w: trace file must be %q, got %q", ErrRunInvalid, TraceFileName, r.Files.Trace)
	}
	if r.Skill != nil {
		if !validIdentifier(r.Skill.ID, benchmark.MaxIDLength) || !isDigest(r.Skill.ContentHash) {
			return fmt.Errorf("%w: invalid skill identity", ErrRunInvalid)
		}
	}
	seenSkills := make(map[string]bool)
	for _, s := range r.Skills {
		if !validIdentifier(s.ID, benchmark.MaxIDLength) || !isDigest(s.ContentHash) {
			return fmt.Errorf("%w: invalid skill identity", ErrRunInvalid)
		}
		if seenSkills[s.ID] {
			return fmt.Errorf("%w: duplicate skill identity %q", ErrRunInvalid, s.ID)
		}
		seenSkills[s.ID] = true
	}
	if r.Submission != nil {
		if r.Submission.Directory != SubmissionDirName {
			return fmt.Errorf("%w: submission directory must be %q", ErrRunInvalid, SubmissionDirName)
		}
		if r.Submission.SourceFixture != "" && !validRelative(r.Submission.SourceFixture) {
			return fmt.Errorf("%w: invalid submission source fixture", ErrRunInvalid)
		}
		if r.Submission.FileCount < 0 || r.Submission.TotalBytes < 0 {
			return fmt.Errorf("%w: negative submission totals", ErrRunInvalid)
		}
		if !isDigest(r.Submission.InitialManifestHash) {
			return fmt.Errorf("%w: invalid submission initial manifest hash", ErrRunInvalid)
		}
	}
	if r.AgentState != nil {
		a := r.AgentState
		if !ValidAgentStatus(a.Status) {
			return fmt.Errorf("%w: unknown agent status %q", ErrRunInvalid, a.Status)
		}
		if !validIdentifier(a.Adapter, benchmark.MaxIDLength) {
			return fmt.Errorf("%w: invalid agent adapter id %q", ErrRunInvalid, a.Adapter)
		}
		if a.AdapterVersion != "" && (len(a.AdapterVersion) > 64 || hasControlChars(a.AdapterVersion)) {
			return fmt.Errorf("%w: invalid agent adapter version", ErrRunInvalid)
		}
		if a.StartedAt.IsZero() {
			return fmt.Errorf("%w: agent started_at is required", ErrRunInvalid)
		}
		if r.Submission == nil || r.Files.AgentResult != AgentResultFileName || a.ResultFile != AgentResultFileName {
			return fmt.Errorf("%w: agent state requires canonical submission and result paths", ErrRunInvalid)
		}
		if a.Status == AgentRunning {
			if a.CompletedAt != nil || a.ResultHash != "" || a.Error != nil {
				return fmt.Errorf("%w: running agent state contains terminal result metadata", ErrRunInvalid)
			}
		} else {
			if a.CompletedAt == nil || a.CompletedAt.Before(a.StartedAt) {
				return fmt.Errorf("%w: terminal agent state requires a valid completed_at", ErrRunInvalid)
			}
			if a.Status == AgentCompleted && a.Error != nil {
				return fmt.Errorf("%w: completed agent state must not contain an error", ErrRunInvalid)
			}
			if a.Status != AgentCompleted && a.Error == nil {
				return fmt.Errorf("%w: unsuccessful agent state requires an error", ErrRunInvalid)
			}
			interruptedRecovery := a.Status == AgentFailed && a.Error != nil && a.Error.Code == "agent_execution_interrupted"
			if a.ResultHash == "" && !interruptedRecovery {
				return fmt.Errorf("%w: terminal agent state requires result_sha256", ErrRunInvalid)
			}
		}
		if a.ResultHash != "" && (!isDigest(a.ResultHash) || a.ResultFile != AgentResultFileName) {
			return fmt.Errorf("%w: invalid agent result SHA-256", ErrRunInvalid)
		}
		seen := make(map[string]bool)
		for _, s := range a.Skills {
			if !validIdentifier(s.ID, benchmark.MaxIDLength) || !isDigest(s.ContentHash) {
				return fmt.Errorf("%w: invalid agent skill identity", ErrRunInvalid)
			}
			if seen[s.ID] {
				return fmt.Errorf("%w: duplicate agent skill identity %q", ErrRunInvalid, s.ID)
			}
			seen[s.ID] = true
		}
		if !sameSkillIdentities(r.Skills, a.Skills) {
			return fmt.Errorf("%w: run and agent-state Skill sets disagree", ErrRunInvalid)
		}
		if len(r.Skills) == 1 {
			if r.Skill == nil || *r.Skill != r.Skills[0] {
				return fmt.Errorf("%w: legacy Skill identity disagrees with mounted Skill set", ErrRunInvalid)
			}
		} else if r.Skill != nil {
			return fmt.Errorf("%w: legacy Skill identity must be absent unless exactly one Skill is mounted", ErrRunInvalid)
		}
		if a.Error != nil {
			if a.Error.Code == "" || len(a.Error.Code) > 64 || a.Error.Message == "" || len(a.Error.Message) > 4096 {
				return fmt.Errorf("%w: invalid agent error", ErrRunInvalid)
			}
		}
	}
	if r.Files.AgentResult != "" {
		if !validRelative(r.Files.AgentResult) || r.Files.AgentResult != AgentResultFileName {
			return fmt.Errorf("%w: invalid agent result file %q", ErrRunInvalid, r.Files.AgentResult)
		}
	}
	return nil
}

func sameSkillIdentities(a, b []SkillIdentity) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
