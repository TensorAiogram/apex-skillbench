package execution

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

// Store is a handle to one experiment's execution metadata store. Opening a
// store never creates or mutates filesystem state.
type Store struct {
	ApexDir      string
	ExperimentID string
	Root         string

	// Now is an optional deterministic clock for tests. Production callers
	// leave it nil to use time.Now.
	Now func() time.Time
}

// Open returns a Store handle for an experiment. It performs only identifier
// validation and path derivation.
func Open(apexDir, experimentID string) (*Store, error) {
	root, err := ExecutionRoot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	return &Store{ApexDir: apexDir, ExperimentID: experimentID, Root: root}, nil
}

func (s *Store) now(floor time.Time) time.Time {
	t := time.Now().UTC()
	if s != nil && s.Now != nil {
		t = s.Now().UTC()
	}
	if !floor.IsZero() && t.Before(floor.UTC()) {
		return floor.UTC()
	}
	return t
}

func noMutation(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrNoMutation) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrNoMutation, err)
}

func wrapGateLockError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrLocked) {
		return errors.Join(ErrGateActive, err)
	}
	return err
}

func randomHexID(prefix string, size int) (string, error) {
	buf := make([]byte, size)
	if _, err := randomRead(buf); err != nil {
		return "", err
	}
	return prefix + fmt.Sprintf("%x", buf), nil
}

func (s *Store) ensureStoreLayout(create bool) error {
	expRoot, err := experiment.ExperimentRoot(s.ApexDir, s.ExperimentID)
	if err != nil {
		return noMutation(err)
	}
	if err := requireRealDirectory(expRoot); err != nil {
		return noMutation(err)
	}
	if info, err := os.Lstat(s.Root); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return noMutation(fmt.Errorf("%w: execution root must be a real directory", ErrCorrupt))
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return noMutation(fmt.Errorf("%w: execution root missing", ErrIncomplete))
		}
		if err := ensureRealDirectoryOrCreate(s.Root, 0o755); err != nil {
			return noMutation(err)
		}
	} else {
		return noMutation(err)
	}
	for _, rel := range []string{StateDirName, AttemptsDirName} {
		dir := filepath.Join(s.Root, rel)
		info, err := os.Lstat(dir)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return noMutation(fmt.Errorf("%w: invalid execution directory: %s", ErrCorrupt, rel))
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return noMutation(err)
		}
		if !create {
			return noMutation(fmt.Errorf("%w: execution directory missing: %s", ErrIncomplete, rel))
		}
		if err := ensureRealDirectoryOrCreate(dir, 0o755); err != nil {
			return noMutation(err)
		}
	}
	if create {
		for _, name := range []string{ExecutionLockFileName, TransactionLockFileName} {
			if err := ensureControlLockFileStrict(filepath.Join(s.Root, name)); err != nil {
				return noMutation(err)
			}
		}
	} else if err := validateControlLocks(s.Root); err != nil {
		return noMutation(err)
	}
	return nil
}

// storeBootstrapped reports whether the store has a committed manifest. When
// the manifest is absent it also proves that no unexpected artifacts exist so
// first admission can only start from a pristine layout.
func storeBootstrapped(root string) (bool, error) {
	manifestPresent, err := pathExists(filepath.Join(root, ManifestFileName))
	if err != nil {
		return false, err
	}
	if manifestPresent {
		return true, nil
	}
	err = filepath.WalkDir(root, func(abs string, entry fs.DirEntry, walkErr error) error {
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
			return fmt.Errorf("%w: symbolic link in uninitialized execution store: %s", ErrCorrupt, rel)
		}
		if entry.IsDir() {
			if rel != StateDirName && rel != AttemptsDirName {
				return fmt.Errorf("%w: unexpected directory in uninitialized execution store: %s", ErrCorrupt, rel)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: non-regular file in uninitialized execution store: %s", ErrCorrupt, rel)
		}
		if rel == ExecutionLockFileName || rel == TransactionLockFileName {
			return nil
		}
		if rel == StateDirName+"/"+TransactionFileName {
			return fmt.Errorf("%w: transaction journal present without manifest", ErrIncomplete)
		}
		return fmt.Errorf("%w: unexpected artifact in uninitialized execution store: %s", ErrCorrupt, rel)
	})
	if err != nil {
		return false, err
	}
	return false, nil
}

func pendingJournalPath(root string) string {
	return filepath.Join(root, StateDirName, TransactionFileName)
}

func (s *Store) checkNoPendingJournal() error {
	present, err := pathExists(pendingJournalPath(s.Root))
	if err != nil {
		return err
	}
	if present {
		return fmt.Errorf("%w: pending execution transaction; recovery required", ErrIncomplete)
	}
	return nil
}

func (s *Store) acquireStoreGateLock() (*Lock, error) {
	lock, err := acquireExistingLock(filepath.Join(s.Root, ExecutionLockFileName))
	if err != nil {
		return nil, wrapGateLockError(err)
	}
	return lock, nil
}

func (s *Store) acquireStoreTransactionLock() (*Lock, error) {
	return acquireExistingLock(filepath.Join(s.Root, TransactionLockFileName))
}

func readPriorInventoryBytes(root string) ([]byte, []byte, error) {
	invBytes, err := readBoundedRegular(filepath.Join(root, InventoryFileName), MaxInventoryBytes)
	if err != nil {
		return nil, nil, err
	}
	hashBytes, err := readBoundedRegular(filepath.Join(root, InventoryHashFileName), 65)
	if err != nil {
		return nil, nil, err
	}
	if len(hashBytes) != 65 || string(hashBytes[:64]) != sha256Bytes(invBytes) {
		return nil, nil, fmt.Errorf("%w: inventory hash sidecar mismatch", ErrCorrupt)
	}
	return invBytes, hashBytes, nil
}

