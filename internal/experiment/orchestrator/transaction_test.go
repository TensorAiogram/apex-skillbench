package orchestrator

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

func initPolicyForTest() InitialPolicy {
	return InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
}

func setFaultForTest(t *testing.T, point string) {
	t.Helper()
	transactionFaultHook = func(got string) error {
		if got == point {
			return fmt.Errorf("injected fault at %s", point)
		}
		return nil
	}
	t.Cleanup(func() { transactionFaultHook = nil })
}

func clearFaultForTest() { transactionFaultHook = nil }

func assertSnapshotsEqual(t *testing.T, before, after map[string][]byte) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("file set changed: before=%d after=%d", len(before), len(after))
	}
	for path, data := range before {
		other, ok := after[path]
		if !ok {
			t.Fatalf("file disappeared: %s", path)
		}
		if !bytes.Equal(data, other) {
			t.Fatalf("file content changed: %s", path)
		}
	}
}

func initForTest(t *testing.T) (string, *experiment.Experiment, string) {
	t.Helper()
	apex, e, _ := persistPlanning(t)
	manifest, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	root, err := OrchestrationRoot(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.OrchestrationID == "" {
		t.Fatal("missing orchestration ID")
	}
	return apex, e, root
}

func verifyFinishedInit(t *testing.T, apex, experimentID string) {
	t.Helper()
	manifest, state, events, err := Inspect(apex, experimentID)
	if err != nil {
		t.Fatalf("inspect after recovery: %v", err)
	}
	if state.Status != StatusInitialized || len(events) != 1 || state.Sequence != 1 || manifest.OrchestrationID != state.OrchestrationID {
		t.Fatalf("unexpected recovered init state: %+v events=%d", state, len(events))
	}
	root := mustRoot(t, apex, experimentID)
	assertFinalArtifactLayout(t, root, false)
	if err := RecoverPending(root, experimentID, manifest.OrchestrationID); err != nil {
		t.Fatalf("no-journal recovery: %v", err)
	}
	assertFinalArtifactLayout(t, root, false)
}

func mustRoot(t *testing.T, apex, experimentID string) string {
	t.Helper()
	root, err := OrchestrationRoot(apex, experimentID)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func verifyFinishedCancel(t *testing.T, apex, experimentID string) {
	t.Helper()
	manifest, state, events, err := Inspect(apex, experimentID)
	if err != nil {
		t.Fatalf("inspect cancelled: %v", err)
	}
	if state.Status != StatusCancelling || !state.CancellationIntent || len(events) != 2 || state.EventPrefixCount != 2 || state.Sequence != 2 {
		t.Fatalf("unexpected cancelled state: %+v events=%d", state, len(events))
	}
	if manifest.OrchestrationID != state.OrchestrationID {
		t.Fatal("identity mismatch")
	}
	root := mustRoot(t, apex, experimentID)
	assertFinalArtifactLayout(t, root, true)
	before := snapshotForTest(root)
	if err := Recover(apex, experimentID); err != nil {
		t.Fatalf("repeated recover: %v", err)
	}
	after := snapshotForTest(root)
	assertSnapshotsEqual(t, before, after)
	assertFinalArtifactLayout(t, root, true)
}

func TestInitializeFaultMatrixRecoversOrFailsClosed(t *testing.T) {
	postJournalPoints := []string{
		"journal:after_write",
		"event:before_write",
		"event:partial",
		"event:written",
		"event:after_write",
		"cleanup:before",
		"cleanup:after",
		"final:before_verify",
		"final:after_verify",
		"journal:before_remove",
		"journal:after_remove",
		"recovery:after_classify",
	}
	for i := 0; i < 7; i++ {
		postJournalPoints = append(postJournalPoints,
			fmt.Sprintf("op:before:%d", i),
			fmt.Sprintf("op:after:%d", i),
			fmt.Sprintf("txn:temp_partial:%d", i),
			fmt.Sprintf("txn:temp_written:%d", i),
		)
	}
	for _, point := range postJournalPoints {
		point := point
		t.Run("post-"+point, func(t *testing.T) {
			apex, e, _ := persistPlanning(t)
			setFaultForTest(t, point)
			_, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()})
			clearFaultForTest()
			if err == nil {
				t.Fatalf("fault %s did not interrupt initialization", point)
			}
			root := mustRoot(t, apex, e.ID)
			if point == "journal:after_remove" {
				// The transaction already completed before the fault.
				verifyFinishedInit(t, apex, e.ID)
				return
			}
			afterFault := snapshotForTest(root)
			if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("inspect after %s error = %v, want ErrIncomplete", point, err)
			}
			assertSnapshotsEqual(t, afterFault, snapshotForTest(root))
			if present, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil || !present {
				t.Fatalf("journal after %s present=%v err=%v", point, present, err)
			}
			if err := Recover(apex, e.ID); err != nil {
				t.Fatalf("recover after %s: %v", point, err)
			}
			verifyFinishedInit(t, apex, e.ID)
			if present, _ := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); present {
				t.Fatal("journal remains after recovery")
			}
		})
	}
}

