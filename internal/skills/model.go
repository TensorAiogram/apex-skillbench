// Package skills loads, parses, validates and fingerprints Agent Skill
// directories.
//
// Pure logic (document.go, format.go, policy.go, hash.go) is kept separate from
// filesystem access (scan.go, inspect.go). Nothing in this package executes
// files from a Skill directory.
package skills

import "sort"

// ReportSchemaVersion identifies the JSON layout of Report. Increment it for
// any incompatible change.
const ReportSchemaVersion = 1

// Status is the overall outcome of validating a Skill directory. It describes
// format and structure only. It is never a claim that the Skill is safe to run.
type Status string

// Validation statuses.
const StatusValid Status = "valid"
const StatusValidWarnings Status = "valid_with_warnings"
const StatusInvalid Status = "invalid"

// Severity classifies a Finding.
type Severity string

// Finding severities.
const SeverityError Severity = "error"
const SeverityWarning Severity = "warning"
const SeverityInfo Severity = "info"

// EntryKind identifies the kind of a Skill directory entry.
type EntryKind string

// Entry kinds. Directories are not hashed; only files and symlinks are.
const KindFile EntryKind = "file"
const KindSymlink EntryKind = "symlink"

// Finding is one structured validation result.
type Finding struct {
	RuleID      string   `json:"rule_id"`
	Severity    Severity `json:"severity"`
	Path        string   `json:"path"`
	Line        int      `json:"line,omitempty"`
	Message     string   `json:"message"`
	Remediation string   `json:"remediation,omitempty"`
}

// Entry describes one hashed entry of a Skill directory. Paths are relative to
// the Skill root and always use forward slashes.
type Entry struct {
	Path       string    `json:"path"`
	Kind       EntryKind `json:"kind"`
	Size       int64     `json:"size,omitempty"`
	SHA256     string    `json:"sha256,omitempty"`
	LinkTarget string    `json:"link_target,omitempty"`
}

// DirectoryInfo summarizes the entries found in a Skill directory.
type DirectoryInfo struct {
	Files      int     `json:"files"`
	Symlinks   int     `json:"symlinks"`
	TotalBytes int64   `json:"total_bytes"`
	Entries    []Entry `json:"entries"`
}

// Skill is the loaded representation of a Skill directory.
type Skill struct {
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	License       string            `json:"license,omitempty"`
	Compatibility string            `json:"compatibility,omitempty"`
	AllowedTools  string            `json:"allowed_tools,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	UnknownFields []string          `json:"unknown_fields,omitempty"`
	ContentHash   string            `json:"content_hash"`
	BodyLines     int               `json:"body_lines"`
	Directory     DirectoryInfo     `json:"directory"`
}

// Report is the result of validating one Skill directory.
type Report struct {
	SchemaVersion int       `json:"schema_version"`
	Path          string    `json:"path"`
	Status        Status    `json:"status"`
	Findings      []Finding `json:"findings"`
	Skill         *Skill    `json:"skill,omitempty"`
}

// Counts returns the number of error and warning findings.
func (r Report) Counts() (errorCount, warningCount int) {
	for _, f := range r.Findings {
		switch f.Severity {
		case SeverityError:
			errorCount++
		case SeverityWarning:
			warningCount++
		}
	}
	return errorCount, warningCount
}

func (r *Report) add(findings ...Finding) {
	r.Findings = append(r.Findings, findings...)
}

// finalize sorts findings into a stable order and derives the overall status.
func (r *Report) finalize() {
	sort.SliceStable(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.RuleID != b.RuleID {
			return a.RuleID < b.RuleID
		}
		return a.Message < b.Message
	})

	r.Status = StatusValid
	for _, f := range r.Findings {
		if f.Severity == SeverityError {
			r.Status = StatusInvalid
			return
		}
		if f.Severity == SeverityWarning {
			r.Status = StatusValidWarnings
		}
	}
}
