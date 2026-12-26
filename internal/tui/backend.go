// Package tui implements the interactive terminal user interface for
// APEX-SkillBench. It owns only presentation and navigation state; all
// benchmark, Skill, evaluation, and project operations are reached through the
// Backend interface implemented by the CLI layer.
package tui

// Backend is the complete set of application operations the TUI may request.
// Implementations adapt existing APEX-SkillBench services; the TUI itself never
// executes benchmarks, agents, or commands.
type Backend interface {
	Overview() (OverviewView, error)
	ListReports() ([]ReportSummary, error)

	ListSuites() ([]SuiteSummary, error)
	InspectSuite(path string) (SuiteDetail, error)
	PrepareRun(suitePath, taskID string) (PrepareResult, error)

	ListEvaluatedRuns() ([]EvaluatedRun, error)
	CompareRuns(baselineID, candidateID string) (ComparisonView, error)
	ListComparisons() ([]ComparisonSummary, error)
	ComparisonDetail(id string) (ComparisonView, error)

	ListRuns() ([]RunSummary, error)
	RunDetail(id string) (RunDetail, error)

	ListSkills() ([]SkillSummary, error)
	InspectSkill(path string) (SkillDetail, error)

	Settings() (SettingsView, error)
	InitializeProject() (string, error)
}

// OverviewView is the dashboard summary computed from persisted project data.
// Counts and lists are truthful snapshots; empty slices or zero values mean no
// matching artifacts were found.
type OverviewView struct {
	ConfigExists      bool
	TotalRuns         int
	EvaluatedRuns     int
	UnreadableRuns    int
	Suites            int
	Skills            int
	Comparisons       int
	ValidComparisons  int
	RecentActivity    []ActivityItem
	LatestEvaluations []EvaluationOutcome
	Notes             []string
}

// ActivityItem is one recent run or comparison entry shown on the dashboard.
type ActivityItem struct {
	Kind      string
	ID        string
	SuiteID   string
	TaskID    string
	Detail    string
	Status    string
	Timestamp string
}

// EvaluationOutcome is one latest evaluated run with its factual score.
type EvaluationOutcome struct {
	RunID     string
	SuiteID   string
	TaskID    string
	SkillID   string
	AgentID   string
	Model     string
	Status    string
	Score     float64
	Timestamp string
}

// ReportSummary is one persisted evaluation or comparison report entry.
type ReportSummary struct {
	Kind      string
	ID        string
	Title     string
	Subtitle  string
	Status    string
	CreatedAt string
}

// Finding is a presentation-friendly validation or evaluation finding.
type Finding struct {
	Severity    string
	Code        string
	Location    string
	Message     string
	Remediation string
}

// SuiteSummary is one discovered benchmark suite directory.
type SuiteSummary struct {
	Path string
}

// TaskSummary is one task in a validated benchmark suite.
type TaskSummary struct {
	ID             string
	Name           string
	Category       string
	Difficulty     string
	CheckCount     int
	HasAgent       bool
	TimeoutSeconds int
}

// SuiteDetail is the safe, read-only inspection result for a suite.
type SuiteDetail struct {
	Path         string
	Status       string
	SuiteID      string
	Name         string
	Version      string
	Description  string
	Tasks        []TaskSummary
	Findings     []Finding
	ErrorCount   int
	WarningCount int
}

// PrepareResult describes a run created by the existing workspace preparation
// engine. It never claims that an agent or benchmark check ran.
type PrepareResult struct {
	RunID     string
	RunPath   string
	TaskID    string
	Status    string
	RunDir    string
	AgentTask bool
	NextSteps []string
}

// RunSummary is one prepared run in the project inventory.
type RunSummary struct {
	ID               string
	SuiteID          string
	SuiteVersion     string
	TaskID           string
	Status           string
	CreatedAt        string
	UpdatedAt        string
	AgentTask        bool
	AgentStatus      string
	HasEvaluation    bool
	EvaluationStatus string
	EvaluationScore  float64
	AgentID          string
	Model            string
	SkillID          string
	ReadError        string
}

// EvaluatedRun is one run with a verified persisted evaluation artifact.
type EvaluatedRun struct {
	ID        string
	SuiteID   string
	TaskID    string
	AgentID   string
	Model     string
	SkillID   string
	Status    string
	Score     float64
	CreatedAt string
}

// CheckView is one deterministic check result from an evaluation artifact.
type CheckView struct {
	ID          string
	Type        string
	Status      string
	Weight      int64
	Explanation string
	Expected    string
	Actual      string
	Error       string
}

// EvaluationView summarizes a persisted evaluation artifact.
type EvaluationView struct {
	EvaluationID   string
	Status         string
	BenchmarkID    string
	TaskID         string
	AgentID        string
	AgentVersion   string
	Model          string
	Score          float64
	MaximumScore   float64
	Passed         int
	Failed         int
	Skipped        int
	Unavailable    int
	Errors         int
	Checks         []CheckView
	Findings       []Finding
	ReportMarkdown string
}

// RunDetail is the full read-only view of one prepared run.
type RunDetail struct {
	Summary        RunSummary
	RunDir         string
	AgentState     string
	WorkspaceFiles int
	WorkspaceBytes int64
	Evaluation     *EvaluationView
	Checks         []CheckView
	Findings       []Finding
	Notes          []string
}

// ComparisonMetric is one factual baseline versus Skill-enabled metric.
type ComparisonMetric struct {
	Name       string
	Available  bool
	Baseline   *float64
	Skill      *float64
	Difference *float64
	Relative   *float64
	Unit       string
}

// ComparisonView is a persisted or newly created comparison.
type ComparisonView struct {
	ComparisonID   string
	BenchmarkID    string
	TaskID         string
	SkillID        string
	BaselineRunID  string
	SkillRunID     string
	AgentID        string
	Model          string
	ComparedAt     string
	Valid          bool
	SampleCount    int
	Metrics        []ComparisonMetric
	Findings       []Finding
	ReportMarkdown string
}

// ComparisonSummary is one comparison in the project inventory.
type ComparisonSummary struct {
	ComparisonID string
	BenchmarkID  string
	TaskID       string
	SkillID      string
	ComparedAt   string
	Valid        bool
}

// SkillSummary is one discovered Skill directory.
type SkillSummary struct {
	Path         string
	Name         string
	Description  string
	Status       string
	AllowedTools string
	Files        int
}

// SkillDetail is the read-only validation and inspection result for a Skill.
type SkillDetail struct {
	Path          string
	Status        string
	Name          string
	Description   string
	License       string
	Compatibility string
	AllowedTools  string
	ContentHash   string
	BodyLines     int
	Files         int
	Symlinks      int
	TotalBytes    int64
	Metadata      map[string]string
	UnknownFields []string
	Findings      []Finding
	ErrorCount    int
	WarningCount  int
}

// AgentAdapterView describes one locally detected Agent adapter.
type AgentAdapterView struct {
	ID          string
	Description string
	Binary      string
	Available   bool
	Note        string
}

// SettingsView is the read-only project configuration and adapter status.
type SettingsView struct {
	ProjectDir           string
	ConfigPath           string
	DirExists            bool
	ConfigExists         bool
	SchemaVersion        int
	TimeoutSeconds       int
	MaxOutputBytes       int64
	PythonEnabled        bool
	PythonCommand        string
	PythonTimeoutSeconds int
	Adapters             []AgentAdapterView
	Notes                []string
}
