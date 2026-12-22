// Package workspace prepares and verifies the working directory of a benchmark
// run. A workspace is a plain directory copy of a task fixture, plus a manifest
// that records every file's size and SHA-256 hash.
//
// This package copies and hashes files. It is not a security sandbox: nothing
// here stops a process that later runs inside the workspace from reading or
// writing anything its user can access.
package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

// ManifestSchemaVersion identifies the JSON layout of Manifest.
const ManifestSchemaVersion = 1

// MaxManifestBytes bounds the size of a manifest.json file read from disk.
const MaxManifestBytes = 8 << 20

// Sentinel errors. Callers match them with errors.Is.
var (
	ErrExists        = errors.New("workspace destination already exists")
	ErrUnsafe        = errors.New("unsafe workspace source")
	ErrLimit         = errors.New("workspace limit exceeded")
	ErrMismatch      = errors.New("workspace does not match its manifest")
	ErrManifest      = errors.New("invalid workspace manifest")
	ErrInvalidLimits = errors.New("invalid workspace limits")
)

// Limits bounds the size of a workspace. Exceeding any limit is an error.
type Limits struct {
	MaxFiles      int
	MaxFileBytes  int64
	MaxTotalBytes int64
	MaxDepth      int
}

// DefaultLimits returns the limits used when none are configured. The file
// count and per-file limit match the fixture limits that benchmark validation
// already enforces.
func DefaultLimits() Limits {
	return Limits{
		MaxFiles:      benchmark.MaxFixtureFiles,
		MaxFileBytes:  benchmark.MaxFixtureFileBytes,
		MaxTotalBytes: 16 << 20,
		MaxDepth:      8,
	}
}

func (l Limits) validate() error {
	switch {
	case l.MaxFiles < 1:
		return fmt.Errorf("%w: MaxFiles must be at least 1", ErrInvalidLimits)
	case l.MaxFileBytes < 1:
		return fmt.Errorf("%w: MaxFileBytes must be at least 1", ErrInvalidLimits)
	case l.MaxTotalBytes < 1:
		return fmt.Errorf("%w: MaxTotalBytes must be at least 1", ErrInvalidLimits)
	case l.MaxDepth < 1:
		return fmt.Errorf("%w: MaxDepth must be at least 1", ErrInvalidLimits)
	}
	return nil
}

// Entry records one regular file in a workspace. Paths use forward slashes and
// are relative to the workspace root.
type Entry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest describes the complete contents of a workspace. It contains no
// timestamps, owners, permissions or absolute paths, so identical contents
// always produce an identical manifest.
type Manifest struct {
	SchemaVersion int     `json:"schema_version"`
	Files         []Entry `json:"files"`
	FileCount     int     `json:"file_count"`
	TotalBytes    int64   `json:"total_bytes"`
	ContentHash   string  `json:"content_hash"`
}

// newManifest sorts the entries by path and computes the totals and content hash.
func newManifest(entries []Entry) Manifest {
	sorted := make([]Entry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })

	var total int64
	for _, e := range sorted {
		total += e.Size
	}
	return Manifest{
		SchemaVersion: ManifestSchemaVersion,
		Files:         sorted,
		FileCount:     len(sorted),
		TotalBytes:    total,
		ContentHash:   contentHash(sorted),
	}
}

