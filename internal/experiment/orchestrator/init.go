package orchestrator

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

func OrchestrationRoot(apexDir, experimentID string) (string, error) {
	if err := experiment.ValidateIdentifier(experimentID); err != nil {
		return "", err
	}
	root, err := experiment.ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, OrchestrationDirName), nil
}

func newOrchestrationID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "orch-" + hex.EncodeToString(buf), nil
}

type InitializeOptions struct {
	ApexDir      string
	ExperimentID string
	Policy       InitialPolicy
	Now          func() time.Time
}

func Initialize(opts InitializeOptions) (result *OrchestrationManifest, retErr error) {
	if opts.ApexDir == "" {
		return nil, fmt.Errorf("apex directory is required")
	}
	if err := experiment.ValidateIdentifier(opts.ExperimentID); err != nil {
		return nil, err
	}
	e, err := experiment.ReadManifestStrict(opts.ApexDir, opts.ExperimentID)
	if err != nil {
		return nil, err
	}
	phase5bState, err := experiment.ReadStateStrict(opts.ApexDir, opts.ExperimentID)
	if err != nil {
		return nil, err
	}
	set, err := experiment.ReadTrialPlansStrict(opts.ApexDir, opts.ExperimentID)
	if err != nil {
		return nil, err
	}
	if !phase5bState.PlanningComplete {
		return nil, fmt.Errorf("%w: experiment planning must be complete", ErrIncomplete)
	}
	if set.ExperimentHash != e.ManifestHash {
		return nil, fmt.Errorf("%w: trial plan hash mismatch", ErrCorrupt)
	}

	// Prepare and validate the immutable initial policy before creating or
	// changing any orchestration path. Execution permissions are never
	// silently granted or stripped; an invalid requested policy fails closed.
	initialPolicy := opts.Policy
	if initialPolicy.SchemaVersion == 0 {
		initialPolicy.SchemaVersion = PolicySchemaVersion
	}
	if initialPolicy.MaxWorkers == 0 {
		initialPolicy.MaxWorkers = 1
	}
	if initialPolicy.QueueCapacity == 0 {
		initialPolicy.QueueCapacity = 1
	}
	if initialPolicy.PerTrialTimeoutSec == 0 {
		initialPolicy.PerTrialTimeoutSec = e.Execution.PerTrialTimeoutSeconds
	}
	if initialPolicy.ExperimentTimeoutSec == 0 {
		initialPolicy.ExperimentTimeoutSec = e.Execution.ExperimentTimeoutSeconds
	}
	if initialPolicy.MaxOutputBytes == 0 {
		initialPolicy.MaxOutputBytes = 1 << 20
	}
	copyPolicy := initialPolicy
	copyPolicy.PolicyHash = ""
	policyHash, err := canonicalHash(copyPolicy)
	if err != nil {
		return nil, err
	}
	initialPolicy.PolicyHash = policyHash
	if err := initialPolicy.Validate(); err != nil {
		return nil, err
	}

	root, err := OrchestrationRoot(opts.ApexDir, opts.ExperimentID)
	if err != nil {
		return nil, err
	}
	if err := ensureNoSymlinkComponents(filepath.Dir(root)); err != nil {
		return nil, err
	}
	if err := ensureRealDirectoryOrCreate(root, 0o755); err != nil {
		return nil, err
	}
	stateDir := filepath.Join(root, StateDirName)
	policyDir := filepath.Join(root, PolicyDirName)
	lockPath := filepath.Join(root, TransactionLockFileName)
	// Only initialization may create the transaction lock. If the root exists
	// without a lock, it must already be a fresh pre-journal root; otherwise
	// fail closed without creating the lock or mutating any evidence.
	if lockPresent, err := pathExists(lockPath); err != nil {
		return nil, err
	} else if !lockPresent {
		if err := validateFreshRootLocked(root, stateDir, policyDir); err != nil {
			return nil, err
		}
	}
	lock, err := acquireLock(lockPath)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Release()) }()

	if present, err := pathExists(filepath.Join(root, ManifestFileName)); err != nil {
		return nil, err
	} else if present {
		return nil, ErrImmutable
	}
	if present, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil {
		return nil, err
	} else if present {
		return nil, ErrIncomplete
	}
	if err := validateFreshRootLocked(root, stateDir, policyDir); err != nil {
		return nil, err
	}
	if err := ensureRealDirectoryOrCreate(stateDir, 0o755); err != nil {
		return nil, err
	}
	if err := ensureRealDirectoryOrCreate(policyDir, 0o755); err != nil {
		return nil, err
	}
	if err := runTransactionFault("init:after_dirs"); err != nil {
		return nil, err
	}

	orchestrationID, err := newOrchestrationID()
	if err != nil {
		return nil, err
	}

	now := utcNow(opts.Now)
	manifest := &OrchestrationManifest{
		SchemaVersion:   ManifestSchemaVersion,
		OrchestrationID: orchestrationID,
		Experiment: ImmutableExperimentIdentity{
			ExperimentID:           e.ID,
			ExperimentManifestHash: e.ManifestHash,
			PlanningHash:           set.PlanHash,
			TrialPlanHash:          set.PlanHash,
			PlanningComplete:       true,
		},
		InitialPolicy:   initialPolicy,
		InitialPolicyID: "initial-" + initialPolicy.PolicyHash[:16],
		CreatedAt:       now,
	}
	copyManifest := *manifest
	copyManifest.ManifestHash = ""
	manifestHash, err := canonicalHash(copyManifest)
	if err != nil {
		return nil, err
	}
	manifest.ManifestHash = manifestHash
	if err := manifest.Validate(); err != nil {
		return nil, err
	}

	manifestData, err := marshalJSON(manifest)
	if err != nil {
		return nil, err
	}
	manifestHashData := []byte(sha256Bytes(manifestData) + "\n")
	policyData, err := marshalJSON(&initialPolicy)
	if err != nil {
		return nil, err
	}
	policyHashData := []byte(sha256Bytes(policyData) + "\n")

	event := OrchestrationEvent{
		SchemaVersion: EventSchemaVersion,
		Sequence:      1,
		Time:          now,
		Event:         "orchestration_initialized",
		EntityType:    "orchestration",
		EntityID:      orchestrationID,
		To:            StatusInitialized,
	}
	if err := event.Validate(); err != nil {
		return nil, err
	}
	eventData, err := marshalJSON(event)
	if err != nil {
		return nil, err
	}
	orchState := &OrchestrationState{
		SchemaVersion:         StateSchemaVersion,
		OrchestrationID:       orchestrationID,
		ExperimentID:          e.ID,
		Status:                StatusInitialized,
		Sequence:              1,
		EventPrefixCount:      1,
		EventPrefixByteLength: int64(len(eventData)),
		EventPrefixHash:       sha256Bytes(eventData),
		CancellationIntent:    false,
		UpdatedAt:             now,
	}
	if err := orchState.SetHash(); err != nil {
		return nil, err
	}
	stateData, err := marshalJSON(orchState)
	if err != nil {
		return nil, err
	}

	entries := []InventoryEntry{
		{Path: ManifestFileName, Type: "metadata", Existence: "present", Size: int64(len(manifestData)), SHA256: sha256Bytes(manifestData), Schema: ManifestSchemaVersion},
		{Path: ManifestHashFileName, Type: "hash_sidecar", Existence: "present", Size: int64(len(manifestHashData)), SHA256: sha256Bytes(manifestHashData), Schema: 1},
		{Path: PolicyDirName + "/" + InitialPolicyFileName, Type: "initial_policy", Existence: "present", Size: int64(len(policyData)), SHA256: sha256Bytes(policyData), Schema: PolicySchemaVersion},
		{Path: PolicyDirName + "/" + InitialPolicyHashFileName, Type: "hash_sidecar", Existence: "present", Size: int64(len(policyHashData)), SHA256: sha256Bytes(policyHashData), Schema: 1},
		{Path: StateDirName + "/" + StateFileName, Type: "state", Existence: "present", Size: int64(len(stateData)), SHA256: sha256Bytes(stateData), Schema: StateSchemaVersion},
		{Path: StateDirName + "/" + EventsFileName, Type: "event_log", Existence: "present", Size: int64(len(eventData)), SHA256: sha256Bytes(eventData), Schema: EventSchemaVersion},
	}
	sortInventoryEntries(entries)
	inventoryRoot, err := canonicalInventoryRoot(entries)
	if err != nil {
		return nil, err
	}
	inventory := InventoryManifest{
		SchemaVersion:   InventorySchemaVersion,
		ExperimentID:    e.ID,
		OrchestrationID: orchestrationID,
		Entries:         entries,
		RootHash:        inventoryRoot,
	}
	inventoryData, err := marshalJSON(&inventory)
	if err != nil {
		return nil, err
	}
	inventoryHashData := []byte(sha256Bytes(inventoryData) + "\n")
	operations := []ArtifactOperation{
		{Operation: "create_exact", Path: ManifestFileName, IntentHash: sha256Bytes(manifestData), IntentBytes: manifestData, Size: int64(len(manifestData))},
		{Operation: "create_exact", Path: ManifestHashFileName, IntentHash: sha256Bytes(manifestHashData), IntentBytes: manifestHashData, Size: int64(len(manifestHashData))},
		{Operation: "create_exact", Path: PolicyDirName + "/" + InitialPolicyFileName, IntentHash: sha256Bytes(policyData), IntentBytes: policyData, Size: int64(len(policyData))},
		{Operation: "create_exact", Path: PolicyDirName + "/" + InitialPolicyHashFileName, IntentHash: sha256Bytes(policyHashData), IntentBytes: policyHashData, Size: int64(len(policyHashData))},
		{Operation: "create_exact", Path: StateDirName + "/" + StateFileName, IntentHash: sha256Bytes(stateData), IntentBytes: stateData, Size: int64(len(stateData))},
		{Operation: "create_exact", Path: InventoryFileName, IntentHash: sha256Bytes(inventoryData), IntentBytes: inventoryData, Size: int64(len(inventoryData))},
		{Operation: "create_exact", Path: InventoryHashFileName, IntentHash: sha256Bytes(inventoryHashData), IntentBytes: inventoryHashData, Size: int64(len(inventoryHashData))},
	}
	journal, err := newJournal(journalSpec{
		TransactionType:   TransactionTypeInitialize,
		ExperimentID:      e.ID,
		OrchestrationID:   orchestrationID,
		Sequence:          1,
		PriorState:        nil,
		IntendedState:     *orchState,
		PriorEventBytes:   nil,
		Event:             event,
		PriorInventory:    nil,
		IntendedInventory: inventory,
		Operations:        operations,
	})
	if err != nil {
		return nil, err
	}
	if err := writeJournal(root, journal); err != nil {
		return nil, err
	}
	if err := recoverJournal(root, journal); err != nil {
		return nil, fmt.Errorf("initialization recovery failed: %w", err)
	}
	gotManifest, _, _, err := validateRootContents(root, e.ID)
	if err != nil {
		return nil, err
	}
	return gotManifest, nil
}

func ensureRealDirectoryOrCreate(path string, perm os.FileMode) error {
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: path must be a real directory: %s", ErrCorrupt, path)
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(path, perm); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: path must be a real directory: %s", ErrCorrupt, path)
	}
	return syncDirectory(filepath.Dir(path))
}

func validateFreshRootLocked(root, stateDir, policyDir string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		switch name {
		case StateDirName, PolicyDirName, TransactionLockFileName:
			// Allowed; directories and contents are validated below.
		default:
			return fmt.Errorf("%w: orchestration root is not fresh: unexpected entry %s", ErrIncomplete, name)
		}
	}
	for _, dir := range []string{stateDir, policyDir} {
		if info, err := os.Lstat(dir); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return fmt.Errorf("%w: path must be a real directory: %s", ErrCorrupt, dir)
			}
			children, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			if len(children) != 0 {
				return fmt.Errorf("%w: orchestration directory is not empty: %s", ErrIncomplete, dir)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
