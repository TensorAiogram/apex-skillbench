package execution

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

const helperEnv = "APEX_EXECUTION_HELPER"

type injectedFault struct{ message string }

func (e injectedFault) Error() string { return e.message }

func setupExperiment(t *testing.T) (string, string, *experiment.TrialPlanSet) {
	t.Helper()
	apexDir := filepath.Join(t.TempDir(), ".apex")
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "benchmarks", "examples", "experiment-planning", "experiment.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	e, err := experiment.ParseYAML(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := experiment.Validate(e); err != nil {
		t.Fatal(err)
	}
	if err := e.FillFingerprints(); err != nil {
		t.Fatal(err)
	}
	plans, pairs, err := experiment.Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := experiment.WriteManifest(apexDir, e); err != nil {
		t.Fatal(err)
	}
	if err := experiment.WritePlanningSet(apexDir, e.ID, plans, pairs); err != nil {
		t.Fatal(err)
	}
	if _, err := experiment.Activate(apexDir, e.ID, time.Now().UTC().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	return apexDir, e.ID, plans
}

func testStore(t *testing.T, apexDir, experimentID string) *Store {
	t.Helper()
	store, err := Open(apexDir, experimentID)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	var n int64
	store.Now = func() time.Time {
		n++
		return base.Add(time.Duration(n) * time.Second)
	}
	return store
}

func admit(t *testing.T, store *Store, trialID string) *AttemptAdmission {
	t.Helper()
	a, err := store.Admit(trialID)
	if err != nil {
		t.Fatalf("Admit(%s): %v", trialID, err)
	}
	return a
}

func attemptState(t *testing.T, s *ExecutionState, id string) AttemptExecutionState {
	t.Helper()
	i := stateAttemptIndex(s, id)
	if i < 0 {
		t.Fatalf("missing Attempt %s", id)
	}
	return s.Attempts[i]
}

func snapshotTree(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			out[p] = nil
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = b
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertTreeEqual(t *testing.T, a, b map[string][]byte) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("tree entry count changed: before %d after %d", len(a), len(b))
	}
	for p, old := range a {
		got, ok := b[p]
		if !ok || !bytes.Equal(old, got) {
			t.Fatalf("tree entry changed: %s", p)
		}
	}
}

func TestPureStateMachineTransitionTables(t *testing.T) {
	attempts := []AttemptState{AttemptAdmitted, AttemptClaimed, AttemptAborted, AttemptIndeterminate}
	legalAttempts := map[AttemptState]map[AttemptState]bool{
		AttemptAdmitted: {AttemptClaimed: true, AttemptAborted: true, AttemptIndeterminate: true},
		AttemptClaimed:  {AttemptAborted: true, AttemptIndeterminate: true},
	}
	for _, from := range attempts {
		if !ValidAttemptState(from) {
			t.Errorf("invalid Attempt state %q", from)
		}
		for _, to := range attempts {
			if got, want := ValidAttemptTransition(from, to), legalAttempts[from][to]; got != want {
				t.Errorf("Attempt transition %s -> %s = %v, want %v", from, to, got, want)
			}
		}
	}
	if ValidAttemptState("PREPARING") {
		t.Fatal("future Attempt state is accepted")
	}

	trials := []TrialState{TrialPending, TrialClaimed, TrialRetryable, TrialIndeterminate}
	legalTrials := map[TrialState]map[TrialState]bool{
		TrialPending:   {TrialClaimed: true},
		TrialClaimed:   {TrialRetryable: true, TrialIndeterminate: true},
		TrialRetryable: {TrialClaimed: true, TrialIndeterminate: true},
	}
	for _, from := range trials {
		if !ValidTrialState(from) {
			t.Errorf("invalid Trial state %q", from)
		}
		for _, to := range trials {
			if got, want := ValidTrialTransition(from, to), legalTrials[from][to]; got != want {
				t.Errorf("Trial transition %s -> %s = %v, want %v", from, to, got, want)
			}
		}
	}
	if ValidTrialState("COMPLETED") {
		t.Fatal("future Trial state is accepted")
	}
	for from, tos := range map[GateStatus][]GateStatus{
		GateIdle:   {GateActive, GateHalted},
		GateActive: {GateIdle, GateHalted},
		GateHalted: nil,
	} {
		for _, to := range []GateStatus{GateIdle, GateActive, GateHalted} {
			want := false
			for _, allowed := range tos {
				want = want || to == allowed
			}
			if got := ValidGateTransition(from, to); got != want {
				t.Errorf("gate transition %s -> %s = %v, want %v", from, to, got, want)
			}
		}
	}
}

