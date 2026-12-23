package experiment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
)

const (
	TransitionJournalFileName = "transition.json"
	TransitionJournalVersion  = 1
	MaxTransitionJournalBytes = 1 << 20
)

type transitionJournal struct {
	SchemaVersion   int              `json:"schema_version"`
	ExperimentID    string           `json:"experiment_id"`
	ManifestHash    string           `json:"manifest_hash"`
	PriorState      *ExperimentState `json:"prior_state,omitempty"`
	NextState       ExperimentState  `json:"next_state"`
	PriorEventBytes int64            `json:"prior_event_bytes"`
	PriorEventHash  string           `json:"prior_event_hash"`
	PriorEventCount int              `json:"prior_event_count"`
	Event           ExperimentEvent  `json:"event"`
	JournalHash     string           `json:"journal_hash"`
}

func eventFilePath(root string) string {
	return filepath.Join(root, StateDirName, EventsFileName)
}

func transitionJournalPath(root string) string {
	return filepath.Join(root, StateDirName, TransitionJournalFileName)
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func eventLine(event ExperimentEvent) ([]byte, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func makeTransitionJournal(experimentID, manifestHash string, prior *ExperimentState, priorEventBytes []byte, priorEvents []ExperimentEvent, event ExperimentEvent, next ExperimentState) (*transitionJournal, error) {
	if err := ValidateIdentifier(experimentID); err != nil {
		return nil, err
	}
	if event.SchemaVersion == 0 {
		event.SchemaVersion = EventSchemaVersion
	}
	if event.SchemaVersion != EventSchemaVersion || event.Time.IsZero() {
		return nil, fmt.Errorf("invalid transition event schema or timestamp")
	}
	event.Time = event.Time.UTC()
	event.Sequence = len(priorEvents) + 1
	candidate := append(append([]ExperimentEvent(nil), priorEvents...), event)
	if err := validateEventHistory(candidate); err != nil {
		return nil, err
	}
	if prior == nil {
		if len(priorEventBytes) != 0 || len(priorEvents) != 0 || event.Event != EventExperimentCreated || event.From != "" || event.To != StatusDraft {
			return nil, fmt.Errorf("invalid creation transition intent")
		}
	} else {
		if prior.ExperimentID != experimentID || prior.ManifestHash != manifestHash {
			return nil, fmt.Errorf("prior state identity does not match transition")
		}
		if event.From != prior.Status || !ValidTransition(prior.Status, event.To) {
			return nil, fmt.Errorf("transition does not follow the prior state")
		}
		if event.Time.Before(prior.UpdatedAt) {
			return nil, fmt.Errorf("transition timestamp predates prior state")
		}
	}
	next.SchemaVersion = StateSchemaVersion
	next.ExperimentID = experimentID
	next.ManifestHash = manifestHash
	next.Status = event.To
	next.UpdatedAt = event.Time
	next.StateHash = ""
	hash, err := stateHash(next)
	if err != nil {
		return nil, err
	}
	next.StateHash = hash
	journal := &transitionJournal{
		SchemaVersion:   TransitionJournalVersion,
		ExperimentID:    experimentID,
		ManifestHash:    manifestHash,
		PriorState:      prior,
		NextState:       next,
		PriorEventBytes: int64(len(priorEventBytes)),
		PriorEventHash:  hashBytes(priorEventBytes),
		PriorEventCount: len(priorEvents),
		Event:           event,
	}
	journal.JournalHash, err = transitionJournalHash(journal)
	if err != nil {
		return nil, err
	}
	return journal, nil
}

func transitionJournalHash(journal *transitionJournal) (string, error) {
	copyJournal := *journal
	copyJournal.JournalHash = ""
	return SHA256Canonical(copyJournal)
}

func writeTransitionIntent(root string, journal *transitionJournal) error {
	path := transitionJournalPath(root)
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%w: a lifecycle transition is already pending", ErrCorrupt)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := MarshalJSON(journal)
	if err != nil {
		return err
	}
	if len(data) > MaxTransitionJournalBytes {
		return fmt.Errorf("transition journal exceeds %d bytes", MaxTransitionJournalBytes)
	}
	return writeAtomicRegular(path, data, 0o644)
}

func readTransitionIntent(root, experimentID, manifestHash string) (*transitionJournal, error) {
	data, err := readArtifact(transitionJournalPath(root), MaxTransitionJournalBytes)
	if err != nil {
		return nil, err
	}
	var journal transitionJournal
	if err := decodeStrictJSON(data, &journal); err != nil {
		return nil, fmt.Errorf("%w: cannot decode lifecycle transition journal: %v", ErrCorrupt, err)
	}
	if journal.SchemaVersion != TransitionJournalVersion || journal.ExperimentID != experimentID || journal.ManifestHash != manifestHash {
		return nil, fmt.Errorf("%w: lifecycle transition journal identity mismatch", ErrCorrupt)
	}
	if err := validateDigest("transition manifest_hash", journal.ManifestHash); err != nil {
		return nil, fmt.Errorf("%w: invalid transition manifest hash", ErrCorrupt)
	}
	if err := validateDigest("transition prior_event_hash", journal.PriorEventHash); err != nil {
		return nil, fmt.Errorf("%w: invalid transition prior event hash", ErrCorrupt)
	}
	if journal.PriorEventBytes < 0 || journal.PriorEventBytes > MaxEventFileBytes || journal.PriorEventCount < 0 || journal.Event.Sequence != journal.PriorEventCount+1 {
		return nil, fmt.Errorf("%w: malformed lifecycle transition journal counters", ErrCorrupt)
	}
	gotHash, err := transitionJournalHash(&journal)
	if err != nil {
		return nil, err
	}
	if gotHash != journal.JournalHash {
		return nil, fmt.Errorf("%w: lifecycle transition journal hash mismatch", ErrCorrupt)
	}
	if err := validateTransitionIntent(&journal); err != nil {
		return nil, err
	}
	return &journal, nil
}

func validateTransitionIntent(journal *transitionJournal) error {
	if journal.Event.SchemaVersion != EventSchemaVersion || journal.Event.Time.IsZero() {
		return fmt.Errorf("%w: transition event schema or time is invalid", ErrCorrupt)
	}
	if journal.PriorState == nil {
		if journal.PriorEventBytes != 0 || journal.PriorEventCount != 0 || journal.Event.Sequence != 1 ||
			journal.Event.Event != EventExperimentCreated || journal.Event.From != "" || journal.Event.To != StatusDraft ||
			journal.PriorEventHash != hashBytes(nil) {
			return fmt.Errorf("%w: malformed experiment creation transition", ErrCorrupt)
		}
	} else {
		prior := *journal.PriorState
		if prior.ExperimentID != journal.ExperimentID || prior.ManifestHash != journal.ManifestHash ||
			journal.PriorEventBytes == 0 || journal.PriorEventCount == 0 ||
			journal.Event.From != prior.Status || !ValidTransition(prior.Status, journal.Event.To) ||
			journal.Event.Time.Before(prior.UpdatedAt) {
			return fmt.Errorf("%w: lifecycle transition does not follow prior state", ErrCorrupt)
		}
		priorHash, err := stateHash(prior)
		if err != nil {
			return err
		}
		if prior.StateHash == "" || priorHash != prior.StateHash {
			return fmt.Errorf("%w: prior transition state hash mismatch", ErrCorrupt)
		}
	}
	next := ExperimentState{}
	if journal.PriorState == nil {
		if journal.Event.Event != EventExperimentCreated || journal.Event.Sequence != 1 || journal.Event.From != "" || journal.Event.To != StatusDraft {
			return fmt.Errorf("%w: invalid experiment creation event", ErrCorrupt)
		}
		next = ExperimentState{
			SchemaVersion:    StateSchemaVersion,
			ExperimentID:     journal.ExperimentID,
			Status:           StatusDraft,
			ManifestHash:     journal.ManifestHash,
			PlanningComplete: false,
			UpdatedAt:        journal.Event.Time.UTC(),
		}
	} else {
		next = *journal.PriorState
		if err := next.Transition(journal.Event.To, journal.Event.Time); err != nil {
			return fmt.Errorf("%w: invalid transition journal state change: %v", ErrCorrupt, err)
		}
	}
	next.SchemaVersion = StateSchemaVersion
	next.ExperimentID = journal.ExperimentID
	next.ManifestHash = journal.ManifestHash
	next.StateHash = ""
	nextHash, err := stateHash(next)
	if err != nil {
		return err
	}
	next.StateHash = nextHash
	if !reflect.DeepEqual(next, journal.NextState) {
		return fmt.Errorf("%w: transition journal next state mismatch", ErrCorrupt)
	}
	return nil
}

func commitTransitionLocked(root string, journal *transitionJournal) error {
	if err := runPersistenceFaultHook("transition:before_intent"); err != nil {
		return err
	}
	if err := writeTransitionIntent(root, journal); err != nil {
		return err
	}
	if err := runPersistenceFaultHook("transition:after_intent"); err != nil {
		return err
	}
	return finishTransitionLocked(root, journal)
}

func commitStateEventTransition(apexDir, experimentID string, manifest *Experiment, prior *ExperimentState, event ExperimentEvent) (*ExperimentState, error) {
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	priorBytes, err := readArtifact(eventFilePath(root), MaxEventFileBytes)
	if err != nil {
		return nil, err
	}
	priorEvents, err := decodeEventList(priorBytes)
	if err != nil {
		return nil, err
	}
	if prior == nil || len(priorEvents) == 0 || priorEvents[len(priorEvents)-1].To != prior.Status || prior.UpdatedAt.Before(priorEvents[len(priorEvents)-1].Time) {
		return nil, fmt.Errorf("%w: current state and event history are inconsistent", ErrCorrupt)
	}
	next := *prior
	if err := next.Transition(event.To, event.Time); err != nil {
		return nil, err
	}
	journal, err := makeTransitionJournal(experimentID, manifest.ManifestHash, prior, priorBytes, priorEvents, event, next)
	if err != nil {
		return nil, err
	}
	if err := commitTransitionLocked(root, journal); err != nil {
		return nil, err
	}
	return &journal.NextState, nil
}

func recoverPendingTransitionIfAnyLocked(apexDir, experimentID string) error {
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	present, err := pathExistsNoFollow(transitionJournalPath(root))
	if err != nil {
		return fmt.Errorf("%w: cannot inspect lifecycle transition journal: %v", ErrCorrupt, err)
	}
	if !present {
		return nil
	}
	manifest, err := readManifestArtifact(apexDir, experimentID)
	if err != nil {
		return err
	}
	return recoverTransitionLocked(apexDir, experimentID, manifest)
}

// RecoverPendingTransition completes an interrupted lifecycle transition only
// when the durable intent, exact prior event prefix, and current state identify
// one unique outcome. It is idempotent and never rewrites historical events.
func RecoverPendingTransition(apexDir, experimentID string) error {
	lock, err := acquireExperimentParentLock(apexDir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	present, err := pathExistsNoFollow(transitionJournalPath(root))
	if err != nil {
		return fmt.Errorf("%w: cannot inspect lifecycle transition journal: %v", ErrCorrupt, err)
	}
	if !present {
		return nil
	}
	manifest, err := readManifestArtifact(apexDir, experimentID)
	if err != nil {
		return err
	}
	return recoverTransitionLocked(apexDir, experimentID, manifest)
}

func recoverTransitionLocked(apexDir, experimentID string, manifest *Experiment) error {
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	journal, err := readTransitionIntent(root, experimentID, manifest.ManifestHash)
	if err != nil {
		return err
	}
	return finishTransitionLocked(root, journal)
}

func finishTransitionLocked(root string, journal *transitionJournal) error {
	if err := runPersistenceFaultHook("transition:before_recovery"); err != nil {
		return err
	}
	path := eventFilePath(root)
	currentEvents, err := readArtifact(path, MaxEventFileBytes)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) || journal.PriorEventBytes != 0 {
			return fmt.Errorf("%w: cannot read transition event history: %v", ErrCorrupt, err)
		}
		currentEvents = []byte{}
	}
	priorLength := int(journal.PriorEventBytes)
	if len(currentEvents) < priorLength || hashBytes(currentEvents[:priorLength]) != journal.PriorEventHash {
		return fmt.Errorf("%w: transition event history does not contain the journaled prefix", ErrCorrupt)
	}
	priorBytes := currentEvents[:priorLength]
	var priorEvents []ExperimentEvent
	if journal.PriorState == nil {
		if len(priorBytes) != 0 || journal.PriorEventHash != hashBytes(nil) {
			return fmt.Errorf("%w: creation transition has unexpected prior event history", ErrCorrupt)
		}
	} else {
		priorEvents, err = decodeEventList(priorBytes)
		if err != nil || len(priorEvents) != journal.PriorEventCount {
			return fmt.Errorf("%w: journaled prior event history is invalid", ErrCorrupt)
		}
		if priorEvents[len(priorEvents)-1].To != journal.PriorState.Status || journal.PriorState.UpdatedAt.Before(priorEvents[len(priorEvents)-1].Time) {
			return fmt.Errorf("%w: journaled prior state disagrees with event history", ErrCorrupt)
		}
	}
	candidate := append(append([]ExperimentEvent(nil), priorEvents...), journal.Event)
	if err := validateEventHistory(candidate); err != nil {
		return err
	}
	expectedLine, err := eventLine(journal.Event)
	if err != nil {
		return err
	}
	suffix := currentEvents[priorLength:]
	if len(suffix) > len(expectedLine) || !bytesHasPrefix(expectedLine, suffix) {
		return fmt.Errorf("%w: transition event suffix is not the journaled event", ErrCorrupt)
	}
	fullEventPresent := len(suffix) == len(expectedLine)
	if fullEventPresent {
		allEvents, err := decodeEventList(currentEvents)
		if err != nil || !reflect.DeepEqual(allEvents, candidate) {
			return fmt.Errorf("%w: appended event history does not match transition intent", ErrCorrupt)
		}
	}

	state, statePresent, err := readOptionalState(root, journal.ExperimentID)
	if err != nil {
		return err
	}
	stateIsNext := statePresent && reflect.DeepEqual(*state, journal.NextState)
	stateIsPrior := journal.PriorState != nil && statePresent && reflect.DeepEqual(*state, *journal.PriorState)
	if journal.PriorState == nil {
		if statePresent && !stateIsNext {
			return fmt.Errorf("%w: creation transition found an unrelated state", ErrCorrupt)
		}
	} else if !stateIsNext && !stateIsPrior {
		return fmt.Errorf("%w: current state is neither side of the journaled transition", ErrCorrupt)
	}

	if !fullEventPresent {
		if len(suffix) != 0 {
			if err := truncateEventFileTo(path, int64(priorLength)); err != nil {
				return fmt.Errorf("%w: cannot remove incomplete journaled event suffix: %v", ErrCorrupt, err)
			}
		}
		if err := runPersistenceFaultHook("transition:before_event_append"); err != nil {
			return err
		}
		if err := runPersistenceFaultHook("event:before_write"); err != nil {
			return err
		}
		if err := appendJournalEventLine(path, expectedLine); err != nil {
			return err
		}
		if err := runPersistenceFaultHook("transition:after_event_append"); err != nil {
			return err
		}
	}
	writtenEvents, err := readArtifact(path, MaxEventFileBytes)
	if err != nil {
		return err
	}
	allEvents, err := decodeEventList(writtenEvents)
	if err != nil || !reflect.DeepEqual(allEvents, candidate) {
		return fmt.Errorf("%w: recovered event history does not match transition intent", ErrCorrupt)
	}

	if !stateIsNext {
		if err := runPersistenceFaultHook("transition:before_state_write"); err != nil {
			return err
		}
		if err := runPersistenceFaultHook("transition:during_state_write"); err != nil {
			return err
		}
		if err := writeStateAtomic(root, &journal.NextState); err != nil {
			return err
		}
		if err := runPersistenceFaultHook("transition:after_state_write"); err != nil {
			return err
		}
	}
	verifiedState, present, err := readOptionalState(root, journal.ExperimentID)
	if err != nil || !present || !reflect.DeepEqual(*verifiedState, journal.NextState) {
		return fmt.Errorf("%w: recovered state does not match transition intent", ErrCorrupt)
	}
	verifiedEvents, err := readArtifact(path, MaxEventFileBytes)
	if err != nil {
		return err
	}
	if !bytesEqual(verifiedEvents, append(append([]byte(nil), priorBytes...), expectedLine...)) {
		return fmt.Errorf("%w: recovered event bytes differ from transition intent", ErrCorrupt)
	}
	if err := runPersistenceFaultHook("transition:before_complete"); err != nil {
		return err
	}
	if err := os.Remove(transitionJournalPath(root)); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Join(root, StateDirName)); err != nil {
		return err
	}
	if err := runPersistenceFaultHook("transition:after_complete"); err != nil {
		return err
	}
	return nil
}

