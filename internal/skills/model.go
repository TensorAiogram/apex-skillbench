// Package skills loads, parses, validates and fingerprints Agent Skill
// directories.
//
// Pure logic (document.go, format.go, policy.go, hash.go) is kept separate from
// filesystem access (scan.go, inspect.go). Nothing in this package executes
// files from a Skill directory.
package skills

import "github.com/apex-skillbench/apex-skillbench/internal/findings"

// ReportSchemaVersion identifies the JSON layout of Report. Increment it for
// any incompatible change.
const ReportSchemaVersion = 1

// Status, Severity and Finding are shared with every validator. They are
// aliases so existing Skill code and JSON output are unchanged.
type Status = findings.Status

// Validation statuses, re-exported from the findings package.
const StatusValid = findings.StatusValid
const StatusValidWarnings = findings.StatusValidWarnings
const StatusInvalid = findings.StatusInvalid

// Severity classifies a Finding.
type Severity = findings.Severity

// Finding severities, re-exported from the findings package.
const SeverityError = findings.SeverityError
const SeverityWarning = findings.SeverityWarning
const SeverityInfo = findings.SeverityInfo

// Finding is one structured validation result.
type Finding = findings.Finding

// EntryKind identifies the kind of a Skill directory entry.
type EntryKind string

// Entry kinds. Directories are not hashed; only files and symlinks are.
const KindFile EntryKind = "file"
const KindSymlink EntryKind = "symlink"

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
	return findings.Counts(r.Findings)
}

func (r *Report) add(fs ...Finding) {
	r.Findings = append(r.Findings, fs...)
}

// finalize sorts findings into a stable order and derives the overall status.
func (r *Report) finalize() {
	findings.Sort(r.Findings)
	r.Status = findings.DeriveStatus(r.Findings)
}
