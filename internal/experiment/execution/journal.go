package execution

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
)

const (
	TransactionTypeAttemptAdmitted      = "attempt_admitted"
	TransactionTypeAttemptClaimed       = "attempt_claimed"
	TransactionTypeAttemptAborted       = "attempt_aborted"
	TransactionTypeAttemptIndeterminate = "attempt_indeterminate"
	TransactionTypeRecoveryHalted       = "recovery_halted"
)

func validTransactionType(t string) bool {
	switch t {
	case TransactionTypeAttemptAdmitted, TransactionTypeAttemptClaimed,
		TransactionTypeAttemptAborted, TransactionTypeAttemptIndeterminate,
		TransactionTypeRecoveryHalted:
		return true
	default:
		return false
	}
}

type ArtifactOperation struct {
	Operation   string `json:"operation"`
	Path        string `json:"path"`
	PriorHash   string `json:"prior_hash,omitempty"`
	IntentHash  string `json:"intent_hash,omitempty"`
	IntentBytes []byte `json:"intent_bytes,omitempty"`
	Size        int64  `json:"size,omitempty"`
}

type TransactionJournal struct {
	SchemaVersion                int                 `json:"schema_version"`
	TransactionID                string              `json:"transaction_id"`
	TransactionType              string              `json:"transaction_type"`
	ExperimentID                 string              `json:"experiment_id"`
	StoreID                      string              `json:"store_id"`
	Sequence                     int64               `json:"sequence"`
	PriorState                   *ExecutionState     `json:"prior_state,omitempty"`
	IntendedState                ExecutionState      `json:"intended_state"`
	PriorEventCount              int                 `json:"prior_event_count"`
	PriorEventByteLength         int64               `json:"prior_event_byte_length"`
	PriorEventPrefixHash         string              `json:"prior_event_prefix_hash"`
	IntendedEventBytes           []byte              `json:"intended_event_bytes"`
	IntendedEventHash            string              `json:"intended_event_hash"`
	IntendedFinalEventCount      int                 `json:"intended_final_event_count"`
	IntendedFinalEventByteLength int64               `json:"intended_final_event_byte_length"`
	IntendedFinalEventHash       string              `json:"intended_final_event_hash"`
	PriorInventory               *InventoryManifest  `json:"prior_inventory,omitempty"`
	IntendedInventory            InventoryManifest   `json:"intended_inventory"`
	Operations                   []ArtifactOperation `json:"operations"`
	JournalHash                  string              `json:"journal_hash"`
}

type journalSpec struct {
	TransactionID     string
	TransactionType   string
	ExperimentID      string
	StoreID           string
	Sequence          int64
	PriorState        *ExecutionState
	IntendedState     ExecutionState
	PriorEventBytes   []byte
	Event             ExecutionEvent
	PriorInventory    *InventoryManifest
	IntendedInventory InventoryManifest
	Operations        []ArtifactOperation
}

func newTransactionID() (string, error) {
	buf := make([]byte, 8)
	if _, err := randomRead(buf); err != nil {
		return "", err
	}
	return "txn-" + hex.EncodeToString(buf), nil
}

func newJournal(spec journalSpec) (*TransactionJournal, error) {
	if !validTransactionType(spec.TransactionType) || spec.Event.Event != spec.TransactionType {
		return nil, ErrCorrupt
	}
	if err := spec.IntendedState.Validate(); err != nil {
		return nil, err
	}
	if spec.PriorState != nil {
		if err := spec.PriorState.Validate(); err != nil {
			return nil, err
		}
	}
	transactionID := spec.TransactionID
	if transactionID == "" {
		var err error
		transactionID, err = newTransactionID()
		if err != nil {
			return nil, err
		}
	}
	if !transactionIDPattern.MatchString(transactionID) {
		return nil, ErrCorrupt
	}
	event := spec.Event
	event.TransactionID = transactionID
	if event.Sequence != spec.IntendedState.Sequence {
		return nil, ErrCorrupt
	}
	if err := event.Validate(); err != nil {
		return nil, err
	}
	eventBytes, err := marshalJSON(event)
	if err != nil {
		return nil, err
	}
	if len(eventBytes) == 0 || len(eventBytes) > MaxEventLineBytes {
		return nil, ErrCorrupt
	}
	priorBytes := append([]byte(nil), spec.PriorEventBytes...)
	finalBytes := append(append([]byte(nil), priorBytes...), eventBytes...)
	if len(finalBytes) > MaxEventBytes {
		return nil, ErrCorrupt
	}
	priorCount := 0
	if spec.PriorState != nil {
		priorCount = spec.PriorState.EventPrefixCount
	}
	j := &TransactionJournal{
		SchemaVersion:                TransactionSchemaVersion,
		TransactionID:                transactionID,
		TransactionType:              spec.TransactionType,
		ExperimentID:                 spec.ExperimentID,
		StoreID:                      spec.StoreID,
		Sequence:                     spec.Sequence,
		PriorState:                   spec.PriorState,
		IntendedState:                spec.IntendedState,
		PriorEventCount:              priorCount,
		PriorEventByteLength:         int64(len(priorBytes)),
		PriorEventPrefixHash:         sha256Bytes(priorBytes),
		IntendedEventBytes:           eventBytes,
		IntendedEventHash:            sha256Bytes(eventBytes),
		IntendedFinalEventCount:      priorCount + 1,
		IntendedFinalEventByteLength: int64(len(finalBytes)),
		IntendedFinalEventHash:       sha256Bytes(finalBytes),
		PriorInventory:               spec.PriorInventory,
		IntendedInventory:            spec.IntendedInventory,
		Operations:                   spec.Operations,
	}
	if err := j.SetHash(); err != nil {
		return nil, err
	}
	if err := j.Validate(); err != nil {
		return nil, err
	}
	return j, nil
}