// strictTrialPlan loads the immutable Phase 5B plan for trialID after full
// strict planning validation.
func (s *Store) strictTrialPlan(trialID string) (*experiment.TrialPlan, *experiment.TrialPlanSet, *experiment.Experiment, error) {
	manifest, err := experiment.ReadManifestStrict(s.ApexDir, s.ExperimentID)
	if err != nil {
		if errors.Is(err, experiment.ErrNotFound) {
			return nil, nil, nil, fmt.Errorf("%w: experiment not found: %v", ErrNotFound, err)
		}
		return nil, nil, nil, err
	}
	state, err := experiment.ReadStateStrict(s.ApexDir, s.ExperimentID)
	if err != nil {
		return nil, nil, nil, err
	}
	if !state.PlanningComplete {
		return nil, nil, nil, fmt.Errorf("%w: experiment planning is not complete", ErrIncomplete)
	}
	planSet, err := experiment.ReadTrialPlansStrict(s.ApexDir, s.ExperimentID)
	if err != nil {
		return nil, nil, nil, err
	}
	if planSet.ExperimentID != s.ExperimentID || planSet.ExperimentHash != manifest.ManifestHash {
		return nil, nil, nil, fmt.Errorf("%w: trial plan set is not bound to experiment manifest", ErrPlanMismatch)
	}
	var found *experiment.TrialPlan
	for i := range planSet.Trials {
		if planSet.Trials[i].TrialID == trialID {
			if found != nil {
				return nil, nil, nil, fmt.Errorf("%w: duplicate trial in plan set", ErrPlanMismatch)
			}
			p := planSet.Trials[i]
			found = &p
		}
	}
	if found == nil {
		return nil, nil, nil, fmt.Errorf("%w: trial %s is not in the canonical plan set", ErrNotFound, trialID)
	}
	if err := validateTrialPlanRecord(found); err != nil {
		return nil, nil, nil, err
	}
	if found.ExperimentID != s.ExperimentID || found.ExperimentHash != manifest.ManifestHash {
		return nil, nil, nil, fmt.Errorf("%w: trial plan identity mismatch", ErrPlanMismatch)
	}
	strictTrial, err := experiment.ReadTrialStrict(s.ApexDir, s.ExperimentID, trialID)
	if err != nil {
		return nil, nil, nil, err
	}
	if !reflect.DeepEqual(*strictTrial, *found) {
		return nil, nil, nil, fmt.Errorf("%w: persisted strict trial differs from plan set", ErrPlanMismatch)
	}
	if found.PairID != "" {
		pair, err := experiment.ReadPairStrict(s.ApexDir, s.ExperimentID, found.PairID)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%w: cannot read strict pair %s: %v", ErrPlanMismatch, found.PairID, err)
		}
		if pair.ExperimentID != s.ExperimentID || pair.ExperimentHash != manifest.ManifestHash ||
			(pair.LeftTrialID != found.TrialID && pair.RightTrialID != found.TrialID) {
			return nil, nil, nil, fmt.Errorf("%w: strict pair reference does not include Trial %s", ErrPlanMismatch, found.TrialID)
		}
	}
	return found, planSet, manifest, nil
}

type admissionAsset struct {
	id      string
	data    []byte
	sidecar []byte
}

type journalBuild struct {
	transactionType        string
	storeID                string
	experimentManifestHash string
	planHash               string
	priorState             *ExecutionState
	priorEventBytes        []byte
	priorInventory         *InventoryManifest
	priorInventoryBytes    []byte
	priorInventoryHashData []byte
	event                  ExecutionEvent
	mutate                 func(*ExecutionState) error
	manifestBytes          []byte
	manifestHashBytes      []byte
	admissions             []admissionAsset
}

func setInventoryEntry(entries []InventoryEntry, entry InventoryEntry) []InventoryEntry {
	for i := range entries {
		if entries[i].Path == entry.Path {
			entries[i] = entry
			return entries
		}
	}
	return append(entries, entry)
}

