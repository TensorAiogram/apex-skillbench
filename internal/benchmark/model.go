// Package benchmark defines, parses, validates and inspects benchmark suites.
//
// A benchmark suite is a directory containing suite.yaml and optional fixture
// directories. This package never executes a command. Validation and inspection
// only read files and check them against the documented schema. Execution is
// planned for a later phase.
package benchmark

// SuiteFileName is the file a benchmark suite directory must contain.
const SuiteFileName = "suite.yaml"

// SchemaVersion is the only benchmark schema version this build supports.
const SchemaVersion = 1

// ReportSchemaVersion identifies the JSON layout of Report.
const ReportSchemaVersion = 1

// Category describes the kind of work a task asks an agent to perform. Only the
// representation is defined in this phase; no category is executable yet.
type Category string

// Supported task categories.
const CategoryBugFix Category = "bug_fix"
const CategoryTestImplementation Category = "test_implementation"
const CategoryCodeGeneration Category = "code_generation"
const CategoryCodeQuality Category = "code_quality"
const CategoryToolUse Category = "tool_use"
const CategoryReasoning Category = "reasoning"

// Difficulty is an optional, human-assigned estimate of task difficulty.
type Difficulty string

// Supported difficulty levels.
const DifficultyEasy Difficulty = "easy"
const DifficultyMedium Difficulty = "medium"
const DifficultyHard Difficulty = "hard"

// CheckType identifies a deterministic evaluation check.
type CheckType string

// Supported evaluation check types. Each type accepts only its own fields.
const CheckCommand CheckType = "command"
const CheckFileExists CheckType = "file_exists"
const CheckFileContains CheckType = "file_contains"
const CheckJSONEquals CheckType = "json_equals"

// Suite is a parsed benchmark suite. Fields may be empty or invalid until the
// suite has been validated.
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
//
// Input is what the agent is shown. Expected lists the outcomes a correct result
// must have, in plain language. Evaluation holds the deterministic checks that
// decide pass or fail. Expected is documentation of intent; Evaluation is what
// gets measured.
type Task struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description,omitempty"`
	Category       Category          `json:"category"`
	Difficulty     Difficulty        `json:"difficulty,omitempty"`
	Input          Input             `json:"input"`
	Workspace      *Workspace        `json:"workspace,omitempty"`
	Expected       Expected          `json:"expected"`
	Evaluation     Evaluation        `json:"evaluation"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	Tags           []string          `json:"tags,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// Input is the material given to the agent.
type Input struct {
	Instructions string `json:"instructions"`
}

// Workspace names the fixture directory copied into a task's working directory.
// The fixture path is relative to the suite directory.
type Workspace struct {
	Fixture string `json:"fixture"`
}

// Expected describes the outcomes a correct solution must produce.
type Expected struct {
	Outcomes []string `json:"outcomes"`
}

// Evaluation is the ordered list of deterministic checks for a task.
type Evaluation struct {
	Checks []Check `json:"checks"`
}

// Check is one deterministic evaluation step. Only the fields that belong to
// its Type may be set; the parser rejects any other field.
//
//   - command: runs Argv without a shell and expects ExpectExitCode (default 0).
//     If ExpectStdoutContains is set, stdout must contain it.
//   - file_exists: Path must exist in the workspace after the run.
//   - file_contains: the file at Path must contain Text.
//   - json_equals: the JSON file at Path must have a string value equal to
//     Value at the RFC 6901 JSON Pointer Pointer.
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
}