func (j *TransactionJournal) SetHash() error {
	j.JournalHash = ""
	hash, err := canonicalHash(*j)
	if err != nil {
		return err
	}
	j.JournalHash = hash
	return nil
}

func stateBytes(s *ExecutionState) ([]byte, error) {
	if s == nil {
		return nil, ErrCorrupt
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return marshalJSON(s)
}

func (j *TransactionJournal) Validate() error {
	if j == nil || j.SchemaVersion != TransactionSchemaVersion || !transactionIDPattern.MatchString(j.TransactionID) {
		return ErrCorrupt
	}
	if !validTransactionType(j.TransactionType) {
		return ErrCorrupt
	}
	if !validIdentifier(j.ExperimentID) || !validStoreID(j.StoreID) || j.Sequence < 1 {
		return ErrCorrupt
	}
	if j.PriorEventCount < 0 || j.PriorEventByteLength < 0 || j.IntendedFinalEventCount < 0 || j.IntendedFinalEventByteLength < 0 {
		return ErrCorrupt
	}
	if j.PriorEventCount == 0 && (j.PriorEventByteLength != 0 || j.PriorEventPrefixHash != sha256Bytes(nil)) {
		return ErrCorrupt
	}
	if j.PriorEventCount > 0 && j.PriorEventByteLength == 0 {
		return ErrCorrupt
	}
	if j.PriorEventByteLength > MaxEventBytes || j.IntendedFinalEventByteLength > MaxEventBytes {
		return ErrCorrupt
	}
	if err := validateDigest("prior_event_prefix_hash", j.PriorEventPrefixHash); err != nil {
		return ErrCorrupt
	}
	if err := validateDigest("intended_event_hash", j.IntendedEventHash); err != nil {
		return ErrCorrupt
	}
	if err := validateDigest("intended_final_event_hash", j.IntendedFinalEventHash); err != nil {
		return ErrCorrupt
	}
	if err := validateDigest("journal_hash", j.JournalHash); err != nil {
		return ErrCorrupt
	}
	if len(j.IntendedEventBytes) == 0 || len(j.IntendedEventBytes) > MaxEventLineBytes || j.IntendedEventBytes[len(j.IntendedEventBytes)-1] != '\n' {
		return ErrCorrupt
	}
	if sha256Bytes(j.IntendedEventBytes) != j.IntendedEventHash {
		return ErrCorrupt
	}
	if j.IntendedFinalEventCount != j.PriorEventCount+1 ||
		j.IntendedFinalEventByteLength != j.PriorEventByteLength+int64(len(j.IntendedEventBytes)) {
		return ErrCorrupt
	}
	var event ExecutionEvent
	if err := decodeStrictJSON(j.IntendedEventBytes, &event); err != nil {
		return ErrCorrupt
	}
	if err := event.Validate(); err != nil {
		return ErrCorrupt
	}
	if event.Event != j.TransactionType {
		return ErrCorrupt
	}
	if event.TransactionID != j.TransactionID {
		return ErrCorrupt
	}
	if event.Sequence != int64(j.PriorEventCount)+1 || event.Sequence != j.Sequence {
		return ErrCorrupt
	}
	if err := j.IntendedState.Validate(); err != nil {
		return ErrCorrupt
	}
	if j.IntendedState.StoreID != j.StoreID || j.IntendedState.ExperimentID != j.ExperimentID || j.IntendedState.Sequence != j.Sequence {
		return ErrCorrupt
	}
	if j.IntendedState.EventPrefixCount != j.IntendedFinalEventCount ||
		j.IntendedState.EventPrefixByteLength != j.IntendedFinalEventByteLength ||
		j.IntendedState.EventPrefixHash != j.IntendedFinalEventHash {
		return ErrCorrupt
	}
	if !j.IntendedState.UpdatedAt.Equal(event.Time) {
		return ErrCorrupt
	}
	if j.PriorState != nil {
		if err := j.PriorState.Validate(); err != nil {
			return ErrCorrupt
		}
		if j.PriorState.StoreID != j.StoreID || j.PriorState.ExperimentID != j.ExperimentID {
			return ErrCorrupt
		}
		if j.Sequence != j.PriorState.Sequence+1 {
			return ErrCorrupt
		}
		if j.PriorState.EventPrefixCount != j.PriorEventCount ||
			j.PriorState.EventPrefixByteLength != j.PriorEventByteLength ||
			j.PriorState.EventPrefixHash != j.PriorEventPrefixHash ||
			j.PriorState.UpdatedAt.After(event.Time) {
			return ErrCorrupt
		}
	} else {
		if j.TransactionType != TransactionTypeAttemptAdmitted || j.Sequence != 1 || j.PriorInventory != nil ||
			j.PriorEventCount != 0 || j.PriorEventByteLength != 0 {
			return ErrCorrupt
		}
	}

	if err := j.validateInventoriesAndOperations(event); err != nil {
		return ErrCorrupt
	}
	if err := validateJournalStateTransition(j, event); err != nil {
		return ErrCorrupt
	}

	copyJournal := *j
	copyJournal.JournalHash = ""
	hash, err := canonicalHash(copyJournal)
	if err != nil || hash != j.JournalHash {
		return ErrCorrupt
	}
	return nil
}

func (j *TransactionJournal) validateInventoriesAndOperations(event ExecutionEvent) error {
	if err := validateInventoryManifestStructure(&j.IntendedInventory, j.ExperimentID, j.StoreID); err != nil {
		return ErrCorrupt
	}
	if j.PriorInventory != nil {
		if err := validateInventoryManifestStructure(j.PriorInventory, j.ExperimentID, j.StoreID); err != nil {
			return ErrCorrupt
		}
	}
	if (j.PriorState == nil) != (j.PriorInventory == nil) {
		return ErrCorrupt
	}

	eventsPath := StateDirName + "/" + EventsFileName
	// No deletion: every prior non-event artifact must exist in the intended
	// inventory, and unchanged entries must be byte-identical.
	for _, priorEntry := range entriesOf(j.PriorInventory) {
		if priorEntry.Path == eventsPath {
			continue
		}
		intendedEntry, ok := inventoryEntryFor(j.IntendedInventory.Entries, priorEntry.Path)
		if !ok || intendedEntry.Type != priorEntry.Type || intendedEntry.Schema != priorEntry.Schema {
			return ErrCorrupt
		}
		if intendedEntry.SHA256 != priorEntry.SHA256 && intendedEntry.Path != StateDirName+"/"+StateFileName &&
			intendedEntry.Path != InventoryFileName && intendedEntry.Path != InventoryHashFileName {
			return ErrCorrupt
		}
	}
	// Derive the exact required operation set from prior/intended inventories.
	expectedOps := make(map[string]string)
	for _, intendedEntry := range j.IntendedInventory.Entries {
		if intendedEntry.Path == eventsPath {
			continue
		}
		priorEntry, existed := inventoryEntryFor(entriesOf(j.PriorInventory), intendedEntry.Path)
		if !existed {
			expectedOps[intendedEntry.Path] = "create_exact"
			continue
		}
		if !reflect.DeepEqual(priorEntry, intendedEntry) {
			expectedOps[intendedEntry.Path] = "replace_exact"
		}
	}
	// The inventory manifest and its sidecar are control artifacts not listed
	// inside the inventory itself, but every transaction creates or replaces
	// them through the same journaled operations.
	if j.PriorInventory == nil {
		expectedOps[InventoryFileName] = "create_exact"
		expectedOps[InventoryHashFileName] = "create_exact"
	} else {
		expectedOps[InventoryFileName] = "replace_exact"
		expectedOps[InventoryHashFileName] = "replace_exact"
	}
	if len(j.Operations) != len(expectedOps) {
		return ErrCorrupt
	}
	seenOps := make(map[string]ArtifactOperation, len(j.Operations))
	for _, op := range j.Operations {
		clean, err := canonicalArtifactPath(op.Path)
		if err != nil || clean != op.Path || op.Path == eventsPath {
			return ErrCorrupt
		}
		expectedOperation, ok := expectedOps[op.Path]
		if !ok || op.Operation != expectedOperation {
			return ErrCorrupt
		}
		if _, duplicate := seenOps[op.Path]; duplicate {
			return ErrCorrupt
		}
		isInventoryControl := op.Path == InventoryFileName || op.Path == InventoryHashFileName
		if !isInventoryControl {
			intendedEntry, ok := inventoryEntryFor(j.IntendedInventory.Entries, op.Path)
			if !ok {
				return ErrCorrupt
			}
			switch op.Operation {
			case "create_exact":
				if op.PriorHash != "" {
					return ErrCorrupt
				}
				if _, existed := inventoryEntryFor(entriesOf(j.PriorInventory), op.Path); existed {
					return ErrCorrupt
				}
			case "replace_exact":
				priorEntry, existed := inventoryEntryFor(entriesOf(j.PriorInventory), op.Path)
				if !existed || op.PriorHash != priorEntry.SHA256 {
					return ErrCorrupt
				}
			default:
				return ErrCorrupt
			}
			limit := artifactLimit(op.Path)
			if err := validateDigest("intent_artifact_hash", op.IntentHash); err != nil {
				return ErrCorrupt
			}
			if op.IntentHash == "" || int64(len(op.IntentBytes)) != op.Size || op.Size < 0 || op.Size > limit {
				return ErrCorrupt
			}
			if sha256Bytes(op.IntentBytes) != op.IntentHash || intendedEntry.SHA256 != op.IntentHash || intendedEntry.Size != op.Size {
				return ErrCorrupt
			}
		} else {
			if err := validateDigest("intent_artifact_hash", op.IntentHash); err != nil {
				return ErrCorrupt
			}
			limit := artifactLimit(op.Path)
			if op.IntentHash == "" || int64(len(op.IntentBytes)) != op.Size || op.Size < 0 || op.Size > limit {
				return ErrCorrupt
			}
			if sha256Bytes(op.IntentBytes) != op.IntentHash {
				return ErrCorrupt
			}
			if j.PriorInventory == nil {
				if op.Operation != "create_exact" || op.PriorHash != "" {
					return ErrCorrupt
				}
			} else if op.Operation != "replace_exact" || validateDigest("prior_artifact_hash", op.PriorHash) != nil {
				return ErrCorrupt
			}
		}
		seenOps[op.Path] = op
	}
	for path := range expectedOps {
		if _, ok := seenOps[path]; !ok {
			return ErrCorrupt
		}
	}
	// Only the event's own admission artifact and sidecar may be created.
	for path := range seenOps {
		if isAdmissionArtifactPath(path) || isAdmissionSidecarPath(path) {
			if event.Event != TransactionTypeAttemptAdmitted || path != admissionArtifactPath(event.EntityID) && path != admissionHashPath(event.EntityID) {
				return ErrCorrupt
			}
		}
	}

	// State and inventory operation bytes must exactly match the embedded
	// structures and their sidecars/replacements.
	statePath := StateDirName + "/" + StateFileName
	stateOp, ok := seenOps[statePath]
	if !ok {
		return ErrCorrupt
	}
	intendedStateBytes, err := stateBytes(&j.IntendedState)
	if err != nil || !bytes.Equal(intendedStateBytes, stateOp.IntentBytes) {
		return ErrCorrupt
	}
	if j.PriorState != nil {
		priorStateBytes, err := stateBytes(j.PriorState)
		if err != nil || stateOp.Operation != "replace_exact" || sha256Bytes(priorStateBytes) != stateOp.PriorHash {
			return ErrCorrupt
		}
	} else if stateOp.Operation != "create_exact" {
		return ErrCorrupt
	}

	inventoryOp, ok := seenOps[InventoryFileName]
	if !ok {
		return ErrCorrupt
	}
	intendedInventoryBytes, err := marshalJSON(&j.IntendedInventory)
	if err != nil || !bytes.Equal(intendedInventoryBytes, inventoryOp.IntentBytes) {
		return ErrCorrupt
	}
	hashOp, ok := seenOps[InventoryHashFileName]
	if !ok {
		return ErrCorrupt
	}
	expectedInvHashBytes := []byte(sha256Bytes(intendedInventoryBytes) + "\n")
	if !bytes.Equal(expectedInvHashBytes, hashOp.IntentBytes) {
		return ErrCorrupt
	}
	if j.PriorInventory != nil {
		priorInventoryBytes, err := marshalJSON(j.PriorInventory)
		if err != nil || inventoryOp.Operation != "replace_exact" || sha256Bytes(priorInventoryBytes) != inventoryOp.PriorHash {
			return ErrCorrupt
		}
		priorHashBytes := []byte(sha256Bytes(priorInventoryBytes) + "\n")
		if hashOp.Operation != "replace_exact" || sha256Bytes(priorHashBytes) != hashOp.PriorHash {
			return ErrCorrupt
		}
	} else if inventoryOp.Operation != "create_exact" || hashOp.Operation != "create_exact" {
		return ErrCorrupt
	}

	// Validate semantic contents of all created admission artifacts and the
	// initial manifest. Existing admission artifacts are proven unchanged by
	// the prior inventory hash and are validated in the pre-state during
	// recovery/normal reads.
	manifestEntry, manifestOK := inventoryEntryFor(j.IntendedInventory.Entries, ManifestFileName)
	if !manifestOK {
		return ErrCorrupt
	}
	if op, created := seenOps[ManifestFileName]; created {
		if j.PriorState != nil || op.Operation != "create_exact" {
			return ErrCorrupt
		}
		var manifest ExecutionManifest
		if err := decodeStrictJSON(op.IntentBytes, &manifest); err != nil {
			return ErrCorrupt
		}
		if err := manifest.Validate(); err != nil {
			return ErrCorrupt
		}
		if manifest.ExperimentID != j.ExperimentID || manifest.StoreID != j.StoreID ||
			!manifest.CreatedAt.Equal(event.Time) ||
			manifest.ExperimentManifestHash != j.IntendedState.ExperimentManifestHash ||
			manifest.PlanHash != j.IntendedState.PlanHash {
			return ErrCorrupt
		}
		if manifestEntry.SHA256 != op.IntentHash {
			return ErrCorrupt
		}
		sidecarOp, ok := seenOps[ManifestHashFileName]
		if !ok || sidecarOp.Operation != "create_exact" ||
			!bytes.Equal(sidecarOp.IntentBytes, []byte(sha256Bytes(op.IntentBytes)+"\n")) {
			return ErrCorrupt
		}
	} else if manifestEntry.Type != "manifest" {
		return ErrCorrupt
	}

	attemptPath := admissionArtifactPath(event.EntityID)
	if event.Event == TransactionTypeAttemptAdmitted {
		op, created := seenOps[attemptPath]
		if !created || op.Operation != "create_exact" {
			return ErrCorrupt
		}
		sidecarOp, sidecarCreated := seenOps[admissionHashPath(event.EntityID)]
		if !sidecarCreated || sidecarOp.Operation != "create_exact" ||
			!bytes.Equal(sidecarOp.IntentBytes, []byte(sha256Bytes(op.IntentBytes)+"\n")) {
			return ErrCorrupt
		}
		var admission AttemptAdmission
		if err := decodeStrictJSON(op.IntentBytes, &admission); err != nil {
			return ErrCorrupt
		}
		if err := admission.Validate(); err != nil {
			return ErrCorrupt
		}
		if admission.AttemptID != event.EntityID || admission.TrialID != event.TrialID ||
			admission.ExperimentID != j.ExperimentID ||
			admission.ExperimentManifestHash != j.IntendedState.ExperimentManifestHash ||
			admission.PlanHash != j.IntendedState.PlanHash {
			return ErrCorrupt
		}
		attemptIdx := stateAttemptIndex(&j.IntendedState, event.EntityID)
		if attemptIdx < 0 {
			return ErrCorrupt
		}
		attempt := j.IntendedState.Attempts[attemptIdx]
		if attempt.AdmissionHash != admission.AdmissionHash ||
			attempt.AttemptNumber != admission.AttemptNumber ||
			attempt.TrialID != admission.TrialID {
			return ErrCorrupt
		}
		if j.PriorState == nil {
			if admission.AttemptNumber != 1 {
				return ErrCorrupt
			}
		} else {
			expectedNumber := 1
			for _, priorAttempt := range j.PriorState.Attempts {
				if priorAttempt.TrialID == event.TrialID && priorAttempt.AttemptNumber >= expectedNumber {
					expectedNumber = priorAttempt.AttemptNumber + 1
				}
			}
			if admission.AttemptNumber != expectedNumber {
				return ErrCorrupt
			}
		}
	} else {
		if _, created := seenOps[attemptPath]; created {
			return ErrCorrupt
		}
		if _, created := seenOps[admissionHashPath(event.EntityID)]; created {
			return ErrCorrupt
		}
	}

	// Event log inventory entries must match the journaled prefix/final bytes.
	intendedEventsEntry, ok := inventoryEntryFor(j.IntendedInventory.Entries, eventsPath)
	if !ok || intendedEventsEntry.Type != "event_log" || intendedEventsEntry.Schema != EventSchemaVersion ||
		intendedEventsEntry.Size != j.IntendedFinalEventByteLength || intendedEventsEntry.SHA256 != j.IntendedFinalEventHash {
		return ErrCorrupt
	}
	if j.PriorInventory != nil {
		priorEventsEntry, ok := inventoryEntryFor(j.PriorInventory.Entries, eventsPath)
		if !ok || priorEventsEntry.Type != "event_log" || priorEventsEntry.Schema != EventSchemaVersion ||
			priorEventsEntry.Size != j.PriorEventByteLength || priorEventsEntry.SHA256 != j.PriorEventPrefixHash {
			return ErrCorrupt
		}
	}
	return nil
}

func normalizeStateSlices(s *ExecutionState) {
	if s.Trials == nil {
		s.Trials = []TrialExecutionState{}
	}
	for i := range s.Trials {
		if s.Trials[i].AttemptIDs == nil {
			s.Trials[i].AttemptIDs = []string{}
		}
	}
	if s.Attempts == nil {
		s.Attempts = []AttemptExecutionState{}
	}
}

func stateTrialIndex(s *ExecutionState, trialID string) int {
	for i := range s.Trials {
		if s.Trials[i].TrialID == trialID {
			return i
		}
	}
	return -1
}

func stateAttemptIndex(s *ExecutionState, attemptID string) int {
	for i := range s.Attempts {
		if s.Attempts[i].AttemptID == attemptID {
			return i
		}
	}
	return -1
}

func sortStateSlices(s *ExecutionState) {
	sort.Slice(s.Trials, func(i, j int) bool { return s.Trials[i].TrialID < s.Trials[j].TrialID })
	sort.Slice(s.Attempts, func(i, j int) bool { return s.Attempts[i].AttemptID < s.Attempts[j].AttemptID })
}

func clearGateOwnership(gate *GateState) {
	gate.OwnerToken = ""
	gate.SessionID = ""
	gate.AttemptID = ""
	gate.TrialID = ""
	gate.Stage = ""
}

func validateJournalStateTransition(j *TransactionJournal, event ExecutionEvent) error {
	prior := j.PriorState
	intended := j.IntendedState.Clone()
	normalizeStateSlices(&intended)

	var expected ExecutionState
	if prior == nil {
		if j.TransactionType != TransactionTypeAttemptAdmitted || j.Sequence != 1 || event.FencingGeneration != 0 {
			return ErrCorrupt
		}
		if stateAttemptIndex(&intended, event.EntityID) < 0 {
			return ErrCorrupt
		}
		gate := GateState{
			SchemaVersion:     GateSchemaVersion,
			Status:            GateIdle,
			FencingGeneration: 0,
			UpdatedAt:         event.Time,
		}
		expected = ExecutionState{
			SchemaVersion:          StateSchemaVersion,
			StoreID:                j.StoreID,
			ExperimentID:           j.ExperimentID,
			ExperimentManifestHash: intended.ExperimentManifestHash,
			PlanHash:               intended.PlanHash,
			Sequence:               1,
			EventPrefixCount:       1,
			EventPrefixByteLength:  j.IntendedFinalEventByteLength,
			EventPrefixHash:        j.IntendedFinalEventHash,
			Gate:                   gate,
			Trials: []TrialExecutionState{{
				TrialID:          event.TrialID,
				State:            TrialPending,
				CurrentAttemptID: "",
				AttemptIDs:       []string{event.EntityID},
				UpdatedAt:        event.Time,
			}},
			Attempts: []AttemptExecutionState{{
				AttemptID:     event.EntityID,
				TrialID:       event.TrialID,
				AttemptNumber: intended.Attempts[stateAttemptIndex(&intended, event.EntityID)].AttemptNumber,
				AdmissionHash: intended.Attempts[stateAttemptIndex(&intended, event.EntityID)].AdmissionHash,
				State:         AttemptAdmitted,
				UpdatedAt:     event.Time,
			}},
			UpdatedAt: event.Time,
		}
	} else {
		p := prior.Clone()
		normalizeStateSlices(&p)
		expected = p
		expected.Sequence = prior.Sequence + 1
		expected.EventPrefixCount = prior.EventPrefixCount + 1
		expected.EventPrefixByteLength = j.IntendedFinalEventByteLength
		expected.EventPrefixHash = j.IntendedFinalEventHash
		expected.UpdatedAt = event.Time
		switch j.TransactionType {
		case TransactionTypeAttemptAdmitted:
			if event.FencingGeneration != prior.Gate.FencingGeneration || prior.Gate.Status != GateIdle {
				return ErrCorrupt
			}
			for _, a := range prior.Attempts {
				if a.State != AttemptAborted {
					return ErrCorrupt
				}
			}
			trialIdx := stateTrialIndex(&expected, event.TrialID)
			if event.TrialFrom == "" {
				if trialIdx >= 0 {
					return ErrCorrupt
				}
				expected.Trials = append(expected.Trials, TrialExecutionState{
					TrialID:          event.TrialID,
					State:            TrialPending,
					CurrentAttemptID: "",
					AttemptIDs:       []string{event.EntityID},
					UpdatedAt:        event.Time,
				})
			} else {
				if trialIdx < 0 || string(expected.Trials[trialIdx].State) != event.TrialFrom ||
					expected.Trials[trialIdx].CurrentAttemptID != "" {
					return ErrCorrupt
				}
				expected.Trials[trialIdx].AttemptIDs = append(expected.Trials[trialIdx].AttemptIDs, event.EntityID)
				expected.Trials[trialIdx].UpdatedAt = event.Time
			}
			attemptIdx := stateAttemptIndex(&intended, event.EntityID)
			if attemptIdx < 0 {
				return ErrCorrupt
			}
			newAttempt := intended.Attempts[attemptIdx]
			newAttempt.State = AttemptAdmitted
			newAttempt.UpdatedAt = event.Time
			expected.Attempts = append(expected.Attempts, newAttempt)
			sortStateSlices(&expected)
		case TransactionTypeAttemptClaimed:
			if prior.Gate.Status != GateIdle || event.FencingGeneration != prior.Gate.FencingGeneration+1 {
				return ErrCorrupt
			}
			if !ownerTokenPattern.MatchString(intended.Gate.OwnerToken) || !sessionIDPattern.MatchString(intended.Gate.SessionID) {
				return ErrCorrupt
			}
			expected.Gate = GateState{
				SchemaVersion:     GateSchemaVersion,
				Status:            GateActive,
				FencingGeneration: event.FencingGeneration,
				OwnerToken:        intended.Gate.OwnerToken,
				SessionID:         intended.Gate.SessionID,
				AttemptID:         event.EntityID,
				TrialID:           event.TrialID,
				Stage:             StageClaimed,
				UpdatedAt:         event.Time,
			}
			aIdx := stateAttemptIndex(&expected, event.EntityID)
			if aIdx < 0 || expected.Attempts[aIdx].State != AttemptAdmitted || expected.Attempts[aIdx].TrialID != event.TrialID {
				return ErrCorrupt
			}
			expected.Attempts[aIdx].State = AttemptClaimed
			expected.Attempts[aIdx].UpdatedAt = event.Time
			tIdx := stateTrialIndex(&expected, event.TrialID)
			if tIdx < 0 || string(expected.Trials[tIdx].State) != event.TrialFrom ||
				expected.Trials[tIdx].CurrentAttemptID != "" {
				return ErrCorrupt
			}
			expected.Trials[tIdx].State = TrialClaimed
			expected.Trials[tIdx].CurrentAttemptID = event.EntityID
			expected.Trials[tIdx].UpdatedAt = event.Time
		case TransactionTypeAttemptAborted:
			aIdx := stateAttemptIndex(&expected, event.EntityID)
			if aIdx < 0 || expected.Attempts[aIdx].TrialID != event.TrialID {
				return ErrCorrupt
			}
			switch event.AttemptFrom {
			case string(AttemptClaimed):
				if prior.Gate.Status != GateActive || prior.Gate.AttemptID != event.EntityID || prior.Gate.TrialID != event.TrialID {
					return ErrCorrupt
				}
				expected.Gate.Status = GateIdle
				clearGateOwnership(&expected.Gate)
				expected.Gate.UpdatedAt = event.Time
				expected.Attempts[aIdx].State = AttemptAborted
				expected.Attempts[aIdx].UpdatedAt = event.Time
				tIdx := stateTrialIndex(&expected, event.TrialID)
				if tIdx < 0 || expected.Trials[tIdx].State != TrialClaimed ||
					expected.Trials[tIdx].CurrentAttemptID != event.EntityID {
					return ErrCorrupt
				}
				expected.Trials[tIdx].State = TrialRetryable
				expected.Trials[tIdx].CurrentAttemptID = ""
				expected.Trials[tIdx].UpdatedAt = event.Time
			case string(AttemptAdmitted):
				if prior.Gate.Status != GateIdle || event.FencingGeneration != prior.Gate.FencingGeneration {
					return ErrCorrupt
				}
				expected.Attempts[aIdx].State = AttemptAborted
				expected.Attempts[aIdx].UpdatedAt = event.Time
				tIdx := stateTrialIndex(&expected, event.TrialID)
				if tIdx < 0 || string(expected.Trials[tIdx].State) != event.TrialFrom ||
					event.TrialFrom != event.TrialTo ||
					(event.TrialFrom != string(TrialPending) && event.TrialFrom != string(TrialRetryable)) {
					return ErrCorrupt
				}
				if expected.Trials[tIdx].CurrentAttemptID != "" {
					return ErrCorrupt
				}
				expected.Trials[tIdx].UpdatedAt = event.Time
			default:
				return ErrCorrupt
			}
		case TransactionTypeAttemptIndeterminate:
			aIdx := stateAttemptIndex(&expected, event.EntityID)
			if aIdx < 0 || expected.Attempts[aIdx].TrialID != event.TrialID {
				return ErrCorrupt
			}
			tIdx := stateTrialIndex(&expected, event.TrialID)
			if tIdx < 0 {
				return ErrCorrupt
			}
			if event.FencingGeneration != prior.Gate.FencingGeneration {
				return ErrCorrupt
			}
			switch event.AttemptFrom {
			case string(AttemptClaimed):
				if prior.Gate.Status != GateActive || prior.Gate.AttemptID != event.EntityID || prior.Gate.TrialID != event.TrialID {
					return ErrCorrupt
				}
				expected.Attempts[aIdx].State = AttemptIndeterminate
				expected.Attempts[aIdx].UpdatedAt = event.Time
				if expected.Trials[tIdx].State != TrialClaimed || expected.Trials[tIdx].CurrentAttemptID != event.EntityID {
					return ErrCorrupt
				}
				expected.Trials[tIdx].State = TrialIndeterminate
				expected.Trials[tIdx].CurrentAttemptID = ""
				expected.Trials[tIdx].UpdatedAt = event.Time
			case string(AttemptAdmitted):
				if prior.Gate.Status != GateIdle {
					return ErrCorrupt
				}
				expected.Attempts[aIdx].State = AttemptIndeterminate
				expected.Attempts[aIdx].UpdatedAt = event.Time
				if string(expected.Trials[tIdx].State) != event.TrialFrom || expected.Trials[tIdx].CurrentAttemptID != "" {
					return ErrCorrupt
				}
				if event.TrialFrom == string(TrialPending) {
					if event.TrialTo != string(TrialPending) {
						return ErrCorrupt
					}
				} else if event.TrialFrom == string(TrialRetryable) {
					if event.TrialTo != string(TrialIndeterminate) {
						return ErrCorrupt
					}
					expected.Trials[tIdx].State = TrialIndeterminate
					expected.Trials[tIdx].CurrentAttemptID = ""
				} else {
					return ErrCorrupt
				}
				expected.Trials[tIdx].UpdatedAt = event.Time
			default:
				return ErrCorrupt
			}
			expected.Gate.Status = GateHalted
			clearGateOwnership(&expected.Gate)
			expected.Gate.UpdatedAt = event.Time
		case TransactionTypeRecoveryHalted:
			if prior.Gate.Status != event.GateFrom || (prior.Gate.Status != GateIdle && prior.Gate.Status != GateActive) {
				return ErrCorrupt
			}
			if event.FencingGeneration != prior.Gate.FencingGeneration {
				return ErrCorrupt
			}
			expected.Gate.Status = GateHalted
			clearGateOwnership(&expected.Gate)
			expected.Gate.UpdatedAt = event.Time
			for i := range expected.Attempts {
				if expected.Attempts[i].State == AttemptAdmitted || expected.Attempts[i].State == AttemptClaimed {
					expected.Attempts[i].State = AttemptIndeterminate
					expected.Attempts[i].UpdatedAt = event.Time
				}
			}
			for i := range expected.Trials {
				if expected.Trials[i].State == TrialClaimed || expected.Trials[i].State == TrialRetryable {
					expected.Trials[i].State = TrialIndeterminate
					expected.Trials[i].CurrentAttemptID = ""
					expected.Trials[i].UpdatedAt = event.Time
				}
			}
		default:
			return ErrCorrupt
		}
	}

	normalizeStateSlices(&expected)
	sortStateSlices(&expected)
	if err := expected.SetHash(); err != nil {
		return err
	}
	if expected.StateHash != intended.StateHash || !reflect.DeepEqual(expected, intended) {
		return ErrCorrupt
	}
	return nil
}

func entriesOf(inv *InventoryManifest) []InventoryEntry {
	if inv == nil {
		return nil
	}
	return inv.Entries
}

func readJournalFile(root, experimentID string) (*TransactionJournal, error) {
	path := filepath.Join(root, StateDirName, TransactionFileName)
	var journal TransactionJournal
	if err := readStrictJSON(path, MaxTransactionBytes, &journal); err != nil {
		return nil, err
	}
	if journal.ExperimentID != experimentID || journal.Validate() != nil {
		return nil, ErrCorrupt
	}
	return &journal, nil
}

func journalTempPath(root, transactionID string) string {
	return filepath.Join(root, StateDirName, ".apex-txn-"+transactionID+"-journal.tmp")
}

func operationTempPath(root string, journal *TransactionJournal, index int) string {
	target := filepath.Join(root, filepath.FromSlash(journal.Operations[index].Path))
	return filepath.Join(filepath.Dir(target), fmt.Sprintf(".apex-txn-%s-%d.tmp", journal.TransactionID, index))
}

func writeJournal(root string, journal *TransactionJournal) error {
	if err := journal.Validate(); err != nil {
		return err
	}
	data, err := marshalJSON(journal)
	if err != nil {
		return err
	}
	if len(data) > MaxTransactionBytes {
		return ErrCorrupt
	}
	journalPath := filepath.Join(root, StateDirName, TransactionFileName)
	if present, err := pathExists(journalPath); err != nil {
		return err
	} else if present {
		return ErrCorrupt
	}
	if err := runTransactionFault("journal:before_write"); err != nil {
		return err
	}
	tmpPath := journalTempPath(root, journal.TransactionID)
	if present, err := pathExists(tmpPath); err != nil {
		return err
	} else if present {
		// Without a committed journal, an existing temporary path is not
		// attributable to this transaction and must never be adopted or
		// deleted.
		return ErrCorrupt
	}
	if err := writeTransactionTemp(tmpPath, data, ExecutionFileMode, "journal"); err != nil {
		return err
	}
	if err := runTransactionFault("journal:before_rename"); err != nil {
		return err
	}
	if err := renameFile(tmpPath, journalPath); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Dir(journalPath)); err != nil {
		return err
	}
	if err := runTransactionFault("journal:after_write"); err != nil {
		return err
	}
	return nil
}