func readOptionalState(root, experimentID string) (*ExperimentState, bool, error) {
	data, err := readArtifact(filepath.Join(root, StateDirName, StateFileName), MaxStateJSONBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var state ExperimentState
	if err := decodeStrictJSON(data, &state); err != nil {
		return nil, false, fmt.Errorf("%w: cannot decode state during transition recovery: %v", ErrCorrupt, err)
	}
	if state.ExperimentID != experimentID || state.SchemaVersion != StateSchemaVersion {
		return nil, false, fmt.Errorf("%w: transition recovery state identity mismatch", ErrCorrupt)
	}
	hash, err := stateHash(state)
	if err != nil {
		return nil, false, err
	}
	if hash != state.StateHash {
		return nil, false, fmt.Errorf("%w: transition recovery state hash mismatch", ErrCorrupt)
	}
	return &state, true, nil
}

func truncateEventFileTo(path string, length int64) error {
	if err := ensureNoSymlinkComponents(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("event history is not a regular file")
	}
	f, err := openFileNoFollow(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return fmt.Errorf("event history changed while opening")
	}
	if err := f.Truncate(length); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func appendJournalEventLine(path string, data []byte) error {
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := openFileNoFollow(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: event history is not a regular file", ErrCorrupt)
	}
	if len(data) > 1 {
		n, writeErr := f.Write(data[:len(data)/2])
		if writeErr != nil {
			return writeErr
		}
		if n != len(data)/2 {
			return io.ErrShortWrite
		}
		if err := runPersistenceFaultHook("event:after_partial_write"); err != nil {
			return err
		}
		data = data[len(data)/2:]
	}
	n, err := f.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	if err := runPersistenceFaultHook("event:after_write"); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		closed = true
		return err
	}
	closed = true
	return syncDirectory(filepath.Dir(path))
}

func bytesHasPrefix(value, prefix []byte) bool {
	if len(prefix) > len(value) {
		return false
	}
	for i := range prefix {
		if value[i] != prefix[i] {
			return false
		}
	}
	return true
}

func bytesEqual(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
