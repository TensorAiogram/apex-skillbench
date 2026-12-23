package orchestrator

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

func assertFinalArtifactLayout(t *testing.T, root string, cancelled bool) {
	t.Helper()
	allowed := map[string]bool{
		ManifestFileName:                                true,
		ManifestHashFileName:                            true,
		InventoryFileName:                               true,
		InventoryHashFileName:                           true,
		TransactionLockFileName:                         true,
		ExecutionLockFileName:                           true,
		StateDirName + "/" + StateFileName:              true,
		StateDirName + "/" + EventsFileName:             true,
		PolicyDirName + "/" + InitialPolicyFileName:     true,
		PolicyDirName + "/" + InitialPolicyHashFileName: true,
	}
	if cancelled {
		allowed[CancellationFileName] = true
		allowed[CancellationHashFileName] = true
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
		if entry.IsDir() {
			if rel != StateDirName && rel != PolicyDirName {
				return fmt.Errorf("unexpected final directory %s", rel)
			}
			return nil
		}
		if !allowed[rel] {
			return fmt.Errorf("unexpected final file %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if present, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil || present {
		t.Fatalf("final journal present=%v err=%v", present, err)
	}
}

func stagePendingCancellation(t *testing.T, point string) (string, *experiment.Experiment, string, *TransactionJournal) {
	t.Helper()
	apex, e, root := initForTest(t)
	setFaultForTest(t, point)
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatalf("fault %s did not interrupt cancellation", point)
	}
	clearFaultForTest()
	journal, err := readJournal(root, e.ID, "")
	if err != nil {
		t.Fatalf("read pending journal after %s: %v", point, err)
	}
	return apex, e, root, journal
}

func rewriteInventoryFromDisk(t *testing.T, root, experimentID, orchestrationID string) {
	t.Helper()
	inv, err := buildInventoryFromDisk(root, experimentID, orchestrationID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := marshalJSON(inv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, InventoryFileName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, InventoryHashFileName), []byte(sha256Bytes(data)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMissingTransactionLockFailsClosedWithoutCreating(t *testing.T) {
	apex, e, root := initForTest(t)
	lockPath := filepath.Join(root, TransactionLockFileName)
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("inspect without lock error = %v, want ErrIncomplete", err)
	}
	if err := Recover(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("recover without lock error = %v, want ErrIncomplete", err)
	}
	if _, err := Cancellation(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("cancel without lock error = %v, want ErrIncomplete", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
	if _, err := os.Lstat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing lock was recreated: %v", err)
	}
}

func TestAcquireLockFailurePropagatesWithoutLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, TransactionLockFileName)
	previous := lockFileFn
	t.Cleanup(func() { lockFileFn = previous })
	injected := errors.New("injected lock failure")
	lockFileFn = func(*os.File, *lockState) error { return injected }
	lock, err := acquireLock(path)
	if lock != nil || !errors.Is(err, injected) {
		t.Fatalf("acquireLock = %+v, %v; want nil lock and injected error", lock, err)
	}
	lockFileFn = lockFile
	acquired, err := acquireLock(path)
	if err != nil {
		t.Fatalf("acquire after restoring lock implementation: %v", err)
	}
	if err := acquired.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := acquired.Release(); err != nil {
		t.Fatalf("second release: %v", err)
	}
}

func TestTamperedOrReplacedInitialPolicyFailsClosed(t *testing.T) {
	t.Run("sidecar-mismatch", func(t *testing.T) {
		apex, e, root := initForTest(t)
		path := filepath.Join(root, PolicyDirName, InitialPolicyFileName)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(data, ' '), 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotForTest(root)
		if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect tampered policy error = %v, want ErrCorrupt", err)
		}
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover tampered policy error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})

	t.Run("rehashed-policy-differs-from-manifest", func(t *testing.T) {
		apex, e, root := initForTest(t)
		manifest, _, _, err := Inspect(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		policyPath := filepath.Join(root, PolicyDirName, InitialPolicyFileName)
		policyData, err := os.ReadFile(policyPath)
		if err != nil {
			t.Fatal(err)
		}
		var policy InitialPolicy
		if err := decodeStrictJSON(policyData, &policy); err != nil {
			t.Fatal(err)
		}
		policy.MaxWorkers++
		policy.PolicyHash = ""
		policyHash, err := canonicalHash(policy)
		if err != nil {
			t.Fatal(err)
		}
		policy.PolicyHash = policyHash
		policyData, err = marshalJSON(&policy)
		if err != nil {
			t.Fatal(err)
		}
		policySidecar := []byte(sha256Bytes(policyData) + "\n")
		if err := os.WriteFile(policyPath, policyData, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, PolicyDirName, InitialPolicyHashFileName), policySidecar, 0o644); err != nil {
			t.Fatal(err)
		}
		inventoryPath := filepath.Join(root, InventoryFileName)
		inventoryData, err := os.ReadFile(inventoryPath)
		if err != nil {
			t.Fatal(err)
		}
		var inventory InventoryManifest
		if err := decodeStrictJSON(inventoryData, &inventory); err != nil {
			t.Fatal(err)
		}
		policyRel := PolicyDirName + "/" + InitialPolicyFileName
		policyHashRel := PolicyDirName + "/" + InitialPolicyHashFileName
		for i := range inventory.Entries {
			switch inventory.Entries[i].Path {
			case policyRel:
				inventory.Entries[i].Size = int64(len(policyData))
				inventory.Entries[i].SHA256 = sha256Bytes(policyData)
			case policyHashRel:
				inventory.Entries[i].Size = int64(len(policySidecar))
				inventory.Entries[i].SHA256 = sha256Bytes(policySidecar)
			}
		}
		inventory.RootHash, err = canonicalInventoryRoot(inventory.Entries)
		if err != nil {
			t.Fatal(err)
		}
		inventoryData, err = marshalJSON(&inventory)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(inventoryPath, inventoryData, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, InventoryHashFileName), []byte(sha256Bytes(inventoryData)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := validateInventoryWithIdentity(root, e.ID, manifest.OrchestrationID); err != nil {
			t.Fatalf("test setup inventory should be self-consistent: %v", err)
		}
		before := snapshotForTest(root)
		if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect replaced policy error = %v, want ErrCorrupt", err)
		}
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover replaced policy error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})

	t.Run("manifest-policy-id-mismatch", func(t *testing.T) {
		apex, e, root := initForTest(t)
		manifestPath := filepath.Join(root, ManifestFileName)
		data, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		var manifest OrchestrationManifest
		if err := decodeStrictJSON(data, &manifest); err != nil {
			t.Fatal(err)
		}
		manifest.InitialPolicyID = "initial-0000000000000000"
		copyManifest := manifest
		copyManifest.ManifestHash = ""
		manifest.ManifestHash, err = canonicalHash(copyManifest)
		if err != nil {
			t.Fatal(err)
		}
		data, err = marshalJSON(&manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifestPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ManifestHashFileName), []byte(sha256Bytes(data)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotForTest(root)
		if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect mismatched manifest policy id error = %v, want ErrCorrupt", err)
		}
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover mismatched manifest policy id error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})
}

func TestPendingJournalRejectsUnauthorizedPolicyReplacement(t *testing.T) {
	apex, e, root, journal := stagePendingCancellation(t, "journal:after_write")
	policyPath := filepath.Join(root, PolicyDirName, InitialPolicyFileName)
	policyData, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	var policy InitialPolicy
	if err := decodeStrictJSON(policyData, &policy); err != nil {
		t.Fatal(err)
	}
	policy.MaxWorkers++
	policy.PolicyHash = ""
	hash, err := canonicalHash(policy)
	if err != nil {
		t.Fatal(err)
	}
	policy.PolicyHash = hash
	newPolicyData, err := marshalJSON(&policy)
	if err != nil {
		t.Fatal(err)
	}
	newPolicySidecar := []byte(sha256Bytes(newPolicyData) + "\n")

	policyRel := PolicyDirName + "/" + InitialPolicyFileName
	policyHashRel := PolicyDirName + "/" + InitialPolicyHashFileName
	priorPolicy, _ := inventoryEntryFor(journal.PriorInventory.Entries, policyRel)
	priorPolicyHash, _ := inventoryEntryFor(journal.PriorInventory.Entries, policyHashRel)
	for i := range journal.IntendedInventory.Entries {
		switch journal.IntendedInventory.Entries[i].Path {
		case policyRel:
			journal.IntendedInventory.Entries[i].Size = int64(len(newPolicyData))
			journal.IntendedInventory.Entries[i].SHA256 = sha256Bytes(newPolicyData)
		case policyHashRel:
			journal.IntendedInventory.Entries[i].Size = int64(len(newPolicySidecar))
			journal.IntendedInventory.Entries[i].SHA256 = sha256Bytes(newPolicySidecar)
		}
	}
	journal.IntendedInventory.RootHash, err = canonicalInventoryRoot(journal.IntendedInventory.Entries)
	if err != nil {
		t.Fatal(err)
	}
	journal.Operations = append(journal.Operations,
		ArtifactOperation{Operation: "replace_exact", Path: policyRel, PriorHash: priorPolicy.SHA256, IntentHash: sha256Bytes(newPolicyData), IntentBytes: newPolicyData, Size: int64(len(newPolicyData))},
		ArtifactOperation{Operation: "replace_exact", Path: policyHashRel, PriorHash: priorPolicyHash.SHA256, IntentHash: sha256Bytes(newPolicySidecar), IntentBytes: newPolicySidecar, Size: int64(len(newPolicySidecar))},
	)
	if err := journal.SetHash(); err != nil {
		t.Fatal(err)
	}
	if err := journal.Validate(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unauthorized policy replacement journal validation = %v, want ErrCorrupt", err)
	}
	forgedData, err := marshalJSON(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, StateDirName, TransactionFileName), forgedData, 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("recover unauthorized policy replacement = %v, want ErrCorrupt", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
}

func TestPendingJournalRejectsUnsupportedOperation(t *testing.T) {
	apex, e, root, journal := stagePendingCancellation(t, "journal:after_write")
	journal.Operations[0].Operation = "remove_exact"
	if err := journal.SetHash(); err != nil {
		t.Fatal(err)
	}
	if err := journal.Validate(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unsupported operation journal validation = %v, want ErrCorrupt", err)
	}
	forgedData, err := marshalJSON(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, StateDirName, TransactionFileName), forgedData, 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("recover unsupported operation journal = %v, want ErrCorrupt", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
}

func TestPendingJournalForgedFinalEventHashRejectedBeforeMutation(t *testing.T) {
	apex, e, root, journal := stagePendingCancellation(t, "journal:after_write")
	forgedHash := sha256Bytes([]byte("forged final events"))
	journal.IntendedFinalEventHash = forgedHash
	journal.IntendedState.EventPrefixHash = forgedHash
	if err := journal.IntendedState.SetHash(); err != nil {
		t.Fatal(err)
	}
	stateData, err := marshalJSON(&journal.IntendedState)
	if err != nil {
		t.Fatal(err)
	}
	statePath := StateDirName + "/" + StateFileName
	eventsPath := StateDirName + "/" + EventsFileName
	for i := range journal.Operations {
		switch journal.Operations[i].Path {
		case statePath:
			journal.Operations[i].IntentHash = sha256Bytes(stateData)
			journal.Operations[i].IntentBytes = stateData
			journal.Operations[i].Size = int64(len(stateData))
		}
	}
	for i := range journal.IntendedInventory.Entries {
		switch journal.IntendedInventory.Entries[i].Path {
		case statePath:
			journal.IntendedInventory.Entries[i].Size = int64(len(stateData))
			journal.IntendedInventory.Entries[i].SHA256 = sha256Bytes(stateData)
		case eventsPath:
			journal.IntendedInventory.Entries[i].SHA256 = forgedHash
		}
	}
	journal.IntendedInventory.RootHash, err = canonicalInventoryRoot(journal.IntendedInventory.Entries)
	if err != nil {
		t.Fatal(err)
	}
	inventoryData, err := marshalJSON(&journal.IntendedInventory)
	if err != nil {
		t.Fatal(err)
	}
	inventoryHashData := []byte(sha256Bytes(inventoryData) + "\n")
	for i := range journal.Operations {
		switch journal.Operations[i].Path {
		case InventoryFileName:
			journal.Operations[i].IntentHash = sha256Bytes(inventoryData)
			journal.Operations[i].IntentBytes = inventoryData
			journal.Operations[i].Size = int64(len(inventoryData))
		case InventoryHashFileName:
			journal.Operations[i].IntentHash = sha256Bytes(inventoryHashData)
			journal.Operations[i].IntentBytes = inventoryHashData
			journal.Operations[i].Size = int64(len(inventoryHashData))
		}
	}
	if err := journal.SetHash(); err != nil {
		t.Fatal(err)
	}
	if err := journal.Validate(); err != nil {
		t.Fatalf("forged journal should pass syntactic validation: %v", err)
	}
	forgedData, err := marshalJSON(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, StateDirName, TransactionFileName), forgedData, 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("recover forged final event hash = %v, want ErrCorrupt", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
}

func TestRecoveryInterruptionAtEventTruncate(t *testing.T) {
	apex, e, root := initForTest(t)
	priorEvents, err := os.ReadFile(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	setFaultForTest(t, "event:partial")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected injected partial event fault")
	}
	clearFaultForTest()
	partialEvents, err := os.ReadFile(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(partialEvents) <= len(priorEvents) || !bytes.HasPrefix(partialEvents, priorEvents) {
		t.Fatalf("event log did not retain partial append: prior=%d partial=%d", len(priorEvents), len(partialEvents))
	}
	if present, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil || !present {
		t.Fatalf("journal missing after partial event: present=%v err=%v", present, err)
	}

	setFaultForTest(t, "event:after_truncate")
	if err := Recover(apex, e.ID); err == nil {
		t.Fatal("expected injected truncate follow-up fault")
	}
	clearFaultForTest()
	truncatedEvents, err := os.ReadFile(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(truncatedEvents, priorEvents) {
		t.Fatal("fault after truncate did not leave exact prior event prefix")
	}
	if present, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil || !present {
		t.Fatalf("journal missing after recovery fault: present=%v err=%v", present, err)
	}
	if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("inspect while pending error = %v, want ErrIncomplete", err)
	}
	if err := Recover(apex, e.ID); err != nil {
		t.Fatalf("recovery after event truncate fault: %v", err)
	}
	verifyFinishedCancel(t, apex, e.ID)
}

func TestConcurrentRecoveryCompletesPendingTransaction(t *testing.T) {
	apex, e, _ := initForTest(t)
	setFaultForTest(t, "op:after:2")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected pending cancellation")
	}
	clearFaultForTest()
	const workers = 8
	var wg sync.WaitGroup
	results := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index] = Recover(apex, e.ID)
		}(i)
	}
	wg.Wait()
	successes := 0
	for _, err := range results {
		if err == nil {
			successes++
			continue
		}
		if !errors.Is(err, ErrLocked) {
			t.Fatalf("unexpected concurrent recovery error: %v", err)
		}
	}
	if successes == 0 {
		t.Fatal("no concurrent recovery succeeded")
	}
	verifyFinishedCancel(t, apex, e.ID)
}

func TestCorruptPendingJournalFailsClosedWithoutMutation(t *testing.T) {
	apex, e, root, _ := stagePendingCancellation(t, "journal:after_write")
	journalPath := filepath.Join(root, StateDirName, TransactionFileName)
	if err := os.WriteFile(journalPath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt pending journal recovery error = %v, want ErrCorrupt", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
}

func TestStateEventAndCancellationIntentDivergenceFailsClosed(t *testing.T) {
	t.Run("state-event-history", func(t *testing.T) {
		apex, e, _ := initForTest(t)
		if _, err := Cancellation(apex, e.ID); err != nil {
			t.Fatal(err)
		}
		manifest, state, events, err := Inspect(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		root := mustRoot(t, apex, e.ID)
		events[1].From = StatusReady
		var eventData []byte
		for i := range events {
			line, err := marshalJSON(&events[i])
			if err != nil {
				t.Fatal(err)
			}
			eventData = append(eventData, line...)
		}
		if err := os.WriteFile(filepath.Join(root, StateDirName, EventsFileName), eventData, 0o644); err != nil {
			t.Fatal(err)
		}
		state.EventPrefixByteLength = int64(len(eventData))
		state.EventPrefixHash = sha256Bytes(eventData)
		if err := state.SetHash(); err != nil {
			t.Fatal(err)
		}
		stateData, err := marshalJSON(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, StateDirName, StateFileName), stateData, 0o644); err != nil {
			t.Fatal(err)
		}
		rewriteInventoryFromDisk(t, root, e.ID, manifest.OrchestrationID)
		before := snapshotForTest(root)
		if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect state/event divergence error = %v, want ErrCorrupt", err)
		}
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover state/event divergence error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})

	t.Run("cancellation-intent-missing", func(t *testing.T) {
		apex, e, _ := initForTest(t)
		if _, err := Cancellation(apex, e.ID); err != nil {
			t.Fatal(err)
		}
		manifest, _, _, err := Inspect(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		root := mustRoot(t, apex, e.ID)
		if err := os.Remove(filepath.Join(root, CancellationFileName)); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, CancellationHashFileName)); err != nil {
			t.Fatal(err)
		}
		rewriteInventoryFromDisk(t, root, e.ID, manifest.OrchestrationID)
		before := snapshotForTest(root)
		if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect missing cancellation intent error = %v, want ErrCorrupt", err)
		}
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover missing cancellation intent error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})

	t.Run("intent-event-request-id-divergence", func(t *testing.T) {
		apex, e, _ := initForTest(t)
		if _, err := Cancellation(apex, e.ID); err != nil {
			t.Fatal(err)
		}
		manifest, _, _, err := Inspect(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		root := mustRoot(t, apex, e.ID)
		intentPath := filepath.Join(root, CancellationFileName)
		data, err := os.ReadFile(intentPath)
		if err != nil {
			t.Fatal(err)
		}
		var intent CancellationIntent
		if err := decodeStrictJSON(data, &intent); err != nil {
			t.Fatal(err)
		}
		intent.RequestID = "cancel-divergent"
		if err := intent.SetHash(); err != nil {
			t.Fatal(err)
		}
		data, err = marshalJSON(&intent)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(intentPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, CancellationHashFileName), []byte(sha256Bytes(data)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rewriteInventoryFromDisk(t, root, e.ID, manifest.OrchestrationID)
		before := snapshotForTest(root)
		if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect intent/event divergence error = %v, want ErrCorrupt", err)
		}
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover intent/event divergence error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})
}

