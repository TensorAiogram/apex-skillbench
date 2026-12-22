package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/skills"
)

const safetyNote = "Note: this check covers format and structure only. A valid result does not show that a Skill is safe to run."

// errWriter writes formatted text and keeps the first write error.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) printf(format string, args ...any) {
	if e.err == nil {
		_, e.err = fmt.Fprintf(e.w, format, args...)
	}
}

func statusLabel(status skills.Status) string {
	switch status {
	case skills.StatusValid:
		return "valid"
	case skills.StatusValidWarnings:
		return "valid with warnings"
	default:
		return "invalid"
	}
}

func valueOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// renderValidate writes the summary shown by "apex skill validate".
func renderValidate(w io.Writer, report skills.Report) error {
	ew := &errWriter{w: w}
	errorCount, warningCount := report.Counts()

	ew.printf("Skill:   %s\n", report.Path)
	ew.printf("Status:  %s\n", statusLabel(report.Status))
	writeFindings(ew, report.Findings)
	ew.printf("\nSummary: %d error(s), %d warning(s)\n", errorCount, warningCount)
	ew.printf("%s\n", safetyNote)
	return ew.err
}

// renderInspect writes the details shown by "apex skill inspect".
func renderInspect(w io.Writer, report skills.Report) error {
	ew := &errWriter{w: w}

	ew.printf("Path:        %s\n", report.Path)
	if s := report.Skill; s != nil {
		ew.printf("Name:        %s\n", valueOrDash(s.Name))
		ew.printf("Description: %s\n", valueOrDash(s.Description))
		if s.License != "" {
			ew.printf("License:     %s\n", s.License)
		}
		if s.Compatibility != "" {
			ew.printf("Compatibility: %s\n", s.Compatibility)
		}
		if s.AllowedTools != "" {
			ew.printf("Allowed tools: %s\n", s.AllowedTools)
		}
		if len(s.Metadata) > 0 {
			keys := make([]string, 0, len(s.Metadata))
			for k := range s.Metadata {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			ew.printf("Metadata:\n")
			for _, k := range keys {
				ew.printf("  %s: %s\n", k, s.Metadata[k])
			}
		}
		if len(s.UnknownFields) > 0 {
			ew.printf("Unknown fields: %s\n", strings.Join(s.UnknownFields, ", "))
		}
		ew.printf("Content hash (SHA-256): %s\n", s.ContentHash)
		ew.printf("Body lines:  %d\n", s.BodyLines)

		ew.printf("\nDirectory:\n")
		ew.printf("  Files:      %d\n", s.Directory.Files)
		ew.printf("  Symlinks:   %d\n", s.Directory.Symlinks)
		ew.printf("  Total size: %d bytes\n", s.Directory.TotalBytes)
		for _, e := range s.Directory.Entries {
			switch e.Kind {
			case skills.KindFile:
				ew.printf("    file     %s (%d bytes)\n", e.Path, e.Size)
			case skills.KindSymlink:
				ew.printf("    symlink  %s -> %s\n", e.Path, e.LinkTarget)
			}
		}
	}

	errorCount, warningCount := report.Counts()
	ew.printf("\nValidation: %s (%d error(s), %d warning(s))\n",
		statusLabel(report.Status), errorCount, warningCount)
	writeFindings(ew, report.Findings)
	ew.printf("\n%s\n", safetyNote)
	return ew.err
}

func writeFindings(ew *errWriter, findings []skills.Finding) {
	if len(findings) == 0 {
		ew.printf("\nFindings: none\n")
		return
	}
	ew.printf("\nFindings:\n")
	for _, f := range findings {
		location := f.Path
		if f.Line > 0 {
			location = fmt.Sprintf("%s:%d", f.Path, f.Line)
		}
		ew.printf("  %-7s %s  %s\n", strings.ToUpper(string(f.Severity)), f.RuleID, location)
		ew.printf("          %s\n", f.Message)
		if f.Remediation != "" {
			ew.printf("          fix: %s\n", f.Remediation)
		}
	}
}

// writeJSON writes value as indented JSON.
func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}
