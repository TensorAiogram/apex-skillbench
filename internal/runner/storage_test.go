package runner

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
	"github.com/apex-skillbench/apex-skillbench/internal/workspace"
)

func sampleRun() Run {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	return Run{
		SchemaVersion:       RunSchemaVersion,
		ID:                  "run-20261222t120000z-a1b2c3d4",
		Suite:               SuiteIdentity{ID: "sample-suite", Version: "1.2.3"},
		TaskID:              "sample-task",
		FixtureManifestHash: strings.Repeat("a", 64),
		DefinitionHash:      strings.Repeat("b", 64),
		CreatedAt:           now,
		UpdatedAt:           now,
		Status:              StatusReady,
		Workspace: WorkspaceInfo{
			Directory:     WorkspaceDirName,
			SourceFixture: "fixtures/sample-task",
			ManifestFile:  ManifestFileName,
			FileCount:     2,
			TotalBytes:    10,
		},
		Execution: ExecutionConfig{
			TimeoutSeconds:    30,
			MaxOutputBytes:    4096,
			ContinueOnFailure: true,
		},
		Files: RunFiles{
			Definition: DefinitionFileName,
			Manifest:   ManifestFileName,
			Results:    ResultsFileName,
			Trace:      TraceFileName,
		},
	}
}

func TestValidateRunRejectsBadMetadata(t *testing.T) {
	cases := map[string]func(*Run){
		"schema":                 func(r *Run) { r.SchemaVersion = 2 },
		"run id":                 func(r *Run) { r.ID = "../escape" },
		"suite id":               func(r *Run) { r.Suite.ID = "Bad_ID" },
		"task id":                func(r *Run) { r.TaskID = "" },
		"status":                 func(r *Run) { r.Status = "RUNNING" },
		"created":                func(r *Run) { r.CreatedAt = time.Time{} },
		"manifest hash":          func(r *Run) { r.FixtureManifestHash = "short" },
		"definition":             func(r *Run) { r.DefinitionHash = strings.ToUpper(strings.Repeat("a", 64)) },
		"workspace dir":          func(r *Run) { r.Workspace.Directory = "../outside" },
		"workspace dir nested":   func(r *Run) { r.Workspace.Directory = "nested/workspace" },
		"workspace dir other":    func(r *Run) { r.Workspace.Directory = "other" },
		"fixture":                func(r *Run) { r.Workspace.SourceFixture = "/abs" },
		"fixture traversal":      func(r *Run) { r.Workspace.SourceFixture = "../fixtures/task" },
		"fixture unnormalized":   func(r *Run) { r.Workspace.SourceFixture = "fixtures/./task" },
		"manifest file":          func(r *Run) { r.Workspace.ManifestFile = "" },
		"manifest file nested":   func(r *Run) { r.Workspace.ManifestFile = "nested/manifest.json" },
		"manifest file other":    func(r *Run) { r.Workspace.ManifestFile = "other.json" },
		"definition file nested": func(r *Run) { r.Files.Definition = "nested/definition.json" },
		"definition file other":  func(r *Run) { r.Files.Definition = "other.json" },
		"run manifest nested":    func(r *Run) { r.Files.Manifest = "nested/manifest.json" },
		"run manifest other":     func(r *Run) { r.Files.Manifest = "other.json" },
		"results file nested":    func(r *Run) { r.Files.Results = "nested/results.json" },
		"results file other":     func(r *Run) { r.Files.Results = "out/results.json" },
		"trace file nested":      func(r *Run) { r.Files.Trace = "nested/trace.jsonl" },
		"trace file other":       func(r *Run) { r.Files.Trace = "trace.json" },
		"negative":               func(r *Run) { r.Workspace.TotalBytes = -1 },
		"timeout":                func(r *Run) { r.Execution.TimeoutSeconds = 0 },
		"output":                 func(r *Run) { r.Execution.MaxOutputBytes = 0 },
		"files":                  func(r *Run) { r.Files.Results = "../results.json" },
		"skill":                  func(r *Run) { r.Skill = &SkillIdentity{ID: "ok", ContentHash: "bad"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := sampleRun()
			mutate(&r)
			if err := ValidateRun(r); !errors.Is(err, ErrRunInvalid) {
				t.Fatalf("expected ErrRunInvalid, got %v", err)
			}
		})
	}
	if err := ValidateRun(sampleRun()); err != nil {
		t.Fatalf("sample run should be valid: %v", err)
	}
}

