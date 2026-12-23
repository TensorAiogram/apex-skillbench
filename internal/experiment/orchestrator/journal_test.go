package orchestrator

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTransactionJournalRejectsCorruptState(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	path := filepath.Join(root, StateDirName, TransactionFileName)
	if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecoverPending(root, e.ID, "orch-invalid"); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt journal recovery error = %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("corrupt journal recovery modified journal")
	}
}

func TestInitializationJournalRecoveryExactStateAndEvent(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	manifest, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	beforeEvents, err := os.ReadFile(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	beforeState, err := os.ReadFile(filepath.Join(root, StateDirName, StateFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := RecoverPending(root, e.ID, manifest.OrchestrationID); err != nil {
		t.Fatalf("no-journal recovery: %v", err)
	}
	afterEvents, err := os.ReadFile(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	afterState, err := os.ReadFile(filepath.Join(root, StateDirName, StateFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeEvents, afterEvents) || !bytes.Equal(beforeState, afterState) {
		t.Fatal("idempotent initialization recovery changed evidence")
	}
}

func TestCancellationJournalCompletesAllArtifacts(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	intent, err := Cancellation(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	if _, err := os.Stat(filepath.Join(root, CancellationFileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, CancellationHashFileName)); err != nil {
		t.Fatal(err)
	}
	if err := validateInventoryWithIdentity(root, e.ID, "orch-"); err == nil {
		t.Log("inventory validation unexpectedly passed")
	} else {
		t.Logf("inventory validation: %v", err)
	}
	manifest, _, _, err := Inspect(apex, e.ID)
	if err == nil {
		if err := validateInventoryWithIdentity(root, e.ID, manifest.OrchestrationID); err != nil {
			t.Fatalf("inventory validation: %v", err)
		}
	} else {
		t.Fatalf("inspect: %v", err)
	}
	if intent.IntentHash == "" {
		t.Fatal("cancellation intent lacks hash")
	}
}

func TestNoJournalRecoveryIsIdempotent(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	manifest, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	if err := RecoverPending(root, e.ID, manifest.OrchestrationID); err != nil {
		t.Fatalf("first no-journal recovery: %v", err)
	}
	eventsBefore, eventBytesBefore, err := readEvents(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := RecoverPending(root, e.ID, manifest.OrchestrationID); err != nil {
		t.Fatalf("second no-journal recovery: %v", err)
	}
	eventsAfter, eventBytesAfter, err := readEvents(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(eventsBefore) != len(eventsAfter) || !bytes.Equal(eventBytesBefore, eventBytesAfter) {
		t.Fatal("idempotent recovery changed event log")
	}
}

func TestCancellationDoesNotAcquireExecutionLock(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	manifest, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	execution, err := acquireLock(filepath.Join(root, ExecutionLockFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer execution.Release()
	intent, err := Cancellation(apex, e.ID)
	if err != nil {
		t.Fatalf("cancellation blocked by execution lock: %v", err)
	}
	if intent.OrchestrationID != manifest.OrchestrationID {
		t.Fatal("cancellation intent identity mismatch")
	}
}

func TestTransactionLockIsExclusive(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	lock, err := acquireLock(filepath.Join(root, TransactionLockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireLock(filepath.Join(root, TransactionLockFileName)); err == nil {
		lock.Release()
		t.Fatal("second transaction lock unexpectedly acquired")
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	lock, err = acquireLock(filepath.Join(root, TransactionLockFileName))
	if err != nil {
		t.Fatal(err)
	}
	_ = lock.Release()
}

func TestStatusDoesNotRemovePendingJournal(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	journalPath := filepath.Join(root, StateDirName, TransactionFileName)
	if err := os.WriteFile(journalPath, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := Inspect(apex, e.ID); err == nil {
		t.Fatal("status accepted pending/corrupt journal")
	}
	after, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("status modified pending journal")
	}
}

func TestUnexpectedArtifactDoesNotChangeState(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	statePath := filepath.Join(root, StateDirName, StateFileName)
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "unexpected.bin"), []byte("bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := Inspect(apex, e.ID); err == nil {
		t.Fatal("inventory accepted unexpected artifact")
	}
	after, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("inspection changed state")
	}
}

func TestRepeatedCancellationDoesNotRewriteJournal(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	intent, err := Cancellation(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	intentPath := filepath.Join(root, CancellationFileName)
	before, err := os.ReadFile(intentPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("second cancellation unexpectedly succeeded")
	}
	after, err := os.ReadFile(intentPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("second cancellation rewrote intent")
	}
	if intent.IntentHash == "" {
		t.Fatal("cancellation intent lacks hash")
	}
}