func TestMissingRequiredMetadataClassifiedIncompleteWithoutMutation(t *testing.T) {
	for _, missing := range []string{
		ManifestFileName,
		ManifestHashFileName,
		PolicyDirName + "/" + InitialPolicyFileName,
		PolicyDirName + "/" + InitialPolicyHashFileName,
		StateDirName + "/" + StateFileName,
		StateDirName + "/" + EventsFileName,
		InventoryFileName,
		InventoryHashFileName,
	} {
		missing := missing
		t.Run(stringsForTest(missing), func(t *testing.T) {
			apex, e, root := initForTest(t)
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(missing))); err != nil {
				t.Fatal(err)
			}
			before := snapshotForTest(root)
			if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("inspect with missing %s error = %v, want ErrIncomplete", missing, err)
			}
			if err := Recover(apex, e.ID); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("recover with missing %s error = %v, want ErrIncomplete", missing, err)
			}
			if _, err := Cancellation(apex, e.ID); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("cancel with missing %s error = %v, want ErrIncomplete", missing, err)
			}
			assertSnapshotsEqual(t, before, snapshotForTest(root))
		})
	}
}

func stringsForTest(value string) string {
	return string(bytes.ReplaceAll([]byte(value), []byte("/"), []byte("-")))
}

func TestCancellationPreJournalFaultBoundariesPreserveEvidence(t *testing.T) {
	for _, point := range []string{
		"journal:before_write",
		"txn:temp_partial:journal",
		"txn:temp_written:journal",
		"journal:before_rename",
	} {
		point := point
		t.Run(point, func(t *testing.T) {
			apex, e, root := initForTest(t)
			before := snapshotForTest(root)
			setFaultForTest(t, point)
			if _, err := Cancellation(apex, e.ID); err == nil {
				t.Fatalf("fault %s did not interrupt cancellation", point)
			}
			clearFaultForTest()
			after := snapshotForTest(root)
			if present, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil || present {
				t.Fatalf("journal after %s present=%v err=%v", point, present, err)
			}
			for rel, data := range before {
				if !bytes.Equal(data, after[rel]) {
					t.Fatalf("pre-journal fault %s changed existing artifact %s", point, rel)
				}
			}
			if point == "journal:before_write" {
				assertSnapshotsEqual(t, before, after)
			} else if len(after) != len(before)+1 {
				t.Fatalf("fault %s left %d extra files, want 1 transaction temp", point, len(after)-len(before))
			} else {
				foundTemp := false
				for rel := range after {
					if _, existed := before[rel]; !existed {
						if !strings.HasPrefix(filepath.Base(rel), ".apex-txn-") || !strings.HasSuffix(rel, "-journal.tmp") {
							t.Fatalf("fault %s left unexpected file %s", point, rel)
						}
						foundTemp = true
					}
				}
				if !foundTemp {
					t.Fatalf("fault %s did not leave its transaction temp file", point)
				}
			}
			if point == "journal:before_write" {
				// The fault happened before any transaction temp or journal
				// was created; the previously completed state remains valid.
				verifyFinishedInit(t, apex, e.ID)
				return
			}
			// With no journal, the leftover temp is unattributed: read,
			// recovery, and retry must fail closed and preserve it.
			preserved := snapshotForTest(root)
			if _, _, _, err := Inspect(apex, e.ID); err == nil {
				t.Fatalf("inspect accepted state after %s", point)
			}
			if err := Recover(apex, e.ID); err == nil {
				t.Fatalf("recover accepted state after %s", point)
			}
			if _, err := Cancellation(apex, e.ID); err == nil {
				t.Fatalf("retry cancellation accepted state after %s", point)
			}
			assertSnapshotsEqual(t, preserved, snapshotForTest(root))
		})
	}
}

