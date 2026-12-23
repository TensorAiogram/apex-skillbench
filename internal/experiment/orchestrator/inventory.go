package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const (
	InventorySchemaVersion = 1
	InventoryFileName      = "inventory.json"
	InventoryHashFileName  = "inventory.sha256"
)

type artifactSpec struct {
	Type   string
	Limit  int64
	Schema int
}

var artifactSpecs = map[string]artifactSpec{
	ManifestFileName:     {Type: "metadata", Limit: MaxManifestBytes, Schema: ManifestSchemaVersion},
	ManifestHashFileName: {Type: "hash_sidecar", Limit: 65, Schema: 1},
	filepath.ToSlash(filepath.Join(StateDirName, StateFileName)):              {Type: "state", Limit: MaxStateBytes, Schema: StateSchemaVersion},
	filepath.ToSlash(filepath.Join(StateDirName, EventsFileName)):             {Type: "event_log", Limit: MaxEventBytes, Schema: EventSchemaVersion},
	filepath.ToSlash(filepath.Join(PolicyDirName, InitialPolicyFileName)):     {Type: "initial_policy", Limit: MaxPolicyBytes, Schema: PolicySchemaVersion},
	filepath.ToSlash(filepath.Join(PolicyDirName, InitialPolicyHashFileName)): {Type: "hash_sidecar", Limit: 65, Schema: 1},
	CancellationFileName:     {Type: "cancellation_intent", Limit: MaxPolicyBytes, Schema: CancellationSchemaVersion},
	CancellationHashFileName: {Type: "hash_sidecar", Limit: 65, Schema: 1},
}

var requiredInventoryPaths = []string{
	ManifestFileName,
	ManifestHashFileName,
	StateDirName + "/" + StateFileName,
	StateDirName + "/" + EventsFileName,
	PolicyDirName + "/" + InitialPolicyFileName,
	PolicyDirName + "/" + InitialPolicyHashFileName,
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

// canonicalArtifactPath validates a slash-separated relative artifact path.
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

type InventoryEntry struct {
	Path      string `json:"path"`
	Type      string `json:"type"`
	Existence string `json:"existence"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Schema    int    `json:"schema,omitempty"`
}

type InventoryManifest struct {
	SchemaVersion   int              `json:"schema_version"`
	ExperimentID    string           `json:"experiment_id"`
	OrchestrationID string           `json:"orchestration_id"`
	Entries         []InventoryEntry `json:"entries"`
	RootHash        string           `json:"root_hash,omitempty"`
}

func validateInventoryManifestStructure(m *InventoryManifest, experimentID, orchestrationID string) error {
	if m == nil || m.SchemaVersion != InventorySchemaVersion {
		return ErrCorrupt
	}
	if !validIdentifier(m.ExperimentID) || !validOrchestrationID(m.OrchestrationID) {
		return ErrCorrupt
	}
	if m.ExperimentID != experimentID || m.OrchestrationID != orchestrationID {
		return ErrCorrupt
	}
	if err := validateDigest("inventory_root_hash", m.RootHash); err != nil {
		return ErrCorrupt
	}
	if len(m.Entries) == 0 || len(m.Entries) > 64 {
		return ErrCorrupt
	}
	seen := make(map[string]bool, len(m.Entries))
	byPath := make(map[string]InventoryEntry, len(m.Entries))
	for i, entry := range m.Entries {
		clean, err := canonicalArtifactPath(entry.Path)
		if err != nil || clean != entry.Path || hasTransactionTempNameComponent(entry.Path) {
			return ErrCorrupt
		}
		spec, ok := artifactSpecs[entry.Path]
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
		if seen[entry.Path] {
			return ErrCorrupt
		}
		if i > 0 && m.Entries[i-1].Path >= entry.Path {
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
	for _, pair := range [][2]string{
		{ManifestFileName, ManifestHashFileName},
		{PolicyDirName + "/" + InitialPolicyFileName, PolicyDirName + "/" + InitialPolicyHashFileName},
		{CancellationFileName, CancellationHashFileName},
	} {
		main, mainOK := byPath[pair[0]]
		sidecar, sidecarOK := byPath[pair[1]]
		if mainOK != sidecarOK {
			return ErrCorrupt
		}
		if !mainOK {
			continue
		}
		expected := []byte(main.SHA256 + "\n")
		if sidecar.Size != int64(len(expected)) || sidecar.SHA256 != sha256Bytes(expected) {
			return ErrCorrupt
		}
	}
	rootHash, err := canonicalInventoryRoot(m.Entries)
	if err != nil || rootHash != m.RootHash {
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

func requireRealDirectory(dir string) error {
	if err := ensureNoSymlinkComponents(dir); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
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

// buildInventoryFromDisk computes the authoritative inventory by scanning the
// complete orchestration directory. It rejects unexpected entries, symlinks,
// special files, oversized artifacts, and any temporary file. Control files
// (locks, inventory files, and the pending transaction journal) are verified to
// be regular files but are not inventory entries.
func buildInventoryFromDisk(root, experimentID, orchestrationID string) (*InventoryManifest, error) {
	if err := requireRealDirectory(root); err != nil {
		return nil, err
	}
	for _, relDir := range []string{StateDirName, PolicyDirName} {
		if err := requireRealDirectory(filepath.Join(root, relDir)); err != nil {
			return nil, err
		}
	}
	entries := make([]InventoryEntry, 0)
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
			return fmt.Errorf("%w: symbolic link in orchestration directory: %s", ErrCorrupt, rel)
		}
		if entry.IsDir() {
			if rel != StateDirName && rel != PolicyDirName {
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
		if hasTransactionTempNameComponent(rel) {
			return fmt.Errorf("%w: unattributed transaction temporary file: %s", ErrCorrupt, rel)
		}
		if controlFileNames[rel] {
			return nil
		}
		spec, ok := artifactSpecs[rel]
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
	if seen[CancellationFileName] != seen[CancellationHashFileName] {
		if seen[CancellationFileName] {
			return nil, fmt.Errorf("%w: cancellation hash sidecar missing", ErrCorrupt)
		}
		return nil, fmt.Errorf("%w: cancellation hash sidecar without intent", ErrCorrupt)
	}
	rootHash, err := canonicalInventoryRoot(entries)
	if err != nil {
		return nil, err
	}
	return &InventoryManifest{
		SchemaVersion:   InventorySchemaVersion,
		ExperimentID:    experimentID,
		OrchestrationID: orchestrationID,
		Entries:         entries,
		RootHash:        rootHash,
	}, nil
}

// validateInventoryWithIdentity verifies the persisted inventory manifest and
// its hash sidecar against the complete on-disk artifact set. It is strict even
// when there is no pending transaction journal.
func validateInventoryWithIdentity(root, experimentID, orchestrationID string) error {
	if !validIdentifier(experimentID) || !validOrchestrationID(orchestrationID) {
		return ErrCorrupt
	}
	disk, err := buildInventoryFromDisk(root, experimentID, orchestrationID)
	if err != nil {
		return err
	}
	inventoryPath := filepath.Join(root, InventoryFileName)
	inventoryHashPath := filepath.Join(root, InventoryHashFileName)
	data, err := readBoundedRegular(inventoryPath, MaxStateBytes)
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
	if err := validateInventoryManifestStructure(&persisted, experimentID, orchestrationID); err != nil {
		return err
	}
	if !inventoryEntriesEqual(persisted.Entries, disk.Entries) || persisted.RootHash != disk.RootHash {
		return fmt.Errorf("%w: persisted inventory differs from on-disk artifacts", ErrCorrupt)
	}
	return nil
}
