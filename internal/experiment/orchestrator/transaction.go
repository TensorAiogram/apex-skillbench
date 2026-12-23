package orchestrator

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
)

type artifactState struct {
	present bool
	data    []byte
	hash    string
}

type transactionPreState struct {
	artifacts    map[string]artifactState
	currentEvent []byte
}

// Recover explicitly recovers an orchestration transaction if one is pending
// and always validates the complete artifact set afterwards. With no journal it
// performs strict validation only and never mutates persistent state.
func Recover(apexDir, experimentID string) (err error) {
	if err := experimentIdentifierValid(experimentID); err != nil {
		return err
	}
	root, err := OrchestrationRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	if present, err := pathExists(root); err != nil {
		return err
	} else if !present {
		return ErrNotFound
	}
	lock, err := acquireExistingLock(filepath.Join(root, TransactionLockFileName))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	if err := recoverRootLocked(root, experimentID); err != nil {
		return err
	}
	_, _, _, err = validateRootContents(root, experimentID)
	return err
}

// RecoverPending recovers a pending transaction at an orchestration root and
// verifies the completed state. When orchestrationID is non-empty it must match
// the journaled identity.
func RecoverPending(root, experimentID, orchestrationID string) (err error) {
	if err := experimentIdentifierValid(experimentID); err != nil {
		return err
	}
	if orchestrationID != "" && !validOrchestrationID(orchestrationID) {
		return ErrCorrupt
	}
	if err := requireRealDirectory(root); err != nil {
		return err
	}
	lock, err := acquireExistingLock(filepath.Join(root, TransactionLockFileName))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	journalPath := filepath.Join(root, StateDirName, TransactionFileName)
	present, err := pathExists(journalPath)
	if err != nil {
		return err
	}
	if present {
		journal, err := readJournal(root, experimentID, orchestrationID)
		if err != nil {
			return err
		}
		if err := recoverJournal(root, journal); err != nil {
			return err
		}
	} else if orchestrationID != "" {
		// No journal: validation below establishes the completed state.
		// orchestrationID must agree with the manifest when it exists.
		if manifestPresent, err := pathExists(filepath.Join(root, ManifestFileName)); err != nil {
			return err
		} else if manifestPresent {
			manifest, _, _, err := validateRootContents(root, experimentID)
			if err != nil {
				return err
			}
			if manifest.OrchestrationID != orchestrationID {
				return ErrCorrupt
			}
			return nil
		}
	}
	_, _, _, err = validateRootContents(root, experimentID)
	return err
}

func recoverRootLocked(root, experimentID string) error {
	journalPath := filepath.Join(root, StateDirName, TransactionFileName)
	present, err := pathExists(journalPath)
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	journal, err := readJournal(root, experimentID, "")
	if err != nil {
		return err
	}
	// If a manifest already exists it must belong to the same orchestration.
	if manifestPresent, err := pathExists(filepath.Join(root, ManifestFileName)); err != nil {
		return err
	} else if manifestPresent {
		manifestData, err := readBoundedRegular(filepath.Join(root, ManifestFileName), MaxManifestBytes)
		if err != nil {
			return err
		}
		var manifest OrchestrationManifest
		if err := decodeStrictJSON(manifestData, &manifest); err != nil {
			return ErrCorrupt
		}
		if err := manifest.Validate(); err != nil {
			return ErrCorrupt
		}
		if manifest.Experiment.ExperimentID != experimentID || manifest.OrchestrationID != journal.OrchestrationID {
			return ErrCorrupt
		}
	}
	return recoverJournal(root, journal)
}

func recoverJournal(root string, journal *TransactionJournal) error {
	if err := journal.Validate(); err != nil {
		return err
	}
	pre, err := inspectTransactionPreState(root, journal)
	if err != nil {
		return err
	}
	if err := runTransactionFault("recovery:after_classify"); err != nil {
		return err
	}
	if err := applyJournalEvents(root, journal, pre.currentEvent); err != nil {
		return err
	}
	if err := applyJournalOperations(root, journal, pre); err != nil {
		return err
	}
	if err := cleanupJournalTemps(root, journal); err != nil {
		return err
	}
	if err := runTransactionFault("final:before_verify"); err != nil {
		return err
	}
	if err := verifyFinalJournalState(root, journal); err != nil {
		return err
	}
	if err := runTransactionFault("final:after_verify"); err != nil {
		return err
	}
	if err := runTransactionFault("journal:before_remove"); err != nil {
		return err
	}
	journalPath := filepath.Join(root, StateDirName, TransactionFileName)
	if err := os.Remove(journalPath); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Dir(journalPath)); err != nil {
		return err
	}
	if err := runTransactionFault("journal:after_remove"); err != nil {
		return err
	}
	return nil
}