func TestInitializePreJournalFaults(t *testing.T) {
	t.Run("before-journal-retry-succeeds", func(t *testing.T) {
		apex, e, _ := persistPlanning(t)
		setFaultForTest(t, "journal:before_write")
		if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()}); err == nil {
			t.Fatal("expected injected fault")
		}
		clearFaultForTest()
		if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()}); err != nil {
			t.Fatalf("retry after pre-journal fault: %v", err)
		}
		verifyFinishedInit(t, apex, e.ID)
	})
	for _, point := range []string{"txn:temp_partial:journal", "txn:temp_written:journal", "journal:before_rename"} {
		point := point
		t.Run(point, func(t *testing.T) {
			apex, e, _ := persistPlanning(t)
			setFaultForTest(t, point)
			if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()}); err == nil {
				t.Fatal("expected injected fault")
			}
			clearFaultForTest()
			root := mustRoot(t, apex, e.ID)
			stateDir := filepath.Join(root, StateDirName)
			beforeStateDir, err := os.ReadDir(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(beforeStateDir) == 0 {
				t.Fatal("expected transaction-owned temporary journal file to remain")
			}
			before := snapshotForTest(root)
			// No journal exists. Recovery must fail closed and must not delete
			// the unattributed temporary file.
			if err := Recover(apex, e.ID); err == nil {
				t.Fatal("recover unexpectedly accepted pre-journal temp file")
			}
			assertSnapshotsEqual(t, before, snapshotForTest(root))
			if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()}); err == nil {
				t.Fatal("retry initialization accepted unattributed temporary file")
			}
			assertSnapshotsEqual(t, before, snapshotForTest(root))
		})
	}
	t.Run("after-dirs-retry-succeeds", func(t *testing.T) {
		apex, e, _ := persistPlanning(t)
		setFaultForTest(t, "init:after_dirs")
		if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()}); err == nil {
			t.Fatal("expected injected fault")
		}
		clearFaultForTest()
		if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()}); err != nil {
			t.Fatalf("retry after empty dirs: %v", err)
		}
		verifyFinishedInit(t, apex, e.ID)
	})
}

func TestCancellationFaultMatrixRecovers(t *testing.T) {
	points := []string{
		"journal:after_write",
		"event:before_write",
		"event:partial",
		"event:written",
		"event:after_write",
		"cleanup:before",
		"cleanup:after",
		"final:before_verify",
		"final:after_verify",
		"journal:before_remove",
		"journal:after_remove",
		"recovery:after_classify",
	}
	for i := 0; i < 5; i++ {
		points = append(points,
			fmt.Sprintf("op:before:%d", i),
			fmt.Sprintf("op:after:%d", i),
			fmt.Sprintf("txn:temp_partial:%d", i),
			fmt.Sprintf("txn:temp_written:%d", i),
		)
	}
	for _, point := range points {
		point := point
		t.Run(point, func(t *testing.T) {
			apex, e, root := initForTest(t)
			setFaultForTest(t, point)
			_, err := Cancellation(apex, e.ID)
			clearFaultForTest()
			if err == nil {
				t.Fatalf("fault %s did not interrupt cancellation", point)
			}
			if point == "journal:after_remove" {
				verifyFinishedCancel(t, apex, e.ID)
				return
			}
			afterFault := snapshotForTest(root)
			if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("inspect after %s error = %v, want ErrIncomplete", point, err)
			}
			assertSnapshotsEqual(t, afterFault, snapshotForTest(root))
			if present, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil || !present {
				t.Fatalf("journal after %s present=%v err=%v", point, present, err)
			}
			if err := Recover(apex, e.ID); err != nil {
				t.Fatalf("recover after %s: %v", point, err)
			}
			verifyFinishedCancel(t, apex, e.ID)
			if present, _ := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); present {
				t.Fatal("journal remains after recovery")
			}
		})
	}
}

