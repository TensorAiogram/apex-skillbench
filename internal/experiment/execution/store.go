package execution

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

const (
	ExecutionDirName        = "execution"
	StateDirName            = "state"
	AttemptsDirName         = "attempts"
	ManifestFileName        = "manifest.json"
	ManifestHashFileName    = "manifest.sha256"
	StateFileName           = "state.json"
	EventsFileName          = "events.jsonl"
	TransactionFileName     = "transaction.json"
	InventoryFileName       = "inventory.json"
	InventoryHashFileName   = "inventory.sha256"
	ExecutionLockFileName   = "execution.lock"
	TransactionLockFileName = "transaction.lock"
)

// ExecutionRoot returns the Phase 5C.2A execution metadata store root for an
// experiment. It never creates files or directories.
func ExecutionRoot(apexDir, experimentID string) (string, error) {
	expRoot, err := experiment.ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return "", err
	}
	return filepath.Join(expRoot, ExecutionDirName), nil
}

func sha256Sum(data []byte) [32]byte {
	return sha256.Sum256(data)
}

func decodeStrictJSON(data []byte, v any) error {
	return experiment.DecodeStrictJSON(data, v)
}

func ensureNoSymlinkComponents(path string) error {
	if err := experiment.EnsureNoSymlinkComponents(path); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return nil
}

func requireRealDirectory(dir string) error {
	if err := ensureNoSymlinkComponents(dir); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: required directory missing: %s", ErrIncomplete, dir)
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: invalid directory: %s", ErrCorrupt, dir)
	}
	return nil
}

func ensureRealDirectoryOrCreate(dir string, perm os.FileMode) error {
	if err := ensureNoSymlinkComponents(filepath.Dir(dir)); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: path must be a real directory: %s", ErrCorrupt, dir)
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, perm); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: path must be a real directory: %s", ErrCorrupt, dir)
	}
	return syncDirectory(filepath.Dir(dir))
}

func pathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func readBoundedRegular(path string, limit int64) ([]byte, error) {
	if err := ensureNoSymlinkComponents(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: symbolic link: %s", ErrCorrupt, path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: not a regular file: %s", ErrCorrupt, path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%w: execution metadata file permissions must be private: %s", ErrCorrupt, path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", ErrCorrupt, limit)
	}
	f, err := openFileNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		return nil, closeWithError(f, err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, closeWithError(f, fmt.Errorf("%w: file changed while opening", ErrCorrupt))
	}
	data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
	closeErr := f.Close()
	if readErr != nil || closeErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", ErrCorrupt, limit)
	}
	return data, nil
}

func verifyHash(path string, data []byte) error {
	value, err := readBoundedRegular(path, 65)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: hash sidecar missing", ErrIncomplete)
		}
		return fmt.Errorf("%w: cannot read hash sidecar: %v", ErrCorrupt, err)
	}
	if len(value) != 65 || value[64] != '\n' {
		return fmt.Errorf("%w: malformed hash sidecar", ErrCorrupt)
	}
	if string(value[:64]) != sha256Bytes(data) {
		return fmt.Errorf("%w: artifact hash mismatch", ErrCorrupt)
	}
	return nil
}

func readStrictJSON(path string, limit int64, v any) error {
	data, err := readBoundedRegular(path, limit)
	if err != nil {
		return err
	}
	if err := decodeStrictJSON(data, v); err != nil {
		return fmt.Errorf("%w: cannot decode JSON: %v", ErrCorrupt, err)
	}
	return nil
}

func readOptionalBounded(path string, limit int64) ([]byte, error) {
	data, err := readBoundedRegular(path, limit)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return data, nil
}

func readEvents(path string) ([]ExecutionEvent, []byte, error) {
	data, err := readBoundedRegular(path, MaxEventBytes)
	if err != nil {
		return nil, nil, err
	}
	if len(data) == 0 {
		return nil, data, fmt.Errorf("%w: event log is empty", ErrCorrupt)
	}
	if data[len(data)-1] != '\n' {
		return nil, data, fmt.Errorf("%w: event log is not newline-terminated", ErrCorrupt)
	}
	var events []ExecutionEvent
	transactionIDs := make(map[string]bool)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64<<10), MaxEventLineBytes)
	for scanner.Scan() {
		if len(events) >= MaxEventCount {
			return nil, data, fmt.Errorf("%w: event count exceeds %d", ErrCorrupt, MaxEventCount)
		}
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			return nil, data, fmt.Errorf("%w: empty event line", ErrCorrupt)
		}
		var event ExecutionEvent
		if err := decodeStrictJSON(line, &event); err != nil {
			return nil, data, fmt.Errorf("%w: invalid event JSON: %v", ErrCorrupt, err)
		}
		if err := event.Validate(); err != nil {
			return nil, data, err
		}
		if event.Sequence != int64(len(events)+1) {
			return nil, data, fmt.Errorf("%w: event sequence gap or duplicate", ErrCorrupt)
		}
		if len(events) > 0 && event.Time.Before(events[len(events)-1].Time) {
			return nil, data, fmt.Errorf("%w: event timestamp moved backwards", ErrCorrupt)
		}
		if transactionIDs[event.TransactionID] {
			return nil, data, fmt.Errorf("%w: duplicate event transaction ID", ErrCorrupt)
		}
		transactionIDs[event.TransactionID] = true
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, data, fmt.Errorf("%w: cannot scan event log: %v", ErrCorrupt, err)
	}
	return events, data, nil
}