// contentHash is a SHA-256 over the sorted entries. Paths are quoted with Go's
// %q so that names containing spaces cannot be confused with other fields.
//
// The exact hashed byte stream is:
//
//	"apex-workspace v1\n"
//	"file " + %q(path) + " " + decimal size + " " + lowercase hex SHA-256 + "\n"  (one line per file, sorted by path bytes)
//
// The manifest schema version participates through the versioned header.
// FileCount and TotalBytes are derived from the entries and are not hashed
// separately. Timestamps, absolute paths, owners, modes and traversal order do
// not participate.
func contentHash(sorted []Entry) string {
	h := sha256.New()
	_, _ = io.WriteString(h, "apex-workspace v1\n")
	for _, e := range sorted {
		_, _ = fmt.Fprintf(h, "file %q %d %s\n", e.Path, e.Size, e.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// checkName rejects relative names that could be misread or escape the root.
// It delegates the syntactic rules to the benchmark schema so validation and
// execution share one definition of a safe relative path.
func checkName(rel string) error {
	if !benchmark.IsSafeRelativePath(rel) {
		return unsafef("%q is not a safe relative path", rel)
	}
	return nil
}

// ValidateManifest checks that m is internally consistent: supported schema
// version, safe and sorted unique paths, well-formed digests and totals that
// match the entries.
func ValidateManifest(m Manifest) error {
	if m.SchemaVersion != ManifestSchemaVersion {
		return fmt.Errorf("%w: unsupported schema_version %d", ErrManifest, m.SchemaVersion)
	}
	if m.FileCount != len(m.Files) {
		return fmt.Errorf("%w: file_count is %d but there are %d files", ErrManifest, m.FileCount, len(m.Files))
	}
	var total int64
	for i, e := range m.Files {
		if err := checkName(e.Path); err != nil {
			return fmt.Errorf("%w: %v", ErrManifest, err)
		}
		if i > 0 && m.Files[i-1].Path >= e.Path {
			return fmt.Errorf("%w: files are not strictly sorted by path at %q", ErrManifest, e.Path)
		}
		if e.Size < 0 {
			return fmt.Errorf("%w: file %q has negative size", ErrManifest, e.Path)
		}
		if err := checkDigest(e.SHA256); err != nil {
			return fmt.Errorf("%w: file %q has %v", ErrManifest, e.Path, err)
		}
		total += e.Size
	}
	if total != m.TotalBytes {
		return fmt.Errorf("%w: total_bytes is %d but entries sum to %d", ErrManifest, m.TotalBytes, total)
	}
	if err := checkDigest(m.ContentHash); err != nil {
		return fmt.Errorf("%w: content_hash has %v", ErrManifest, err)
	}
	if got := contentHash(m.Files); got != m.ContentHash {
		return fmt.Errorf("%w: content_hash does not match file entries", ErrManifest)
	}
	return nil
}

func checkDigest(d string) error {
	if len(d) != 64 {
		return fmt.Errorf("invalid SHA-256 digest %q", d)
	}
	if strings.ToLower(d) != d {
		return fmt.Errorf("SHA-256 digest %q is not lowercase hex", d)
	}
	if _, err := hex.DecodeString(d); err != nil {
		return fmt.Errorf("invalid SHA-256 digest %q", d)
	}
	return nil
}

// MarshalManifest encodes m as deterministic indented JSON with a trailing
// newline. It validates m first.
func MarshalManifest(m Manifest) ([]byte, error) {
	if err := ValidateManifest(m); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrManifest, err)
	}
	return append(data, '\n'), nil
}

// ReadManifest reads and validates a manifest JSON file. Unknown fields and
// trailing data are rejected so a corrupted file fails loudly. The manifest
// must be a regular, non-symlink file.
func ReadManifest(path string) (Manifest, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: cannot inspect manifest: %v", ErrManifest, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return Manifest{}, fmt.Errorf("%w: manifest must be a regular file, not a symbolic link or special file", ErrManifest)
	}
	f, err := os.Open(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: cannot open manifest: %v", ErrManifest, err)
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: cannot inspect opened manifest: %v", ErrManifest, err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return Manifest{}, fmt.Errorf("%w: manifest changed while being opened", ErrManifest)
	}

	data, err := io.ReadAll(io.LimitReader(f, MaxManifestBytes+1))
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: cannot read manifest: %v", ErrManifest, err)
	}
	if len(data) > MaxManifestBytes {
		return Manifest{}, fmt.Errorf("%w: manifest exceeds %d bytes", ErrManifest, MaxManifestBytes)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%w: cannot decode manifest: %v", ErrManifest, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Manifest{}, fmt.Errorf("%w: manifest contains trailing JSON data", ErrManifest)
	}
	if err := ValidateManifest(m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// within reports whether p is root or lies beneath it. Both must be clean.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func unsafef(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsafe, fmt.Sprintf(format, args...))
}

func limitf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrLimit, fmt.Sprintf(format, args...))
}

func mismatchf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMismatch, fmt.Sprintf(format, args...))
}

func manifestf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrManifest, fmt.Sprintf(format, args...))
}