func TestCancellationBeforeJournalFaultLeavesCompletedState(t *testing.T) {
	apex, e, root := initForTest(t)
	before := snapshotForTest(root)
	setFaultForTest(t, "journal:before_write")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected injected fault")
	}
	clearFaultForTest()
	after := snapshotForTest(root)
	if len(before) != len(after) {
		t.Fatalf("pre-journal cancellation fault changed file set: before=%d after=%d", len(before), len(after))
	}
	for path, data := range before {
		if !bytes.Equal(data, after[path]) {
			t.Fatalf("pre-journal cancellation fault changed %s", path)
		}
	}
	verifyFinishedInit(t, apex, e.ID)
}

func TestRecoveryInterruptionAndRepeatedRecovery(t *testing.T) {
	apex, e, _ := initForTest(t)
	// Interrupt cancellation after state installation, leaving a journal and
	// an intended state with only inventory files still pending.
	setFaultForTest(t, "op:after:2")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected cancellation fault")
	}
	clearFaultForTest()
	// Interrupt the first recovery attempt after it has begun final checks.
	setFaultForTest(t, "final:before_verify")
	if err := Recover(apex, e.ID); err == nil {
		t.Fatal("expected recovery fault")
	}
	clearFaultForTest()
	// Recovery remains pending and repeatable.
	if err := Recover(apex, e.ID); err != nil {
		t.Fatalf("second recovery attempt: %v", err)
	}
	verifyFinishedCancel(t, apex, e.ID)
	if err := Recover(apex, e.ID); err != nil {
		t.Fatalf("third recovery attempt: %v", err)
	}
}

func TestAmbiguousPendingStateFailsClosedWithoutMutation(t *testing.T) {
	apex, e, root := initForTest(t)
	setFaultForTest(t, "op:after:2")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected cancellation fault")
	}
	clearFaultForTest()
	cancelPath := filepath.Join(root, CancellationFileName)
	data, err := os.ReadFile(cancelPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cancelPath, append(data, 'x'), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("ambiguous recovery error = %v, want ErrCorrupt", err)
	}
	after := snapshotForTest(root)
	assertSnapshotsEqual(t, before, after)
}

func TestMissingPendingArtifactFailsClosedWithoutMutation(t *testing.T) {
	apex, e, root := initForTest(t)
	setFaultForTest(t, "op:after:2")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected cancellation fault")
	}
	clearFaultForTest()
	statePath := filepath.Join(root, StateDirName, StateFileName)
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("missing artifact recovery error = %v, want ErrCorrupt", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
}