func (s *Store) buildJournal(b journalBuild) (*TransactionJournal, error) {
	txnID, err := newTransactionID()
	if err != nil {
		return nil, err
	}
	event := b.event
	event.SchemaVersion = EventSchemaVersion
	if b.priorState == nil {
		event.Sequence = 1
	} else {
		event.Sequence = b.priorState.Sequence + 1
	}
	event.TransactionID = txnID
	if err := event.Validate(); err != nil {
		return nil, err
	}
	eventBytes, err := marshalJSON(event)
	if err != nil || len(eventBytes) == 0 || len(eventBytes) > MaxEventLineBytes {
		return nil, ErrCorrupt
	}
	finalEvents := append(append([]byte(nil), b.priorEventBytes...), eventBytes...)
	if len(finalEvents) > MaxEventBytes {
		return nil, ErrCorrupt
	}
	finalHash := sha256Bytes(finalEvents)

	var state ExecutionState
	if b.priorState == nil {
		state = ExecutionState{
			SchemaVersion:          StateSchemaVersion,
			StoreID:                b.storeID,
			ExperimentID:           s.ExperimentID,
			ExperimentManifestHash: b.experimentManifestHash,
			PlanHash:               b.planHash,
			Sequence:               1,
			EventPrefixCount:       1,
			EventPrefixByteLength:  int64(len(finalEvents)),
			EventPrefixHash:        finalHash,
			UpdatedAt:              event.Time,
		}
	} else {
		state = b.priorState.Clone()
		state.Sequence = b.priorState.Sequence + 1
		state.EventPrefixCount = b.priorState.EventPrefixCount + 1
		state.EventPrefixByteLength = int64(len(finalEvents))
		state.EventPrefixHash = finalHash
		state.UpdatedAt = event.Time
	}
	if err := b.mutate(&state); err != nil {
		return nil, err
	}
	normalizeStateSlices(&state)
	sortStateSlices(&state)
	if err := state.SetHash(); err != nil {
		return nil, err
	}
	if err := state.Validate(); err != nil {
		return nil, err
	}
	intendedStateBytes, err := marshalJSON(&state)
	if err != nil {
		return nil, err
	}

	entries := make([]InventoryEntry, 0)
	if b.priorInventory != nil {
		entries = append(entries, b.priorInventory.Entries...)
	}
	if b.priorState == nil {
		if len(b.manifestBytes) == 0 || len(b.manifestHashBytes) == 0 {
			return nil, ErrCorrupt
		}
		entries = setInventoryEntry(entries, InventoryEntry{
			Path: ManifestFileName, Type: "manifest", Existence: "present",
			Size: int64(len(b.manifestBytes)), SHA256: sha256Bytes(b.manifestBytes), Schema: ManifestSchemaVersion,
		})
		entries = setInventoryEntry(entries, InventoryEntry{
			Path: ManifestHashFileName, Type: "hash_sidecar", Existence: "present",
			Size: int64(len(b.manifestHashBytes)), SHA256: sha256Bytes(b.manifestHashBytes), Schema: 1,
		})
	} else if len(b.manifestBytes) != 0 || len(b.manifestHashBytes) != 0 {
		return nil, ErrCorrupt
	}
	entries = setInventoryEntry(entries, InventoryEntry{
		Path: StateDirName + "/" + StateFileName, Type: "state", Existence: "present",
		Size: int64(len(intendedStateBytes)), SHA256: sha256Bytes(intendedStateBytes), Schema: StateSchemaVersion,
	})
	entries = setInventoryEntry(entries, InventoryEntry{
		Path: StateDirName + "/" + EventsFileName, Type: "event_log", Existence: "present",
		Size: int64(len(finalEvents)), SHA256: finalHash, Schema: EventSchemaVersion,
	})
	assetBytes := map[string][]byte{
		StateDirName + "/" + StateFileName: intendedStateBytes,
	}
	if b.priorState == nil {
		assetBytes[ManifestFileName] = b.manifestBytes
		assetBytes[ManifestHashFileName] = b.manifestHashBytes
	}
	for _, admission := range b.admissions {
		if !validAttemptID(admission.id) || len(admission.data) == 0 || len(admission.sidecar) == 0 {
			return nil, ErrCorrupt
		}
		artifactPath := admissionArtifactPath(admission.id)
		sidecarPath := admissionHashPath(admission.id)
		if _, existed := inventoryEntryFor(entries, artifactPath); existed {
			return nil, ErrCorrupt
		}
		entries = setInventoryEntry(entries, InventoryEntry{
			Path: artifactPath, Type: "attempt_admission", Existence: "present",
			Size: int64(len(admission.data)), SHA256: sha256Bytes(admission.data), Schema: AdmissionSchemaVersion,
		})
		entries = setInventoryEntry(entries, InventoryEntry{
			Path: sidecarPath, Type: "hash_sidecar", Existence: "present",
			Size: int64(len(admission.sidecar)), SHA256: sha256Bytes(admission.sidecar), Schema: 1,
		})
		assetBytes[artifactPath] = admission.data
		assetBytes[sidecarPath] = admission.sidecar
	}
	sortInventoryEntries(entries)
	rootHash, err := canonicalInventoryRoot(entries)
	if err != nil {
		return nil, err
	}
	intendedInventory := InventoryManifest{
		SchemaVersion: InventorySchemaVersion,
		ExperimentID:  s.ExperimentID,
		StoreID:       b.storeID,
		Entries:       entries,
		RootHash:      rootHash,
	}
	if err := validateInventoryManifestStructure(&intendedInventory, s.ExperimentID, b.storeID); err != nil {
		return nil, err
	}
	intendedInventoryBytes, err := marshalJSON(&intendedInventory)
	if err != nil {
		return nil, err
	}
	intendedInventoryHashBytes := []byte(sha256Bytes(intendedInventoryBytes) + "\n")

	eventsPath := StateDirName + "/" + EventsFileName
	operations := make([]ArtifactOperation, 0, len(entries))
	for _, entry := range intendedInventory.Entries {
		if entry.Path == eventsPath {
			continue
		}
		priorEntry, existed := inventoryEntryFor(entriesOf(b.priorInventory), entry.Path)
		if existed && reflect.DeepEqual(priorEntry, entry) {
			continue
		}
		data, ok := assetBytes[entry.Path]
		if !ok || sha256Bytes(data) != entry.SHA256 || int64(len(data)) != entry.Size {
			return nil, ErrCorrupt
		}
		op := ArtifactOperation{
			Path:        entry.Path,
			IntentHash:  entry.SHA256,
			IntentBytes: data,
			Size:        entry.Size,
		}
		if existed {
			op.Operation = "replace_exact"
			op.PriorHash = priorEntry.SHA256
		} else {
			op.Operation = "create_exact"
		}
		operations = append(operations, op)
	}
	inventoryOp := ArtifactOperation{
		Path:        InventoryFileName,
		IntentHash:  sha256Bytes(intendedInventoryBytes),
		IntentBytes: intendedInventoryBytes,
		Size:        int64(len(intendedInventoryBytes)),
	}
	inventoryHashOp := ArtifactOperation{
		Path:        InventoryHashFileName,
		IntentHash:  sha256Bytes(intendedInventoryHashBytes),
		IntentBytes: intendedInventoryHashBytes,
		Size:        int64(len(intendedInventoryHashBytes)),
	}
	if b.priorInventory == nil {
		inventoryOp.Operation = "create_exact"
		inventoryHashOp.Operation = "create_exact"
	} else {
		if len(b.priorInventoryBytes) == 0 || len(b.priorInventoryHashData) == 0 {
			return nil, ErrCorrupt
		}
		inventoryOp.Operation = "replace_exact"
		inventoryOp.PriorHash = sha256Bytes(b.priorInventoryBytes)
		inventoryHashOp.Operation = "replace_exact"
		inventoryHashOp.PriorHash = sha256Bytes(b.priorInventoryHashData)
	}
	operations = append(operations, inventoryOp, inventoryHashOp)
	sort.Slice(operations, func(i, j int) bool { return operations[i].Path < operations[j].Path })

	return newJournal(journalSpec{
		TransactionID:     txnID,
		TransactionType:   b.transactionType,
		ExperimentID:      s.ExperimentID,
		StoreID:           b.storeID,
		Sequence:          event.Sequence,
		PriorState:        b.priorState,
		IntendedState:     state,
		PriorEventBytes:   b.priorEventBytes,
		Event:             event,
		PriorInventory:    b.priorInventory,
		IntendedInventory: intendedInventory,
		Operations:        operations,
	})
}

func (s *Store) commitJournal(journal *TransactionJournal) error {
	if err := writeJournal(s.Root, journal); err != nil {
		return fmt.Errorf("write execution journal: %w", err)
	}
	if err := recoverJournal(s.Root, journal); err != nil {
		return fmt.Errorf("apply execution transaction: %w", err)
	}
	return nil
}

func (s *Store) readPriorTransactionInputs(snapshot *storeSnapshot) ([]byte, []byte, []byte, error) {
	priorInvBytes, priorInvHashBytes, err := readPriorInventoryBytes(s.Root)
	if err != nil {
		return nil, nil, nil, err
	}
	return snapshot.eventBytes, priorInvBytes, priorInvHashBytes, nil
}