func TestPendingJournalRejectsInvalidPriorEventHistoryBeforeMutation(t *testing.T) {
	apex, e, root, journal := stagePendingCancellation(t, "journal:after_write")
	eventsPath := filepath.Join(root, StateDirName, EventsFileName)
	eventData, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	var priorEvent OrchestrationEvent
	if err := decodeStrictJSON(bytes.TrimSpace(eventData), &priorEvent); err != nil {
		t.Fatal(err)
	}
	priorEvent.Event = "unexpected_initial_event"
	newPriorEventData, err := marshalJSON(&priorEvent)
	if err != nil {
		t.Fatal(err)
	}

	// Rewrite the prior state, inventory, journal, and on-disk artifacts so
	// every hash chain is internally valid. Only the event history semantics
	// are inconsistent; recovery must reject it before applying the journal.
	statePath := StateDirName + "/" + StateFileName
	eventsRel := StateDirName + "/" + EventsFileName
	journal.PriorState.EventPrefixByteLength = int64(len(newPriorEventData))
	journal.PriorState.EventPrefixHash = sha256Bytes(newPriorEventData)
	if err := journal.PriorState.SetHash(); err != nil {
		t.Fatal(err)
	}
	priorStateData, err := marshalJSON(journal.PriorState)
	if err != nil {
		t.Fatal(err)
	}
	for i := range journal.PriorInventory.Entries {
		switch journal.PriorInventory.Entries[i].Path {
		case eventsRel:
			journal.PriorInventory.Entries[i].Size = int64(len(newPriorEventData))
			journal.PriorInventory.Entries[i].SHA256 = sha256Bytes(newPriorEventData)
		case statePath:
			journal.PriorInventory.Entries[i].Size = int64(len(priorStateData))
			journal.PriorInventory.Entries[i].SHA256 = sha256Bytes(priorStateData)
		}
	}
	journal.PriorInventory.RootHash, err = canonicalInventoryRoot(journal.PriorInventory.Entries)
	if err != nil {
		t.Fatal(err)
	}
	priorInventoryData, err := marshalJSON(journal.PriorInventory)
	if err != nil {
		t.Fatal(err)
	}
	priorInventoryHashData := []byte(sha256Bytes(priorInventoryData) + "\n")

	journal.PriorEventByteLength = int64(len(newPriorEventData))
	journal.PriorEventPrefixHash = sha256Bytes(newPriorEventData)
	finalEvents := append(append([]byte(nil), newPriorEventData...), journal.IntendedEventBytes...)
	journal.IntendedFinalEventByteLength = int64(len(finalEvents))
	journal.IntendedFinalEventHash = sha256Bytes(finalEvents)
	journal.IntendedState.EventPrefixByteLength = int64(len(finalEvents))
	journal.IntendedState.EventPrefixHash = journal.IntendedFinalEventHash
	if err := journal.IntendedState.SetHash(); err != nil {
		t.Fatal(err)
	}
	intendedStateData, err := marshalJSON(&journal.IntendedState)
	if err != nil {
		t.Fatal(err)
	}
	for i := range journal.IntendedInventory.Entries {
		switch journal.IntendedInventory.Entries[i].Path {
		case eventsRel:
			journal.IntendedInventory.Entries[i].Size = int64(len(finalEvents))
			journal.IntendedInventory.Entries[i].SHA256 = journal.IntendedFinalEventHash
		case statePath:
			journal.IntendedInventory.Entries[i].Size = int64(len(intendedStateData))
			journal.IntendedInventory.Entries[i].SHA256 = sha256Bytes(intendedStateData)
		}
	}
	journal.IntendedInventory.RootHash, err = canonicalInventoryRoot(journal.IntendedInventory.Entries)
	if err != nil {
		t.Fatal(err)
	}
	intendedInventoryData, err := marshalJSON(&journal.IntendedInventory)
	if err != nil {
		t.Fatal(err)
	}
	intendedInventoryHashData := []byte(sha256Bytes(intendedInventoryData) + "\n")
	var intendedStateEntry, priorStateEntry *InventoryEntry
	for i := range journal.PriorInventory.Entries {
		if journal.PriorInventory.Entries[i].Path == statePath {
			priorStateEntry = &journal.PriorInventory.Entries[i]
		}
	}
	for i := range journal.IntendedInventory.Entries {
		if journal.IntendedInventory.Entries[i].Path == statePath {
			intendedStateEntry = &journal.IntendedInventory.Entries[i]
		}
	}
	if priorStateEntry == nil || intendedStateEntry == nil {
		t.Fatal("state inventory entry missing")
	}
	for i := range journal.Operations {
		op := &journal.Operations[i]
		switch op.Path {
		case statePath:
			op.PriorHash = priorStateEntry.SHA256
			op.IntentHash = intendedStateEntry.SHA256
			op.IntentBytes = intendedStateData
			op.Size = int64(len(intendedStateData))
		case InventoryFileName:
			op.PriorHash = sha256Bytes(priorInventoryData)
			op.IntentHash = sha256Bytes(intendedInventoryData)
			op.IntentBytes = intendedInventoryData
			op.Size = int64(len(intendedInventoryData))
		case InventoryHashFileName:
			op.PriorHash = sha256Bytes(priorInventoryHashData)
			op.IntentHash = sha256Bytes(intendedInventoryHashData)
			op.IntentBytes = intendedInventoryHashData
			op.Size = int64(len(intendedInventoryHashData))
		}
	}
	if err := journal.SetHash(); err != nil {
		t.Fatal(err)
	}
	if err := journal.Validate(); err != nil {
		t.Fatalf("forged prior history journal should pass structural validation: %v", err)
	}
	if err := os.WriteFile(eventsPath, newPriorEventData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, StateDirName, StateFileName), priorStateData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, InventoryFileName), priorInventoryData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, InventoryHashFileName), priorInventoryHashData, 0o644); err != nil {
		t.Fatal(err)
	}
	forgedJournal, err := marshalJSON(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, StateDirName, TransactionFileName), forgedJournal, 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("recover invalid prior event history error = %v, want ErrCorrupt", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
}

