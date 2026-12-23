package orchestrator

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

func validExperiment() *experiment.Experiment {
	prompt := "Fix the greeting function."
	return &experiment.Experiment{
		SchemaVersion: experiment.SchemaVersion,
		ID:            "orchestration-test",
		Name:          "Orchestration test",
		Benchmark: experiment.BenchmarkRef{
			SuiteID:             "agent-fix",
			SuiteVersion:        "1.0.0",
			SuiteHash:           repeatTest("1", 64),
			TaskID:              "fix-greeting",
			TaskDefinitionHash:  repeatTest("2", 64),
			FixtureManifestHash: repeatTest("3", 64),
		},
		Design: experiment.Design{Type: experiment.DesignPaired, Repetitions: 2, ControlID: "control"},
		Pairing: experiment.PairingPolicy{
			Mode:        experiment.DesignPaired,
			Key:         []string{"benchmark.task_id", "random.seed"},
			Match:       []string{"benchmark.task_id", "agent.adapter", "environment.fingerprint"},
			AllowedDiff: []string{"condition.skill"},
		},
		Randomization: experiment.RandomizationPolicy{Algorithm: experiment.RandomizationAlgorithm, AlgorithmVersion: experiment.RandomizationAlgorithmVersion, Seed: stringPointerTest("test-seed"), BlockSize: 1},
		Conditions: []experiment.Condition{
			{ID: "control", Role: experiment.RoleControl, Agent: experiment.AgentConfiguration{Adapter: "opencode", AdapterVersion: "1", Profile: "test", ToolPermissions: []experiment.PermissionRule{{Action: "shell", Effect: "deny", Resource: "*"}}}, Model: experiment.ModelConfiguration{Provider: "test", RequestedModel: "model-a", SamplingAvailable: false}, Skill: experiment.SkillConfiguration{Mode: experiment.SkillDisabled}, Prompt: experiment.PromptConfiguration{Text: prompt, Fingerprint: shaTest(prompt)}, Environment: experiment.EnvironmentConfiguration{Metadata: map[string]string{"os": "linux"}}},
			{ID: "treatment", Role: experiment.RoleTreatment, Agent: experiment.AgentConfiguration{Adapter: "opencode", AdapterVersion: "1", Profile: "test", ToolPermissions: []experiment.PermissionRule{{Action: "shell", Effect: "deny", Resource: "*"}}}, Model: experiment.ModelConfiguration{Provider: "test", RequestedModel: "model-a", SamplingAvailable: false}, Skill: experiment.SkillConfiguration{Mode: experiment.SkillFull, SourceHash: repeatTest("4", 64), ArtifactHash: repeatTest("5", 64)}, Prompt: experiment.PromptConfiguration{Text: prompt, Fingerprint: shaTest(prompt)}, Environment: experiment.EnvironmentConfiguration{Metadata: map[string]string{"os": "linux"}}},
		},
		Execution: experiment.ExecutionPolicy{PerTrialTimeoutSeconds: 30, ExperimentTimeoutSeconds: 300, MaxConcurrency: 2, ContinueOnFailure: true},
	}
}

func repeatTest(value string, count int) string {
	out := []byte{}
	for len(out) < count {
		out = append(out, value[0])
	}
	return string(out)
}

func stringPointerTest(value string) *string { return &value }

func shaTest(value string) string {
	return sha256Bytes([]byte(value))
}

func persistPlanning(t *testing.T) (string, *experiment.Experiment, string) {
	t.Helper()
	apex := t.TempDir()
	e := validExperiment()
	set, pairs, err := experiment.Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := experiment.WriteManifest(apex, e); err != nil {
		t.Fatal(err)
	}
	if err := experiment.WritePlanningSet(apex, e.ID, set, pairs); err != nil {
		t.Fatal(err)
	}
	if _, err := experiment.Activate(apex, e.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	root, err := OrchestrationRoot(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	return apex, e, root
}

func snapshotForTest(root string) map[string][]byte {
	out := make(map[string][]byte)
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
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
		out[rel] = data
		return nil
	}); err != nil {
		panic(fmt.Sprintf("snapshot %s: %v", root, err))
	}
	return out
}