func writeTransactionTemp(tmpPath string, data []byte, perm os.FileMode, pointSuffix string) error {
	dir := filepath.Dir(tmpPath)
	if err := ensureNoSymlinkComponents(dir); err != nil {
		return err
	}
	if info, err := os.Lstat(tmpPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return ErrCorrupt
		}
		return ErrCorrupt
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := openFileNoFollow(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	closeWithErr := func(err error) error {
		return closeWithError(f, err)
	}
	if len(data) > 1 {
		half := len(data) / 2
		n, err := f.Write(data[:half])
		if err != nil || n != half {
			if err == nil {
				err = ErrCorrupt
			}
			return closeWithErr(err)
		}
		if err := runTransactionFault("txn:temp_partial:" + pointSuffix); err != nil {
			return closeWithErr(err)
		}
		data = data[half:]
	}
	if _, err := f.Write(data); err != nil {
		return closeWithErr(err)
	}
	if err := runTransactionFault("txn:temp_written:" + pointSuffix); err != nil {
		return closeWithErr(err)
	}
	if err := f.Chmod(perm); err != nil {
		return closeWithErr(err)
	}
	if err := f.Sync(); err != nil {
		return closeWithErr(err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := syncDirectory(dir); err != nil {
		return err
	}
	return runTransactionFault("txn:temp_synced:" + pointSuffix)
}

func removeOwnedTemp(tmpPath string) error {
	info, err := os.Lstat(tmpPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrCorrupt
	}
	if err := os.Remove(tmpPath); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(tmpPath))
}

var randomRead = rand.Read