func TestValidateRunAgentResultHash(t *testing.T) {
	r := sampleRun()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	r.Files.AgentResult = AgentResultFileName
	r.Submission = &SubmissionInfo{
		Directory: SubmissionDirName, InitialManifestHash: r.FixtureManifestHash,
	}
	r.AgentState = &AgentState{
		Status: AgentCompleted, Adapter: "fake-agent", AdapterVersion: "1.0.0",
		StartedAt: now, CompletedAt: &now, ResultFile: AgentResultFileName,
		ResultHash: strings.Repeat("c", 64),
	}
	if err := ValidateRun(r); err != nil {
		t.Fatalf("valid result hash rejected: %v", err)
	}
	for name, mutate := range map[string]func(*Run){
		"malformed hash":          func(r *Run) { r.AgentState.ResultHash = "bad" },
		"missing completed hash":  func(r *Run) { r.AgentState.ResultHash = "" },
		"missing result file":     func(r *Run) { r.AgentState.ResultFile = "" },
		"missing run result file": func(r *Run) { r.Files.AgentResult = "" },
		"completed with error": func(r *Run) {
			r.AgentState.Error = &RunError{Code: "provider_error", Message: "failed"}
		},
		"failed without error": func(r *Run) { r.AgentState.Status = AgentFailed },
	} {
		t.Run(name, func(t *testing.T) {
			copy := r
			state := *r.AgentState
			copy.AgentState = &state
			mutate(&copy)
			if err := ValidateRun(copy); !errors.Is(err, ErrRunInvalid) {
				t.Fatalf("ValidateRun = %v, want ErrRunInvalid", err)
			}
		})
	}
	interrupted := r
	interruptedState := *r.AgentState
	interrupted.AgentState = &interruptedState
	interrupted.AgentState.Status = AgentFailed
	interrupted.AgentState.ResultHash = ""
	interrupted.AgentState.Error = &RunError{Code: "agent_execution_interrupted", Message: "interrupted"}
	if err := ValidateRun(interrupted); err != nil {
		t.Fatalf("valid interrupted recovery representation rejected: %v", err)
	}
}

func TestRunPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := sampleRun()
	if err := SaveRun(dir, want); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	got, err := LoadRun(dir)
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if got.ID != want.ID || got.Status != want.Status || got.TaskID != want.TaskID ||
		got.FixtureManifestHash != want.FixtureManifestHash || got.DefinitionHash != want.DefinitionHash ||
		got.Workspace != want.Workspace || got.Execution != want.Execution || got.Files != want.Files {
		t.Fatalf("round trip mismatch:\n got=%+v\nwant=%+v", got, want)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".apex-tmp-") {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
}

func TestLoadRunHandlesCorruption(t *testing.T) {
	cases := map[string]string{
		"malformed": `{"schema_version": 1,`,
		"unknown":   `{"schema_version": 1, "unknown": true}`,
		"trailing":  `{"schema_version": 1} {}`,
		"wrong version": func() string {
			r := sampleRun()
			r.SchemaVersion = 99
			data, _ := marshalJSON(r)
			return string(data)
		}(),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, RunFileName), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadRun(dir); !errors.Is(err, ErrRunInvalid) {
				t.Fatalf("expected ErrRunInvalid, got %v", err)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		if _, err := LoadRun(t.TempDir()); !errors.Is(err, ErrRunInvalid) {
			t.Fatalf("expected ErrRunInvalid, got %v", err)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation requires Unix-like permissions")
		}
		dir := t.TempDir()
		target := filepath.Join(t.TempDir(), "run.json")
		data, _ := marshalJSON(sampleRun())
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, RunFileName)); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		if _, err := LoadRun(dir); !errors.Is(err, ErrRunInvalid) {
			t.Fatalf("expected ErrRunInvalid for symlink run.json, got %v", err)
		}
	})
}

func TestWriteFileAtomicDurableModeAndNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "atomic.json")
	if err := writeFileAtomic(path, []byte("{\n  \"ok\": true\n}\n"), 0o640); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "{\n  \"ok\": true\n}\n" {
		t.Fatalf("unexpected atomic file content: %q", got)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if gotMode := info.Mode().Perm(); gotMode != 0o640 {
			t.Fatalf("atomic file mode = %04o, want 0640", gotMode)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".apex-tmp-") {
			t.Fatalf("temporary atomic-write file left behind: %s", entry.Name())
		}
	}
}