// Admit creates an immutable Attempt admission bound to the exact persisted
// TrialPlan. The first admission initializes the execution store; later
// admissions are retries that preserve every prior admission and attempt
// record.
func (s *Store) Admit(trialID string) (*AttemptAdmission, error) {
	if s == nil {
		return nil, noMutation(ErrIdentityMismatch)
	}
	if err := experiment.ValidateIdentifier(trialID); err != nil {
		return nil, noMutation(fmt.Errorf("%w: invalid trial identifier", ErrIdentityMismatch))
	}
	plan, planSet, manifest, err := s.strictTrialPlan(trialID)
	if err != nil {
		return nil, noMutation(err)
	}
	storeRootExists, err := pathExists(s.Root)
	if err != nil {
		return nil, noMutation(err)
	}
	if err := s.ensureStoreLayout(!storeRootExists); err != nil {
		return nil, err
	}
	gateLock, err := s.acquireStoreGateLock()
	if err != nil {
		return nil, noMutation(err)
	}
	defer func() { _ = gateLock.Release() }()
	txnLock, err := s.acquireStoreTransactionLock()
	if err != nil {
		return nil, noMutation(err)
	}
	defer func() { _ = txnLock.Release() }()
	if err := s.checkNoPendingJournal(); err != nil {
		return nil, noMutation(err)
	}
	// Re-read the immutable Phase 5B identity after acquiring this store's
	// locks. The admission below is built only from the same exact strict
	// planning records observed inside the mutation critical section.
	lockedPlan, lockedPlanSet, lockedManifest, err := s.strictTrialPlan(trialID)
	if err != nil {
		return nil, noMutation(err)
	}
	if !reflect.DeepEqual(plan, lockedPlan) || planSet.PlanHash != lockedPlanSet.PlanHash ||
		manifest.ManifestHash != lockedManifest.ManifestHash {
		return nil, noMutation(fmt.Errorf("%w: TrialPlan identity changed while admission was being prepared", ErrPlanMismatch))
	}
	plan, planSet, manifest = lockedPlan, lockedPlanSet, lockedManifest
	bootstrapped, err := storeBootstrapped(s.Root)
	if err != nil {
		return nil, noMutation(err)
	}

	var (
		priorState             *ExecutionState
		priorEventBytes        []byte
		priorInventory         *InventoryManifest
		priorInventoryBytes    []byte
		priorInventoryHashData []byte
		storeID                string
		priorAdmissions        map[string]*AttemptAdmission
	)
	if bootstrapped {
		snapshot, err := validateStoreFull(s.ApexDir, s.ExperimentID)
		if err != nil {
			return nil, noMutation(err)
		}
		priorState = snapshot.state
		priorInventory = snapshot.inventory
		priorAdmissions = snapshot.admissions
		storeID = snapshot.manifest.StoreID
		priorEventBytes, priorInventoryBytes, priorInventoryHashData, err = s.readPriorTransactionInputs(snapshot)
		if err != nil {
			return nil, noMutation(err)
		}
		switch priorState.Gate.Status {
		case GateIdle:
		case GateActive:
			return nil, noMutation(fmt.Errorf("%w: cannot admit while an execution owner is active", ErrGateActive))
		case GateHalted:
			return nil, noMutation(fmt.Errorf("%w: retry is refused after INDETERMINATE/HALTED recovery", ErrGateHalted))
		default:
			return nil, noMutation(ErrCorrupt)
		}
		for _, attempt := range priorState.Attempts {
			if attempt.State != AttemptAborted {
				return nil, noMutation(fmt.Errorf("%w: attempt %s is not terminal ABORTED", ErrInvalidTransition, attempt.AttemptID))
			}
		}
		if idx := stateTrialIndex(priorState, trialID); idx >= 0 {
			trialState := priorState.Trials[idx].State
			if trialState != TrialPending && trialState != TrialRetryable {
				return nil, noMutation(fmt.Errorf("%w: trial %s state %s cannot admit a retry", ErrInvalidTransition, trialID, trialState))
			}
		}
	} else {
		storeID, err = randomHexID("exec-", 8)
		if err != nil {
			return nil, noMutation(err)
		}
		priorAdmissions = map[string]*AttemptAdmission{}
	}

	attemptID := ""
	for i := 0; i < 8; i++ {
		candidate, err := randomHexID("attempt-", 8)
		if err != nil {
			return nil, noMutation(err)
		}
		if _, exists := priorAdmissions[candidate]; !exists {
			attemptID = candidate
			break
		}
	}
	if attemptID == "" {
		return nil, fmt.Errorf("cannot allocate unique attempt identifier")
	}
	attemptNumber := 1
	if priorState != nil {
		if len(priorState.Attempts) >= MaxAttempts {
			return nil, noMutation(fmt.Errorf("%w: execution store reached the Attempt limit", ErrIncomplete))
		}
		if stateTrialIndex(priorState, trialID) < 0 && len(priorState.Trials) >= MaxTrials {
			return nil, noMutation(fmt.Errorf("%w: execution store reached the Trial limit", ErrIncomplete))
		}
		for _, attempt := range priorState.Attempts {
			if attempt.TrialID == trialID && attempt.AttemptNumber >= attemptNumber {
				attemptNumber = attempt.AttemptNumber + 1
			}
		}
	}
	var floor time.Time
	if priorState != nil {
		floor = priorState.UpdatedAt
	}
	now := s.now(floor)

	admission := &AttemptAdmission{
		SchemaVersion:          AdmissionSchemaVersion,
		AttemptID:              attemptID,
		AttemptNumber:          attemptNumber,
		ExperimentID:           s.ExperimentID,
		ExperimentManifestHash: manifest.ManifestHash,
		PlanHash:               planSet.PlanHash,
		TrialID:                trialID,
		PairID:                 plan.PairID,
		TrialPlan:              *plan,
		AdmittedAt:             now,
	}
	trialPlanHash, err := canonicalHash(admission.TrialPlan)
	if err != nil {
		return nil, err
	}
	admission.TrialPlanHash = trialPlanHash
	if err := admission.SetHash(); err != nil {
		return nil, err
	}
	if err := admission.Validate(); err != nil {
		return nil, err
	}
	admissionBytes, err := marshalJSON(admission)
	if err != nil {
		return nil, err
	}
	asset := admissionAsset{
		id:      attemptID,
		data:    admissionBytes,
		sidecar: []byte(sha256Bytes(admissionBytes) + "\n"),
	}

	var manifestBytes, manifestHashBytes []byte
	if priorState == nil {
		manifest := &ExecutionManifest{
			SchemaVersion:          ManifestSchemaVersion,
			StoreID:                storeID,
			ExperimentID:           s.ExperimentID,
			ExperimentManifestHash: manifest.ManifestHash,
			PlanHash:               planSet.PlanHash,
			CreatedAt:              now,
		}
		if err := manifest.SetHash(); err != nil {
			return nil, err
		}
		if err := manifest.Validate(); err != nil {
			return nil, err
		}
		manifestBytes, err = marshalJSON(manifest)
		if err != nil {
			return nil, err
		}
		manifestHashBytes = []byte(sha256Bytes(manifestBytes) + "\n")
	}

	event := ExecutionEvent{
		Time:              now,
		Event:             TransactionTypeAttemptAdmitted,
		EntityType:        "attempt",
		EntityID:          attemptID,
		TrialID:           trialID,
		AttemptTo:         string(AttemptAdmitted),
		GateTo:            GateIdle,
		FencingGeneration: 0,
	}
	if priorState != nil {
		event.GateFrom = GateIdle
		event.FencingGeneration = priorState.Gate.FencingGeneration
		if idx := stateTrialIndex(priorState, trialID); idx >= 0 {
			event.TrialFrom = string(priorState.Trials[idx].State)
			event.TrialTo = event.TrialFrom
		} else {
			event.TrialTo = string(TrialPending)
		}
	} else {
		event.TrialTo = string(TrialPending)
	}

	mutate := func(state *ExecutionState) error {
		newAttempt := AttemptExecutionState{
			AttemptID:     attemptID,
			TrialID:       trialID,
			AttemptNumber: attemptNumber,
			AdmissionHash: admission.AdmissionHash,
			State:         AttemptAdmitted,
			UpdatedAt:     now,
		}
		if priorState == nil {
			state.Gate = GateState{
				SchemaVersion:     GateSchemaVersion,
				Status:            GateIdle,
				FencingGeneration: 0,
				UpdatedAt:         now,
			}
			state.Trials = []TrialExecutionState{{
				TrialID:    trialID,
				State:      TrialPending,
				AttemptIDs: []string{attemptID},
				UpdatedAt:  now,
			}}
			state.Attempts = []AttemptExecutionState{newAttempt}
			return nil
		}
		if idx := stateTrialIndex(state, trialID); idx >= 0 {
			state.Trials[idx].AttemptIDs = append(state.Trials[idx].AttemptIDs, attemptID)
			state.Trials[idx].UpdatedAt = now
		} else {
			state.Trials = append(state.Trials, TrialExecutionState{
				TrialID:    trialID,
				State:      TrialPending,
				AttemptIDs: []string{attemptID},
				UpdatedAt:  now,
			})
		}
		state.Attempts = append(state.Attempts, newAttempt)
		return nil
	}

	journal, err := s.buildJournal(journalBuild{
		transactionType:        TransactionTypeAttemptAdmitted,
		storeID:                storeID,
		experimentManifestHash: manifest.ManifestHash,
		planHash:               planSet.PlanHash,
		priorState:             priorState,
		priorEventBytes:        priorEventBytes,
		priorInventory:         priorInventory,
		priorInventoryBytes:    priorInventoryBytes,
		priorInventoryHashData: priorInventoryHashData,
		event:                  event,
		mutate:                 mutate,
		manifestBytes:          manifestBytes,
		manifestHashBytes:      manifestHashBytes,
		admissions:             []admissionAsset{asset},
	})
	if err != nil {
		return nil, noMutation(err)
	}
	if err := s.commitJournal(journal); err != nil {
		return nil, err
	}
	copyAdmission := *admission
	return &copyAdmission, nil
}