func inspectTransactionPreState(root string, journal *TransactionJournal) (*transactionPreState, error) {
	for _, dir := range []string{root, filepath.Join(root, StateDirName), filepath.Join(root, PolicyDirName)} {
		if err := requireRealDirectory(dir); err != nil {
			return nil, err
		}
	}
	ownedTemps := map[string]bool{
		journalTempPath(root, journal.TransactionID): true,
	}
	for i := range journal.Operations {
		ownedTemps[operationTempPath(root, journal, i)] = true
	}
	eventsPath := StateDirName + "/" + EventsFileName
	artifactPaths := map[string]bool{
		InventoryFileName:     true,
		InventoryHashFileName: true,
		eventsPath:            true,
	}
	for _, entry := range journal.IntendedInventory.Entries {
		artifactPaths[entry.Path] = true
	}
	for _, entry := range entriesOf(journal.PriorInventory) {
		artifactPaths[entry.Path] = true
	}
	for _, op := range journal.Operations {
		artifactPaths[op.Path] = true
	}

	artifacts := make(map[string]artifactState)
	for rel := range artifactPaths {
		abs, err := artifactAbsPath(root, rel)
		if err != nil {
			return nil, err
		}
		data, err := readOptionalBounded(abs, artifactLimit(rel))
		if err != nil {
			return nil, err
		}
		if data == nil {
			artifacts[rel] = artifactState{present: false}
		} else {
			artifacts[rel] = artifactState{present: true, data: data, hash: sha256Bytes(data)}
		}
	}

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
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: non-regular file: %s", ErrCorrupt, rel)
		}
		if controlFileNames[rel] || rel == StateDirName+"/"+TransactionFileName {
			return nil
		}
		if ownedTemps[abs] {
			return nil
		}
		if hasTransactionTempNameComponent(rel) {
			return fmt.Errorf("%w: unexpected temporary file: %s", ErrCorrupt, rel)
		}
		if artifactPaths[rel] {
			return nil
		}
		return fmt.Errorf("%w: unexpected artifact during transaction: %s", ErrCorrupt, rel)
	})
	if err != nil {
		return nil, err
	}

	// Validate event log state including recognized partial append prefixes.
	events := artifacts[eventsPath]
	priorHasEvents := journal.PriorState != nil
	var currentEvents []byte
	var priorEvents []OrchestrationEvent
	if !events.present {
		if priorHasEvents {
			return nil, fmt.Errorf("%w: event log missing during transaction", ErrCorrupt)
		}
		currentEvents = nil
	} else {
		currentEvents = events.data
		if priorHasEvents {
			if int64(len(currentEvents)) < journal.PriorEventByteLength {
				return nil, fmt.Errorf("%w: event log shorter than journaled prior prefix", ErrCorrupt)
			}
			priorBytes := currentEvents[:journal.PriorEventByteLength]
			if sha256Bytes(priorBytes) != journal.PriorEventPrefixHash {
				return nil, fmt.Errorf("%w: prior event prefix hash mismatch", ErrCorrupt)
			}
			parsedPrior, _, err := readEventPrefix(append([]byte(nil), priorBytes...), journal.PriorEventCount)
			if err != nil {
				return nil, err
			}
			priorEvents = parsedPrior
		}
		pos := journal.PriorEventByteLength
		if !priorHasEvents {
			pos = 0
		}
		tail := currentEvents[pos:]
		if len(tail) > len(journal.IntendedEventBytes) || !bytes.HasPrefix(journal.IntendedEventBytes, tail) {
			return nil, fmt.Errorf("%w: event log suffix does not match journaled event", ErrCorrupt)
		}
	}
	var priorEventBytes []byte
	if priorHasEvents {
		priorEventBytes = currentEvents[:journal.PriorEventByteLength]
	}
	expectedFinalEvents := append(append([]byte(nil), priorEventBytes...), journal.IntendedEventBytes...)
	if int64(len(expectedFinalEvents)) != journal.IntendedFinalEventByteLength ||
		sha256Bytes(expectedFinalEvents) != journal.IntendedFinalEventHash {
		return nil, fmt.Errorf("%w: journaled final event hash does not match prior prefix and intended event", ErrCorrupt)
	}

	// Validate all artifacts are exactly in their journaled prior or intended
	// state. Any other content fails closed before any mutation.
	for rel := range artifactPaths {
		if rel == eventsPath {
			continue
		}
		st := artifacts[rel]
		priorEntry, priorExists := inventoryEntryFor(entriesOf(journal.PriorInventory), rel)
		intendedEntry, intendedExists := inventoryEntryFor(journal.IntendedInventory.Entries, rel)
		if rel == InventoryFileName || rel == InventoryHashFileName {
			priorExists = journal.PriorState != nil
			intendedExists = true
			priorEntry = InventoryEntry{}
			intendedEntry = InventoryEntry{}
			if priorExists {
				for _, op := range journal.Operations {
					if op.Path == rel {
						priorEntry.SHA256 = op.PriorHash
					}
				}
			}
			for _, op := range journal.Operations {
				if op.Path == rel {
					intendedEntry.SHA256 = op.IntentHash
				}
			}
		}
		if !st.present {
			if priorExists && intendedExists {
				return nil, fmt.Errorf("%w: artifact missing during replacement: %s", ErrCorrupt, rel)
			}
			if !priorExists && !intendedExists {
				return nil, fmt.Errorf("%w: unexpected artifact path: %s", ErrCorrupt, rel)
			}
			continue
		}
		matchesPrior := priorExists && st.hash == priorEntry.SHA256
		matchesIntended := intendedExists && st.hash == intendedEntry.SHA256
		if !matchesPrior && !matchesIntended {
			return nil, fmt.Errorf("%w: artifact %s is neither in journaled prior nor intended state", ErrCorrupt, rel)
		}
	}

	// Validate the on-disk state file decodes to one of the two journaled states.
	statePath := StateDirName + "/" + StateFileName
	if st := artifacts[statePath]; st.present {
		var state OrchestrationState
		if err := decodeStrictJSON(st.data, &state); err != nil {
			return nil, ErrCorrupt
		}
		if err := state.Validate(); err != nil {
			return nil, ErrCorrupt
		}
		var stateOp ArtifactOperation
		for _, op := range journal.Operations {
			if op.Path == statePath {
				stateOp = op
				break
			}
		}
		matchesPrior := journal.PriorState != nil && st.hash == stateOp.PriorHash
		matchesIntended := st.hash == stateOp.IntentHash
		if matchesPrior {
			priorBytes, err := stateBytes(journal.PriorState)
			if err != nil || !bytes.Equal(priorBytes, st.data) || !reflect.DeepEqual(state, *journal.PriorState) {
				return nil, ErrCorrupt
			}
		} else if matchesIntended {
			intendedBytes, err := stateBytes(&journal.IntendedState)
			if err != nil || !bytes.Equal(intendedBytes, st.data) || !reflect.DeepEqual(state, journal.IntendedState) {
				return nil, ErrCorrupt
			}
		} else {
			return nil, ErrCorrupt
		}
	}
	if err := validatePreStateSemantics(journal, artifacts, priorEvents); err != nil {
		return nil, err
	}
	return &transactionPreState{artifacts: artifacts, currentEvent: currentEvents}, nil
}