func TestInitialPolicyRejectsExecutionPermissions(t *testing.T) {
	makePolicy := func(t *testing.T, agent, command bool) InitialPolicy {
		t.Helper()
		p := InitialPolicy{
			SchemaVersion:        PolicySchemaVersion,
			AgentExecution:       agent,
			CommandExecution:     command,
			MaxWorkers:           1,
			QueueCapacity:        1,
			PerTrialTimeoutSec:   30,
			ExperimentTimeoutSec: 300,
			MaxOutputBytes:       1024,
		}
		hash, err := canonicalHash(p)
		if err != nil {
			t.Fatal(err)
		}
		p.PolicyHash = hash
		return p
	}
	if policy := makePolicy(t, false, false); policy.Validate() != nil {
		t.Fatalf("baseline policy invalid: %v", policy.Validate())
	}
	for _, tc := range []struct {
		name           string
		agent, command bool
	}{{"agent", true, false}, {"command", false, true}} {
		policy := makePolicy(t, tc.agent, tc.command)
		if err := policy.Validate(); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s execution policy validation = %v, want ErrCorrupt", tc.name, err)
		}
	}
}

func TestMissingTransactionLockWithPendingJournalFailsClosedWithoutCreating(t *testing.T) {
	apex, e, root := initForTest(t)
	setFaultForTest(t, "journal:after_write")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected pending cancellation journal")
	}
	clearFaultForTest()
	lockPath := filepath.Join(root, TransactionLockFileName)
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("inspect pending journal without lock error = %v, want ErrIncomplete", err)
	}
	if err := Recover(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("recover pending journal without lock error = %v, want ErrIncomplete", err)
	}
	if err := RecoverPending(root, e.ID, ""); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("recover pending root without lock error = %v, want ErrIncomplete", err)
	}
	if _, err := Cancellation(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("cancel pending journal without lock error = %v, want ErrIncomplete", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
	if _, err := os.Lstat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing lock was recreated: %v", err)
	}
}

