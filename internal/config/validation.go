package config

import (
	"fmt"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

const (
	maxTimeoutSeconds = 24 * 60 * 60
	maxOutputBytes    = 64 << 20
)

// Validate checks that every field holds a value the application can use.
// All problems are reported together so the user can fix them in one pass.
func (c Config) Validate() error {
	var problems []string

	if c.SchemaVersion != SchemaVersion {
		problems = append(problems,
			fmt.Sprintf("schema_version must be %d, got %d", SchemaVersion, c.SchemaVersion))
	}
	if c.Runner.TimeoutSeconds < 1 || c.Runner.TimeoutSeconds > maxTimeoutSeconds {
		problems = append(problems,
			fmt.Sprintf("runner.timeout_seconds must be between 1 and %d", maxTimeoutSeconds))
	}
	if c.Runner.MaxOutputBytes < 1 || c.Runner.MaxOutputBytes > maxOutputBytes {
		problems = append(problems,
			fmt.Sprintf("runner.max_output_bytes must be between 1 and %d", maxOutputBytes))
	}
	if c.Evaluator.PythonTimeoutSeconds < 1 || c.Evaluator.PythonTimeoutSeconds > maxTimeoutSeconds {
		problems = append(problems,
			fmt.Sprintf("evaluator.python_timeout_seconds must be between 1 and %d", maxTimeoutSeconds))
	}
	if c.Evaluator.PythonEnabled && strings.TrimSpace(c.Evaluator.PythonCommand) == "" {
		problems = append(problems,
			"evaluator.python_command must not be empty when evaluator.python_enabled is true")
	}

	if len(problems) > 0 {
		return &core.Error{
			Code:    core.CodeConfig,
			Message: "invalid configuration: " + strings.Join(problems, "; "),
		}
	}
	return nil
}
