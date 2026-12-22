package benchmark

// Package benchmark defines, parses, validates and inspects benchmark suites.
//
// A benchmark suite is a directory containing suite.yaml and optional fixture
// directories. This package never executes commands or agents. Validation and
// inspection read suite and fixture files; execution and evaluation are owned
// by internal/runner.

// SuiteFileName is the file a benchmark suite directory must contain.
const SuiteFileName = "suite.yaml"

// SchemaVersion is the only benchmark schema version this build supports.
const SchemaVersion = 1

// ReportSchemaVersion identifies the JSON layout of Report.
const ReportSchemaVersion = 1

// Category describes the kind of work a task asks an agent to perform.
type Category string

const (
	CategoryBugFix             Category = "bug_fix"
	CategoryTestImplementation Category = "test_implementation"
	CategoryCodeGeneration     Category = "code_generation"
	CategoryCodeQuality        Category = "code_quality"
	CategoryToolUse            Category = "tool_use"
	CategoryReasoning          Category = "reasoning"
)

// Difficulty is an optional human-assigned task difficulty.
type Difficulty string

const (
	DifficultyEasy   Difficulty = "easy"
	DifficultyMedium Difficulty = "medium"
	DifficultyHard   Difficulty = "hard"
)

// CheckType identifies a deterministic evaluation check.
type CheckType string

const (
	CheckCommand      CheckType = "command"
	CheckFileExists   CheckType = "file_exists"
	CheckFileContains CheckType = "file_contains"
	CheckJSONEquals   CheckType = "json_equals"
)

// Suite is a parsed benchmark suite.
type Suite struct {
	SchemaVersion int               `json:"schema_version"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Description   string            `json:"description,omitempty"`
	Version       string            `json:"version,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	Tasks         []Task            `json:"tasks"`
}

// Task is one reproducible unit of work.
type Task struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description,omitempty"`
	Category       Category          `json:"category"`
	Difficulty     Difficulty        `json:"difficulty,omitempty"`
	Input          Input             `json:"input"`
	Workspace      *Workspace        `json:"workspace,omitempty"`
	Agent          *AgentTask        `json:"agent,omitempty"`
	Expected       Expected          `json:"expected"`
	Evaluation     Evaluation        `json:"evaluation"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	Tags           []string          `json:"tags,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

type Input struct {
	Instructions string `json:"instructions"`
}

type Workspace struct {
	Fixture string `json:"fixture"`
}

type AgentTask struct {
	Prompt string `json:"prompt"`
}

type Expected struct {
	Outcomes []string `json:"outcomes"`
}

type Evaluation struct {
	Checks []Check `json:"checks"`
}

// Check is one deterministic evaluation step. Weight is optional for backward
// compatibility. Omitted or zero weight means 1 by default.
type Check struct {
	Name                 string    `json:"name,omitempty"`
	Type                 CheckType `json:"type"`
	Argv                 []string  `json:"argv,omitempty"`
	ExpectExitCode       int       `json:"expect_exit_code,omitempty"`
	ExpectStdoutContains string    `json:"expect_stdout_contains,omitempty"`
	Path                 string    `json:"path,omitempty"`
	Text                 string    `json:"text,omitempty"`
	Pointer              string    `json:"pointer,omitempty"`
	Value                string    `json:"value,omitempty"`
	Weight               int       `json:"weight,omitempty"`
}

// EffectiveWeight returns the compatibility-preserving default weight of 1.
// Zero is explicitly defined as “use default weight 1”, not as zero contribution.
func (c Check) EffectiveWeight() int {
	if c.Weight == 0 {
		return 1
	}
	return c.Weight
}