func validatePreStateSemantics(journal *TransactionJournal, artifacts map[string]artifactState, priorEvents []OrchestrationEvent) error {
	var manifest *OrchestrationManifest
	if st := artifacts[ManifestFileName]; st.present {
		var decoded OrchestrationManifest
		if err := decodeStrictJSON(st.data, &decoded); err != nil {
			return fmt.Errorf("%w: invalid manifest during transaction", ErrCorrupt)
		}
		if err := decoded.Validate(); err != nil || decoded.Experiment.ExperimentID != journal.ExperimentID || decoded.OrchestrationID != journal.OrchestrationID {
			return ErrCorrupt
		}
		manifest = &decoded
	}
	if journal.PriorState != nil {
		if manifest == nil || len(priorEvents) == 0 {
			return fmt.Errorf("%w: prior event history missing during transaction", ErrCorrupt)
		}
		if err := validateOrchestrationHistory(manifest, journal.PriorState, priorEvents, nil); err != nil {
			return fmt.Errorf("%w: invalid prior event history during transaction", ErrCorrupt)
		}
	}
	if st := artifacts[PolicyDirName+"/"+InitialPolicyFileName]; st.present {
		var policy InitialPolicy
		if err := decodeStrictJSON(st.data, &policy); err != nil {
			return ErrCorrupt
		}
		if err := policy.Validate(); err != nil {
			return ErrCorrupt
		}
		if manifest != nil && !reflect.DeepEqual(policy, manifest.InitialPolicy) {
			return fmt.Errorf("%w: initial policy does not match manifest during transaction", ErrCorrupt)
		}
	}
	if st := artifacts[CancellationFileName]; st.present {
		var intent CancellationIntent
		if err := decodeStrictJSON(st.data, &intent); err != nil {
			return ErrCorrupt
		}
		if err := intent.Validate(); err != nil || intent.OrchestrationID != journal.OrchestrationID {
			return ErrCorrupt
		}
	}
	for _, sidecar := range []string{ManifestHashFileName, PolicyDirName + "/" + InitialPolicyHashFileName, CancellationHashFileName} {
		if st := artifacts[sidecar]; st.present {
			if len(st.data) != 65 || st.data[64] != '\n' || !digestPattern.MatchString(string(st.data[:64])) {
				return ErrCorrupt
			}
		}
	}
	return nil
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

func artifactLimit(rel string) int64 {
	if spec, ok := artifactSpecs[rel]; ok {
		return spec.Limit
	}
	return MaxStateBytes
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

func applyJournalEvents(root string, journal *TransactionJournal, current []byte) error {
	eventsPath := filepath.Join(root, StateDirName, EventsFileName)
	if journal.PriorState != nil {
		if int64(len(current)) >= journal.PriorEventByteLength && bytes.Equal(current, append(append([]byte(nil), current[:journal.PriorEventByteLength]...), journal.IntendedEventBytes...)) {
			return nil
		}
	} else if bytes.Equal(current, journal.IntendedEventBytes) {
		return nil
	}
	if err := runTransactionFault("event:before_write"); err != nil {
		return err
	}
	if int64(len(current)) > journal.PriorEventByteLength {
		if err := truncateEventPrefix(eventsPath, journal.PriorEventByteLength); err != nil {
			return err
		}
		if err := runTransactionFault("event:after_truncate"); err != nil {
			return err
		}
	}
	if int64(len(current)) >= journal.PriorEventByteLength {
		existingFinal := journal.PriorState != nil && len(current) == int(journal.PriorEventByteLength)+len(journal.IntendedEventBytes) &&
			bytes.HasSuffix(current, journal.IntendedEventBytes)
		if !existingFinal {
			if err := appendEventExact(eventsPath, journal.IntendedEventBytes); err != nil {
				return err
			}
		}
	}
	return runTransactionFault("event:after_write")
}

func applyJournalOperations(root string, journal *TransactionJournal, pre *transactionPreState) error {
	for i := range journal.Operations {
		op := journal.Operations[i]
		st := pre.artifacts[op.Path]
		abs, err := artifactAbsPath(root, op.Path)
		if err != nil {
			return err
		}
		switch op.Operation {
		case "create_exact", "replace_exact":
			if st.present && st.hash == op.IntentHash {
				continue
			}
			if op.Operation == "replace_exact" && (!st.present || st.hash != op.PriorHash) {
				return ErrCorrupt
			}
			if op.Operation == "create_exact" && st.present {
				return ErrCorrupt
			}
			if err := runTransactionFault("op:before:" + strconv.Itoa(i)); err != nil {
				return err
			}
			tmp := operationTempPath(root, journal, i)
			if err := removeOwnedTemp(tmp); err != nil {
				return err
			}
			if err := writeTransactionTemp(tmp, op.IntentBytes, 0o644, strconv.Itoa(i)); err != nil {
				return err
			}
			if info, err := os.Lstat(abs); err == nil {
				if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
					return ErrCorrupt
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if err := renameFile(tmp, abs); err != nil {
				return err
			}
			if err := syncDirectory(filepath.Dir(abs)); err != nil {
				return err
			}
			if err := runTransactionFault("op:after:" + strconv.Itoa(i)); err != nil {
				return err
			}
		default:
			return ErrCorrupt
		}
	}
	return nil
}

func cleanupJournalTemps(root string, journal *TransactionJournal) error {
	if err := runTransactionFault("cleanup:before"); err != nil {
		return err
	}
	if err := removeOwnedTemp(journalTempPath(root, journal.TransactionID)); err != nil {
		return err
	}
	for i := range journal.Operations {
		if err := removeOwnedTemp(operationTempPath(root, journal, i)); err != nil {
			return err
		}
	}
	return runTransactionFault("cleanup:after")
}

func verifyFinalJournalState(root string, journal *TransactionJournal) error {
	statePath := filepath.Join(root, StateDirName, StateFileName)
	stateData, err := readBoundedRegular(statePath, MaxStateBytes)
	if err != nil {
		return ErrCorrupt
	}
	expectedStateBytes, err := stateBytes(&journal.IntendedState)
	if err != nil || !bytes.Equal(stateData, expectedStateBytes) {
		return fmt.Errorf("%w: final state does not match journal intent", ErrCorrupt)
	}
	var state OrchestrationState
	if err := decodeStrictJSON(stateData, &state); err != nil || !reflect.DeepEqual(state, journal.IntendedState) {
		return fmt.Errorf("%w: final state decoding mismatch", ErrCorrupt)
	}

	eventsPath := filepath.Join(root, StateDirName, EventsFileName)
	eventBytes, err := readBoundedRegular(eventsPath, MaxEventBytes)
	if err != nil || int64(len(eventBytes)) != journal.IntendedFinalEventByteLength || sha256Bytes(eventBytes) != journal.IntendedFinalEventHash {
		return fmt.Errorf("%w: final event log does not match journal intent", ErrCorrupt)
	}
	events, _, err := readEvents(eventsPath)
	if err != nil || len(events) != journal.IntendedFinalEventCount {
		return fmt.Errorf("%w: final event count does not match journal intent", ErrCorrupt)
	}

	for _, op := range journal.Operations {
		abs, err := artifactAbsPath(root, op.Path)
		if err != nil {
			return err
		}
		data, err := readOptionalBounded(abs, artifactLimit(op.Path))
		switch op.Operation {
		case "create_exact", "replace_exact":
			if err != nil || data == nil || sha256Bytes(data) != op.IntentHash {
				return fmt.Errorf("%w: final artifact %s does not match journal intent", ErrCorrupt, op.Path)
			}
		default:
			return ErrCorrupt
		}
	}

	disk, err := buildInventoryFromDisk(root, journal.ExperimentID, journal.OrchestrationID)
	if err != nil {
		return err
	}
	if !inventoryEntriesEqual(disk.Entries, journal.IntendedInventory.Entries) || disk.RootHash != journal.IntendedInventory.RootHash {
		return fmt.Errorf("%w: final inventory does not match journal intent", ErrCorrupt)
	}
	if err := validateInventoryWithIdentity(root, journal.ExperimentID, journal.OrchestrationID); err != nil {
		return err
	}
	// Full semantic validation of manifest, state, events, and inventory.
	manifest, _, _, err := validateRootContents(root, journal.ExperimentID)
	if err != nil {
		return err
	}
	if manifest.OrchestrationID != journal.OrchestrationID {
		return ErrCorrupt
	}
	return nil
}

func truncateEventPrefix(path string, length int64) error {
	if err := ensureNoSymlinkComponents(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrCorrupt
	}
	f, err := openFileNoFollow(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	opened, err := f.Stat()
	if err != nil {
		return closeWithError(f, err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return closeWithError(f, ErrCorrupt)
	}
	if err := f.Truncate(length); err != nil {
		return closeWithError(f, err)
	}
	if err := f.Sync(); err != nil {
		return closeWithError(f, err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func appendEventExact(path string, data []byte) (retErr error) {
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return ErrCorrupt
	}
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := openFileNoFollow(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			retErr = errors.Join(retErr, f.Close())
		}
	}()
	if len(data) > 1 {
		half := len(data) / 2
		n, err := f.Write(data[:half])
		if err != nil || n != half {
			if err == nil {
				err = ErrCorrupt
			}
			return err
		}
		if err := runTransactionFault("event:partial"); err != nil {
			return err
		}
		data = data[half:]
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := runTransactionFault("event:written"); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	closed = true
	if err := f.Close(); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func experimentIdentifierValid(experimentID string) error {
	if experimentID == "" {
		return ErrCorrupt
	}
	// Reuse the same identifier contract as Phase 5B through experiment path
	// validation in OrchestrationRoot; this local check catches obvious abuse.
	if hasControl(experimentID) || filepath.IsAbs(experimentID) {
		return ErrCorrupt
	}
	return nil
}