func TestCreateRunDirNeverOverwrites(t *testing.T) {
	runsDir := filepath.Join(t.TempDir(), "runs")
	first, err := CreateRunDir(runsDir, "run-fixed")
	if err != nil {
		t.Fatalf("CreateRunDir: %v", err)
	}
	marker := filepath.Join(first, "marker.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = CreateRunDir(runsDir, "run-fixed")
	if !errors.Is(err, ErrRunExists) {
		t.Fatalf("expected ErrRunExists, got %v", err)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "keep" {
		t.Fatalf("existing run was modified: %q %v", got, err)
	}
	if _, err := CreateRunDir(runsDir, "../escape"); !errors.Is(err, ErrRunInvalid) {
		t.Fatalf("expected ErrRunInvalid for unsafe id, got %v", err)
	}
}

func sampleDefinition() TaskDefinition {
	return TaskDefinition{
		SchemaVersion: DefinitionSchemaVersion,
		SuiteID:       "sample-suite",
		SuiteVersion:  "1.2.3",
		Task: benchmark.Task{
			ID:   "sample-task",
			Name: "Sample task",
			Evaluation: benchmark.Evaluation{
				Checks: []benchmark.Check{{Name: "exists", Type: benchmark.CheckFileExists, Path: "a.txt"}},
			},
		},
	}
}

func TestDefinitionRoundTripAndTamperDetection(t *testing.T) {
	dir := t.TempDir()
	def := sampleDefinition()
	hash, err := WriteDefinition(dir, def)
	if err != nil {
		t.Fatalf("WriteDefinition: %v", err)
	}
	if len(hash) != 64 {
		t.Fatalf("hash = %q", hash)
	}
	r := sampleRun()
	r.DefinitionHash = hash
	r.Suite.ID = def.SuiteID
	r.TaskID = def.Task.ID
	got, err := LoadDefinition(dir, r)
	if err != nil {
		t.Fatalf("LoadDefinition: %v", err)
	}
	if got.Task.ID != def.Task.ID || got.Task.Evaluation.Checks[0].Path != "a.txt" {
		t.Fatalf("definition mismatch: %+v", got)
	}

	data, err := os.ReadFile(filepath.Join(dir, DefinitionFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DefinitionFileName), append(data, []byte(" ")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDefinition(dir, r); !errors.Is(err, ErrDefinitionMismatch) {
		t.Fatalf("expected ErrDefinitionMismatch, got %v", err)
	}
}

func TestDefinitionLoadHandlesCorruptedJSON(t *testing.T) {
	dir := t.TempDir()
	data := []byte(`{"schema_version": 1, "suite_id": "sample-suite", "task": {`)
	sum := sha256.Sum256(data)
	if err := os.WriteFile(filepath.Join(dir, DefinitionFileName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	r := sampleRun()
	r.DefinitionHash = hex.EncodeToString(sum[:])
	if _, err := LoadDefinition(dir, r); !errors.Is(err, ErrRunInvalid) {
		t.Fatalf("expected ErrRunInvalid, got %v", err)
	}
}

func TestTraceWriterOrderingAndValidation(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), TraceFileName)
	w, err := OpenTraceWriter(path, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Append(TraceEvent{Event: EventRunCreated, Status: StatusPending}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if err := w.Append(TraceEvent{Event: EventLifecycleTransition, From: StatusPending, To: StatusPreparing, Status: StatusPreparing}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	events, err := ReadTrace(path)
	if err != nil {
		t.Fatalf("ReadTrace: %v", err)
	}
	if len(events) != 2 || events[0].Sequence != 1 || events[1].Sequence != 2 {
		t.Fatalf("unexpected trace: %+v", events)
	}
	if events[0].Event != EventRunCreated || events[1].To != StatusPreparing {
		t.Fatalf("unexpected trace events: %+v", events)
	}

	w2, err := OpenTraceWriter(path, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if err := w2.Append(TraceEvent{Event: EventWorkspacePrepared}); err != nil {
		t.Fatal(err)
	}
	if err := w2.Close(); err != nil {
		t.Fatal(err)
	}
	events, err = ReadTrace(path)
	if err != nil || len(events) != 3 || events[2].Sequence != 3 {
		t.Fatalf("trace did not continue sequence: %+v, %v", events, err)
	}

	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("argv")) || bytes.Contains(raw, []byte("stdout")) {
		t.Fatalf("trace unexpectedly contains command fields: %s", raw)
	}
}

func TestReadTraceRejectsCorruption(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	line := func(seq int, event string) string {
		data, _ := marshalJSON(TraceEvent{SchemaVersion: TraceSchemaVersion, Sequence: seq, Time: now, Event: event})
		return strings.TrimSpace(string(data))
	}
	cases := map[string]string{
		"empty file line": "\n",
		"malformed":       "{",
		"bad sequence":    line(2, EventRunCreated) + "\n",
		"bad version":     strings.Replace(line(1, EventRunCreated), `"schema_version": 1`, `"schema_version": 9`, 1) + "\n",
		"missing event":   strings.Replace(line(1, EventRunCreated), `"event": "run_created"`, `"event": ""`, 1) + "\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), TraceFileName)
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadTrace(path); err == nil {
				t.Fatal("expected trace read error")
			}
			if _, err := OpenTraceWriter(path, nil); err == nil {
				t.Fatal("expected OpenTraceWriter to reject corrupt trace")
			}
		})
	}
}

func TestManifestReadRejectsMalformedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ManifestFileName)
	if err := os.WriteFile(path, []byte(`{"schema_version": 1,`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.ReadManifest(path); !errors.Is(err, workspace.ErrManifest) {
		t.Fatalf("expected workspace.ErrManifest, got %v", err)
	}
}
