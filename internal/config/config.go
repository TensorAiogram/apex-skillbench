// Package config defines the APEX project configuration model, its defaults,
// validation, and persistence.
package config

// Project layout constants.
const (
	// DirName is the per-project directory created by "apex init".
	DirName = ".apex"
	// FileName is the configuration file inside DirName.
	FileName = "config.yaml"
	// SchemaVersion is the configuration schema version this build understands.
	SchemaVersion = 1
)

// Layout lists the subdirectories created inside DirName by "apex init".
var Layout = []string{"skills", "benchmarks", "runs", "cache"}

// Config is the complete project configuration.
type Config struct {
	SchemaVersion int             `yaml:"schema_version"`
	Runner        RunnerConfig    `yaml:"runner"`
	Evaluator     EvaluatorConfig `yaml:"evaluator"`
}

// RunnerConfig controls local benchmark execution.
type RunnerConfig struct {
	// TimeoutSeconds bounds the wall-clock duration of one task execution.
	TimeoutSeconds int `yaml:"timeout_seconds"`
	// MaxOutputBytes caps the captured stdout and stderr of each process.
	MaxOutputBytes int64 `yaml:"max_output_bytes"`
}

// EvaluatorConfig controls the optional Python evaluation subsystem.
// Deterministic Go evaluators never depend on this configuration.
type EvaluatorConfig struct {
	// PythonEnabled turns on the Python evaluator process. It is disabled by default.
	PythonEnabled bool `yaml:"python_enabled"`
	// PythonCommand is the executable used to start the evaluator, e.g. "python3".
	// It is executed directly with an argument array, never through a shell.
	PythonCommand string `yaml:"python_command"`
	// PythonTimeoutSeconds bounds each request sent to the Python evaluator.
	PythonTimeoutSeconds int `yaml:"python_timeout_seconds"`
}

// Default returns the configuration written by "apex init".
func Default() Config {
	return Config{
		SchemaVersion: SchemaVersion,
		Runner: RunnerConfig{
			TimeoutSeconds: 120,
			MaxOutputBytes: 1 << 20,
		},
		Evaluator: EvaluatorConfig{
			PythonEnabled:        false,
			PythonCommand:        "python3",
			PythonTimeoutSeconds: 30,
		},
	}
}
