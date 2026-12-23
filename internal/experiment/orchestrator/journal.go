package orchestrator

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
	"regexp"
)

const (
	TransactionTypeInitialize = "initialize"
	TransactionTypeCancel     = "cancel"
)

var transactionIDPattern = regexp.MustCompile(`^txn-[0-9a-f]{16}$`)

func operationTypesForTransaction(transactionType string) map[string]string {
	statePath := StateDirName + "/" + StateFileName
	switch transactionType {
	case TransactionTypeInitialize:
		return map[string]string{
			ManifestFileName:                                "create_exact",
			ManifestHashFileName:                            "create_exact",
			PolicyDirName + "/" + InitialPolicyFileName:     "create_exact",
			PolicyDirName + "/" + InitialPolicyHashFileName: "create_exact",
			statePath:             "create_exact",
			InventoryFileName:     "create_exact",
			InventoryHashFileName: "create_exact",
		}
	case TransactionTypeCancel:
		return map[string]string{
			CancellationFileName:     "create_exact",
			CancellationHashFileName: "create_exact",
			statePath:                "replace_exact",
			InventoryFileName:        "replace_exact",
			InventoryHashFileName:    "replace_exact",
		}
	default:
		return nil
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
	OrchestrationID              string              `json:"orchestration_id"`
	Sequence                     int64               `json:"sequence"`
	PriorState                   *OrchestrationState `json:"prior_state,omitempty"`
	IntendedState                OrchestrationState  `json:"intended_state"`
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
	TransactionType   string
	ExperimentID      string
	OrchestrationID   string
	Sequence          int64
	PriorState        *OrchestrationState
	IntendedState     OrchestrationState
	PriorEventBytes   []byte
	Event             OrchestrationEvent
	PriorInventory    *InventoryManifest
	IntendedInventory InventoryManifest
	Operations        []ArtifactOperation
}

func newTransactionID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "txn-" + hex.EncodeToString(buf), nil
}

