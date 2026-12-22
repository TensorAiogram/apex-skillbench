package cli

import (
	"io"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

const benchmarkSafetyNote = "Note: this check covers format and structure only. Validation never runs benchmark commands, so a valid suite is not shown to be correct or safe to execute."

// renderBenchmarkValidate writes the summary shown by "apex benchmark validate".
func renderBenchmarkValidate(w io.Writer, report benchmark.Report) error {
	ew := &errWriter{w: w}
	errorCount, warningCount := report.Counts()

	ew.printf("Suite:   %s\n", report.Path)
	ew.printf("Status:  %s\n", statusLabel(report.Status))
	writeFindings(ew, report.Findings)
	ew.printf("\nSummary: %d error(s), %d warning(s)\n", errorCount, warningCount)
	ew.printf("%s\n", benchmarkSafetyNote)
	return ew.err
}

// renderBenchmarkInspect writes the details shown by "apex benchmark inspect".
func renderBenchmarkInspect(w io.Writer, report benchmark.Report) error {
	ew := &errWriter{w: w}

	ew.printf("Path:        %s\n", report.Path)
	if s := report.Suite; s != nil {
		ew.printf("Suite ID:    %s\n", valueOrDash(s.ID))
		ew.printf("Name:        %s\n", valueOrDash(s.Name))
		ew.printf("Version:     %s\n", valueOrDash(s.Version))
		if s.Description != "" {
			ew.printf("Description: %s\n", s.Description)
		}
		ew.printf("Schema:      %d\n", s.SchemaVersion)
		ew.printf("\nTasks (%d):\n", len(s.Tasks))
		for _, t := range s.Tasks {
			fixture := "-"
			if t.Workspace != nil && t.Workspace.Fixture != "" {
				fixture = t.Workspace.Fixture
			}
			ew.printf("  %-28s %-16s %-8s checks=%d fixture=%s\n",
				valueOrDash(t.ID), valueOrDash(string(t.Category)), valueOrDash(string(t.Difficulty)),
				len(t.Evaluation.Checks), fixture)
		}
	}

	errorCount, warningCount := report.Counts()
	ew.printf("\nValidation: %s (%d error(s), %d warning(s))\n",
		statusLabel(report.Status), errorCount, warningCount)
	writeFindings(ew, report.Findings)
	ew.printf("\n%s\n", benchmarkSafetyNote)
	return ew.err
}