func readEventPrefix(data []byte, expectedCount int) ([]ExecutionEvent, []byte, error) {
	if len(data) == 0 {
		if expectedCount == 0 {
			return nil, data, nil
		}
		return nil, data, fmt.Errorf("%w: missing prior event prefix", ErrCorrupt)
	}
	if data[len(data)-1] != '\n' {
		return nil, data, fmt.Errorf("%w: prior event prefix is not newline-terminated", ErrCorrupt)
	}
	var events []ExecutionEvent
	transactionIDs := make(map[string]bool)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64<<10), MaxEventLineBytes)
	for scanner.Scan() {
		var event ExecutionEvent
		line := scanner.Bytes()
		if err := decodeStrictJSON(line, &event); err != nil {
			return nil, data, fmt.Errorf("%w: invalid prior event: %v", ErrCorrupt, err)
		}
		if err := event.Validate(); err != nil {
			return nil, data, err
		}
		if event.Sequence != int64(len(events)+1) {
			return nil, data, ErrCorrupt
		}
		if len(events) > 0 && event.Time.Before(events[len(events)-1].Time) {
			return nil, data, ErrCorrupt
		}
		if transactionIDs[event.TransactionID] {
			return nil, data, ErrCorrupt
		}
		transactionIDs[event.TransactionID] = true
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, data, ErrCorrupt
	}
	if len(events) != expectedCount {
		return nil, data, ErrCorrupt
	}
	return events, data, nil
}

type artifactSpec struct {
	Type   string
	Limit  int64
	Schema int
}

var fixedArtifactSpecs = map[string]artifactSpec{
	ManifestFileName:                    {Type: "manifest", Limit: MaxManifestBytes, Schema: ManifestSchemaVersion},
	ManifestHashFileName:                {Type: "hash_sidecar", Limit: 65, Schema: 1},
	StateDirName + "/" + StateFileName:  {Type: "state", Limit: MaxStateBytes, Schema: StateSchemaVersion},
	StateDirName + "/" + EventsFileName: {Type: "event_log", Limit: MaxEventBytes, Schema: EventSchemaVersion},
}

var requiredInventoryPaths = []string{
	ManifestFileName,
	ManifestHashFileName,
	StateDirName + "/" + StateFileName,
	StateDirName + "/" + EventsFileName,
}

var controlFileNames = map[string]bool{
	InventoryFileName:                        true,
	InventoryHashFileName:                    true,
	StateDirName + "/" + TransactionFileName: true,
	ExecutionLockFileName:                    true,
	TransactionLockFileName:                  true,
}

func isTransactionTempName(name string) bool {
	return strings.HasPrefix(name, ".apex-txn-") || strings.HasPrefix(name, ".apex-tmp-")
}

func hasTransactionTempNameComponent(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if isTransactionTempName(part) {
			return true
		}
	}
	return false
}

func canonicalArtifactPath(rel string) (string, error) {
	if rel == "" || hasControl(rel) || strings.Contains(rel, "\\") || strings.HasPrefix(rel, "/") {
		return "", ErrCorrupt
	}
	if path.Clean(rel) != rel || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", ErrCorrupt
	}
	if filepath.IsAbs(rel) {
		return "", ErrCorrupt
	}
	return rel, nil
}

func artifactAbsPath(root, rel string) (string, error) {
	clean, err := canonicalArtifactPath(rel)
	if err != nil {
		return "", err
	}
	if !strings.Contains(clean, "/") && isTransactionTempName(clean) {
		return "", ErrCorrupt
	}
	return filepath.Join(root, filepath.FromSlash(clean)), nil
}

func artifactSpecFor(rel string) (artifactSpec, bool) {
	if spec, ok := fixedArtifactSpecs[rel]; ok {
		return spec, true
	}
	const prefix = AttemptsDirName + "/"
	if !strings.HasPrefix(rel, prefix) {
		return artifactSpec{}, false
	}
	rest := strings.TrimPrefix(rel, prefix)
	if strings.Contains(rest, "/") {
		return artifactSpec{}, false
	}
	if strings.HasSuffix(rest, ".json") {
		id := strings.TrimSuffix(rest, ".json")
		if validAttemptID(id) {
			return artifactSpec{Type: "attempt_admission", Limit: MaxAdmissionBytes, Schema: AdmissionSchemaVersion}, true
		}
		return artifactSpec{}, false
	}
	if strings.HasSuffix(rest, ".sha256") {
		id := strings.TrimSuffix(rest, ".sha256")
		if validAttemptID(id) {
			return artifactSpec{Type: "hash_sidecar", Limit: 65, Schema: 1}, true
		}
		return artifactSpec{}, false
	}
	return artifactSpec{}, false
}

func artifactLimit(rel string) int64 {
	if spec, ok := artifactSpecFor(rel); ok {
		return spec.Limit
	}
	switch rel {
	case InventoryFileName:
		return MaxInventoryBytes
	case InventoryHashFileName:
		return 65
	default:
		return MaxStateBytes
	}
}

func admissionArtifactPath(attemptID string) string {
	return AttemptsDirName + "/" + attemptID + ".json"
}

func admissionHashPath(attemptID string) string {
	return AttemptsDirName + "/" + attemptID + ".sha256"
}