func TestPendingJournalRejectsTruncatedJournalAndArtifactsWithoutMutation(t *testing.T) {
	t.Run("truncated-journal", func(t *testing.T) {
		apex, e, root, _ := stagePendingCancellation(t, "journal:after_write")
		journalPath := filepath.Join(root, StateDirName, TransactionFileName)
		data, err := os.ReadFile(journalPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(journalPath, data[:len(data)/2], 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotForTest(root)
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover truncated journal error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})

	t.Run("truncated-inventory", func(t *testing.T) {
		apex, e, root, _ := stagePendingCancellation(t, "journal:after_write")
		inventoryPath := filepath.Join(root, InventoryFileName)
		data, err := os.ReadFile(inventoryPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(inventoryPath, data[:len(data)/2], 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotForTest(root)
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover truncated inventory error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})

	t.Run("invalid-event-tail", func(t *testing.T) {
		apex, e, root, _ := stagePendingCancellation(t, "journal:after_write")
		eventsPath := filepath.Join(root, StateDirName, EventsFileName)
		data, err := os.ReadFile(eventsPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(eventsPath, append(data, []byte("not-an-event")...), 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotForTest(root)
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover invalid event tail error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})

	t.Run("missing-manifest", func(t *testing.T) {
		apex, e, root, _ := stagePendingCancellation(t, "journal:after_write")
		if err := os.Remove(filepath.Join(root, ManifestFileName)); err != nil {
			t.Fatal(err)
		}
		before := snapshotForTest(root)
		if err := Recover(apex, e.ID); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("recover pending state with missing manifest error = %v, want ErrCorrupt", err)
		}
		assertSnapshotsEqual(t, before, snapshotForTest(root))
	})
}

func TestInitializeRejectsExecutionPolicyWithoutMutation(t *testing.T) {
	for _, tc := range []struct {
		name           string
		agent, command bool
	}{{"agent", true, false}, {"command", false, true}} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			apex, e, _ := persistPlanning(t)
			policy := initPolicyForTest()
			policy.AgentExecution = tc.agent
			policy.CommandExecution = tc.command
			if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("initialize with %s execution permission error = %v, want ErrCorrupt", tc.name, err)
			}
			root, err := OrchestrationRoot(apex, e.ID)
			if err != nil {
				t.Fatal(err)
			}
			if present, err := pathExists(root); err != nil || present {
				t.Fatalf("rejected initialization created orchestration root: present=%v err=%v", present, err)
			}
		})
	}
}

func TestInitialPolicyRejectsRevisionField(t *testing.T) {
	policy := initPolicyForTest()
	policy.SchemaVersion = PolicySchemaVersion
	copyPolicy := policy
	copyPolicy.PolicyHash = ""
	hash, err := canonicalHash(copyPolicy)
	if err != nil {
		t.Fatal(err)
	}
	policy.PolicyHash = hash
	data, err := marshalJSON(&policy)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "{", "{\"revision\":1,", 1))
	var decoded InitialPolicy
	if err := decodeStrictJSON(data, &decoded); err == nil {
		t.Fatal("initial policy decoder accepted an unknown revision field")
	}
}
