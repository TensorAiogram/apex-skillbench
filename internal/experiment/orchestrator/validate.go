package orchestrator

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
)

// Inspect validates the complete persisted orchestration state without
// modifying it. A pending transaction journal is rejected as incomplete.
func Inspect(apexDir, experimentID string) (manifest *OrchestrationManifest, state *OrchestrationState, events []OrchestrationEvent, err error) {
	root, err := OrchestrationRoot(apexDir, experimentID)
	if err != nil {
		return nil, nil, nil, err
	}
	present, err := pathExists(root)
	if err != nil {
		return nil, nil, nil, err
	}
	if !present {
		return nil, nil, nil, ErrNotFound
	}
	lock, err := acquireExistingLock(filepath.Join(root, TransactionLockFileName))
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	if journalPresent, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil {
		return nil, nil, nil, err
	} else if journalPresent {
		return nil, nil, nil, ErrIncomplete
	}
	return validateRootContents(root, experimentID)
}

// validateRootContents performs strict validation of a complete orchestration
// artifact set. It does not acquire locks and does not reject the presence of a
// transaction journal; callers that require a committed state check that first.
func validateRootContents(root, experimentID string) (*OrchestrationManifest, *OrchestrationState, []OrchestrationEvent, error) {
	for _, dir := range []string{root, filepath.Join(root, StateDirName), filepath.Join(root, PolicyDirName)} {
		if err := requireRealDirectory(dir); err != nil {
			return nil, nil, nil, err
		}
	}
	manifestPath := filepath.Join(root, ManifestFileName)
	manifestData, err := readBoundedRegular(manifestPath, MaxManifestBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil, fmt.Errorf("%w: manifest missing", ErrIncomplete)
		}
		return nil, nil, nil, err
	}
	if err := verifyHash(filepath.Join(root, ManifestHashFileName), manifestData); err != nil {
		return nil, nil, nil, err
	}
	var manifest OrchestrationManifest
	if err := decodeStrictJSON(manifestData, &manifest); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: cannot decode manifest: %v", ErrCorrupt, err)
	}
	if err := manifest.Validate(); err != nil {
		return nil, nil, nil, err
	}
	if manifest.Experiment.ExperimentID != experimentID {
		return nil, nil, nil, ErrCorrupt
	}

	// The immutable initial policy is stored both inside the manifest and as a
	// standalone artifact with a hash sidecar. Both copies and the policy ID
	// must agree exactly.
	policyPath := filepath.Join(root, PolicyDirName, InitialPolicyFileName)
	policyData, err := readBoundedRegular(policyPath, MaxPolicyBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil, fmt.Errorf("%w: initial policy missing", ErrIncomplete)
		}
		return nil, nil, nil, err
	}
	if err := verifyHash(filepath.Join(root, PolicyDirName, InitialPolicyHashFileName), policyData); err != nil {
		return nil, nil, nil, err
	}
	var policy InitialPolicy
	if err := decodeStrictJSON(policyData, &policy); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: cannot decode initial policy: %v", ErrCorrupt, err)
	}
	if err := policy.Validate(); err != nil {
		return nil, nil, nil, err
	}
	if !reflect.DeepEqual(policy, manifest.InitialPolicy) {
		return nil, nil, nil, fmt.Errorf("%w: initial policy artifact does not match manifest", ErrCorrupt)
	}

	var state OrchestrationState
	if err := readStrictJSON(filepath.Join(root, StateDirName, StateFileName), MaxStateBytes, &state); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil, fmt.Errorf("%w: state missing", ErrIncomplete)
		}
		return nil, nil, nil, err
	}
	if err := state.Validate(); err != nil {
		return nil, nil, nil, err
	}
	if state.OrchestrationID != manifest.OrchestrationID || state.ExperimentID != experimentID {
		return nil, nil, nil, ErrCorrupt
	}
	if state.EventPrefixCount < 1 || state.Sequence != int64(state.EventPrefixCount) {
		return nil, nil, nil, ErrCorrupt
	}

	eventsPath := filepath.Join(root, StateDirName, EventsFileName)
	events, eventData, err := readEvents(eventsPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil, fmt.Errorf("%w: event log missing", ErrIncomplete)
		}
		return nil, nil, nil, err
	}
	if len(events) != state.EventPrefixCount ||
		int64(len(eventData)) != state.EventPrefixByteLength ||
		sha256Bytes(eventData) != state.EventPrefixHash {
		return nil, nil, nil, ErrCorrupt
	}
	for i, event := range events {
		if event.Sequence != int64(i+1) || event.EntityType != "orchestration" || event.EntityID != state.OrchestrationID {
			return nil, nil, nil, ErrCorrupt
		}
	}
	if !state.UpdatedAt.Equal(events[len(events)-1].Time) {
		return nil, nil, nil, ErrCorrupt
	}

	// Cancellation intent and its hash sidecar form a strict pair, and must
	// agree with state, history, and the journaled event.
	intentPath := filepath.Join(root, CancellationFileName)
	hashPath := filepath.Join(root, CancellationHashFileName)
	intentPresent, err := pathExists(intentPath)
	if err != nil {
		return nil, nil, nil, err
	}
	hashPresent, err := pathExists(hashPath)
	if err != nil {
		return nil, nil, nil, err
	}
	if intentPresent != hashPresent {
		return nil, nil, nil, ErrCorrupt
	}
	var intent *CancellationIntent
	if intentPresent {
		intentData, err := readBoundedRegular(intentPath, MaxPolicyBytes)
		if err != nil {
			return nil, nil, nil, err
		}
		if err := verifyHash(hashPath, intentData); err != nil {
			return nil, nil, nil, err
		}
		var decoded CancellationIntent
		if err := decodeStrictJSON(intentData, &decoded); err != nil {
			return nil, nil, nil, fmt.Errorf("%w: cannot decode cancellation intent: %v", ErrCorrupt, err)
		}
		if err := decoded.Validate(); err != nil {
			return nil, nil, nil, err
		}
		if decoded.OrchestrationID != manifest.OrchestrationID {
			return nil, nil, nil, ErrCorrupt
		}
		intent = &decoded
	}
	if err := validateOrchestrationHistory(&manifest, &state, events, intent); err != nil {
		return nil, nil, nil, err
	}

	if err := validateInventoryWithIdentity(root, experimentID, manifest.OrchestrationID); err != nil {
		return nil, nil, nil, err
	}
	return &manifest, &state, events, nil
}