func isAdmissionArtifactPath(rel string) bool {
	spec, ok := artifactSpecFor(rel)
	return ok && spec.Type == "attempt_admission"
}

func isAdmissionSidecarPath(rel string) bool {
	const prefix = AttemptsDirName + "/"
	if !strings.HasPrefix(rel, prefix) || !strings.HasSuffix(rel, ".sha256") {
		return false
	}
	return validAttemptID(strings.TrimSuffix(strings.TrimPrefix(rel, prefix), ".sha256"))
}

type InventoryEntry struct {
	Path      string `json:"path"`
	Type      string `json:"type"`
	Existence string `json:"existence"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Schema    int    `json:"schema,omitempty"`
}

type InventoryManifest struct {
	SchemaVersion int              `json:"schema_version"`
	ExperimentID  string           `json:"experiment_id"`
	StoreID       string           `json:"store_id"`
	Entries       []InventoryEntry `json:"entries"`
	RootHash      string           `json:"root_hash,omitempty"`
}

func validateInventoryManifestStructure(m *InventoryManifest, experimentID, storeID string) error {
	if m == nil || m.SchemaVersion != InventorySchemaVersion {
		return ErrCorrupt
	}
	if !validIdentifier(m.ExperimentID) || !validStoreID(m.StoreID) {
		return ErrCorrupt
	}
	if m.ExperimentID != experimentID || m.StoreID != storeID {
		return ErrCorrupt
	}
	if err := validateDigest("inventory_root_hash", m.RootHash); err != nil {
		return ErrCorrupt
	}
	if len(m.Entries) == 0 || len(m.Entries) > MaxInventoryEntries {
		return ErrCorrupt
	}
	seen := make(map[string]bool, len(m.Entries))
	byPath := make(map[string]InventoryEntry, len(m.Entries))
	for i, entry := range m.Entries {
		clean, err := canonicalArtifactPath(entry.Path)
		if err != nil || clean != entry.Path || hasTransactionTempNameComponent(entry.Path) {
			return ErrCorrupt
		}
		spec, ok := artifactSpecFor(entry.Path)
		if !ok {
			return ErrCorrupt
		}
		if entry.Type != spec.Type || entry.Existence != "present" || entry.Schema != spec.Schema {
			return ErrCorrupt
		}
		if entry.Size < 0 || entry.Size > spec.Limit {
			return ErrCorrupt
		}
		if err := validateDigest("inventory_entry_sha256", entry.SHA256); err != nil {
			return ErrCorrupt
		}
		if seen[entry.Path] || (i > 0 && m.Entries[i-1].Path >= entry.Path) {
			return ErrCorrupt
		}
		seen[entry.Path] = true
		byPath[entry.Path] = entry
	}
	for _, required := range requiredInventoryPaths {
		if !seen[required] {
			return ErrCorrupt
		}
	}
	if err := validateInventorySidecarPair(byPath, ManifestFileName, ManifestHashFileName); err != nil {
		return err
	}
	prefix := AttemptsDirName + "/"
	for rel, entry := range byPath {
		if !strings.HasPrefix(rel, prefix) {
			continue
		}
		rest := strings.TrimPrefix(rel, prefix)
		if strings.HasSuffix(rest, ".json") {
			id := strings.TrimSuffix(rest, ".json")
			if !validAttemptID(id) {
				return ErrCorrupt
			}
			if err := validateInventorySidecarPair(byPath, rel, admissionHashPath(id)); err != nil {
				return err
			}
		} else if strings.HasSuffix(rest, ".sha256") {
			id := strings.TrimSuffix(rest, ".sha256")
			if !validAttemptID(id) {
				return ErrCorrupt
			}
			if _, ok := byPath[admissionArtifactPath(id)]; !ok {
				return ErrCorrupt
			}
		} else {
			_ = entry
			return ErrCorrupt
		}
	}
	rootHash, err := canonicalInventoryRoot(m.Entries)
	if err != nil || rootHash != m.RootHash {
		return ErrCorrupt
	}
	return nil
}

func validateInventorySidecarPair(byPath map[string]InventoryEntry, mainPath, sidecarPath string) error {
	main, mainOK := byPath[mainPath]
	sidecar, sidecarOK := byPath[sidecarPath]
	if mainOK != sidecarOK {
		return ErrCorrupt
	}
	if !mainOK {
		return nil
	}
	expected := []byte(main.SHA256 + "\n")
	if sidecar.Size != int64(len(expected)) || sidecar.SHA256 != sha256Bytes(expected) {
		return ErrCorrupt
	}
	return nil
}

func inventoryEntryFor(entries []InventoryEntry, rel string) (InventoryEntry, bool) {
	clean, err := canonicalArtifactPath(rel)
	if err != nil {
		return InventoryEntry{}, false
	}
	for _, entry := range entries {
		if entry.Path == clean {
			return entry, true
		}
	}
	return InventoryEntry{}, false
}

func inventoryEntriesEqual(a, b []InventoryEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sortInventoryEntries(entries []InventoryEntry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
}

func canonicalInventoryRoot(entries []InventoryEntry) (string, error) {
	copyEntries := make([]InventoryEntry, len(entries))
	copy(copyEntries, entries)
	sortInventoryEntries(copyEntries)
	data, err := json.Marshal(copyEntries)
	if err != nil {
		return "", err
	}
	return sha256Bytes(data), nil
}

func buildInventoryFromDisk(root, experimentID, storeID string) (*InventoryManifest, error) {
	if err := requireRealDirectory(root); err != nil {
		return nil, err
	}
	for _, relDir := range []string{StateDirName, AttemptsDirName} {
		if err := requireRealDirectory(filepath.Join(root, relDir)); err != nil {
			return nil, err
		}
	}
	entries := make([]InventoryEntry, 0)
	var totalBytes int64
	err := filepath.WalkDir(root, func(abs string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if abs == root {
			return nil
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		info, err := os.Lstat(abs)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symbolic link in execution directory: %s", ErrCorrupt, rel)
		}
		if entry.IsDir() {
			if rel != StateDirName && rel != AttemptsDirName {
				return fmt.Errorf("%w: unexpected directory: %s", ErrCorrupt, rel)
			}
			if !info.IsDir() {
				return fmt.Errorf("%w: invalid directory: %s", ErrCorrupt, rel)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: non-regular file: %s", ErrCorrupt, rel)
		}
		if info.Size() < 0 || totalBytes > MaxTotalStoreBytes-info.Size() {
			return fmt.Errorf("%w: execution store exceeds total size limit", ErrCorrupt)
		}
		totalBytes += info.Size()
		if hasTransactionTempNameComponent(rel) {
			return fmt.Errorf("%w: unattributed transaction temporary file: %s", ErrCorrupt, rel)
		}
		if controlFileNames[rel] {
			return nil
		}
		spec, ok := artifactSpecFor(rel)
		if !ok {
			return fmt.Errorf("%w: unexpected artifact: %s", ErrCorrupt, rel)
		}
		data, err := readBoundedRegular(abs, spec.Limit)
		if err != nil {
			return err
		}
		entries = append(entries, InventoryEntry{
			Path:      rel,
			Type:      spec.Type,
			Existence: "present",
			Size:      int64(len(data)),
			SHA256:    sha256Bytes(data),
			Schema:    spec.Schema,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortInventoryEntries(entries)
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		seen[entry.Path] = true
	}
	for _, required := range requiredInventoryPaths {
		if !seen[required] {
			return nil, fmt.Errorf("%w: required inventory artifact missing: %s", ErrIncomplete, required)
		}
	}
	prefix := AttemptsDirName + "/"
	for rel := range seen {
		if !strings.HasPrefix(rel, prefix) {
			continue
		}
		rest := strings.TrimPrefix(rel, prefix)
		if strings.HasSuffix(rest, ".json") {
			id := strings.TrimSuffix(rest, ".json")
			if !seen[admissionHashPath(id)] {
				return nil, fmt.Errorf("%w: admission hash sidecar missing: %s", ErrCorrupt, rel)
			}
		} else if strings.HasSuffix(rest, ".sha256") {
			id := strings.TrimSuffix(rest, ".sha256")
			if !seen[admissionArtifactPath(id)] {
				return nil, fmt.Errorf("%w: admission hash sidecar without admission: %s", ErrCorrupt, rel)
			}
		}
	}
	rootHash, err := canonicalInventoryRoot(entries)
	if err != nil {
		return nil, err
	}
	return &InventoryManifest{
		SchemaVersion: InventorySchemaVersion,
		ExperimentID:  experimentID,
		StoreID:       storeID,
		Entries:       entries,
		RootHash:      rootHash,
	}, nil
}

func validateInventoryWithIdentity(root, experimentID, storeID string) error {
	if !validIdentifier(experimentID) || !validStoreID(storeID) {
		return ErrCorrupt
	}
	disk, err := buildInventoryFromDisk(root, experimentID, storeID)
	if err != nil {
		return err
	}
	inventoryPath := filepath.Join(root, InventoryFileName)
	inventoryHashPath := filepath.Join(root, InventoryHashFileName)
	data, err := readBoundedRegular(inventoryPath, MaxInventoryBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: inventory manifest missing", ErrIncomplete)
		}
		return fmt.Errorf("%w: cannot read inventory manifest: %v", ErrCorrupt, err)
	}
	if err := verifyHash(inventoryHashPath, data); err != nil {
		return err
	}
	var persisted InventoryManifest
	if err := decodeStrictJSON(data, &persisted); err != nil {
		return fmt.Errorf("%w: cannot decode inventory manifest: %v", ErrCorrupt, err)
	}
	if err := validateInventoryManifestStructure(&persisted, experimentID, storeID); err != nil {
		return err
	}
	if !inventoryEntriesEqual(persisted.Entries, disk.Entries) || persisted.RootHash != disk.RootHash {
		return fmt.Errorf("%w: persisted inventory differs from on-disk artifacts", ErrCorrupt)
	}
	return nil
}

type storeSnapshot struct {
	manifest   *ExecutionManifest
	state      *ExecutionState
	events     []ExecutionEvent
	eventBytes []byte
	inventory  *InventoryManifest
	admissions map[string]*AttemptAdmission
	admitBytes map[string][]byte
}

func readManifestArtifact(root string) (*ExecutionManifest, error) {
	manifestPath := filepath.Join(root, ManifestFileName)
	data, err := readBoundedRegular(manifestPath, MaxManifestBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: manifest missing", ErrIncomplete)
		}
		return nil, err
	}
	if err := verifyHash(filepath.Join(root, ManifestHashFileName), data); err != nil {
		return nil, err
	}
	var manifest ExecutionManifest
	if err := decodeStrictJSON(data, &manifest); err != nil {
		return nil, fmt.Errorf("%w: cannot decode manifest: %v", ErrCorrupt, err)
	}
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func readStateArtifact(root string) (*ExecutionState, error) {
	statePath := filepath.Join(root, StateDirName, StateFileName)
	data, err := readBoundedRegular(statePath, MaxStateBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: state missing", ErrIncomplete)
		}
		return nil, err
	}
	var state ExecutionState
	if err := decodeStrictJSON(data, &state); err != nil {
		return nil, fmt.Errorf("%w: cannot decode state: %v", ErrCorrupt, err)
	}
	if err := state.Validate(); err != nil {
		return nil, err
	}
	return &state, nil
}

func readAdmissionsArtifact(root string) (map[string]*AttemptAdmission, map[string][]byte, error) {
	dir := filepath.Join(root, AttemptsDirName)
	if err := requireRealDirectory(dir); err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: cannot read attempts directory: %v", ErrCorrupt, err)
	}
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	admissions := make(map[string]*AttemptAdmission)
	rawBytes := make(map[string][]byte)
	for _, entry := range entries {
		name := entry.Name()
		if hasTransactionTempNameComponent(name) {
			return nil, nil, fmt.Errorf("%w: unattributed temporary file in attempts directory: %s", ErrCorrupt, name)
		}
		if strings.HasSuffix(name, ".json") {
			attemptID := strings.TrimSuffix(name, ".json")
			if !validAttemptID(attemptID) {
				continue
			}
			if !names[attemptID+".sha256"] {
				return nil, nil, fmt.Errorf("%w: admission hash sidecar missing: %s", ErrIncomplete, name)
			}
			path := filepath.Join(dir, name)
			info, err := os.Lstat(path)
			if err != nil {
				return nil, nil, err
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return nil, nil, fmt.Errorf("%w: admission is not a regular file: %s", ErrCorrupt, name)
			}
			data, err := readBoundedRegular(path, MaxAdmissionBytes)
			if err != nil {
				return nil, nil, err
			}
			if err := verifyHash(filepath.Join(dir, attemptID+".sha256"), data); err != nil {
				return nil, nil, err
			}
			var admission AttemptAdmission
			if err := decodeStrictJSON(data, &admission); err != nil {
				return nil, nil, fmt.Errorf("%w: cannot decode admission %s: %v", ErrCorrupt, attemptID, err)
			}
			if err := admission.Validate(); err != nil {
				return nil, nil, err
			}
			if admission.AttemptID != attemptID {
				return nil, nil, fmt.Errorf("%w: admission filename identity mismatch", ErrIdentityMismatch)
			}
			admissions[attemptID] = &admission
			rawBytes[attemptID] = data
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".sha256") {
			attemptID := strings.TrimSuffix(name, ".sha256")
			if validAttemptID(attemptID) {
				if _, ok := admissions[attemptID]; !ok {
					return nil, nil, fmt.Errorf("%w: admission hash sidecar without admission: %s", ErrCorrupt, name)
				}
				continue
			}
		}
		if strings.HasSuffix(name, ".json") && validAttemptID(strings.TrimSuffix(name, ".json")) {
			continue
		}
		return nil, nil, fmt.Errorf("%w: unexpected entry in attempts directory: %s", ErrCorrupt, name)
	}
	return admissions, rawBytes, nil
}

func validateControlLocks(root string) error {
	for _, name := range []string{ExecutionLockFileName, TransactionLockFileName} {
		path := filepath.Join(root, name)
		if err := ensureNoSymlinkComponents(path); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%w: missing control lock: %s", ErrIncomplete, name)
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("%w: invalid or non-private control lock: %s", ErrCorrupt, name)
		}
	}
	return nil
}

// validateStoreArtifacts validates all persisted artifact hashes, strict
// schemas, event history replay, and inventory equality. It deliberately
// leaves ownership/state consistency and Phase 5B plan binding to separate
// layers so explicit recovery can classify those mismatches as unsafe.
func validateStoreArtifacts(root, experimentID string) (*storeSnapshot, error) {
	for _, dir := range []string{root, filepath.Join(root, StateDirName), filepath.Join(root, AttemptsDirName)} {
		if err := requireRealDirectory(dir); err != nil {
			return nil, err
		}
	}
	if err := validateControlLocks(root); err != nil {
		return nil, err
	}
	if journalPresent, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil {
		return nil, err
	} else if journalPresent {
		return nil, fmt.Errorf("%w: pending execution transaction journal", ErrIncomplete)
	}
	manifest, err := readManifestArtifact(root)
	if err != nil {
		return nil, err
	}
	if manifest.ExperimentID != experimentID {
		return nil, fmt.Errorf("%w: manifest experiment identity mismatch", ErrIdentityMismatch)
	}
	state, err := readStateArtifact(root)
	if err != nil {
		return nil, err
	}
	if state.StoreID != manifest.StoreID || state.ExperimentID != manifest.ExperimentID ||
		state.ExperimentManifestHash != manifest.ExperimentManifestHash || state.PlanHash != manifest.PlanHash {
		return nil, fmt.Errorf("%w: state identity mismatch", ErrIdentityMismatch)
	}
	events, eventBytes, err := readEvents(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: event log missing", ErrIncomplete)
		}
		return nil, err
	}
	if len(events) != state.EventPrefixCount ||
		int64(len(eventBytes)) != state.EventPrefixByteLength ||
		sha256Bytes(eventBytes) != state.EventPrefixHash {
		return nil, fmt.Errorf("%w: state event prefix mismatch", ErrCorrupt)
	}
	if err := validateEventHistory(manifest, state, events); err != nil {
		return nil, err
	}
	admissions, admitBytes, err := readAdmissionsArtifact(root)
	if err != nil {
		return nil, err
	}
	if err := validateInventoryWithIdentity(root, experimentID, manifest.StoreID); err != nil {
		return nil, err
	}
	inventoryPath := filepath.Join(root, InventoryFileName)
	inventoryData, err := readBoundedRegular(inventoryPath, MaxInventoryBytes)
	if err != nil {
		return nil, err
	}
	var inventory InventoryManifest
	if err := decodeStrictJSON(inventoryData, &inventory); err != nil {
		return nil, fmt.Errorf("%w: cannot decode inventory: %v", ErrCorrupt, err)
	}
	return &storeSnapshot{
		manifest:   manifest,
		state:      state,
		events:     events,
		eventBytes: eventBytes,
		inventory:  &inventory,
		admissions: admissions,
		admitBytes: admitBytes,
	}, nil
}

func validateStoreConsistency(snapshot *storeSnapshot) error {
	if snapshot == nil || snapshot.manifest == nil || snapshot.state == nil {
		return ErrCorrupt
	}
	if err := snapshot.state.ValidateConsistency(); err != nil {
		return err
	}
	for _, attempt := range snapshot.state.Attempts {
		admission, ok := snapshot.admissions[attempt.AttemptID]
		if !ok {
			return fmt.Errorf("%w: admission artifact missing for state attempt %s", ErrIdentityMismatch, attempt.AttemptID)
		}
		if admission.AttemptID != attempt.AttemptID || admission.TrialID != attempt.TrialID ||
			admission.AttemptNumber != attempt.AttemptNumber || admission.AdmissionHash != attempt.AdmissionHash {
			return fmt.Errorf("%w: state attempt disagrees with immutable admission %s", ErrIdentityMismatch, attempt.AttemptID)
		}
		if admission.ExperimentID != snapshot.manifest.ExperimentID ||
			admission.ExperimentManifestHash != snapshot.manifest.ExperimentManifestHash ||
			admission.PlanHash != snapshot.manifest.PlanHash {
			return fmt.Errorf("%w: admission %s disagrees with execution manifest", ErrIdentityMismatch, attempt.AttemptID)
		}
	}
	if len(snapshot.admissions) != len(snapshot.state.Attempts) {
		return fmt.Errorf("%w: admission set differs from state attempt set", ErrIdentityMismatch)
	}
	for _, trial := range snapshot.state.Trials {
		expected := make([]AttemptExecutionState, 0)
		for _, attempt := range snapshot.state.Attempts {
			if attempt.TrialID == trial.TrialID {
				expected = append(expected, attempt)
			}
		}
		sort.Slice(expected, func(i, j int) bool { return expected[i].AttemptNumber < expected[j].AttemptNumber })
		if len(expected) != len(trial.AttemptIDs) {
			return fmt.Errorf("%w: trial attempt list mismatch", ErrIdentityMismatch)
		}
		for i := range expected {
			if expected[i].AttemptID != trial.AttemptIDs[i] {
				return fmt.Errorf("%w: trial attempt order does not match admission numbers", ErrIdentityMismatch)
			}
		}
	}
	return nil
}

func validateStoreBinding(apexDir, experimentID string, snapshot *storeSnapshot) error {
	if snapshot == nil || snapshot.manifest == nil || snapshot.state == nil {
		return ErrCorrupt
	}
	expManifest, err := experiment.ReadManifestStrict(apexDir, experimentID)
	if err != nil {
		return fmt.Errorf("%w: cannot read strict experiment manifest: %v", ErrPlanMismatch, err)
	}
	expState, err := experiment.ReadStateStrict(apexDir, experimentID)
	if err != nil {
		return fmt.Errorf("%w: cannot read strict experiment state: %v", ErrPlanMismatch, err)
	}
	planSet, err := experiment.ReadTrialPlansStrict(apexDir, experimentID)
	if err != nil {
		return fmt.Errorf("%w: cannot read strict trial plan set: %v", ErrPlanMismatch, err)
	}
	if expManifest.ID != experimentID || !expState.PlanningComplete || expManifest.ManifestHash != snapshot.manifest.ExperimentManifestHash ||
		planSet.ExperimentID != experimentID || planSet.ExperimentHash != expManifest.ManifestHash ||
		planSet.PlanHash != snapshot.manifest.PlanHash {
		return fmt.Errorf("%w: execution store identity does not match current experiment planning", ErrPlanMismatch)
	}
	plansByTrial := make(map[string]experiment.TrialPlan, len(planSet.Trials))
	for _, p := range planSet.Trials {
		if _, duplicate := plansByTrial[p.TrialID]; duplicate {
			return fmt.Errorf("%w: duplicate trial in plan set", ErrPlanMismatch)
		}
		plansByTrial[p.TrialID] = p
	}
	for attemptID, admission := range snapshot.admissions {
		if admission.ExperimentID != experimentID || admission.ExperimentManifestHash != expManifest.ManifestHash ||
			admission.PlanHash != planSet.PlanHash {
			return fmt.Errorf("%w: admission %s planning identity mismatch", ErrPlanMismatch, attemptID)
		}
		plan, ok := plansByTrial[admission.TrialID]
		if !ok {
			return fmt.Errorf("%w: admission %s references trial outside plan", ErrPlanMismatch, attemptID)
		}
		if !reflect.DeepEqual(plan, admission.TrialPlan) {
			return fmt.Errorf("%w: admission %s trial plan differs from canonical plan", ErrPlanMismatch, attemptID)
		}
		strictTrial, err := experiment.ReadTrialStrict(apexDir, experimentID, admission.TrialID)
		if err != nil {
			return fmt.Errorf("%w: cannot read strict trial %s: %v", ErrPlanMismatch, admission.TrialID, err)
		}
		if !reflect.DeepEqual(*strictTrial, admission.TrialPlan) {
			return fmt.Errorf("%w: admission %s differs from persisted strict trial", ErrPlanMismatch, attemptID)
		}
		hash, err := canonicalHash(plan)
		if err != nil || hash != admission.TrialPlanHash {
			return fmt.Errorf("%w: admission %s trial plan hash mismatch", ErrPlanMismatch, attemptID)
		}
		if admission.PairID != plan.PairID {
			return fmt.Errorf("%w: admission %s pair ID reference mismatch", ErrPlanMismatch, attemptID)
		}
		if admission.PairID != "" {
			pair, err := experiment.ReadPairStrict(apexDir, experimentID, admission.PairID)
			if err != nil {
				return fmt.Errorf("%w: cannot read strict pair %s: %v", ErrPlanMismatch, admission.PairID, err)
			}
			if pair.ExperimentID != experimentID || pair.ExperimentHash != expManifest.ManifestHash ||
				(pair.LeftTrialID != admission.TrialID && pair.RightTrialID != admission.TrialID) {
				return fmt.Errorf("%w: admission %s pair reference does not include its Trial", ErrPlanMismatch, attemptID)
			}
		}
	}
	return nil
}

func validateStoreFull(apexDir, experimentID string) (*storeSnapshot, error) {
	root, err := ExecutionRoot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	snapshot, err := validateStoreArtifacts(root, experimentID)
	if err != nil {
		return nil, err
	}
	if err := validateStoreConsistency(snapshot); err != nil {
		return nil, fmt.Errorf("%w: consistency: %v", ErrCorrupt, err)
	}
	if err := validateStoreBinding(apexDir, experimentID, snapshot); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func validateEventHistory(manifest *ExecutionManifest, state *ExecutionState, events []ExecutionEvent) error {
	if manifest == nil || state == nil || len(events) == 0 {
		return ErrCorrupt
	}
	if state.EventPrefixCount != len(events) || state.Sequence != int64(len(events)) {
		return ErrCorrupt
	}
	if !manifest.CreatedAt.Equal(events[0].Time) || !state.UpdatedAt.Equal(events[len(events)-1].Time) {
		return fmt.Errorf("%w: event history timestamps disagree with manifest or state", ErrCorrupt)
	}
	type replayAttempt struct {
		trialID string
		state   AttemptState
	}
	attempts := make(map[string]replayAttempt)
	trials := make(map[string]TrialExecutionState)
	gate := GateStatus("")
	gateUpdated := events[0].Time
	halted := false
	var lastFencing int64
	previousTime := events[0].Time
	for i, event := range events {
		if event.Sequence != int64(i+1) {
			return ErrCorrupt
		}
		if i > 0 && event.Time.Before(previousTime) {
			return ErrCorrupt
		}
		previousTime = event.Time
		if halted {
			return fmt.Errorf("%w: event after terminal HALTED gate", ErrCorrupt)
		}
		switch event.Event {
		case "attempt_admitted":
			if _, exists := attempts[event.EntityID]; exists {
				return ErrCorrupt
			}
			trial, exists := trials[event.TrialID]
			if event.TrialFrom == "" {
				if exists {
					return ErrCorrupt
				}
			} else {
				if !exists || string(trial.State) != event.TrialFrom {
					return ErrCorrupt
				}
			}
			if i == 0 {
				if gate != "" || event.GateFrom != "" || event.GateTo != GateIdle ||
					event.TrialFrom != "" || event.TrialTo != string(TrialPending) {
					return ErrCorrupt
				}
			} else {
				if gate != GateIdle || event.GateFrom != GateIdle || event.GateTo != GateIdle {
					return ErrCorrupt
				}
			}
			attempts[event.EntityID] = replayAttempt{trialID: event.TrialID, state: AttemptAdmitted}
			if !exists {
				trial = TrialExecutionState{TrialID: event.TrialID, AttemptIDs: []string{event.EntityID}}
			} else {
				trial.AttemptIDs = append(append([]string(nil), trial.AttemptIDs...), event.EntityID)
			}
			trial.State = TrialState(event.TrialTo)
			trial.CurrentAttemptID = ""
			trial.UpdatedAt = event.Time
			trials[event.TrialID] = trial
			gate = GateIdle
			if i == 0 {
				gateUpdated = event.Time
			}
			if event.FencingGeneration != lastFencing {
				return ErrCorrupt
			}
		case "attempt_claimed":
			a, ok := attempts[event.EntityID]
			if !ok || a.state != AttemptAdmitted || a.trialID != event.TrialID {
				return ErrCorrupt
			}
			trial, ok := trials[event.TrialID]
			if !ok || string(trial.State) != event.TrialFrom || gate != GateIdle || trial.CurrentAttemptID != "" {
				return ErrCorrupt
			}
			if event.FencingGeneration != lastFencing+1 || event.FencingGeneration < 1 {
				return ErrCorrupt
			}
			lastFencing = event.FencingGeneration
			a.state = AttemptClaimed
			attempts[event.EntityID] = a
			trial.State = TrialClaimed
			trial.CurrentAttemptID = event.EntityID
			trial.UpdatedAt = event.Time
			trials[event.TrialID] = trial
			gate = GateActive
			gateUpdated = event.Time
		case "attempt_aborted":
			a, ok := attempts[event.EntityID]
			if !ok || string(a.state) != event.AttemptFrom || a.trialID != event.TrialID {
				return ErrCorrupt
			}
			trial, ok := trials[event.TrialID]
			if !ok || string(trial.State) != event.TrialFrom || gate != event.GateFrom {
				return ErrCorrupt
			}
			a.state = AttemptAborted
			attempts[event.EntityID] = a
			if event.AttemptFrom == string(AttemptClaimed) {
				trial.State = TrialRetryable
				trial.CurrentAttemptID = ""
			}
			trial.UpdatedAt = event.Time
			trials[event.TrialID] = trial
			gate = event.GateTo
			if event.GateFrom != event.GateTo {
				gateUpdated = event.Time
			}
			if event.FencingGeneration != lastFencing {
				return ErrCorrupt
			}
		case "attempt_indeterminate":
			a, ok := attempts[event.EntityID]
			if !ok || string(a.state) != event.AttemptFrom || a.trialID != event.TrialID {
				return ErrCorrupt
			}
			trial, ok := trials[event.TrialID]
			if !ok || string(trial.State) != event.TrialFrom || gate != event.GateFrom {
				return ErrCorrupt
			}
			a.state = AttemptIndeterminate
			attempts[event.EntityID] = a
			trial.State = TrialState(event.TrialTo)
			trial.CurrentAttemptID = ""
			trial.UpdatedAt = event.Time
			trials[event.TrialID] = trial
			gate = GateHalted
			gateUpdated = event.Time
			halted = true
			if event.FencingGeneration != lastFencing {
				return ErrCorrupt
			}
		case "recovery_halted":
			if event.EntityID != manifest.StoreID || gate != event.GateFrom || event.GateTo != GateHalted {
				return ErrCorrupt
			}
			for id, a := range attempts {
				if a.state == AttemptAdmitted || a.state == AttemptClaimed {
					a.state = AttemptIndeterminate
					attempts[id] = a
				}
			}
			for id, trial := range trials {
				if trial.State == TrialClaimed || trial.State == TrialRetryable {
					trial.State = TrialIndeterminate
					trial.CurrentAttemptID = ""
					trial.UpdatedAt = event.Time
					trials[id] = trial
				}
			}
			gate = GateHalted
			gateUpdated = event.Time
			halted = true
			if event.FencingGeneration != lastFencing {
				return ErrCorrupt
			}
		default:
			return ErrCorrupt
		}
	}
	if gate != state.Gate.Status {
		return fmt.Errorf("%w: event history gate does not match state gate", ErrCorrupt)
	}
	if !gateUpdated.Equal(state.Gate.UpdatedAt) {
		return fmt.Errorf("%w: event history gate timestamp mismatch", ErrCorrupt)
	}
	if gate == GateActive && state.Gate.FencingGeneration != lastFencing {
		return ErrCorrupt
	}
	if gate == GateIdle || gate == GateHalted {
		if state.Gate.FencingGeneration != lastFencing {
			return ErrCorrupt
		}
	}
	if len(trials) != len(state.Trials) || len(attempts) != len(state.Attempts) {
		return ErrCorrupt
	}
	for id, a := range attempts {
		found := false
		for _, actual := range state.Attempts {
			if actual.AttemptID == id {
				found = true
				if actual.TrialID != a.trialID || actual.State != a.state {
					return fmt.Errorf("%w: event history attempt state mismatch", ErrCorrupt)
				}
				break
			}
		}
		if !found {
			return ErrCorrupt
		}
	}
	for id, trial := range trials {
		found := false
		for _, actual := range state.Trials {
			if actual.TrialID == id {
				found = true
				if actual.State != trial.State || actual.CurrentAttemptID != trial.CurrentAttemptID ||
					!actual.UpdatedAt.Equal(trial.UpdatedAt) {
					return fmt.Errorf("%w: event history trial state mismatch", ErrCorrupt)
				}
				if len(actual.AttemptIDs) != len(trial.AttemptIDs) {
					return ErrCorrupt
				}
				set := make(map[string]bool, len(actual.AttemptIDs))
				for _, attemptID := range actual.AttemptIDs {
					set[attemptID] = true
				}
				for _, attemptID := range trial.AttemptIDs {
					if !set[attemptID] {
						return ErrCorrupt
					}
				}
				break
			}
		}
		if !found {
			return ErrCorrupt
		}
	}
	return nil
}

func ensureNoUnknownEventValues(events []ExecutionEvent) error {
	for _, event := range events {
		if !validEventNames[event.Event] {
			return ErrCorrupt
		}
	}
	return nil
}