func TestInitializeAndInspect(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{SchemaVersion: PolicySchemaVersion, MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024, RetryCount: 0}
	manifest, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	journalPath := filepath.Join(root, StateDirName, TransactionFileName)
	if data, err := os.ReadFile(journalPath); err == nil {
		t.Logf("journal remains: %s", data)
	}
	manifestRoot, state, _, err := Inspect(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateInventoryWithIdentity(root, e.ID, manifestRoot.OrchestrationID); err != nil {
		t.Fatalf("inventory after initialize: %v", err)
	}
	manifestData, err := os.ReadFile(filepath.Join(root, ManifestFileName))
	if err != nil {
		t.Fatal("manifest read", err)
	}
	var decodedManifest OrchestrationManifest
	if err := decodeStrictJSON(manifestData, &decodedManifest); err != nil {
		t.Fatal("manifest decode", err)
	}
	if err := decodedManifest.Validate(); err != nil {
		t.Fatal("manifest validate", err)
	}
	var decodedState OrchestrationState
	if err := readStrictJSON(filepath.Join(root, StateDirName, StateFileName), MaxStateBytes, &decodedState); err != nil {
		t.Fatal("state read", err)
	}
	if err := decodedState.Validate(); err != nil {
		t.Fatal("state validate", err)
	}
	eventsRaw, eventsBytes, err := readEvents(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal("events read", err)
	}
	if len(eventsRaw) != decodedState.EventPrefixCount || int64(len(eventsBytes)) != decodedState.EventPrefixByteLength || sha256Bytes(eventsBytes) != decodedState.EventPrefixHash {
		t.Fatalf("state/event mismatch count=%d/%d bytes=%d/%d hash=%s/%s", len(eventsRaw), decodedState.EventPrefixCount, len(eventsBytes), decodedState.EventPrefixByteLength, sha256Bytes(eventsBytes), decodedState.EventPrefixHash)
	}
	if present, err := pathExists(filepath.Join(root, StateDirName, TransactionFileName)); err != nil || present {
		if err == nil {
			t.Fatalf("pending transaction remains")
		}
		t.Fatal(err)
	}
	gotManifest, state, events, err := Inspect(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotManifest.OrchestrationID != manifest.OrchestrationID || state.Status != StatusInitialized || len(events) != 1 {
		t.Fatalf("unexpected initialization: manifest=%+v state=%+v events=%+v", gotManifest, state, events)
	}
}

func TestInitializationDoesNotOverwrite(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(filepath.Join(apex, "experiments", e.ID, OrchestrationDirName), ManifestFileName))
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); !errors.Is(err, ErrImmutable) {
		t.Fatalf("second initialization error = %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(filepath.Join(apex, "experiments", e.ID, OrchestrationDirName), ManifestFileName))
	if !bytes.Equal(before, after) {
		t.Fatal("second initialization changed manifest")
	}
}

func TestStatusIsReadOnly(t *testing.T) {
	apex, e, root := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	before := snapshotForTest(root)
	if _, _, _, err := Inspect(apex, e.ID); err != nil {
		t.Fatal(err)
	}
	after := snapshotForTest(root)
	if len(before) != len(after) {
		t.Fatal("status changed inventory")
	}
	for path, data := range before {
		if !bytes.Equal(data, after[path]) {
			t.Fatalf("status changed artifact %s", path)
		}
	}
}

func TestCancellationIsDurableAndIdempotent(t *testing.T) {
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
	before := snapshotForTest(root)
	again, err := Cancellation(apex, e.ID)
	if err == nil {
		t.Fatal("repeated cancellation unexpectedly succeeded")
	}
	if again != nil {
		t.Fatal("repeated cancellation returned intent")
	}
	after := snapshotForTest(root)
	for path, data := range before {
		if !bytes.Equal(data, after[path]) {
			t.Fatalf("repeated cancellation changed artifact %s", path)
		}
	}
	if intent.RequestID == "" {
		t.Fatal("cancellation intent missing request ID")
	}
}

func TestUnexpectedInventoryArtifactRejected(t *testing.T) {
	apex, e, _ := persistPlanning(t)
	policy := InitialPolicy{MaxWorkers: 1, QueueCapacity: 1, PerTrialTimeoutSec: 30, ExperimentTimeoutSec: 300, MaxOutputBytes: 1024}
	if _, err := Initialize(InitializeOptions{ApexDir: apex, ExperimentID: e.ID, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	root, _ := OrchestrationRoot(apex, e.ID)
	if err := os.WriteFile(filepath.Join(root, "unexpected.txt"), []byte("unexpected"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unexpected artifact error = %v", err)
	}
}