// Ownership represents an exclusive, OS-locked execution ownership claim. It
// is acquired by Claim and remains held until Abort, MarkIndeterminate, or
// Release closes the OS gate lock. Releasing the lock never clears persisted
// ACTIVE gate state; a crashed owner leaves ACTIVE for explicit recovery.
type Ownership struct {
	AttemptID         string
	TrialID           string
	OwnerToken        string
	SessionID         string
	FencingGeneration int64

	store    *Store
	lock     *Lock
	released bool
}

// Released reports whether the ownership gate lock has been closed.
func (o *Ownership) Released() bool {
	return o == nil || o.released || o.lock == nil
}

func (o *Ownership) releaseGate() error {
	if o == nil || o.released {
		return nil
	}
	o.released = true
	if o.lock == nil {
		return nil
	}
	lock := o.lock
	o.lock = nil
	return lock.Release()
}

// Release closes the OS execution gate lock without altering persisted state.
// It deliberately leaves the persisted gate ACTIVE: no process death is
// inferred from lock release or timestamps.
func (o *Ownership) Release() error {
	return o.releaseGate()
}

func ownershipMatches(state *ExecutionState, o *Ownership) bool {
	if state == nil || o == nil {
		return false
	}
	gate := state.Gate
	if gate.Status != GateActive ||
		gate.OwnerToken != o.OwnerToken ||
		gate.SessionID != o.SessionID ||
		gate.AttemptID != o.AttemptID ||
		gate.TrialID != o.TrialID ||
		gate.FencingGeneration != o.FencingGeneration ||
		gate.Stage != StageClaimed {
		return false
	}
	aIdx := stateAttemptIndex(state, o.AttemptID)
	tIdx := stateTrialIndex(state, o.TrialID)
	if aIdx < 0 || tIdx < 0 {
		return false
	}
	return state.Attempts[aIdx].State == AttemptClaimed &&
		state.Trials[tIdx].State == TrialClaimed &&
		state.Trials[tIdx].CurrentAttemptID == o.AttemptID
}

