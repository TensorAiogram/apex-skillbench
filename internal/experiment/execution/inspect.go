package execution

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

// Inspection is the complete strict view of a committed execution store.
type Inspection struct {
	ExperimentID string              `json:"experiment_id"`
	Manifest     *ExecutionManifest  `json:"manifest"`
	State        *ExecutionState     `json:"state"`
	Events       []ExecutionEvent    `json:"events"`
	Admissions   []*AttemptAdmission `json:"admissions"`
	Inventory    *InventoryManifest  `json:"inventory"`
}

// AttemptView summarizes one admitted attempt for listings and CLI output.
type AttemptView struct {
	AttemptID     string       `json:"attempt_id"`
	TrialID       string       `json:"trial_id"`
	AttemptNumber int          `json:"attempt_number"`
	State         AttemptState `json:"state"`
	TrialState    TrialState   `json:"trial_state"`
	Current       bool         `json:"current"`
	PairID        string       `json:"pair_id,omitempty"`
	AdmittedAt    time.Time    `json:"admitted_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
	AdmissionHash string       `json:"admission_hash"`
	TrialPlanHash string       `json:"trial_plan_hash"`
}

// AttemptDetail includes the immutable admission, containing trial state, and
// relevant events for one attempt.
type AttemptDetail struct {
	Attempt        AttemptView         `json:"attempt"`
	Admission      *AttemptAdmission   `json:"admission"`
	TrialExecution TrialExecutionState `json:"trial_execution_state"`
	Events         []ExecutionEvent    `json:"events"`
}

// Verification is a read-only validation report for a committed store.
type Verification struct {
	Valid             bool       `json:"valid"`
	ExperimentID      string     `json:"experiment_id"`
	StoreID           string     `json:"store_id"`
	ManifestHash      string     `json:"manifest_hash"`
	PlanHash          string     `json:"plan_hash"`
	InventoryRootHash string     `json:"inventory_root_hash"`
	GateStatus        GateStatus `json:"gate_status"`
	FencingGeneration int64      `json:"fencing_generation"`
	AttemptCount      int        `json:"attempt_count"`
	TrialCount        int        `json:"trial_count"`
	EventCount        int        `json:"event_count"`
	InventoryEntries  int        `json:"inventory_entries"`
}

// RecoveryOutcome classifies the result of Recover.
type RecoveryOutcome string

const (
	RecoveryOutcomeClean         RecoveryOutcome = "clean"
	RecoveryOutcomeAborted       RecoveryOutcome = "aborted"
	RecoveryOutcomeIndeterminate RecoveryOutcome = "indeterminate"
)

// RecoveryResult describes what Recover observed or committed.
type RecoveryResult struct {
	ExperimentID      string          `json:"experiment_id"`
	Outcome           RecoveryOutcome `json:"outcome"`
	Mutated           bool            `json:"mutated"`
	GateStatus        GateStatus      `json:"gate_status"`
	FencingGeneration int64           `json:"fencing_generation"`
	Detail            string          `json:"detail,omitempty"`
}

// readVerified performs a strictly read-only verification of the store. It
// acquires only the existing shared metadata transaction lock; it never takes
// the execution gate lock and never creates or mutates files.
func (s *Store) readVerified() (*storeSnapshot, error) {
	if s == nil {
		return nil, noMutation(ErrIdentityMismatch)
	}
	info, err := os.Lstat(s.Root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, noMutation(fmt.Errorf("%w: execution store does not exist", ErrNotFound))
		}
		return nil, noMutation(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, noMutation(fmt.Errorf("%w: execution root must be a real directory", ErrCorrupt))
	}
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
	return snapshot, nil
}

// Inspect returns the complete strict committed view without mutating storage.
func (s *Store) Inspect() (*Inspection, error) {
	snapshot, err := s.readVerified()
	if err != nil {
		return nil, err
	}
	admissions := make([]*AttemptAdmission, 0, len(snapshot.state.Attempts))
	for _, attempt := range snapshot.state.Attempts {
		admission, ok := snapshot.admissions[attempt.AttemptID]
		if !ok {
			return nil, noMutation(fmt.Errorf("%w: admission missing for attempt %s", ErrCorrupt, attempt.AttemptID))
		}
		copyAdmission := *admission
		admissions = append(admissions, &copyAdmission)
	}
	events := append([]ExecutionEvent(nil), snapshot.events...)
	inventoryCopy := *snapshot.inventory
	inventoryCopy.Entries = append([]InventoryEntry(nil), snapshot.inventory.Entries...)
	stateCopy := snapshot.state.Clone()
	return &Inspection{
		ExperimentID: s.ExperimentID,
		Manifest:     snapshot.manifest,
		State:        &stateCopy,
		Events:       events,
		Admissions:   admissions,
		Inventory:    &inventoryCopy,
	}, nil
}

func buildAttemptView(snapshot *storeSnapshot, attempt AttemptExecutionState) (AttemptView, error) {
	admission, ok := snapshot.admissions[attempt.AttemptID]
	if !ok {
		return AttemptView{}, fmt.Errorf("%w: admission missing for attempt %s", ErrCorrupt, attempt.AttemptID)
	}
	tIdx := stateTrialIndex(snapshot.state, attempt.TrialID)
	if tIdx < 0 {
		return AttemptView{}, fmt.Errorf("%w: trial missing for attempt %s", ErrCorrupt, attempt.AttemptID)
	}
	trial := snapshot.state.Trials[tIdx]
	return AttemptView{
		AttemptID:     attempt.AttemptID,
		TrialID:       attempt.TrialID,
		AttemptNumber: attempt.AttemptNumber,
		State:         attempt.State,
		TrialState:    trial.State,
		Current:       trial.CurrentAttemptID == attempt.AttemptID,
		PairID:        admission.PairID,
		AdmittedAt:    admission.AdmittedAt,
		UpdatedAt:     attempt.UpdatedAt,
		AdmissionHash: admission.AdmissionHash,
		TrialPlanHash: admission.TrialPlanHash,
	}, nil
}

// ListAttempts returns deterministic attempt summaries ordered by trial ID,
// attempt number, then attempt ID.
func (s *Store) ListAttempts() ([]AttemptView, error) {
	snapshot, err := s.readVerified()
	if err != nil {
		return nil, err
	}
	views := make([]AttemptView, 0, len(snapshot.state.Attempts))
	for _, attempt := range snapshot.state.Attempts {
		view, err := buildAttemptView(snapshot, attempt)
		if err != nil {
			return nil, noMutation(err)
		}
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].TrialID != views[j].TrialID {
			return views[i].TrialID < views[j].TrialID
		}
		if views[i].AttemptNumber != views[j].AttemptNumber {
			return views[i].AttemptNumber < views[j].AttemptNumber
		}
		return views[i].AttemptID < views[j].AttemptID
	})
	return views, nil
}

// ShowAttempt returns the immutable admission, state, and event history for
// one attempt without mutating storage.
func buildAttemptDetail(snapshot *storeSnapshot, attemptID string) (*AttemptDetail, error) {
	aIdx := stateAttemptIndex(snapshot.state, attemptID)
	if aIdx < 0 {
		return nil, noMutation(fmt.Errorf("%w: attempt %s", ErrNotFound, attemptID))
	}
	attempt := snapshot.state.Attempts[aIdx]
	view, err := buildAttemptView(snapshot, attempt)
	if err != nil {
		return nil, noMutation(err)
	}
	tIdx := stateTrialIndex(snapshot.state, attempt.TrialID)
	if tIdx < 0 {
		return nil, noMutation(fmt.Errorf("%w: trial missing for attempt %s", ErrCorrupt, attemptID))
	}
	admission := *snapshot.admissions[attemptID]
	trialCopy := snapshot.state.Trials[tIdx]
	trialCopy.AttemptIDs = append([]string(nil), trialCopy.AttemptIDs...)
	events := make([]ExecutionEvent, 0)
	for _, event := range snapshot.events {
		if event.EntityID == attemptID || event.Event == TransactionTypeRecoveryHalted {
			events = append(events, event)
		}
	}
	return &AttemptDetail{
		Attempt:        view,
		Admission:      &admission,
		TrialExecution: trialCopy,
		Events:         events,
	}, nil
}

// ShowAttempt returns the immutable admission, state, and event history for
// one attempt without mutating storage.
func (s *Store) ShowAttempt(attemptID string) (*AttemptDetail, error) {
	if !validAttemptID(attemptID) {
		return nil, noMutation(fmt.Errorf("%w: invalid attempt identifier", ErrIdentityMismatch))
	}
	snapshot, err := s.readVerified()
	if err != nil {
		return nil, err
	}
	return buildAttemptDetail(snapshot, attemptID)
}

func buildVerification(s *Store, snapshot *storeSnapshot) *Verification {
	return &Verification{
		Valid:             true,
		ExperimentID:      s.ExperimentID,
		StoreID:           snapshot.manifest.StoreID,
		ManifestHash:      snapshot.manifest.ManifestHash,
		PlanHash:          snapshot.manifest.PlanHash,
		InventoryRootHash: snapshot.inventory.RootHash,
		GateStatus:        snapshot.state.Gate.Status,
		FencingGeneration: snapshot.state.Gate.FencingGeneration,
		AttemptCount:      len(snapshot.state.Attempts),
		TrialCount:        len(snapshot.state.Trials),
		EventCount:        len(snapshot.events),
		InventoryEntries:  len(snapshot.inventory.Entries),
	}
}

// Verify performs complete strict artifact, history, semantic, inventory, and
// Phase 5B plan-binding verification without mutating storage.
func (s *Store) Verify() (*Verification, error) {
	snapshot, err := s.readVerified()
	if err != nil {
		return nil, err
	}
	return buildVerification(s, snapshot), nil
}

// VerifyAttempt verifies the complete store and returns the selected Attempt
// view from one consistent metadata snapshot.
func (s *Store) VerifyAttempt(attemptID string) (*AttemptDetail, *Verification, error) {
	if !validAttemptID(attemptID) {
		return nil, nil, noMutation(fmt.Errorf("%w: invalid attempt identifier", ErrIdentityMismatch))
	}
	snapshot, err := s.readVerified()
	if err != nil {
		return nil, nil, err
	}
	detail, err := buildAttemptDetail(snapshot, attemptID)
	if err != nil {
		return nil, nil, err
	}
	return detail, buildVerification(s, snapshot), nil
}

// checkNoExecutionArtifacts inspects the experiment's execution-facing
// artifact directories and top-level layout for any evidence of Runner/Agent
// or external execution output. Any entry is treated as evidence requiring a
// HALTED refusal; malformed layout is corrupt evidence.
func checkNoExecutionArtifacts(apexDir, experimentID string) (bool, string, error) {
	root, err := experiment.ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return false, "", err
	}
	if err := ensureNoSymlinkComponents(root); err != nil {
		return false, "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, "", fmt.Errorf("%w: experiment root missing", ErrIncomplete)
		}
		return false, "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, "", fmt.Errorf("%w: experiment root is not a real directory", ErrCorrupt)
	}
	standard := map[string]bool{
		experiment.ManifestFileName:     true,
		experiment.ManifestHashFileName: true,
		experiment.StateDirName:         true,
		experiment.PlansDirName:         true,
		experiment.TrialsDirName:        true,
		experiment.PairsDirName:         true,
		experiment.AttemptsDirName:      true,
		experiment.ArtifactsDirName:     true,
		experiment.ReportsDirName:       true,
		ExecutionDirName:                true,
	}
	var evidence []string
	rootEntries, err := os.ReadDir(root)
	if err != nil {
		return false, "", fmt.Errorf("%w: cannot inspect experiment root: %v", ErrCorrupt, err)
	}
	for _, entry := range rootEntries {
		name := entry.Name()
		if !standard[name] {
			evidence = append(evidence, name)
		}
	}
	for _, rel := range []string{experiment.AttemptsDirName, experiment.ArtifactsDirName, experiment.ReportsDirName} {
		dir := filepath.Join(root, rel)
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false, "", fmt.Errorf("%w: execution artifact directory is not a real directory: %s", ErrCorrupt, rel)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false, "", fmt.Errorf("%w: cannot inspect %s: %v", ErrCorrupt, rel, err)
		}
		for _, entry := range entries {
			evidence = append(evidence, rel+"/"+entry.Name())
		}
	}
	if len(evidence) > 0 {
		sort.Strings(evidence)
		detail := "execution artifacts present: " + strings.Join(evidence, ", ")
		if len(detail) > MaxDetailBytes {
			detail = detail[:MaxDetailBytes]
		}
		return true, detail, nil
	}
	return false, "", nil
}

// commitRecoveryAbort journals the safe pre-Agent ABORTED transition for one
// non-terminal attempt whose state, ownership, and plan binding are provably
// consistent and whose execution artifact directories are empty.
func (s *Store) commitRecoveryAbort(snapshot *storeSnapshot, target AttemptExecutionState, detail string) error {
	state := snapshot.state
	tIdx := stateTrialIndex(state, target.TrialID)
	if tIdx < 0 {
		return noMutation(ErrCorrupt)
	}
	trial := state.Trials[tIdx]
	now := s.now(state.UpdatedAt)
	priorEvents, priorInvBytes, priorInvHashBytes, err := s.readPriorTransactionInputs(snapshot)
	if err != nil {
		return noMutation(err)
	}
	event := ExecutionEvent{
		Time:              now,
		Event:             TransactionTypeAttemptAborted,
		EntityType:        "attempt",
		EntityID:          target.AttemptID,
		TrialID:           target.TrialID,
		AttemptFrom:       string(target.State),
		AttemptTo:         string(AttemptAborted),
		FencingGeneration: state.Gate.FencingGeneration,
		Detail:            detail,
	}
	mutate := func(intended *ExecutionState) error {
		a := stateAttemptIndex(intended, target.AttemptID)
		t := stateTrialIndex(intended, target.TrialID)
		if a < 0 || t < 0 {
			return ErrCorrupt
		}
		intended.Attempts[a].State = AttemptAborted
		intended.Attempts[a].UpdatedAt = now
		switch target.State {
		case AttemptAdmitted:
			if state.Gate.Status != GateIdle || trial.CurrentAttemptID != "" {
				return ErrCorrupt
			}
			intended.Trials[t].UpdatedAt = now
		case AttemptClaimed:
			if state.Gate.Status != GateActive || state.Gate.AttemptID != target.AttemptID ||
				state.Gate.TrialID != target.TrialID || trial.State != TrialClaimed ||
				trial.CurrentAttemptID != target.AttemptID {
				return ErrCorrupt
			}
			intended.Gate.Status = GateIdle
			clearGateOwnership(&intended.Gate)
			intended.Gate.UpdatedAt = now
			intended.Trials[t].State = TrialRetryable
			intended.Trials[t].CurrentAttemptID = ""
			intended.Trials[t].UpdatedAt = now
		default:
			return ErrCorrupt
		}
		return nil
	}
	switch target.State {
	case AttemptAdmitted:
		event.TrialFrom = string(trial.State)
		event.TrialTo = string(trial.State)
		event.GateFrom = GateIdle
		event.GateTo = GateIdle
	case AttemptClaimed:
		event.TrialFrom = string(TrialClaimed)
		event.TrialTo = string(TrialRetryable)
		event.GateFrom = GateActive
		event.GateTo = GateIdle
	default:
		return noMutation(ErrCorrupt)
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

// commitRecoveryHalted journals a terminal HALTED transition that converts any
// admitted/claimed attempt to INDETERMINATE, preserves all evidence, and
// permanently refuses future retry.
func (s *Store) commitRecoveryHalted(snapshot *storeSnapshot, detail string) error {
	state := snapshot.state
	if state.Gate.Status != GateIdle && state.Gate.Status != GateActive {
		return noMutation(fmt.Errorf("%w: gate %s cannot transition to HALTED", ErrGateHalted, state.Gate.Status))
	}
	if len(detail) > MaxDetailBytes {
		detail = detail[:MaxDetailBytes]
	}
	now := s.now(state.UpdatedAt)
	priorEvents, priorInvBytes, priorInvHashBytes, err := s.readPriorTransactionInputs(snapshot)
	if err != nil {
		return noMutation(err)
	}
	event := ExecutionEvent{
		Time:              now,
		Event:             TransactionTypeRecoveryHalted,
		EntityType:        "store",
		EntityID:          state.StoreID,
		GateFrom:          state.Gate.Status,
		GateTo:            GateHalted,
		FencingGeneration: state.Gate.FencingGeneration,
		Detail:            detail,
	}
	mutate := func(intended *ExecutionState) error {
		intended.Gate.Status = GateHalted
		clearGateOwnership(&intended.Gate)
		intended.Gate.UpdatedAt = now
		for i := range intended.Attempts {
			if intended.Attempts[i].State == AttemptAdmitted || intended.Attempts[i].State == AttemptClaimed {
				intended.Attempts[i].State = AttemptIndeterminate
				intended.Attempts[i].UpdatedAt = now
			}
		}
		for i := range intended.Trials {
			if intended.Trials[i].State == TrialClaimed || intended.Trials[i].State == TrialRetryable {
				intended.Trials[i].State = TrialIndeterminate
				intended.Trials[i].CurrentAttemptID = ""
				intended.Trials[i].UpdatedAt = now
			}
		}
		return nil
	}
	journal, err := s.buildJournal(journalBuild{
		transactionType:        TransactionTypeRecoveryHalted,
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

// Recover is the only mutating recovery entry point. It rolls forward any
// valid pending transaction journal, then performs safe pre-Agent recovery
// (committing ABORTED with gate IDLE) only when store consistency, plan
// binding, and absence of execution artifacts are all proven. Otherwise it
// commits terminal INDETERMINATE/HALTED while preserving evidence and refuses
// retry. Corrupt evidence, held execution locks, or pending/incomplete
// metadata never cause silent mutation.
func (s *Store) Recover() (*RecoveryResult, error) {
	if s == nil {
		return nil, noMutation(ErrIdentityMismatch)
	}
	info, err := os.Lstat(s.Root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, noMutation(fmt.Errorf("%w: execution store does not exist", ErrNotFound))
		}
		return nil, noMutation(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, noMutation(fmt.Errorf("%w: execution root must be a real directory", ErrCorrupt))
	}
	// Lock order for gate-aware recovery is always execution.lock then
	// transaction.lock. A live execution owner keeps execution.lock held, so
	// recovery fails closed without waiting or stealing ownership.
	gateLock, err := s.acquireStoreGateLock()
	if err != nil {
		if errors.Is(err, ErrLocked) || errors.Is(err, ErrGateActive) {
			return nil, noMutation(fmt.Errorf("execution gate lock is held; recovery made no changes: %w", err))
		}
		return nil, noMutation(err)
	}
	defer func() { _ = gateLock.Release() }()
	txnLock, err := s.acquireStoreTransactionLock()
	if err != nil {
		return nil, noMutation(err)
	}
	defer func() { _ = txnLock.Release() }()

	mutated := false
	rolledType := ""
	journalPresent, err := pathExists(pendingJournalPath(s.Root))
	if err != nil {
		return nil, noMutation(err)
	}
	if journalPresent {
		journal, err := readJournalFile(s.Root, s.ExperimentID)
		if err != nil {
			return nil, noMutation(fmt.Errorf("%w: cannot validate pending execution transaction journal: %v", ErrCorrupt, err))
		}
		if err := recoverJournal(s.Root, journal); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRecoveryIncomplete, err)
		}
		rolledType = journal.TransactionType
		mutated = true
	}

	// Distinguish a pristine/uninitialized layout from a layout containing
	// orphaned temporary or unknown artifacts before artifact validation.
	bootstrapped, err := storeBootstrapped(s.Root)
	if err != nil {
		if mutated {
			return nil, fmt.Errorf("validate execution store after journal roll-forward: %w", err)
		}
		return nil, noMutation(err)
	}
	if !bootstrapped {
		if mutated {
			return nil, fmt.Errorf("%w: execution store is not initialized after journal roll-forward", ErrIncomplete)
		}
		return nil, noMutation(fmt.Errorf("%w: execution store is not initialized", ErrIncomplete))
	}
	snapshot, err := validateStoreArtifacts(s.Root, s.ExperimentID)
	if err != nil {
		if mutated {
			return nil, fmt.Errorf("%w: validate execution store after journal roll-forward: %w", ErrRecoveryIncomplete, err)
		}
		return nil, noMutation(err)
	}
	state := snapshot.state
	result := &RecoveryResult{
		ExperimentID:      s.ExperimentID,
		GateStatus:        state.Gate.Status,
		FencingGeneration: state.Gate.FencingGeneration,
	}
	haltedResult := func(detail string) (*RecoveryResult, error) {
		result.Outcome = RecoveryOutcomeIndeterminate
		result.Mutated = mutated
		result.GateStatus = GateHalted
		result.FencingGeneration = state.Gate.FencingGeneration
		result.Detail = detail
		err := fmt.Errorf("%w: %s", ErrRecoveryIndeterminate, detail)
		if !mutated {
			err = fmt.Errorf("%w: %w", ErrNoMutation, err)
		}
		return result, err
	}
	if state.Gate.Status == GateHalted {
		return haltedResult("gate is HALTED; retry is permanently refused")
	}

	consistencyErr := validateStoreConsistency(snapshot)
	bindingErr := validateStoreBinding(s.ApexDir, s.ExperimentID, snapshot)
	evidence, evidenceDetail, evidenceErr := checkNoExecutionArtifacts(s.ApexDir, s.ExperimentID)
	if evidenceErr != nil {
		if mutated {
			return nil, evidenceErr
		}
		return nil, noMutation(evidenceErr)
	}
	var nonTerminal []AttemptExecutionState
	for _, attempt := range state.Attempts {
		if attempt.State == AttemptAdmitted || attempt.State == AttemptClaimed {
			nonTerminal = append(nonTerminal, attempt)
		}
	}
	safe := consistencyErr == nil && bindingErr == nil && !evidence
	if safe && len(nonTerminal) == 0 {
		result.Outcome = RecoveryOutcomeClean
		result.Mutated = mutated
		result.Detail = "execution metadata is consistent; no recovery mutation needed"
		if rolledType == TransactionTypeAttemptAborted {
			result.Outcome = RecoveryOutcomeAborted
			result.Detail = "recovered committed ABORTED execution transaction"
		}
		return result, nil
	}
	if safe && len(nonTerminal) == 1 {
		target := nonTerminal[0]
		detail := "safe pre-Agent recovery: no execution artifacts present"
		if err := s.commitRecoveryAbort(snapshot, target, detail); err != nil {
			if errors.Is(err, ErrNoMutation) {
				return nil, err
			}
			return nil, fmt.Errorf("%w: commit safe ABORTED recovery: %w", ErrRecoveryIncomplete, err)
		}
		mutated = true
		result.Outcome = RecoveryOutcomeAborted
		result.Mutated = true
		result.GateStatus = GateIdle
		result.FencingGeneration = state.Gate.FencingGeneration
		result.Detail = fmt.Sprintf("attempt %s safely recovered as ABORTED before Agent execution", target.AttemptID)
		return result, nil
	}

	parts := make([]string, 0, 4)
	if consistencyErr != nil {
		parts = append(parts, "state/ownership consistency check failed: "+consistencyErr.Error())
	}
	if bindingErr != nil {
		parts = append(parts, "plan binding check failed: "+bindingErr.Error())
	}
	if evidence {
		parts = append(parts, evidenceDetail)
	}
	if len(nonTerminal) != 1 {
		parts = append(parts, fmt.Sprintf("%d non-terminal attempts present", len(nonTerminal)))
	}
	detail := detailString(parts...)
	if detail == "" {
		detail = "unsafe recovery conditions; refusing retry"
	}
	if err := s.commitRecoveryHalted(snapshot, detail); err != nil {
		if errors.Is(err, ErrNoMutation) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: commit INDETERMINATE/HALTED recovery: %w", ErrRecoveryIncomplete, err)
	}
	mutated = true
	result.Outcome = RecoveryOutcomeIndeterminate
	result.Mutated = true
	result.GateStatus = GateHalted
	result.FencingGeneration = state.Gate.FencingGeneration
	result.Detail = detail
	return result, fmt.Errorf("%w: %s", ErrRecoveryIndeterminate, detail)
}
