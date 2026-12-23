package orchestrator

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// Cancellation records a durable cancellation intent and transitions the
// orchestration metadata to cancelling. It never claims that an external
// process has stopped. The mutation is committed through the same transaction
// protocol as initialization.
func Cancellation(apexDir, experimentID string) (result *CancellationIntent, retErr error) {
	root, err := OrchestrationRoot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	if present, err := pathExists(root); err != nil {
		return nil, err
	} else if !present {
		return nil, ErrNotFound
	}
	lock, err := acquireExistingLock(filepath.Join(root, TransactionLockFileName))
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Release()) }()

	if pending, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil {
		return nil, err
	} else if pending {
		return nil, ErrIncomplete
	}
	manifest, state, events, err := validateRootContents(root, experimentID)
	if err != nil {
		return nil, err
	}
	if state.Status == StatusCancelling || state.Status == StatusCancelled || state.Status == StatusCorrupt {
		return nil, ErrImmutable
	}
	if state.CancellationIntent {
		return nil, ErrImmutable
	}

	priorEventsPath := filepath.Join(root, StateDirName, EventsFileName)
	priorEventBytes, err := readBoundedRegular(priorEventsPath, MaxEventBytes)
	if err != nil {
		return nil, err
	}
	priorStatePath := filepath.Join(root, StateDirName, StateFileName)
	priorStateData, err := readBoundedRegular(priorStatePath, MaxStateBytes)
	if err != nil {
		return nil, err
	}
	priorInventoryPath := filepath.Join(root, InventoryFileName)
	priorInventoryData, err := readBoundedRegular(priorInventoryPath, MaxStateBytes)
	if err != nil {
		return nil, err
	}
	var priorInventory InventoryManifest
	if err := decodeStrictJSON(priorInventoryData, &priorInventory); err != nil {
		return nil, ErrCorrupt
	}
	if err := validateInventoryManifestStructure(&priorInventory, experimentID, manifest.OrchestrationID); err != nil {
		return nil, err
	}
	priorInventoryHashPath := filepath.Join(root, InventoryHashFileName)
	priorInventoryHashData, err := readBoundedRegular(priorInventoryHashPath, 65)
	if err != nil {
		return nil, err
	}

	requestedAt := time.Now().UTC()
	floor := state.UpdatedAt
	if len(events) > 0 && events[len(events)-1].Time.After(floor) {
		floor = events[len(events)-1].Time
	}
	if requestedAt.Before(floor) {
		requestedAt = floor.UTC()
	}
	intent := &CancellationIntent{
		SchemaVersion:   CancellationSchemaVersion,
		OrchestrationID: manifest.OrchestrationID,
		RequestID:       fmt.Sprintf("cancel-%016x", state.Sequence+1),
		Sequence:        state.Sequence + 1,
		RequestedAt:     requestedAt,
	}
	if err := intent.SetHash(); err != nil {
		return nil, err
	}
	intentData, err := marshalJSON(intent)
	if err != nil {
		return nil, err
	}
	cancellationHashData := []byte(sha256Bytes(intentData) + "\n")

	event := OrchestrationEvent{
		SchemaVersion: EventSchemaVersion,
		Sequence:      int64(len(events) + 1),
		Time:          requestedAt,
		Event:         "cancellation_requested",
		EntityType:    "orchestration",
		EntityID:      manifest.OrchestrationID,
		From:          state.Status,
		To:            StatusCancelling,
		TransactionID: intent.RequestID,
	}
	if err := event.Validate(); err != nil {
		return nil, err
	}
	eventData, err := marshalJSON(event)
	if err != nil {
		return nil, err
	}
	finalEventBytes := append(append([]byte(nil), priorEventBytes...), eventData...)

	newState := *state
	newState.CancellationIntent = true
	newState.Status = StatusCancelling
	newState.Sequence = state.Sequence + 1
	newState.UpdatedAt = requestedAt
	newState.EventPrefixCount = len(events) + 1
	newState.EventPrefixByteLength = int64(len(finalEventBytes))
	newState.EventPrefixHash = sha256Bytes(finalEventBytes)
	if err := newState.SetHash(); err != nil {
		return nil, err
	}
	newStateData, err := marshalJSON(&newState)
	if err != nil {
		return nil, err
	}

	entries := append([]InventoryEntry(nil), priorInventory.Entries...)
	stateEntry := InventoryEntry{
		Path:      StateDirName + "/" + StateFileName,
		Type:      "state",
		Existence: "present",
		Size:      int64(len(newStateData)),
		SHA256:    sha256Bytes(newStateData),
		Schema:    StateSchemaVersion,
	}
	eventsEntry := InventoryEntry{
		Path:      StateDirName + "/" + EventsFileName,
		Type:      "event_log",
		Existence: "present",
		Size:      int64(len(finalEventBytes)),
		SHA256:    sha256Bytes(finalEventBytes),
		Schema:    EventSchemaVersion,
	}
	replaced := 0
	for i := range entries {
		switch entries[i].Path {
		case stateEntry.Path:
			entries[i] = stateEntry
			replaced++
		case eventsEntry.Path:
			entries[i] = eventsEntry
			replaced++
		}
	}
	if replaced != 2 {
		return nil, ErrCorrupt
	}
	entries = append(entries,
		InventoryEntry{
			Path:      CancellationFileName,
			Type:      "cancellation_intent",
			Existence: "present",
			Size:      int64(len(intentData)),
			SHA256:    sha256Bytes(intentData),
			Schema:    CancellationSchemaVersion,
		},
		InventoryEntry{
			Path:      CancellationHashFileName,
			Type:      "hash_sidecar",
			Existence: "present",
			Size:      int64(len(cancellationHashData)),
			SHA256:    sha256Bytes(cancellationHashData),
			Schema:    1,
		},
	)
	sortInventoryEntries(entries)
	rootHash, err := canonicalInventoryRoot(entries)
	if err != nil {
		return nil, err
	}
	intendedInventory := InventoryManifest{
		SchemaVersion:   InventorySchemaVersion,
		ExperimentID:    experimentID,
		OrchestrationID: manifest.OrchestrationID,
		Entries:         entries,
		RootHash:        rootHash,
	}
	if err := validateInventoryManifestStructure(&intendedInventory, experimentID, manifest.OrchestrationID); err != nil {
		return nil, err
	}
	intendedInventoryData, err := marshalJSON(&intendedInventory)
	if err != nil {
		return nil, err
	}
	intendedInventoryHashData := []byte(sha256Bytes(intendedInventoryData) + "\n")

	operations := []ArtifactOperation{
		{Operation: "create_exact", Path: CancellationFileName, IntentHash: sha256Bytes(intentData), IntentBytes: intentData, Size: int64(len(intentData))},
		{Operation: "create_exact", Path: CancellationHashFileName, IntentHash: sha256Bytes(cancellationHashData), IntentBytes: cancellationHashData, Size: int64(len(cancellationHashData))},
		{Operation: "replace_exact", Path: StateDirName + "/" + StateFileName, PriorHash: sha256Bytes(priorStateData), IntentHash: sha256Bytes(newStateData), IntentBytes: newStateData, Size: int64(len(newStateData))},
		{Operation: "replace_exact", Path: InventoryFileName, PriorHash: sha256Bytes(priorInventoryData), IntentHash: sha256Bytes(intendedInventoryData), IntentBytes: intendedInventoryData, Size: int64(len(intendedInventoryData))},
		{Operation: "replace_exact", Path: InventoryHashFileName, PriorHash: sha256Bytes(priorInventoryHashData), IntentHash: sha256Bytes(intendedInventoryHashData), IntentBytes: intendedInventoryHashData, Size: int64(len(intendedInventoryHashData))},
	}
	journal, err := newJournal(journalSpec{
		TransactionType:   TransactionTypeCancel,
		ExperimentID:      experimentID,
		OrchestrationID:   manifest.OrchestrationID,
		Sequence:          newState.Sequence,
		PriorState:        state,
		IntendedState:     newState,
		PriorEventBytes:   priorEventBytes,
		Event:             event,
		PriorInventory:    &priorInventory,
		IntendedInventory: intendedInventory,
		Operations:        operations,
	})
	if err != nil {
		return nil, err
	}
	if err := writeJournal(root, journal); err != nil {
		return nil, fmt.Errorf("cancellation journal write failed: %w", err)
	}
	if err := recoverJournal(root, journal); err != nil {
		return nil, fmt.Errorf("cancellation transaction recovery failed: %w", err)
	}
	if _, _, _, err := validateRootContents(root, experimentID); err != nil {
		return nil, err
	}
	return intent, nil
}