// Claim acquires the exclusive OS execution gate and transitions one ADMITTED
// Attempt to CLAIMED with a fresh random owner token, session ID, and monotonic
// fencing generation. An ACTIVE persisted gate or held OS lock is never
// stolen.
func (s *Store) Claim(attemptID string) (*Ownership, error) {
	if s == nil {
		return nil, noMutation(ErrIdentityMismatch)
	}
	if !validAttemptID(attemptID) {
		return nil, noMutation(fmt.Errorf("%w: invalid attempt identifier", ErrIdentityMismatch))
	}
	if info, err := os.Lstat(s.Root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, noMutation(fmt.Errorf("%w: execution store does not exist", ErrNotFound))
		}
		return nil, noMutation(err)
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, noMutation(fmt.Errorf("%w: execution root must be a real directory", ErrCorrupt))
	}
	if err := requireRealDirectory(filepath.Join(s.Root, StateDirName)); err != nil {
		return nil, noMutation(err)
	}
	if err := requireRealDirectory(filepath.Join(s.Root, AttemptsDirName)); err != nil {
		return nil, noMutation(err)
	}
	gateLock, err := s.acquireStoreGateLock()
	if err != nil {
		return nil, noMutation(err)
	}
	ownershipTransferred := false
	defer func() {
		if !ownershipTransferred {
			_ = gateLock.Release()
		}
	}()
	txnLock, err := s.acquireStoreTransactionLock()
	if err != nil {
		return nil, noMutation(err)
	}
	defer func() { _ = txnLock.Release() }()
	if err := s.checkNoPendingJournal(); err != nil {
		return nil, noMutation(err)
	}
	snapshot, err := validateStoreFull(s.ApexDir, s.ExperimentID)
	if err != nil {
		return nil, noMutation(err)
	}
	state := snapshot.state
	switch state.Gate.Status {
	case GateIdle:
	case GateActive:
		return nil, noMutation(fmt.Errorf("%w: persisted gate is ACTIVE; crashed ownership is not transferable", ErrGateActive))
	case GateHalted:
		return nil, noMutation(fmt.Errorf("%w: retry is refused after INDETERMINATE/HALTED recovery", ErrGateHalted))
	default:
		return nil, noMutation(ErrCorrupt)
	}
	aIdx := stateAttemptIndex(state, attemptID)
	if aIdx < 0 {
		return nil, noMutation(fmt.Errorf("%w: attempt %s", ErrNotFound, attemptID))
	}
	attempt := state.Attempts[aIdx]
	if attempt.State != AttemptAdmitted {
		return nil, noMutation(fmt.Errorf("%w: attempt %s state is %s, not ADMITTED", ErrInvalidTransition, attemptID, attempt.State))
	}
	tIdx := stateTrialIndex(state, attempt.TrialID)
	if tIdx < 0 {
		return nil, noMutation(ErrCorrupt)
	}
	trial := state.Trials[tIdx]
	if trial.CurrentAttemptID != "" || (trial.State != TrialPending && trial.State != TrialRetryable) {
		return nil, noMutation(fmt.Errorf("%w: trial %s state %s cannot be claimed", ErrInvalidTransition, trial.TrialID, trial.State))
	}
	ownerToken, err := randomHexID("owner-", 32)
	if err != nil {
		return nil, noMutation(err)
	}
	sessionID, err := randomHexID("session-", 16)
	if err != nil {
		return nil, noMutation(err)
	}
	fencing := state.Gate.FencingGeneration + 1
	now := s.now(state.UpdatedAt)
	priorEvents, priorInvBytes, priorInvHashBytes, err := s.readPriorTransactionInputs(snapshot)
	if err != nil {
		return nil, noMutation(err)
	}
	event := ExecutionEvent{
		Time:              now,
		Event:             TransactionTypeAttemptClaimed,
		EntityType:        "attempt",
		EntityID:          attemptID,
		TrialID:           attempt.TrialID,
		AttemptFrom:       string(AttemptAdmitted),
		AttemptTo:         string(AttemptClaimed),
		TrialFrom:         string(trial.State),
		TrialTo:           string(TrialClaimed),
		GateFrom:          GateIdle,
		GateTo:            GateActive,
		FencingGeneration: fencing,
	}
	mutate := func(intended *ExecutionState) error {
		intended.Gate = GateState{
			SchemaVersion:     GateSchemaVersion,
			Status:            GateActive,
			FencingGeneration: fencing,
			OwnerToken:        ownerToken,
			SessionID:         sessionID,
			AttemptID:         attemptID,
			TrialID:           attempt.TrialID,
			Stage:             StageClaimed,
			UpdatedAt:         now,
		}
		a := stateAttemptIndex(intended, attemptID)
		if a < 0 {
			return ErrCorrupt
		}
		intended.Attempts[a].State = AttemptClaimed
		intended.Attempts[a].UpdatedAt = now
		t := stateTrialIndex(intended, attempt.TrialID)
		if t < 0 {
			return ErrCorrupt
		}
		intended.Trials[t].State = TrialClaimed
		intended.Trials[t].CurrentAttemptID = attemptID
		intended.Trials[t].UpdatedAt = now
		return nil
	}
	journal, err := s.buildJournal(journalBuild{
		transactionType:        TransactionTypeAttemptClaimed,
		storeID:                state.StoreID,
		experimentManifestHash: state.ExperimentManifestHash,
		planHash:               state.PlanHash,
		priorState:             state,
		priorEventBytes:        priorEvents,
		priorInventory:         snapshot.inventory,
		priorInventoryBytes:    priorInvBytes,
		priorInventoryHashData: priorInvHashBytes,
		event:                  event,
		mutate:                 mutate,
	})
	if err != nil {
		return nil, noMutation(err)
	}
	if err := s.commitJournal(journal); err != nil {
		return nil, err
	}
	ownershipTransferred = true
	return &Ownership{
		AttemptID:         attemptID,
		TrialID:           attempt.TrialID,
		OwnerToken:        ownerToken,
		SessionID:         sessionID,
		FencingGeneration: fencing,
		store:             s,
		lock:              gateLock,
	}, nil
}

func (o *Ownership) prepareOwnedMutation() (*storeSnapshot, *Lock, error) {
	if o == nil || o.store == nil || o.lock == nil || o.released {
		return nil, nil, noMutation(fmt.Errorf("%w: ownership is not held", ErrOwnershipMismatch))
	}
	txnLock, err := o.store.acquireStoreTransactionLock()
	if err != nil {
		return nil, nil, noMutation(err)
	}
	releaseOnErr := true
	defer func() {
		if releaseOnErr {
			_ = txnLock.Release()
		}
	}()
	if err := o.store.checkNoPendingJournal(); err != nil {
		return nil, nil, noMutation(err)
	}
	snapshot, err := validateStoreFull(o.store.ApexDir, o.store.ExperimentID)
	if err != nil {
		return nil, nil, noMutation(err)
	}
	if !ownershipMatches(snapshot.state, o) {
		return nil, nil, noMutation(fmt.Errorf("%w: ownership token, session, or fencing generation does not match persisted gate", ErrOwnershipMismatch))
	}
	releaseOnErr = false
	return snapshot, txnLock, nil
}

// Abort commits a CLAIMED Attempt as ABORTED, returns its trial to RETRYABLE,
// clears the ownership gate back to IDLE, and releases the OS gate lock.
func (o *Ownership) Abort(detail string) error {
	if o == nil || o.store == nil {
		return noMutation(fmt.Errorf("%w: ownership is not held", ErrOwnershipMismatch))
	}
	if o.lock == nil || o.released {
		return noMutation(fmt.Errorf("%w: ownership is not held", ErrOwnershipMismatch))
	}
	defer func() { _ = o.releaseGate() }()
	snapshot, txnLock, err := o.prepareOwnedMutation()
	if err != nil {
		return err
	}
	defer func() { _ = txnLock.Release() }()
	state := snapshot.state
	now := o.store.now(state.UpdatedAt)
	priorEvents, priorInvBytes, priorInvHashBytes, err := o.store.readPriorTransactionInputs(snapshot)
	if err != nil {
		return noMutation(err)
	}
	event := ExecutionEvent{
		Time:              now,
		Event:             TransactionTypeAttemptAborted,
		EntityType:        "attempt",
		EntityID:          o.AttemptID,
		TrialID:           o.TrialID,
		AttemptFrom:       string(AttemptClaimed),
		AttemptTo:         string(AttemptAborted),
		TrialFrom:         string(TrialClaimed),
		TrialTo:           string(TrialRetryable),
		GateFrom:          GateActive,
		GateTo:            GateIdle,
		FencingGeneration: state.Gate.FencingGeneration,
		Detail:            detail,
	}
	mutate := func(intended *ExecutionState) error {
		intended.Gate.Status = GateIdle
		clearGateOwnership(&intended.Gate)
		intended.Gate.UpdatedAt = now
		a := stateAttemptIndex(intended, o.AttemptID)
		t := stateTrialIndex(intended, o.TrialID)
		if a < 0 || t < 0 {
			return ErrCorrupt
		}
		intended.Attempts[a].State = AttemptAborted
		intended.Attempts[a].UpdatedAt = now
		intended.Trials[t].State = TrialRetryable
		intended.Trials[t].CurrentAttemptID = ""
		intended.Trials[t].UpdatedAt = now
		return nil
	}
	journal, err := o.store.buildJournal(journalBuild{
		transactionType:        TransactionTypeAttemptAborted,
		storeID:                state.StoreID,
		experimentManifestHash: state.ExperimentManifestHash,
		planHash:               state.PlanHash,
		priorState:             state,
		priorEventBytes:        priorEvents,
		priorInventory:         snapshot.inventory,
		priorInventoryBytes:    priorInvBytes,
		priorInventoryHashData: priorInvHashBytes,
		event:                  event,
		mutate:                 mutate,
	})
	if err != nil {
		return noMutation(err)
	}
	return o.store.commitJournal(journal)
}

