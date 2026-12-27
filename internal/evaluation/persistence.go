package evaluation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	HashFileName       = "hash.sha256"
	ComparisonsDirName = "comparisons"
)

var ErrNotFound = errors.New("evaluation artifact not found")

var comparisonIDPattern = regexp.MustCompile(`^comparison-[0-9a-f]{16}$`)

// WriteEvaluationAtomically writes evaluation.json plus a separate byte-hash
// file. The sidecar is a content-integrity checksum, not an authenticity
// signature. Existing artifacts are not overwritten.
func WriteEvaluationAtomically(runDir string, r *Result) error {
	if r == nil {
		return fmt.Errorf("evaluation result is nil")
	}
	if err := ValidateResult(r); err != nil {
		return err
	}
	if err := VerifyResultHashes(*r); err != nil {
		return err
	}
	data, err := marshalResultDiskJSON(r)
	if err != nil {
		return err
	}
	path := filepath.Join(runDir, "evaluation.json")
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("evaluation result already exists")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := writeAtomic(path, data, 0o644); err != nil {
		return err
	}
	return writeHashAtomically(filepath.Join(runDir, HashFileName), data)
}

// ReadEvaluationStrict reads and validates a run's evaluation.json. Exact
// persisted bytes are checked against the sidecar checksum, then the decoded v2
// structural and evidence hashes are recomputed from canonical content. These
// checks establish content consistency only, not authenticity.
func ReadEvaluationStrict(runDir string) (*Result, error) {
	path := filepath.Join(runDir, "evaluation.json")
	data, err := readBounded(path, MaxReportBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := verifyHash(filepath.Join(runDir, HashFileName), data); err != nil {
		return nil, err
	}
	var r Result
	if err := DecodeStrictJSON(data, &r); err != nil {
		if r.SchemaVersion == LegacySchemaVersion {
			return nil, fmt.Errorf("legacy evaluation schema_version 1 is not supported for read; it requires migration")
		}
		return nil, err
	}
	return &r, nil
}

func validateComparisonID(id string) error {
	if id == "" || !comparisonIDPattern.MatchString(id) {
		return fmt.Errorf("invalid comparison ID %q", id)
	}
	if filepath.IsAbs(id) || strings.ContainsAny(id, `/\\`) || filepath.Base(id) != id {
		return fmt.Errorf("invalid comparison ID %q", id)
	}
	return nil
}

// WriteComparisonAtomically creates .apex/comparisons/<id>/comparison.json.
func WriteComparisonAtomically(apexDir string, r *ComparisonResult) error {
	if r == nil {
		return fmt.Errorf("comparison result is nil")
	}
	if err := ValidateComparison(r); err != nil {
		return err
	}
	data, err := MarshalComparisonJSON(r)
	if err != nil {
		return err
	}
	if err := validateComparisonID(r.ComparisonID); err != nil {
		return err
	}
	root := filepath.Join(apexDir, ComparisonsDirName)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	dir := filepath.Join(root, r.ComparisonID)
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("comparison already exists")
		}
		return err
	}
	if err := writeAtomic(filepath.Join(dir, "comparison.json"), data, 0o644); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	if err := writeHashAtomically(filepath.Join(dir, HashFileName), data); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	return nil
}

// ReadComparisonStrict reads and validates a comparison artifact.
func ReadComparisonStrict(apexDir, comparisonID string) (*ComparisonResult, error) {
	if err := validateComparisonID(comparisonID); err != nil {
		return nil, err
	}
	dir := filepath.Join(apexDir, ComparisonsDirName, comparisonID)
	path := filepath.Join(dir, "comparison.json")
	data, err := readBounded(path, MaxReportBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := verifyHash(filepath.Join(dir, HashFileName), data); err != nil {
		return nil, err
	}
	var r ComparisonResult
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, err
	}
	var extra struct{}
	if err := dec.Decode(&extra); err == nil {
		return nil, fmt.Errorf("trailing JSON data")
	} else if err != io.EOF {
		return nil, err
	}
	if err := ValidateComparison(&r); err != nil {
		return nil, err
	}
	return &r, nil
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".apex-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeHashAtomically(path string, data []byte) error {
	sum := sha256.Sum256(data)
	value := []byte(hex.EncodeToString(sum[:]) + "\n")
	return writeAtomic(path, value, 0o644)
}

func verifyHash(path string, data []byte) error {
	value, err := readBounded(path, 128)
	if err != nil {
		return fmt.Errorf("cannot read artifact hash: %w", err)
	}
	expected := sha256.Sum256(data)
	got := string(bytes.TrimSpace(value))
	if got != hex.EncodeToString(expected[:]) {
		return fmt.Errorf("artifact hash mismatch")
	}
	return nil
}

func readBounded(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symbolic link", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%s changed while being opened", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	return data, nil
}
