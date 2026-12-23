package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
	"github.com/apex-skillbench/apex-skillbench/internal/experiment/orchestrator"
)

func TestExperimentOrchestrationHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"experiment", "orchestration", "--help"}, Env{Stdout: &stdout, Stderr: &stderr, WorkDir: t.TempDir()})
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "orchestration") {
		t.Fatalf("help = %q", stdout.String())
	}
}

func TestExperimentOrchestrationUnknownSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"experiment", "orchestration", "unknown", "experiment-id"}, Env{Stdout: &stdout, Stderr: &stderr, WorkDir: t.TempDir()})
	if code != 2 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
}

func testSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func testJSONLine(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func orchestrationCLIFixture(t *testing.T) (workDir, apexDir, experimentID string) {
	t.Helper()
	workDir = t.TempDir()
	apexDir = filepath.Join(workDir, ".apex")
	data, err := os.ReadFile(exampleExperimentPath(t))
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
	set, pairs, err := experiment.Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := experiment.WriteManifest(apexDir, e); err != nil {
		t.Fatal(err)
	}
	if err := experiment.WritePlanningSet(apexDir, e.ID, set, pairs); err != nil {
		t.Fatal(err)
	}
	if _, err := experiment.Activate(apexDir, e.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runCLI(t, workDir, "experiment", "orchestration", "init", e.ID)
	if code != core.ExitOK {
		t.Fatalf("orchestration init code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	return workDir, apexDir, e.ID
}

func stagePendingCancellationJournal(t *testing.T, root string, applyProgress bool) {
	t.Helper()
	manifestData, err := os.ReadFile(filepath.Join(root, orchestrator.ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	var manifest orchestrator.OrchestrationManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(root, orchestrator.StateDirName, orchestrator.StateFileName)
	stateData, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state orchestrator.OrchestrationState
	if err := json.Unmarshal(stateData, &state); err != nil {
		t.Fatal(err)
	}
	eventsPath := filepath.Join(root, orchestrator.StateDirName, orchestrator.EventsFileName)
	eventsData, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	var events []orchestrator.OrchestrationEvent
	for _, line := range bytes.Split(bytes.TrimSpace(eventsData), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var event orchestrator.OrchestrationEvent
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	inventoryPath := filepath.Join(root, orchestrator.InventoryFileName)
	inventoryData, err := os.ReadFile(inventoryPath)
	if err != nil {
		t.Fatal(err)
	}
	var priorInventory orchestrator.InventoryManifest
	if err := json.Unmarshal(inventoryData, &priorInventory); err != nil {
		t.Fatal(err)
	}
	inventoryHashPath := filepath.Join(root, orchestrator.InventoryHashFileName)
	inventoryHashData, err := os.ReadFile(inventoryHashPath)
	if err != nil {
		t.Fatal(err)
	}

	requestedAt := state.UpdatedAt.Add(time.Second).UTC()
	intent := orchestrator.CancellationIntent{
		SchemaVersion:   orchestrator.CancellationSchemaVersion,
		OrchestrationID: manifest.OrchestrationID,
		RequestID:       fmt.Sprintf("cancel-%016x", state.Sequence+1),
		Sequence:        state.Sequence + 1,
		RequestedAt:     requestedAt,
	}
	if err := intent.SetHash(); err != nil {
		t.Fatal(err)
	}
	intentData := testJSONLine(t, &intent)
	cancellationHashData := []byte(testSHA256(intentData) + "\n")

	event := orchestrator.OrchestrationEvent{
		SchemaVersion: orchestrator.EventSchemaVersion,
		Sequence:      int64(len(events) + 1),
		Time:          requestedAt,
		Event:         "cancellation_requested",
		EntityType:    "orchestration",
		EntityID:      manifest.OrchestrationID,
		From:          state.Status,
		To:            orchestrator.StatusCancelling,
		TransactionID: intent.RequestID,
	}
	eventData := testJSONLine(t, &event)
	finalEventData := append(append([]byte(nil), eventsData...), eventData...)

	newState := state
	newState.CancellationIntent = true
	newState.Status = orchestrator.StatusCancelling
	newState.Sequence = state.Sequence + 1
	newState.UpdatedAt = requestedAt
	newState.EventPrefixCount = len(events) + 1
	newState.EventPrefixByteLength = int64(len(finalEventData))
	newState.EventPrefixHash = testSHA256(finalEventData)
	if err := newState.SetHash(); err != nil {
		t.Fatal(err)
	}
	newStateData := testJSONLine(t, &newState)

	entries := append([]orchestrator.InventoryEntry(nil), priorInventory.Entries...)
	stateRel := orchestrator.StateDirName + "/" + orchestrator.StateFileName
	eventsRel := orchestrator.StateDirName + "/" + orchestrator.EventsFileName
	replaced := 0
	for i := range entries {
		switch entries[i].Path {
		case stateRel:
			entries[i].Size = int64(len(newStateData))
			entries[i].SHA256 = testSHA256(newStateData)
			replaced++
		case eventsRel:
			entries[i].Size = int64(len(finalEventData))
			entries[i].SHA256 = testSHA256(finalEventData)
			replaced++
		}
	}
	if replaced != 2 {
		t.Fatalf("replaced inventory entries = %d, want 2", replaced)
	}
	entries = append(entries,
		orchestrator.InventoryEntry{
			Path:      orchestrator.CancellationFileName,
			Type:      "cancellation_intent",
			Existence: "present",
			Size:      int64(len(intentData)),
			SHA256:    testSHA256(intentData),
			Schema:    orchestrator.CancellationSchemaVersion,
		},
		orchestrator.InventoryEntry{
			Path:      orchestrator.CancellationHashFileName,
			Type:      "hash_sidecar",
			Existence: "present",
			Size:      int64(len(cancellationHashData)),
			SHA256:    testSHA256(cancellationHashData),
			Schema:    1,
		},
	)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	rootHashData, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	intendedInventory := orchestrator.InventoryManifest{
		SchemaVersion:   orchestrator.InventorySchemaVersion,
		ExperimentID:    manifest.Experiment.ExperimentID,
		OrchestrationID: manifest.OrchestrationID,
		Entries:         entries,
		RootHash:        testSHA256(rootHashData),
	}
	intendedInventoryData := testJSONLine(t, &intendedInventory)
	intendedInventoryHashData := []byte(testSHA256(intendedInventoryData) + "\n")

	operations := []orchestrator.ArtifactOperation{
		{Operation: "create_exact", Path: orchestrator.CancellationFileName, IntentHash: testSHA256(intentData), IntentBytes: intentData, Size: int64(len(intentData))},
		{Operation: "create_exact", Path: orchestrator.CancellationHashFileName, IntentHash: testSHA256(cancellationHashData), IntentBytes: cancellationHashData, Size: int64(len(cancellationHashData))},
		{Operation: "replace_exact", Path: stateRel, PriorHash: testSHA256(stateData), IntentHash: testSHA256(newStateData), IntentBytes: newStateData, Size: int64(len(newStateData))},
		{Operation: "replace_exact", Path: orchestrator.InventoryFileName, PriorHash: testSHA256(inventoryData), IntentHash: testSHA256(intendedInventoryData), IntentBytes: intendedInventoryData, Size: int64(len(intendedInventoryData))},
		{Operation: "replace_exact", Path: orchestrator.InventoryHashFileName, PriorHash: testSHA256(inventoryHashData), IntentHash: testSHA256(intendedInventoryHashData), IntentBytes: intendedInventoryHashData, Size: int64(len(intendedInventoryHashData))},
	}
	journal := &orchestrator.TransactionJournal{
		SchemaVersion:                orchestrator.TransactionSchemaVersion,
		TransactionID:                "txn-0000000000000001",
		TransactionType:              orchestrator.TransactionTypeCancel,
		ExperimentID:                 manifest.Experiment.ExperimentID,
		OrchestrationID:              manifest.OrchestrationID,
		Sequence:                     newState.Sequence,
		PriorState:                   &state,
		IntendedState:                newState,
		PriorEventCount:              len(events),
		PriorEventByteLength:         int64(len(eventsData)),
		PriorEventPrefixHash:         testSHA256(eventsData),
		IntendedEventBytes:           eventData,
		IntendedEventHash:            testSHA256(eventData),
		IntendedFinalEventCount:      len(events) + 1,
		IntendedFinalEventByteLength: int64(len(finalEventData)),
		IntendedFinalEventHash:       testSHA256(finalEventData),
		PriorInventory:               &priorInventory,
		IntendedInventory:            intendedInventory,
		Operations:                   operations,
	}
	if err := journal.SetHash(); err != nil {
		t.Fatal(err)
	}
	if err := journal.Validate(); err != nil {
		t.Fatalf("staged pending journal validation: %v", err)
	}
	if applyProgress {
		if err := os.WriteFile(eventsPath, finalEventData, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, orchestrator.CancellationFileName), intentData, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, orchestrator.CancellationHashFileName), cancellationHashData, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	journalData := testJSONLine(t, journal)
	if err := os.WriteFile(filepath.Join(root, orchestrator.StateDirName, orchestrator.TransactionFileName), journalData, 0o644); err != nil {
		t.Fatal(err)
	}
}

func snapshotCLIRoot(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertCLISnapshotsEqual(t *testing.T, before, after map[string][]byte) {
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

func TestExperimentOrchestrationRecoverPendingCLI(t *testing.T) {
	workDir, _, experimentID := orchestrationCLIFixture(t)
	root := filepath.Join(workDir, ".apex", "experiments", experimentID, "orchestration")
	stagePendingCancellationJournal(t, root, true)

	beforeInspect := snapshotCLIRoot(t, root)
	if stdout, stderr, code := runCLI(t, workDir, "experiment", "orchestration", "inspect", experimentID); code == core.ExitOK {
		t.Fatalf("inspect accepted pending transaction: stdout=%q stderr=%q", stdout, stderr)
	}
	assertCLISnapshotsEqual(t, beforeInspect, snapshotCLIRoot(t, root))

	stdout, stderr, code := runCLI(t, workDir, "experiment", "orchestration", "recover", experimentID)
	if code != core.ExitOK {
		t.Fatalf("recover pending code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "recovery complete") {
		t.Fatalf("recover output = %q", stdout)
	}
	if _, err := os.Stat(filepath.Join(root, orchestrator.StateDirName, orchestrator.TransactionFileName)); !os.IsNotExist(err) {
		t.Fatalf("journal still present after CLI recover: %v", err)
	}

	stdout, stderr, code = runCLI(t, workDir, "experiment", "orchestration", "inspect", experimentID, "--json")
	if code != core.ExitOK {
		t.Fatalf("inspect after recover code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var view struct {
		Manifest orchestrator.OrchestrationManifest `json:"manifest"`
		State    orchestrator.OrchestrationState    `json:"state"`
		Events   []orchestrator.OrchestrationEvent  `json:"events"`
	}
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("decode inspect JSON: %v: %q", err, stdout)
	}
	if view.State.Status != orchestrator.StatusCancelling || !view.State.CancellationIntent ||
		view.State.Sequence != 2 || len(view.Events) != 2 || view.State.OrchestrationID != view.Manifest.OrchestrationID {
		t.Fatalf("unexpected state after CLI recover: %+v events=%d", view.State, len(view.Events))
	}
	if view.Events[1].Event != "cancellation_requested" || view.Events[1].From != orchestrator.StatusInitialized ||
		view.Events[1].To != orchestrator.StatusCancelling || view.Events[1].TransactionID == "" {
		t.Fatalf("unexpected cancellation event: %+v", view.Events[1])
	}
	for name, data := range snapshotCLIRoot(t, root) {
		if strings.HasPrefix(filepath.Base(name), ".apex-txn-") || strings.HasPrefix(filepath.Base(name), ".apex-tmp-") {
			t.Fatalf("temporary file remains after recovery: %s (%d bytes)", name, len(data))
		}
	}

	beforeRepeat := snapshotCLIRoot(t, root)
	stdout, stderr, code = runCLI(t, workDir, "experiment", "orchestration", "recover", experimentID, "--json")
	if code != core.ExitOK {
		t.Fatalf("repeat recover code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var repeatView map[string]any
	if err := json.Unmarshal([]byte(stdout), &repeatView); err != nil {
		t.Fatalf("decode repeated recover JSON: %v: %q", err, stdout)
	}
	assertCLISnapshotsEqual(t, beforeRepeat, snapshotCLIRoot(t, root))
}

func TestExperimentOrchestrationRecoverRejectsCorruptPendingJournalCLI(t *testing.T) {
	workDir, _, experimentID := orchestrationCLIFixture(t)
	root := filepath.Join(workDir, ".apex", "experiments", experimentID, "orchestration")
	stagePendingCancellationJournal(t, root, false)
	journalPath := filepath.Join(root, orchestrator.StateDirName, orchestrator.TransactionFileName)
	if err := os.WriteFile(journalPath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotCLIRoot(t, root)
	stdout, stderr, code := runCLI(t, workDir, "experiment", "orchestration", "recover", experimentID)
	if code == core.ExitOK {
		t.Fatalf("recover accepted corrupt journal: stdout=%q stderr=%q", stdout, stderr)
	}
	assertCLISnapshotsEqual(t, before, snapshotCLIRoot(t, root))
}

func TestExperimentOrchestrationRecoverRejectsAmbiguousPendingStateCLI(t *testing.T) {
	workDir, _, experimentID := orchestrationCLIFixture(t)
	root := filepath.Join(workDir, ".apex", "experiments", experimentID, "orchestration")
	stagePendingCancellationJournal(t, root, false)
	manifestPath := filepath.Join(root, orchestrator.ManifestFileName)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(data, []byte("tampered")...), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotCLIRoot(t, root)
	stdout, stderr, code := runCLI(t, workDir, "experiment", "orchestration", "recover", experimentID)
	if code == core.ExitOK {
		t.Fatalf("recover accepted ambiguous pending state: stdout=%q stderr=%q", stdout, stderr)
	}
	assertCLISnapshotsEqual(t, before, snapshotCLIRoot(t, root))
	if _, err := os.Stat(filepath.Join(root, orchestrator.StateDirName, orchestrator.TransactionFileName)); err != nil {
		t.Fatalf("ambiguous recovery did not preserve journal: %v", err)
	}
}