// MarkIndeterminate commits a CLAIMED Attempt as INDETERMINATE, marks its trial
// INDETERMINATE, persists the gate HALTED, and releases the OS gate lock.
// HALTED is terminal and cannot be cleared by this or any other API.
func (o *Ownership) MarkIndeterminate(detail string) error {
	if o == nil || o.store == nil {
		return noMutation(fmt.Errorf("%w: ownership is not held", ErrOwnershipMismatch))
	}
	if o.lock == nil || o.released {
		return noMutation(fmt.Errorf("%w: ownership is not held", ErrOwnershipMismatch))
	}
	defer func() { _ = o.releaseGate() }()
	snapshot, txnLock, err := o.prepareOwnedMutation()
	if err != nil {
		return err
	}
	defer func() { _ = txnLock.Release() }()
	state := snapshot.state
	now := o.store.now(state.UpdatedAt)
	priorEvents, priorInvBytes, priorInvHashBytes, err := o.store.readPriorTransactionInputs(snapshot)
	if err != nil {
		return noMutation(err)
	}
	event := ExecutionEvent{
		Time:              now,
		Event:             TransactionTypeAttemptIndeterminate,
		EntityType:        "attempt",
		EntityID:          o.AttemptID,
		TrialID:           o.TrialID,
		AttemptFrom:       string(AttemptClaimed),
		AttemptTo:         string(AttemptIndeterminate),
		TrialFrom:         string(TrialClaimed),
		TrialTo:           string(TrialIndeterminate),
		GateFrom:          GateActive,
		GateTo:            GateHalted,
		FencingGeneration: state.Gate.FencingGeneration,
		Detail:            detail,
	}
	mutate := func(intended *ExecutionState) error {
		intended.Gate.Status = GateHalted
		clearGateOwnership(&intended.Gate)
		intended.Gate.UpdatedAt = now
		a := stateAttemptIndex(intended, o.AttemptID)
		t := stateTrialIndex(intended, o.TrialID)
		if a < 0 || t < 0 {
			return ErrCorrupt
		}
		intended.Attempts[a].State = AttemptIndeterminate
		intended.Attempts[a].UpdatedAt = now
		intended.Trials[t].State = TrialIndeterminate
		intended.Trials[t].CurrentAttemptID = ""
		intended.Trials[t].UpdatedAt = now
		return nil
	}
	journal, err := o.store.buildJournal(journalBuild{
		transactionType:        TransactionTypeAttemptIndeterminate,
		storeID:                state.StoreID,
		experimentManifestHash: state.ExperimentManifestHash,
		planHash:               state.PlanHash,
		priorState:             state,
		priorEventBytes:        priorEvents,
		priorInventory:         snapshot.inventory,
		priorInventoryBytes:    priorInvBytes,
		priorInventoryHashData: priorInvHashBytes,
		event:                  event,
		mutate:                 mutate,
	})
	if err != nil {
		return noMutation(err)
	}
	return o.store.commitJournal(journal)
}

func (s *Store) openVerifiedForMutation() (*storeSnapshot, *Lock, *Lock, error) {
	if s == nil {
		return nil, nil, nil, noMutation(ErrIdentityMismatch)
	}
	if info, err := os.Lstat(s.Root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil, noMutation(fmt.Errorf("%w: execution store does not exist", ErrNotFound))
		}
		return nil, nil, nil, noMutation(err)
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, nil, nil, noMutation(fmt.Errorf("%w: execution root must be a real directory", ErrCorrupt))
	}
	if err := requireRealDirectory(filepath.Join(s.Root, StateDirName)); err != nil {
		return nil, nil, nil, noMutation(err)
	}
	if err := requireRealDirectory(filepath.Join(s.Root, AttemptsDirName)); err != nil {
		return nil, nil, nil, noMutation(err)
	}
	gateLock, err := s.acquireStoreGateLock()
	if err != nil {
		return nil, nil, nil, noMutation(err)
	}
	txnLock, err := s.acquireStoreTransactionLock()
	if err != nil {
		_ = gateLock.Release()
		return nil, nil, nil, noMutation(err)
	}
	if err := s.checkNoPendingJournal(); err != nil {
		_ = txnLock.Release()
		_ = gateLock.Release()
		return nil, nil, nil, noMutation(err)
	}
	snapshot, err := validateStoreFull(s.ApexDir, s.ExperimentID)
	if err != nil {
		_ = txnLock.Release()
		_ = gateLock.Release()
		return nil, nil, nil, noMutation(err)
	}
	return snapshot, gateLock, txnLock, nil
}