func TestAdmitClaimAbortRetryAndIndeterminateLifecycle(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	trialID := plans.Trials[0].TrialID
	first := admit(t, store, trialID)
	if first.AttemptNumber != 1 || first.TrialID != trialID || first.PairID != plans.Trials[0].PairID {
		t.Fatalf("unexpected first admission: %+v", first)
	}
	if err := first.Validate(); err != nil {
		t.Fatal(err)
	}
	beforeAdmission, err := os.ReadFile(filepath.Join(store.Root, AttemptsDirName, first.AttemptID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	beforeSidecar, err := os.ReadFile(filepath.Join(store.Root, AttemptsDirName, first.AttemptID+".sha256"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(plans.Trials[1].TrialID); !errors.Is(err, ErrInvalidTransition) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("concurrent non-terminal admission error = %v", err)
	}
	owner, err := store.Claim(first.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	if owner.FencingGeneration != 1 || owner.OwnerToken == "" || owner.SessionID == "" {
		t.Fatalf("invalid ownership: %+v", owner)
	}
	if _, err := store.Claim(first.AttemptID); !errors.Is(err, ErrGateActive) || !errors.Is(err, ErrLocked) {
		t.Fatalf("second claim error = %v", err)
	}
	if err := owner.Abort("safe pre-agent abort"); err != nil {
		t.Fatal(err)
	}
	inspection, err := store.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if inspection.State.Gate.Status != GateIdle || inspection.State.Gate.FencingGeneration != 1 ||
		attemptState(t, inspection.State, first.AttemptID).State != AttemptAborted ||
		inspection.State.Trials[0].State != TrialRetryable {
		t.Fatalf("unexpected post-abort state: %+v", inspection.State)
	}
	second := admit(t, store, trialID)
	if second.AttemptID == first.AttemptID || second.AttemptNumber != 2 {
		t.Fatalf("retry reused identity: first=%+v second=%+v", first, second)
	}
	afterAdmission, err := os.ReadFile(filepath.Join(store.Root, AttemptsDirName, first.AttemptID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	afterSidecar, err := os.ReadFile(filepath.Join(store.Root, AttemptsDirName, first.AttemptID+".sha256"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeAdmission, afterAdmission) || !bytes.Equal(beforeSidecar, afterSidecar) {
		t.Fatal("retry changed immutable prior admission")
	}
	owner2, err := store.Claim(second.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	if owner2.FencingGeneration != 2 || owner2.OwnerToken == owner.OwnerToken || owner2.SessionID == owner.SessionID {
		t.Fatalf("fencing/token not renewed: old=%+v new=%+v", owner, owner2)
	}
	if err := owner2.MarkIndeterminate("classification uncertain"); err != nil {
		t.Fatal(err)
	}
	inspection, err = store.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if inspection.State.Gate.Status != GateHalted || inspection.State.Gate.FencingGeneration != 2 ||
		attemptState(t, inspection.State, second.AttemptID).State != AttemptIndeterminate ||
		inspection.State.Trials[0].State != TrialIndeterminate {
		t.Fatalf("unexpected halted state: %+v", inspection.State)
	}
	if _, err := store.Admit(trialID); !errors.Is(err, ErrGateHalted) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("admit after HALTED error = %v", err)
	}
	result, err := store.Recover()
	if result == nil || result.Mutated || !errors.Is(err, ErrRecoveryIndeterminate) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("recover already halted result=%+v err=%v", result, err)
	}
	if _, err := store.Verify(); err != nil {
		t.Fatalf("verify halted store: %v", err)
	}
}

func TestAdmittedAbortAndIndeterminateTransitions(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	trialID := plans.Trials[0].TrialID
	first := admit(t, store, trialID)
	if err := store.Abort(first.AttemptID, "before claim"); err != nil {
		t.Fatal(err)
	}
	inspection, err := store.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if inspection.State.Gate.Status != GateIdle || attemptState(t, inspection.State, first.AttemptID).State != AttemptAborted || inspection.State.Trials[0].State != TrialPending {
		t.Fatalf("admitted abort state: %+v", inspection.State)
	}
	second := admit(t, store, trialID)
	if second.AttemptNumber != 2 {
		t.Fatalf("Attempt number = %d", second.AttemptNumber)
	}
	if err := store.MarkIndeterminate(second.AttemptID, "pre-claim ambiguity"); err != nil {
		t.Fatal(err)
	}
	inspection, err = store.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if inspection.State.Gate.Status != GateHalted || attemptState(t, inspection.State, second.AttemptID).State != AttemptIndeterminate {
		t.Fatalf("admitted indeterminate state: %+v", inspection.State)
	}
}

func TestSafeRecoveryAdmittedAndClaimedIsIdempotent(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	trialID := plans.Trials[0].TrialID
	first := admit(t, store, trialID)
	result, err := store.Recover()
	if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted || !result.Mutated {
		t.Fatalf("recover admitted result=%+v err=%v", result, err)
	}
	result, err = store.Recover()
	if err != nil || result == nil || result.Outcome != RecoveryOutcomeClean || result.Mutated {
		t.Fatalf("repeat recover result=%+v err=%v", result, err)
	}
	second := admit(t, store, trialID)
	owner, err := store.Claim(second.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Release(); err != nil {
		t.Fatal(err)
	}
	result, err = store.Recover()
	if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted || !result.Mutated {
		t.Fatalf("recover claimed result=%+v err=%v", result, err)
	}
	inspection, err := store.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if inspection.State.Gate.Status != GateIdle || inspection.State.Gate.FencingGeneration != owner.FencingGeneration ||
		attemptState(t, inspection.State, first.AttemptID).State != AttemptAborted ||
		attemptState(t, inspection.State, second.AttemptID).State != AttemptAborted ||
		inspection.State.Trials[0].State != TrialRetryable {
		t.Fatalf("recovered state: %+v", inspection.State)
	}
}

func TestRecoveryHaltsOnPlanMismatchAndExecutionEvidence(t *testing.T) {
	t.Run("plan mismatch", func(t *testing.T) {
		apex, experimentID, plans := setupExperiment(t)
		store := testStore(t, apex, experimentID)
		admit(t, store, plans.Trials[0].TrialID)
		expRoot, _ := experiment.ExperimentRoot(apex, experimentID)
		planPath := filepath.Join(expRoot, experiment.PlansDirName, experiment.TrialsPlanFileName)
		original, err := os.ReadFile(planPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(planPath, append(original, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		result, err := store.Recover()
		if !errors.Is(err, ErrRecoveryIndeterminate) || result == nil || !result.Mutated || result.Outcome != RecoveryOutcomeIndeterminate {
			t.Fatalf("plan mismatch recovery result=%+v err=%v", result, err)
		}
		if err := os.WriteFile(planPath, original, 0o644); err != nil {
			t.Fatal(err)
		}
		verification, err := store.Verify()
		if err != nil || verification.GateStatus != GateHalted {
			t.Fatalf("halted verification=%+v err=%v", verification, err)
		}
	})
	t.Run("execution artifacts", func(t *testing.T) {
		apex, experimentID, plans := setupExperiment(t)
		store := testStore(t, apex, experimentID)
		admit(t, store, plans.Trials[0].TrialID)
		expRoot, _ := experiment.ExperimentRoot(apex, experimentID)
		evidence := filepath.Join(expRoot, experiment.ArtifactsDirName, "partial-run.log")
		if err := os.WriteFile(evidence, []byte("preserve me\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		result, err := store.Recover()
		if !errors.Is(err, ErrRecoveryIndeterminate) || result == nil || !result.Mutated || result.GateStatus != GateHalted {
			t.Fatalf("artifact recovery result=%+v err=%v", result, err)
		}
		if data, err := os.ReadFile(evidence); err != nil || string(data) != "preserve me\n" {
			t.Fatalf("evidence changed: %q err=%v", data, err)
		}
	})
}

func TestCorruptEvidenceFailsClosedWithoutMutation(t *testing.T) {
	cases := []struct {
		name   string
		change func(*testing.T, string)
	}{
		{"state bytes", func(t *testing.T, root string) {
			p := filepath.Join(root, StateDirName, StateFileName)
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			b[len(b)/2] ^= 0xff
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"inventory sidecar", func(t *testing.T, root string) {
			p := filepath.Join(root, InventoryHashFileName)
			if err := os.WriteFile(p, []byte(strings.Repeat("0", 64)+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"unknown file", func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "unknown.bin"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"unowned temp", func(t *testing.T, root string) {
			p := filepath.Join(root, StateDirName, ".apex-txn-deadbeefdeadbeef-0.tmp")
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"unexpected directory", func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, "extra"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing sidecar", func(t *testing.T, root string) {
			entries, err := os.ReadDir(filepath.Join(root, AttemptsDirName))
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasSuffix(entry.Name(), ".sha256") {
					if err := os.Remove(filepath.Join(root, AttemptsDirName, entry.Name())); err != nil {
						t.Fatal(err)
					}
					return
				}
			}
			t.Fatal("admission sidecar missing from fixture")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apex, experimentID, plans := setupExperiment(t)
			store := testStore(t, apex, experimentID)
			admit(t, store, plans.Trials[0].TrialID)
			tc.change(t, store.Root)
			before := snapshotTree(t, store.Root)
			result, err := store.Recover()
			if result != nil || !errors.Is(err, ErrNoMutation) || (!errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrIncomplete)) {
				t.Fatalf("recovery result=%+v err=%v", result, err)
			}
			assertTreeEqual(t, before, snapshotTree(t, store.Root))
			if _, err := store.Verify(); !errors.Is(err, ErrNoMutation) {
				t.Fatalf("verify corrupted store error = %v", err)
			}
		})
	}
}

func TestReadOnlyViewsAreByteIdentical(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	admission := admit(t, store, plans.Trials[0].TrialID)
	owner, err := store.Claim(admission.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Release() }()
	before := snapshotTree(t, store.Root)
	if _, err := store.ListAttempts(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ShowAttempt(admission.AttemptID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.VerifyAttempt(admission.AttemptID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Verify(); err != nil {
		t.Fatal(err)
	}
	result, err := store.Recover()
	if result != nil || !errors.Is(err, ErrGateActive) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("recover with live owner result=%+v err=%v", result, err)
	}
	assertTreeEqual(t, before, snapshotTree(t, store.Root))
}

func TestAdmissionRejectsUnknownTrialAndIncompletePlanningWithoutStore(t *testing.T) {
	apex, experimentID, _ := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	if _, err := store.Admit("missing-trial"); !errors.Is(err, ErrNoMutation) || !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown Trial error = %v", err)
	}
	if _, err := os.Lstat(store.Root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown Trial created store: %v", err)
	}
}

func TestAdmissionIdentityBindingAndStrictPlan(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	admission := admit(t, store, plans.Trials[0].TrialID)
	detail, err := store.ShowAttempt(admission.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mustJSON(t, &detail.Admission.TrialPlan), mustJSON(t, &plans.Trials[0])) {
		t.Fatal("immutable admission did not copy exact planned Trial")
	}
	if _, err := store.ShowAttempt("../escape"); !errors.Is(err, ErrIdentityMismatch) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("path traversal Attempt ID error = %v", err)
	}
	if _, err := store.ShowAttempt("attempt-0000000000000000"); !errors.Is(err, ErrNotFound) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("unknown Attempt error = %v", err)
	}
	path := filepath.Join(store.Root, AttemptsDirName, admission.AttemptID+".json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-2] ^= 0x01
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Verify(); !errors.Is(err, ErrCorrupt) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("modified admission accepted: %v", err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := marshalJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestJournalFaultBoundariesAndIdempotentRecovery(t *testing.T) {
	points := []string{
		"journal:before_write", "journal:before_rename", "journal:after_write",
		"txn:temp_partial:journal", "txn:temp_written:journal", "txn:temp_synced:journal",
		"event:before_write", "event:partial", "event:written", "event:after_write",
		"cleanup:before", "cleanup:after", "final:before_verify", "final:after_verify",
		"journal:before_remove", "journal:after_remove",
	}
	for _, point := range points {
		t.Run(point, func(t *testing.T) {
			apex, experimentID, plans := setupExperiment(t)
			store := testStore(t, apex, experimentID)
			triggered := false
			transactionFaultHook = func(actual string) error {
				if !triggered && (actual == point || strings.HasPrefix(point, "txn:temp_") && strings.HasPrefix(actual, point[:strings.LastIndex(point, ":")+1])) {
					triggered = true
					return injectedFault{"fault at " + actual}
				}
				return nil
			}
			_, admitErr := store.Admit(plans.Trials[0].TrialID)
			transactionFaultHook = nil
			if !triggered {
				t.Fatalf("fault point not reached: %s", point)
			}
			if point == "journal:after_remove" {
				if admitErr == nil {
					t.Fatal("after-remove injection did not surface")
				}
				if _, err := store.Verify(); err != nil {
					t.Fatalf("committed transaction invalid: %v", err)
				}
				result, err := store.Recover()
				if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted {
					t.Fatalf("recover committed admission: %+v %v", result, err)
				}
				return
			}
			if admitErr == nil {
				t.Fatalf("fault did not interrupt at %s", point)
			}
			if point == "journal:before_write" {
				if _, err := store.Admit(plans.Trials[0].TrialID); err != nil {
					t.Fatalf("bootstrap retry: %v", err)
				}
				return
			}
			if strings.HasPrefix(point, "journal:before_rename") || strings.HasPrefix(point, "txn:temp_") {
				before := snapshotTree(t, store.Root)
				result, err := store.Recover()
				if result != nil || !errors.Is(err, ErrNoMutation) {
					t.Fatalf("orphan temp recovery: %+v %v", result, err)
				}
				assertTreeEqual(t, before, snapshotTree(t, store.Root))
				return
			}
			result, err := store.Recover()
			if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted || !result.Mutated {
				t.Fatalf("recover point %s: %+v %v", point, result, err)
			}
			result, err = store.Recover()
			if err != nil || result == nil || result.Outcome != RecoveryOutcomeClean || result.Mutated {
				t.Fatalf("repeat recovery point %s: %+v %v", point, result, err)
			}
		})
	}
}

func TestInterruptedRecoveryRetainsJournalAndReportsAmbiguousMutation(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	transactionFaultHook = func(point string) error {
		if point == "journal:after_write" {
			return injectedFault{"stop after journal"}
		}
		return nil
	}
	if _, err := store.Admit(plans.Trials[0].TrialID); err == nil {
		t.Fatal("expected interrupted admission")
	}
	transactionFaultHook = nil
	faulted := false
	transactionFaultHook = func(point string) error {
		if !faulted && strings.HasPrefix(point, "op:after:") {
			faulted = true
			return injectedFault{"stop recovery apply"}
		}
		return nil
	}
	result, err := store.Recover()
	transactionFaultHook = nil
	if !faulted || result != nil || !errors.Is(err, ErrRecoveryIncomplete) || errors.Is(err, ErrNoMutation) {
		t.Fatalf("interrupted recovery result=%+v err=%v", result, err)
	}
	if _, err := os.Stat(filepath.Join(store.Root, StateDirName, TransactionFileName)); err != nil {
		t.Fatalf("journal not preserved: %v", err)
	}
	result, err = store.Recover()
	if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted {
		t.Fatalf("retry recovery: %+v %v", result, err)
	}
}

func TestOwnershipRejectsStaleTokenSessionAndFencing(t *testing.T) {
	for _, field := range []string{"token", "session", "fencing"} {
		t.Run(field, func(t *testing.T) {
			apex, experimentID, plans := setupExperiment(t)
			store := testStore(t, apex, experimentID)
			admission := admit(t, store, plans.Trials[0].TrialID)
			owner, err := store.Claim(admission.AttemptID)
			if err != nil {
				t.Fatal(err)
			}
			stale := *owner
			switch field {
			case "token":
				stale.OwnerToken = "owner-" + strings.Repeat("0", 64)
			case "session":
				stale.SessionID = "session-" + strings.Repeat("0", 32)
			case "fencing":
				stale.FencingGeneration--
			}
			if err := stale.Abort("stale owner"); !errors.Is(err, ErrOwnershipMismatch) || !errors.Is(err, ErrNoMutation) {
				t.Fatalf("stale %s accepted: %v", field, err)
			}
			inspection, err := store.Inspect()
			if err != nil {
				t.Fatal(err)
			}
			if inspection.State.Gate.Status != GateActive || attemptState(t, inspection.State, admission.AttemptID).State != AttemptClaimed {
				t.Fatalf("stale owner altered state: %+v", inspection.State)
			}
			result, err := store.Recover()
			if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted {
				t.Fatalf("safe recovery: %+v %v", result, err)
			}
		})
	}
}

func TestControlLockValidationAndMissingLockNoRecreation(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	admit(t, store, plans.Trials[0].TrialID)
	lockPath := filepath.Join(store.Root, ExecutionLockFileName)
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(plans.Trials[1].TrialID); !errors.Is(err, ErrIncomplete) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("admit missing lock: %v", err)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing lock recreated: %v", err)
	}
	if err := os.Mkdir(lockPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Recover(); !errors.Is(err, ErrCorrupt) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("directory lock accepted: %v", err)
	}
}

func TestExecutionStoreTotalSizeLimit(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	admit(t, store, plans.Trials[0].TrialID)
	p := filepath.Join(store.Root, "zz-size-probe")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxTotalStoreBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Verify(); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "total size limit") {
		t.Fatalf("size limit error = %v", err)
	}
}

func TestExecutionHelperProcess(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		return
	}
	store, err := Open(os.Getenv("APEX_EXEC_APEX"), os.Getenv("APEX_EXEC_EXPERIMENT"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(11)
	}
	owner, err := store.Claim(os.Getenv("APEX_EXEC_ATTEMPT"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(12)
	}
	_, _ = fmt.Fprintln(os.Stdout, "READY")
	_, _ = io.Copy(io.Discard, os.Stdin)
	_ = owner.Release()
	os.Exit(0)
}

func TestChildProcessLockContentionCrashAndRecovery(t *testing.T) {
	apex, experimentID, plans := setupExperiment(t)
	store := testStore(t, apex, experimentID)
	admission := admit(t, store, plans.Trials[0].TrialID)
	cmd := exec.Command(os.Args[0], "-test.run=^TestExecutionHelperProcess$")
	cmd.Env = append(os.Environ(), helperEnv+"=1", "APEX_EXEC_APEX="+apex,
		"APEX_EXEC_EXPERIMENT="+experimentID, "APEX_EXEC_ATTEMPT="+admission.AttemptID)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready := make([]byte, len("READY\n"))
	if _, err := io.ReadFull(stdout, ready); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper failed: %v %s", err, stderr.String())
	}
	if _, err := store.Claim(admission.AttemptID); !errors.Is(err, ErrGateActive) || !errors.Is(err, ErrLocked) {
		t.Fatalf("claim during child: %v", err)
	}
	before := snapshotTree(t, store.Root)
	if result, err := store.Recover(); result != nil || !errors.Is(err, ErrGateActive) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("recover during child: %+v %v", result, err)
	}
	assertTreeEqual(t, before, snapshotTree(t, store.Root))
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = stdin.Close()
	_ = cmd.Wait()
	if _, err := store.Claim(admission.AttemptID); !errors.Is(err, ErrGateActive) || !errors.Is(err, ErrNoMutation) {
		t.Fatalf("claim after crash: %v", err)
	}
	result, err := store.Recover()
	if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted {
		t.Fatalf("recover after child crash: %+v %v", result, err)
	}
}

func TestNoRunnerOrExecutionEntryPoints(t *testing.T) {
	typ := fmt.Sprintf("%T", (*Store)(nil))
	if strings.Contains(strings.ToLower(typ), "runner") {
		t.Fatalf("unexpected Runner binding: %s", typ)
	}
	forbidden := map[string]bool{"Run": true, "Execute": true, "Start": true, "Retry": true, "ForceUnlock": true, "MarkStopped": true}
	methods := reflectTypeMethods((*Store)(nil))
	for _, method := range methods {
		if forbidden[method] {
			t.Fatalf("forbidden public method %s", method)
		}
	}
}

func reflectTypeMethods(v any) []string {
	t := reflect.TypeOf(v)
	methods := make([]string, t.NumMethod())
	for i := range methods {
		methods[i] = t.Method(i).Name
	}
	return methods
}

func TestFaultedClaimAbortAndIndeterminateTransactions(t *testing.T) {
	t.Run("claim roll-forward then safe abort", func(t *testing.T) {
		apex, experimentID, plans := setupExperiment(t)
		store := testStore(t, apex, experimentID)
		admission := admit(t, store, plans.Trials[0].TrialID)
		transactionFaultHook = func(point string) error {
			if point == "journal:after_write" {
				return injectedFault{"claim interrupted"}
			}
			return nil
		}
		if _, err := store.Claim(admission.AttemptID); err == nil {
			t.Fatal("Claim fault not injected")
		}
		transactionFaultHook = nil
		result, err := store.Recover()
		if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted {
			t.Fatalf("claim recovery: %+v %v", result, err)
		}
		inspection, err := store.Inspect()
		if err != nil {
			t.Fatal(err)
		}
		if inspection.State.Gate.FencingGeneration != 1 || attemptState(t, inspection.State, admission.AttemptID).State != AttemptAborted {
			t.Fatalf("recovered claim state: %+v", inspection.State)
		}
	})
	t.Run("abort partial apply rolls forward", func(t *testing.T) {
		apex, experimentID, plans := setupExperiment(t)
		store := testStore(t, apex, experimentID)
		admission := admit(t, store, plans.Trials[0].TrialID)
		owner, err := store.Claim(admission.AttemptID)
		if err != nil {
			t.Fatal(err)
		}
		transactionFaultHook = func(point string) error {
			if strings.HasPrefix(point, "op:after:") {
				return injectedFault{"abort interrupted"}
			}
			return nil
		}
		if err := owner.Abort("fault test"); err == nil {
			t.Fatal("Abort fault not injected")
		}
		transactionFaultHook = nil
		result, err := store.Recover()
		if err != nil || result == nil || result.Outcome != RecoveryOutcomeAborted {
			t.Fatalf("abort recovery: %+v %v", result, err)
		}
		inspection, err := store.Inspect()
		if err != nil {
			t.Fatal(err)
		}
		if inspection.State.Gate.Status != GateIdle || attemptState(t, inspection.State, admission.AttemptID).State != AttemptAborted {
			t.Fatalf("recovered abort state: %+v", inspection.State)
		}
	})
	t.Run("indeterminate journal remains terminal", func(t *testing.T) {
		apex, experimentID, plans := setupExperiment(t)
		store := testStore(t, apex, experimentID)
		admission := admit(t, store, plans.Trials[0].TrialID)
		owner, err := store.Claim(admission.AttemptID)
		if err != nil {
			t.Fatal(err)
		}
		transactionFaultHook = func(point string) error {
			if point == "journal:after_write" {
				return injectedFault{"indeterminate interrupted"}
			}
			return nil
		}
		if err := owner.MarkIndeterminate("fault test"); err == nil {
			t.Fatal("MarkIndeterminate fault not injected")
		}
		transactionFaultHook = nil
		result, err := store.Recover()
		if !errors.Is(err, ErrRecoveryIndeterminate) || result == nil || !result.Mutated || result.GateStatus != GateHalted {
			t.Fatalf("indeterminate recovery: %+v %v", result, err)
		}
	})
	t.Run("recovery halt interrupted then roll-forward", func(t *testing.T) {
		apex, experimentID, plans := setupExperiment(t)
		store := testStore(t, apex, experimentID)
		admit(t, store, plans.Trials[0].TrialID)
		expRoot, _ := experiment.ExperimentRoot(apex, experimentID)
		if err := os.WriteFile(filepath.Join(expRoot, experiment.ArtifactsDirName, "evidence"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		transactionFaultHook = func(point string) error {
			if point == "journal:after_write" {
				return injectedFault{"halt interrupted"}
			}
			return nil
		}
		if _, err := store.Recover(); !errors.Is(err, ErrRecoveryIncomplete) {
			t.Fatalf("first recovery error = %v", err)
		}
		transactionFaultHook = nil
		result, err := store.Recover()
		if !errors.Is(err, ErrRecoveryIndeterminate) || result == nil || !result.Mutated || result.GateStatus != GateHalted {
			t.Fatalf("halt roll-forward: %+v %v", result, err)
		}
	})
}