func validateOrchestrationHistory(manifest *OrchestrationManifest, state *OrchestrationState, events []OrchestrationEvent, intent *CancellationIntent) error {
	if manifest == nil || state == nil || len(events) == 0 {
		return ErrCorrupt
	}
	first := events[0]
	if !manifest.CreatedAt.Equal(first.Time) {
		return ErrCorrupt
	}
	if first.Sequence != 1 || first.Event != "orchestration_initialized" || first.From != "" ||
		first.To != StatusInitialized || first.TransactionID != "" {
		return ErrCorrupt
	}
	if len(events) == 1 {
		if intent != nil || state.Status != StatusInitialized || state.CancellationIntent || state.Sequence != 1 {
			return ErrCorrupt
		}
		if !state.UpdatedAt.Equal(first.Time) {
			return ErrCorrupt
		}
		return nil
	}
	if len(events) != 2 || intent == nil {
		return ErrCorrupt
	}
	second := events[1]
	if second.Sequence != 2 || second.Event != "cancellation_requested" ||
		second.From != StatusInitialized || second.To != StatusCancelling {
		return ErrCorrupt
	}
	if second.TransactionID == "" || second.TransactionID != intent.RequestID {
		return ErrCorrupt
	}
	if state.Status != StatusCancelling || !state.CancellationIntent || state.Sequence != 2 {
		return ErrCorrupt
	}
	if intent.Sequence != 2 || intent.OrchestrationID != manifest.OrchestrationID {
		return ErrCorrupt
	}
	if !state.UpdatedAt.Equal(second.Time) || !intent.RequestedAt.Equal(second.Time) {
		return ErrCorrupt
	}
	return nil
}