// Abort transitions an ADMITTED Attempt directly to ABORTED while the gate is
// IDLE. A CLAIMED attempt must be aborted through its Ownership handle.
func (s *Store) Abort(attemptID, detail string) error {
	if !validAttemptID(attemptID) {
		return noMutation(fmt.Errorf("%w: invalid attempt identifier", ErrIdentityMismatch))
	}
	snapshot, gateLock, txnLock, err := s.openVerifiedForMutation()
	if err != nil {
		return err
	}
	defer func() { _ = txnLock.Release(); _ = gateLock.Release() }()
	state := snapshot.state
	switch state.Gate.Status {
	case GateIdle:
	case GateActive:
		return noMutation(fmt.Errorf("%w: cannot abort an admitted attempt while gate is ACTIVE", ErrGateActive))
	case GateHalted:
		return noMutation(fmt.Errorf("%w: gate is HALTED", ErrGateHalted))
	default:
		return noMutation(ErrCorrupt)
	}
	aIdx := stateAttemptIndex(state, attemptID)
	if aIdx < 0 {
		return noMutation(fmt.Errorf("%w: attempt %s", ErrNotFound, attemptID))
	}
	attempt := state.Attempts[aIdx]
	if attempt.State != AttemptAdmitted {
		return noMutation(fmt.Errorf("%w: attempt %s state is %s, not ADMITTED", ErrInvalidTransition, attemptID, attempt.State))
	}
	tIdx := stateTrialIndex(state, attempt.TrialID)
	if tIdx < 0 {
		return noMutation(ErrCorrupt)
	}
	trial := state.Trials[tIdx]
	if trial.CurrentAttemptID != "" || (trial.State != TrialPending && trial.State != TrialRetryable) {
		return noMutation(fmt.Errorf("%w: trial %s cannot abort admitted attempt", ErrInvalidTransition, trial.TrialID))
	}
	now := s.now(state.UpdatedAt)
	priorEvents, priorInvBytes, priorInvHashBytes, err := s.readPriorTransactionInputs(snapshot)
	if err != nil {
		return noMutation(err)
	}
	event := ExecutionEvent{
		Time:              now,
		Event:             TransactionTypeAttemptAborted,
		EntityType:        "attempt",
		EntityID:          attemptID,
		TrialID:           attempt.TrialID,
		AttemptFrom:       string(AttemptAdmitted),
		AttemptTo:         string(AttemptAborted),
		TrialFrom:         string(trial.State),
		TrialTo:           string(trial.State),
		GateFrom:          GateIdle,
		GateTo:            GateIdle,
		FencingGeneration: state.Gate.FencingGeneration,
		Detail:            detail,
	}
	mutate := func(intended *ExecutionState) error {
		a := stateAttemptIndex(intended, attemptID)
		t := stateTrialIndex(intended, attempt.TrialID)
		if a < 0 || t < 0 {
			return ErrCorrupt
		}
		intended.Attempts[a].State = AttemptAborted
		intended.Attempts[a].UpdatedAt = now
		intended.Trials[t].UpdatedAt = now
		return nil
	}
	journal, err := s.buildJournal(journalBuild{
		transactionType:        TransactionTypeAttemptAborted,
		storeID:                state.StoreID,
		experimentManifestHash: state.ExperimentManifestHash,
		planHash:               state.PlanHash,
		priorState:             state,
		priorEventBytes:        priorEvents,
		priorInventory:         snapshot.inventory,
		priorInventoryBytes:    priorInvBytes,
		priorInventoryHashData: priorInvHashBytes,
		event:                  event,
		mutate:                 mutate,
	})
	if err != nil {
		return noMutation(err)
	}
	return s.commitJournal(journal)
}

// MarkIndeterminate commits an ADMITTED Attempt as INDETERMINATE and persists
// the gate HALTED. It is terminal and refuses future retries.
func (s *Store) MarkIndeterminate(attemptID, detail string) error {
	if !validAttemptID(attemptID) {
		return noMutation(fmt.Errorf("%w: invalid attempt identifier", ErrIdentityMismatch))
	}
	snapshot, gateLock, txnLock, err := s.openVerifiedForMutation()
	if err != nil {
		return err
	}
	defer func() { _ = txnLock.Release(); _ = gateLock.Release() }()
	state := snapshot.state
	switch state.Gate.Status {
	case GateIdle:
	case GateActive:
		return noMutation(fmt.Errorf("%w: cannot mark admitted attempt while gate is ACTIVE", ErrGateActive))
	case GateHalted:
		return noMutation(fmt.Errorf("%w: gate is HALTED", ErrGateHalted))
	default:
		return noMutation(ErrCorrupt)
	}
	aIdx := stateAttemptIndex(state, attemptID)
	if aIdx < 0 {
		return noMutation(fmt.Errorf("%w: attempt %s", ErrNotFound, attemptID))
	}
	attempt := state.Attempts[aIdx]
	if attempt.State != AttemptAdmitted {
		return noMutation(fmt.Errorf("%w: attempt %s state is %s, not ADMITTED", ErrInvalidTransition, attemptID, attempt.State))
	}
	tIdx := stateTrialIndex(state, attempt.TrialID)
	if tIdx < 0 {
		return noMutation(ErrCorrupt)
	}
	trial := state.Trials[tIdx]
	if trial.CurrentAttemptID != "" || (trial.State != TrialPending && trial.State != TrialRetryable) {
		return noMutation(fmt.Errorf("%w: trial %s cannot mark admitted attempt indeterminate", ErrInvalidTransition, trial.TrialID))
	}
	now := s.now(state.UpdatedAt)
	priorEvents, priorInvBytes, priorInvHashBytes, err := s.readPriorTransactionInputs(snapshot)
	if err != nil {
		return noMutation(err)
	}
	trialTo := trial.State
	if trial.State == TrialRetryable {
		trialTo = TrialIndeterminate
	}
	event := ExecutionEvent{
		Time:              now,
		Event:             TransactionTypeAttemptIndeterminate,
		EntityType:        "attempt",
		EntityID:          attemptID,
		TrialID:           attempt.TrialID,
		AttemptFrom:       string(AttemptAdmitted),
		AttemptTo:         string(AttemptIndeterminate),
		TrialFrom:         string(trial.State),
		TrialTo:           string(trialTo),
		GateFrom:          GateIdle,
		GateTo:            GateHalted,
		FencingGeneration: state.Gate.FencingGeneration,
		Detail:            detail,
	}
	mutate := func(intended *ExecutionState) error {
		intended.Gate.Status = GateHalted
		clearGateOwnership(&intended.Gate)
		intended.Gate.UpdatedAt = now
		a := stateAttemptIndex(intended, attemptID)
		t := stateTrialIndex(intended, attempt.TrialID)
		if a < 0 || t < 0 {
			return ErrCorrupt
		}
		intended.Attempts[a].State = AttemptIndeterminate
		intended.Attempts[a].UpdatedAt = now
		if trial.State == TrialRetryable {
			intended.Trials[t].State = TrialIndeterminate
			intended.Trials[t].CurrentAttemptID = ""
		}
		intended.Trials[t].UpdatedAt = now
		return nil
	}
	journal, err := s.buildJournal(journalBuild{
		transactionType:        TransactionTypeAttemptIndeterminate,
		storeID:                state.StoreID,
		experimentManifestHash: state.ExperimentManifestHash,
		planHash:               state.PlanHash,
		priorState:             state,
		priorEventBytes:        priorEvents,
		priorInventory:         snapshot.inventory,
		priorInventoryBytes:    priorInvBytes,
		priorInventoryHashData: priorInvHashBytes,
		event:                  event,
		mutate:                 mutate,
	})
	if err != nil {
		return noMutation(err)
	}
	return s.commitJournal(journal)
}