func newJournal(spec journalSpec) (*TransactionJournal, error) {
	if err := spec.Event.Validate(); err != nil {
		return nil, err
	}
	if err := spec.IntendedState.Validate(); err != nil {
		return nil, err
	}
	if spec.PriorState != nil {
		if err := spec.PriorState.Validate(); err != nil {
			return nil, err
		}
	}
	transactionID, err := newTransactionID()
	if err != nil {
		return nil, err
	}
	eventBytes, err := marshalJSON(spec.Event)
	if err != nil {
		return nil, err
	}
	if len(eventBytes) == 0 || len(eventBytes) > MaxEventLineBytes {
		return nil, ErrCorrupt
	}
	priorBytes := append([]byte(nil), spec.PriorEventBytes...)
	finalBytes := append(append([]byte(nil), priorBytes...), eventBytes...)
	j := &TransactionJournal{
		SchemaVersion:                TransactionSchemaVersion,
		TransactionID:                transactionID,
		TransactionType:              spec.TransactionType,
		ExperimentID:                 spec.ExperimentID,
		OrchestrationID:              spec.OrchestrationID,
		Sequence:                     spec.Sequence,
		PriorState:                   spec.PriorState,
		IntendedState:                spec.IntendedState,
		PriorEventCount:              eventCountForJournal(spec.PriorState, spec.Event.Sequence-1),
		PriorEventByteLength:         int64(len(priorBytes)),
		PriorEventPrefixHash:         sha256Bytes(priorBytes),
		IntendedEventBytes:           eventBytes,
		IntendedEventHash:            sha256Bytes(eventBytes),
		IntendedFinalEventCount:      eventCountForJournal(spec.PriorState, spec.Event.Sequence),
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

func eventCountForJournal(prior *OrchestrationState, sequence int64) int {
	if prior != nil {
		return prior.EventPrefixCount + int(sequence-prior.Sequence)
	}
	return int(sequence)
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

func stateBytes(s *OrchestrationState) ([]byte, error) {
	if s == nil {
		return nil, ErrCorrupt
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return marshalJSON(s)
}

func (j *TransactionJournal) Validate() error {
	if j == nil {
		return ErrCorrupt
	}
	if j.SchemaVersion != TransactionSchemaVersion || !transactionIDPattern.MatchString(j.TransactionID) {
		return ErrCorrupt
	}
	if j.TransactionType != TransactionTypeInitialize && j.TransactionType != TransactionTypeCancel {
		return ErrCorrupt
	}
	if !validIdentifier(j.ExperimentID) || !validOrchestrationID(j.OrchestrationID) || j.Sequence < 1 {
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
	var event OrchestrationEvent
	if err := decodeStrictJSON(j.IntendedEventBytes, &event); err != nil {
		return ErrCorrupt
	}
	if err := event.Validate(); err != nil {
		return ErrCorrupt
	}
	if event.Sequence != int64(j.PriorEventCount)+1 || event.EntityType != "orchestration" || event.EntityID != j.OrchestrationID {
		return ErrCorrupt
	}
	if j.IntendedFinalEventCount != j.PriorEventCount+1 {
		return ErrCorrupt
	}
	if j.IntendedFinalEventByteLength != j.PriorEventByteLength+int64(len(j.IntendedEventBytes)) {
		return ErrCorrupt
	}
	if j.PriorEventCount > 0 && j.PriorEventByteLength > MaxEventBytes {
		return ErrCorrupt
	}
	if j.IntendedFinalEventByteLength > MaxEventBytes {
		return ErrCorrupt
	}

	if err := j.IntendedState.Validate(); err != nil {
		return ErrCorrupt
	}
	if j.IntendedState.OrchestrationID != j.OrchestrationID || j.IntendedState.ExperimentID != j.ExperimentID {
		return ErrCorrupt
	}
	if j.IntendedState.Sequence != j.Sequence || int64(j.IntendedFinalEventCount) != j.Sequence {
		return ErrCorrupt
	}
	if j.IntendedState.EventPrefixCount != j.IntendedFinalEventCount ||
		j.IntendedState.EventPrefixByteLength != j.IntendedFinalEventByteLength ||
		j.IntendedState.EventPrefixHash != j.IntendedFinalEventHash {
		return ErrCorrupt
	}
	if event.To != j.IntendedState.Status || !event.Time.Equal(j.IntendedState.UpdatedAt) {
		return ErrCorrupt
	}

	switch j.TransactionType {
	case TransactionTypeInitialize:
		if j.PriorState != nil || j.PriorInventory != nil || j.PriorEventCount != 0 || j.PriorEventByteLength != 0 {
			return ErrCorrupt
		}
		if j.Sequence != 1 || j.IntendedState.Status != StatusInitialized || j.IntendedState.CancellationIntent {
			return ErrCorrupt
		}
		if event.From != "" || event.TransactionID != "" || event.Event != "orchestration_initialized" {
			return ErrCorrupt
		}
	case TransactionTypeCancel:
		if j.PriorState == nil || j.PriorInventory == nil {
			return ErrCorrupt
		}
		if err := j.PriorState.Validate(); err != nil {
			return ErrCorrupt
		}
		if j.PriorState.OrchestrationID != j.OrchestrationID || j.PriorState.ExperimentID != j.ExperimentID {
			return ErrCorrupt
		}
		if j.Sequence != 2 || j.PriorState.Sequence != 1 || j.PriorState.EventPrefixCount != 1 {
			return ErrCorrupt
		}
		if j.PriorState.EventPrefixCount != j.PriorEventCount ||
			j.PriorState.EventPrefixByteLength != j.PriorEventByteLength ||
			j.PriorState.EventPrefixHash != j.PriorEventPrefixHash {
			return ErrCorrupt
		}
		if j.PriorEventByteLength <= 0 {
			return ErrCorrupt
		}
		if j.IntendedState.Status != StatusCancelling || !j.IntendedState.CancellationIntent {
			return ErrCorrupt
		}
		if j.PriorState.Status != StatusInitialized || j.PriorState.CancellationIntent ||
			!ValidTransition(j.PriorState.Status, j.IntendedState.Status) {
			return ErrCorrupt
		}
		if event.From != j.PriorState.Status || event.Event != "cancellation_requested" {
			return ErrCorrupt
		}
	}

	if err := j.validateInventoriesAndOperations(event); err != nil {
		return err
	}

	copyJournal := *j
	copyJournal.JournalHash = ""
	hash, err := canonicalHash(copyJournal)
	if err != nil || hash != j.JournalHash {
		return ErrCorrupt
	}
	return nil
}

func (j *TransactionJournal) validateInventoriesAndOperations(event OrchestrationEvent) error {
	if err := validateInventoryManifestStructure(&j.IntendedInventory, j.ExperimentID, j.OrchestrationID); err != nil {
		return ErrCorrupt
	}
	if j.PriorInventory != nil {
		if err := validateInventoryManifestStructure(j.PriorInventory, j.ExperimentID, j.OrchestrationID); err != nil {
			return ErrCorrupt
		}
	}
	if j.PriorInventory == nil && j.TransactionType != TransactionTypeInitialize {
		return ErrCorrupt
	}
	_, intendedHasCancelIntent := inventoryEntryFor(j.IntendedInventory.Entries, CancellationFileName)
	_, intendedHasCancelHash := inventoryEntryFor(j.IntendedInventory.Entries, CancellationHashFileName)
	switch j.TransactionType {
	case TransactionTypeInitialize:
		if intendedHasCancelIntent || intendedHasCancelHash {
			return ErrCorrupt
		}
	case TransactionTypeCancel:
		if !intendedHasCancelIntent || !intendedHasCancelHash {
			return ErrCorrupt
		}
		if _, ok := inventoryEntryFor(entriesOf(j.PriorInventory), CancellationFileName); ok {
			return ErrCorrupt
		}
		if _, ok := inventoryEntryFor(entriesOf(j.PriorInventory), CancellationHashFileName); ok {
			return ErrCorrupt
		}
	}

	expectedOps := operationTypesForTransaction(j.TransactionType)
	if len(expectedOps) == 0 || len(j.Operations) != len(expectedOps) {
		return ErrCorrupt
	}
	seenOps := make(map[string]ArtifactOperation, len(j.Operations))
	for _, op := range j.Operations {
		clean, err := canonicalArtifactPath(op.Path)
		expectedOperation, allowed := expectedOps[op.Path]
		if err != nil || clean != op.Path || !allowed {
			return ErrCorrupt
		}
		if _, duplicate := seenOps[op.Path]; duplicate {
			return ErrCorrupt
		}
		switch op.Operation {
		case "create_exact":
			if op.PriorHash != "" {
				return ErrCorrupt
			}
		case "replace_exact":
			if err := validateDigest("prior_artifact_hash", op.PriorHash); err != nil {
				return ErrCorrupt
			}
		default:
			return ErrCorrupt
		}
		if op.Operation != expectedOperation {
			return ErrCorrupt
		}
		limit := int64(MaxStateBytes)
		if spec, ok := artifactSpecs[op.Path]; ok {
			limit = spec.Limit
		}
		if op.IntentHash == "" || int64(len(op.IntentBytes)) != op.Size || op.Size < 0 || op.Size > limit {
			return ErrCorrupt
		}
		if err := validateDigest("intent_artifact_hash", op.IntentHash); err != nil {
			return ErrCorrupt
		}
		if sha256Bytes(op.IntentBytes) != op.IntentHash {
			return ErrCorrupt
		}
		seenOps[op.Path] = op
	}
	// The exact operation set must be present for this transaction type.
	for path := range expectedOps {
		if _, ok := seenOps[path]; !ok {
			return ErrCorrupt
		}
	}

	// Validate the exact state file operation and embedded state values.
	statePath := StateDirName + "/" + StateFileName
	stateOp, hasStateOp := seenOps[statePath]
	if !hasStateOp {
		return ErrCorrupt
	}
	intendedStateBytes, err := stateBytes(&j.IntendedState)
	if err != nil || !bytes.Equal(intendedStateBytes, stateOp.IntentBytes) {
		return ErrCorrupt
	}
	if stateOp.Operation != expectedOperation(j.PriorState, false) {
		return ErrCorrupt
	}
	if j.PriorState != nil {
		priorStateBytes, err := stateBytes(j.PriorState)
		if err != nil || sha256Bytes(priorStateBytes) != stateOp.PriorHash {
			return ErrCorrupt
		}
	}
	if err := validateJournalArtifactSemantics(j, seenOps, event); err != nil {
		return ErrCorrupt
	}

	// Validate exact inventory operations and sidecar.
	invOp, ok := seenOps[InventoryFileName]
	if !ok || invOp.Operation != expectedOperation(j.PriorState, true) {
		return ErrCorrupt
	}
	intendedInventoryBytes, err := marshalJSON(&j.IntendedInventory)
	if err != nil || !bytes.Equal(intendedInventoryBytes, invOp.IntentBytes) {
		return ErrCorrupt
	}
	hashOp, ok := seenOps[InventoryHashFileName]
	if !ok || hashOp.Operation != expectedOperation(j.PriorState, true) {
		return ErrCorrupt
	}
	expectedInvHashBytes := []byte(sha256Bytes(intendedInventoryBytes) + "\n")
	if !bytes.Equal(expectedInvHashBytes, hashOp.IntentBytes) {
		return ErrCorrupt
	}
	if j.PriorInventory != nil {
		priorInventoryBytes, err := marshalJSON(j.PriorInventory)
		if err != nil || sha256Bytes(priorInventoryBytes) != invOp.PriorHash {
			return ErrCorrupt
		}
		priorHashBytes := []byte(sha256Bytes(priorInventoryBytes) + "\n")
		if sha256Bytes(priorHashBytes) != hashOp.PriorHash {
			return ErrCorrupt
		}
	}

	// Validate operations against prior and intended inventories.
	for _, op := range j.Operations {
		if op.Path == InventoryFileName || op.Path == InventoryHashFileName {
			if j.PriorState == nil && op.Operation != "create_exact" {
				return ErrCorrupt
			}
			if j.PriorState != nil && op.Operation != "replace_exact" {
				return ErrCorrupt
			}
			continue
		}
		priorEntry, inPrior := inventoryEntryFor(entriesOf(j.PriorInventory), op.Path)
		intendedEntry, inIntended := inventoryEntryFor(j.IntendedInventory.Entries, op.Path)
		switch op.Operation {
		case "create_exact":
			if inPrior || !inIntended {
				return ErrCorrupt
			}
			if intendedEntry.SHA256 != op.IntentHash || intendedEntry.Size != op.Size {
				return ErrCorrupt
			}
		case "replace_exact":
			if !inPrior || !inIntended || priorEntry.SHA256 != op.PriorHash ||
				intendedEntry.SHA256 != op.IntentHash || intendedEntry.Size != op.Size {
				return ErrCorrupt
			}
		default:
			return ErrCorrupt
		}
	}

	// Every non-event artifact in intended inventory is either changed by an
	// operation or identical to a prior inventory entry.
	eventsPath := StateDirName + "/" + EventsFileName
	for _, entry := range j.IntendedInventory.Entries {
		if entry.Path == eventsPath {
			continue
		}
		if _, changed := seenOps[entry.Path]; changed {
			continue
		}
		priorEntry, ok := inventoryEntryFor(entriesOf(j.PriorInventory), entry.Path)
		if !ok || !reflect.DeepEqual(priorEntry, entry) {
			return ErrCorrupt
		}
	}
	// Every prior entry either remains identical, is changed by an operation,
	// or is deleted explicitly.
	for _, entry := range entriesOf(j.PriorInventory) {
		if entry.Path == eventsPath {
			continue
		}
		if _, changed := seenOps[entry.Path]; changed {
			continue
		}
		intendedEntry, ok := inventoryEntryFor(j.IntendedInventory.Entries, entry.Path)
		if !ok || !reflect.DeepEqual(entry, intendedEntry) {
			return ErrCorrupt
		}
	}

	// Event log inventory entry must exactly describe the journaled event bytes.
	intendedEventsEntry, ok := inventoryEntryFor(j.IntendedInventory.Entries, eventsPath)
	if !ok || intendedEventsEntry.Schema != EventSchemaVersion || intendedEventsEntry.Type != "event_log" ||
		intendedEventsEntry.Size != j.IntendedFinalEventByteLength || intendedEventsEntry.SHA256 != j.IntendedFinalEventHash {
		return ErrCorrupt
	}
	if j.PriorInventory != nil {
		priorEventsEntry, ok := inventoryEntryFor(j.PriorInventory.Entries, eventsPath)
		if !ok || priorEventsEntry.Schema != EventSchemaVersion || priorEventsEntry.Type != "event_log" ||
			priorEventsEntry.Size != j.PriorEventByteLength || priorEventsEntry.SHA256 != j.PriorEventPrefixHash {
			return ErrCorrupt
		}
	}
	return nil
}

func validateJournalArtifactSemantics(j *TransactionJournal, ops map[string]ArtifactOperation, event OrchestrationEvent) error {
	checkSidecarPair := func(mainPath, sidecarPath string) error {
		mainOp, mainPresent := ops[mainPath]
		sidecarOp, sidecarPresent := ops[sidecarPath]
		if mainPresent != sidecarPresent {
			return ErrCorrupt
		}
		if !mainPresent {
			return nil
		}
		expected := []byte(sha256Bytes(mainOp.IntentBytes) + "\n")
		if !bytes.Equal(expected, sidecarOp.IntentBytes) {
			return ErrCorrupt
		}
		return nil
	}
	if err := checkSidecarPair(ManifestFileName, ManifestHashFileName); err != nil {
		return err
	}
	var manifest *OrchestrationManifest
	if op, ok := ops[ManifestFileName]; ok {
		var decoded OrchestrationManifest
		if err := decodeStrictJSON(op.IntentBytes, &decoded); err != nil {
			return ErrCorrupt
		}
		if err := decoded.Validate(); err != nil {
			return ErrCorrupt
		}
		if decoded.Experiment.ExperimentID != j.ExperimentID || decoded.OrchestrationID != j.OrchestrationID {
			return ErrCorrupt
		}
		if !decoded.CreatedAt.Equal(event.Time) {
			return ErrCorrupt
		}
		manifest = &decoded
	}
	if err := checkSidecarPair(PolicyDirName+"/"+InitialPolicyFileName, PolicyDirName+"/"+InitialPolicyHashFileName); err != nil {
		return err
	}
	if op, ok := ops[PolicyDirName+"/"+InitialPolicyFileName]; ok {
		var policy InitialPolicy
		if err := decodeStrictJSON(op.IntentBytes, &policy); err != nil {
			return ErrCorrupt
		}
		if err := policy.Validate(); err != nil {
			return ErrCorrupt
		}
		if manifest != nil && !reflect.DeepEqual(policy, manifest.InitialPolicy) {
			return ErrCorrupt
		}
	}
	if err := checkSidecarPair(CancellationFileName, CancellationHashFileName); err != nil {
		return err
	}
	if op, ok := ops[CancellationFileName]; ok {
		var intent CancellationIntent
		if err := decodeStrictJSON(op.IntentBytes, &intent); err != nil {
			return ErrCorrupt
		}
		if err := intent.Validate(); err != nil {
			return ErrCorrupt
		}
		if intent.OrchestrationID != j.OrchestrationID || intent.Sequence != j.Sequence ||
			!intent.RequestedAt.Equal(j.IntendedState.UpdatedAt) ||
			intent.RequestID != event.TransactionID || intent.Sequence != event.Sequence {
			return ErrCorrupt
		}
	}
	return nil
}

func entriesOf(inv *InventoryManifest) []InventoryEntry {
	if inv == nil {
		return nil
	}
	return inv.Entries
}

func expectedOperation(prior *OrchestrationState, inventoryFile bool) string {
	if prior == nil {
		return "create_exact"
	}
	return "replace_exact"
}

func readJournal(root, experimentID, orchestrationID string) (*TransactionJournal, error) {
	path := filepath.Join(root, StateDirName, TransactionFileName)
	var journal TransactionJournal
	if err := readStrictJSON(path, MaxTransactionBytes, &journal); err != nil {
		return nil, err
	}
	if journal.ExperimentID != experimentID {
		return nil, ErrCorrupt
	}
	if orchestrationID != "" && journal.OrchestrationID != orchestrationID {
		return nil, ErrCorrupt
	}
	if err := journal.Validate(); err != nil {
		return nil, ErrCorrupt
	}
	return &journal, nil
}

func journalTempPath(root, transactionID string) string {
	return filepath.Join(root, StateDirName, ".apex-txn-"+transactionID+"-journal.tmp")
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
	if err := removeOwnedTemp(tmpPath); err != nil {
		return err
	}
	if err := writeTransactionTemp(tmpPath, data, 0o644, "journal"); err != nil {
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

// writeTransactionTemp writes a transaction-owned file at an exact temporary
// path. The temporary path is derived from the transaction ID and operation
// index, so recovery can attribute and remove only its own temporary files.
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
	return nil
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

func operationTempPath(root string, journal *TransactionJournal, index int) string {
	target := filepath.Join(root, filepath.FromSlash(journal.Operations[index].Path))
	return filepath.Join(filepath.Dir(target), fmt.Sprintf(".apex-txn-%s-%d.tmp", journal.TransactionID, index))
}