func TestUnexpectedPendingArtifactFailsClosedWithoutMutation(t *testing.T) {
	apex, e, root := initForTest(t)
	setFaultForTest(t, "op:after:1")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected cancellation fault")
	}
	clearFaultForTest()
	if err := os.WriteFile(filepath.Join(root, "extra.dat"), []byte("extra"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unexpected artifact recovery error = %v, want ErrCorrupt", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
}

func TestUnexpectedPendingTempFailsClosedWithoutMutation(t *testing.T) {
	apex, e, root := initForTest(t)
	setFaultForTest(t, "op:after:1")
	if _, err := Cancellation(apex, e.ID); err == nil {
		t.Fatal("expected cancellation fault")
	}
	clearFaultForTest()
	foreign := filepath.Join(root, StateDirName, ".apex-txn-deadbeefdeadbeef-0.tmp")
	if err := os.WriteFile(foreign, []byte("foreign"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if err := Recover(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("foreign temp recovery error = %v, want ErrCorrupt", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("foreign temp file was removed")
	}
}

func TestOrphanTempWithoutJournalFailsClosed(t *testing.T) {
	apex, e, root := initForTest(t)
	temp := filepath.Join(root, StateDirName, ".apex-txn-0000000000000000-0.tmp")
	if err := os.WriteFile(temp, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if _, _, _, err := Inspect(apex, e.ID); err == nil {
		t.Fatal("inspect accepted orphan temporary file")
	}
	if err := Recover(apex, e.ID); err == nil {
		t.Fatal("recover accepted orphan temporary file")
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
	if _, err := os.Stat(temp); err != nil {
		t.Fatal("orphan temporary file was removed")
	}
}

func TestNoJournalValidationDetectsCorruption(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(root string) error
	}{
		{"missing-manifest", func(root string) error { return os.Remove(filepath.Join(root, ManifestFileName)) }},
		{"modified-state", func(root string) error {
			path := filepath.Join(root, StateDirName, StateFileName)
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(path, append(data, ' '), 0o644)
		}},
		{"missing-inventory", func(root string) error { return os.Remove(filepath.Join(root, InventoryFileName)) }},
		{"hash-mismatch", func(root string) error {
			path := filepath.Join(root, ManifestHashFileName)
			return os.WriteFile(path, []byte(sha256Bytes([]byte("wrong"))+"\n"), 0o644)
		}},
		{"unexpected-file", func(root string) error {
			return os.WriteFile(filepath.Join(root, "unexpected.txt"), []byte("x"), 0o644)
		}},
		{"unexpected-subdir", func(root string) error {
			return os.Mkdir(filepath.Join(root, "unexpected-dir"), 0o755)
		}},
		{"cancellation-pair-mismatch", func(root string) error {
			return os.WriteFile(filepath.Join(root, CancellationFileName), []byte("{}"), 0o644)
		}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			apex, e, root := initForTest(t)
			if err := tc.mutate(root); err != nil {
				t.Fatal(err)
			}
			before := snapshotForTest(root)
			if _, _, _, err := Inspect(apex, e.ID); err == nil {
				t.Fatal("inspect accepted corrupted state")
			}
			if err := Recover(apex, e.ID); err == nil {
				t.Fatal("recover accepted corrupted state")
			}
			assertSnapshotsEqual(t, before, snapshotForTest(root))
		})
	}
}

func TestConcurrentInitializationAllowsOneWinner(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	const workers = 8
	var wg sync.WaitGroup
	results := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, results[index] = Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()})
		}(i)
	}
	wg.Wait()
	successes := 0
	for _, err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrLocked) && !errors.Is(err, ErrImmutable) && !errors.Is(err, ErrIncomplete) {
			t.Fatalf("unexpected concurrent init error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent init successes = %d, want 1", successes)
	}
	verifyFinishedInit(t, apex, e.ID)
}

func TestConcurrentCancellationAllowsOneWinner(t *testing.T) {
	apex, e, _ := initForTest(t)
	const workers = 8
	var wg sync.WaitGroup
	results := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, results[index] = Cancellation(apex, e.ID)
		}(i)
	}
	wg.Wait()
	successes := 0
	for _, err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrLocked) && !errors.Is(err, ErrImmutable) && !errors.Is(err, ErrIncomplete) {
			t.Fatalf("unexpected concurrent cancellation error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent cancellation successes = %d, want 1", successes)
	}
	verifyFinishedCancel(t, apex, e.ID)
}

func TestSymlinkInArtifactTreeFailsClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require privileges on Windows")
	}
	apex, e, root := initForTest(t)
	linkPath := filepath.Join(root, StateDirName, "unexpected-link")
	if err := os.Symlink(filepath.Join(root, ManifestFileName), linkPath); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	before := snapshotForTest(root)
	if _, _, _, err := Inspect(apex, e.ID); err == nil {
		t.Fatal("inspect accepted symlink in artifact tree")
	}
	if err := Recover(apex, e.ID); err == nil {
		t.Fatal("recover accepted symlink in artifact tree")
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
	if info, err := os.Lstat(linkPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was removed or replaced")
	}
}

func TestInitializeRejectsNonFreshExistingRoot(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	root := mustRoot(t, apex, e.ID)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	unexpected := filepath.Join(root, "unexpected.bin")
	if err := os.WriteFile(unexpected, []byte("preserve"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: initPolicyForTest()}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("initialize non-fresh root error = %v, want ErrIncomplete", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
	if _, err := os.Lstat(filepath.Join(root, TransactionLockFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected initialization created transaction lock: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, ExecutionLockFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected initialization created execution lock: %v", err)
	}
}

func TestTransactionLockBlocksInspectCancelAndRecover(t *testing.T) {
	apex, e, root := initForTest(t)
	lock, err := acquireLock(filepath.Join(root, TransactionLockFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	before := snapshotForTest(root)
	if _, _, _, err := Inspect(apex, e.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("inspect while locked error = %v, want ErrLocked", err)
	}
	if _, err := Cancellation(apex, e.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("cancel while locked error = %v, want ErrLocked", err)
	}
	if err := Recover(apex, e.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("recover while locked error = %v, want ErrLocked", err)
	}
	assertSnapshotsEqual(t, before, snapshotForTest(root))
}
