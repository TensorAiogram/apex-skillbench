package experiment

import (
	"bufio"
	"bytes"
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
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ExperimentsDirName            = "experiments"
	ManifestFileName              = "experiment.json"
	ManifestHashFileName          = "experiment.sha256"
	StateDirName                  = "state"
	StateFileName                 = "experiment-state.json"
	EventsFileName                = "events.jsonl"
	PlansDirName                  = "plans"
	TrialsPlanFileName            = "trials.json"
	TrialsDirName                 = "trials"
	PairsDirName                  = "pairs"
	AttemptsDirName               = "attempts"
	ArtifactsDirName              = "artifacts"
	ReportsDirName                = "reports"
	PlanningCompleteFileName      = "planning-complete.json"
	PlanningCompleteSchemaVersion = 1
	MaxExperimentJSONBytes        = 2 << 20
	MaxPlanJSONBytes              = 8 << 20
	MaxStateJSONBytes             = 1 << 20
	MaxEventFileBytes             = 4 << 20
)

const (
	EventExperimentCreated   = "experiment_created"
	EventExperimentValidated = "experiment_validated"
	EventExperimentActivated = "experiment_activated"
)

var (
	ErrNotFound   = errors.New("experiment artifact not found")
	ErrImmutable  = errors.New("experiment artifact is immutable")
	ErrCorrupt    = errors.New("corrupt experiment artifact")
	ErrIncomplete = errors.New("incomplete experiment planning")
)

var experimentIDPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// persistenceFaultHook is a test-only injection point for interrupted writes.
var persistenceFaultHook func(operation string) error

func runPersistenceFaultHook(operation string) error {
	if persistenceFaultHook != nil {
		return persistenceFaultHook(operation)
	}
	return nil
}

type PlanningCompleteMarker struct {
	SchemaVersion  int       `json:"schema_version"`
	ExperimentID   string    `json:"experiment_id"`
	ExperimentHash string    `json:"experiment_hash"`
	PlanHash       string    `json:"plan_hash"`
	CompletedAt    time.Time `json:"completed_at"`
}

func ValidateIdentifier(id string) error {
	if id == "" || len(id) > 96 || !experimentIDPattern.MatchString(id) {
		return fmt.Errorf("invalid experiment identifier %q", id)
	}
	if filepath.IsAbs(id) || strings.ContainsAny(id, `/\\`) || filepath.Base(id) != id {
		return fmt.Errorf("invalid experiment identifier %q", id)
	}
	return nil
}

func ExperimentRoot(apexDir, experimentID string) (string, error) {
	if err := ValidateIdentifier(experimentID); err != nil {
		return "", err
	}
	return filepath.Join(apexDir, ExperimentsDirName, experimentID), nil
}

func CreateLayout(apexDir, experimentID string) (string, error) {
	lock, err := acquireExperimentParentLock(apexDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = lock.Release() }()
	return createLayoutLocked(apexDir, experimentID)
}

func createLayoutLocked(apexDir, experimentID string) (string, error) {
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return "", err
	}
	if err := ensureNoSymlinkComponents(filepath.Dir(root)); err != nil {
		return "", err
	}
	if info, err := os.Lstat(root); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("experiment root must be a real directory")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	for _, rel := range []string{"", StateDirName, PlansDirName, TrialsDirName, PairsDirName, AttemptsDirName, ArtifactsDirName, ReportsDirName} {
		path := root
		if rel != "" {
			path = filepath.Join(root, rel)
		}
		if err := ensureDirStrict(path, 0o755); err != nil {
			return "", err
		}
	}
	return root, nil
}

func preflightNewExperimentRoot(root string) error {
	info, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: experiment root must be a real directory", ErrCorrupt)
	}
	dirs := []string{root}
	for _, name := range []string{StateDirName, PlansDirName, TrialsDirName, PairsDirName, AttemptsDirName, ArtifactsDirName, ReportsDirName} {
		dirs = append(dirs, filepath.Join(root, name))
	}
	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: experiment layout contains a non-directory entry: %s", ErrCorrupt, dir)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return ErrImmutable
		}
	}
	return nil
}

func ensureDirStrict(path string, perm os.FileMode) error {
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("path must be a real directory: %s", path)
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(path, perm); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("path must be a real directory: %s", path)
	}
	return nil
}

func WriteManifest(apexDir string, e *Experiment) (string, error) {
	if err := Validate(e); err != nil {
		return "", err
	}
	if err := e.FillFingerprints(); err != nil {
		return "", err
	}
	root, err := ExperimentRoot(apexDir, e.ID)
	if err != nil {
		return "", err
	}
	data, err := MarshalManifest(e)
	if err != nil {
		return "", err
	}
	parentLock, err := acquireExperimentParentLock(apexDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = parentLock.Release() }()
	if err := ensureNoSymlinkComponents(apexDir); err != nil {
		return "", err
	}
	if err := ensureNoSymlinkComponents(root); err != nil {
		return "", err
	}
	manifestPath := filepath.Join(root, ManifestFileName)
	if err := preflightNewExperimentRoot(root); err != nil {
		return "", err
	}
	if err := runPersistenceFaultHook("manifest:before_layout"); err != nil {
		return "", err
	}
	if _, err := createLayoutLocked(apexDir, e.ID); err != nil {
		return "", err
	}
	if err := writeAtomicRegular(manifestPath, data, 0o644); err != nil {
		return "", err
	}
	if err := runPersistenceFaultHook("manifest:after_manifest"); err != nil {
		return "", err
	}
	if err := writeHashAtomic(filepath.Join(root, ManifestHashFileName), data); err != nil {
		return "", err
	}
	if err := runPersistenceFaultHook("manifest:after_manifest_hash"); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	state := ExperimentState{
		SchemaVersion:    StateSchemaVersion,
		ExperimentID:     e.ID,
		Status:           StatusDraft,
		ManifestHash:     e.ManifestHash,
		PlanningComplete: false,
		UpdatedAt:        now,
	}
	journal, err := makeTransitionJournal(e.ID, e.ManifestHash, nil, nil, nil,
		ExperimentEvent{SchemaVersion: EventSchemaVersion, Time: now, Event: EventExperimentCreated, To: StatusDraft}, state)
	if err != nil {
		return "", err
	}
	if err := runPersistenceFaultHook("transition:before_intent"); err != nil {
		return "", err
	}
	if err := writeTransitionIntent(root, journal); err != nil {
		return "", err
	}
	if err := runPersistenceFaultHook("transition:after_intent"); err != nil {
		return "", err
	}
	if err := runPersistenceFaultHook("manifest:before_state"); err != nil {
		return "", err
	}
	if err := finishTransitionLocked(root, journal); err != nil {
		return "", err
	}
	if err := runPersistenceFaultHook("manifest:after_state"); err != nil {
		return "", err
	}
	return root, nil
}

// readManifestArtifact reads and validates only the immutable manifest and its
// sidecar. Callers that expose public strict reads must also validate the
// lifecycle tree through loadValidatedSnapshot.
func readManifestArtifact(apexDir, experimentID string) (*Experiment, error) {
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	if err := ensureNoSymlinkComponents(apexDir); err != nil {
		return nil, err
	}
	if err := ensureNoSymlinkComponents(root); err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(root, ManifestFileName)
	data, err := readArtifact(manifestPath, MaxExperimentJSONBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			has, evidenceErr := experimentHasArtifacts(root)
			if evidenceErr != nil {
				return nil, fmt.Errorf("%w: %v", ErrCorrupt, evidenceErr)
			}
			if has {
				return nil, fmt.Errorf("%w: experiment manifest is missing but other experiment artifacts exist", ErrCorrupt)
			}
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := verifyHash(filepath.Join(root, ManifestHashFileName), data); err != nil {
		return nil, err
	}
	var e Experiment
	if err := decodeStrictJSON(data, &e); err != nil {
		return nil, fmt.Errorf("%w: cannot decode experiment manifest: %v", ErrCorrupt, err)
	}
	if err := Validate(&e); err != nil {
		return nil, err
	}
	if e.ID != experimentID {
		return nil, fmt.Errorf("%w: manifest experiment ID mismatch", ErrCorrupt)
	}
	if err := validatePersistedFingerprints(&e); err != nil {
		return nil, err
	}
	return &e, nil
}

func MarshalManifest(e *Experiment) ([]byte, error) {
	if e == nil {
		return nil, fmt.Errorf("experiment is nil")
	}
	data, err := MarshalJSON(e)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxExperimentJSONBytes {
		return nil, fmt.Errorf("experiment manifest exceeds %d bytes", MaxExperimentJSONBytes)
	}
	return data, nil
}

func MarshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeStrictJSON(data []byte, v any) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("JSON input is not valid UTF-8")
	}
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("trailing JSON data")
	}
	return nil
}

func WritePlanningSet(apexDir, experimentID string, set *TrialPlanSet, pairs []PlannedPair) error {
	lock, err := acquireExperimentParentLock(apexDir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if err := recoverPendingTransitionIfAnyLocked(apexDir, experimentID); err != nil {
		return err
	}
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return err
	}
	manifest, state := snapshot.manifest, snapshot.state
	if state.PlanningComplete {
		return ErrImmutable
	}
	if err := validatePlanningSetForWrite(manifest, experimentID, set, pairs); err != nil {
		return err
	}
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	if err := preflightImmutablePlanningPaths(root, set, pairs, true); err != nil {
		return err
	}
	if err := writeTrialPlansLocked(root, set); err != nil {
		return err
	}
	if err := runPersistenceFaultHook("planning:after_trials"); err != nil {
		return err
	}
	if err := writePairsLocked(root, pairs); err != nil {
		return err
	}
	if err := runPersistenceFaultHook("planning:after_pairs"); err != nil {
		return err
	}
	if err := runPersistenceFaultHook("planning:before_marker"); err != nil {
		return err
	}
	persistedSet, _, err := readPlanArtifacts(apexDir, experimentID, manifest)
	if err != nil {
		return err
	}
	if persistedSet.PlanHash != set.PlanHash {
		return fmt.Errorf("%w: persisted plan hash differs from planned hash", ErrCorrupt)
	}
	completedAt := lifecycleTimestamp(state.UpdatedAt)
	if err := writePlanningCompleteLocked(root, manifest, set, completedAt); err != nil {
		return err
	}
	if err := runPersistenceFaultHook("planning:after_marker_before_state"); err != nil {
		return err
	}
	state.PlanningComplete = true
	state.UpdatedAt = completedAt
	if err := runPersistenceFaultHook("planning:before_state"); err != nil {
		return err
	}
	if err := writeStateAtomic(root, state); err != nil {
		return err
	}
	if err := runPersistenceFaultHook("planning:after_state"); err != nil {
		return err
	}
	return nil
}

func validatePlanningSetForWrite(manifest *Experiment, experimentID string, set *TrialPlanSet, pairs []PlannedPair) error {
	if set == nil {
		return fmt.Errorf("trial plan set is required")
	}
	if set.ExperimentID != experimentID {
		return fmt.Errorf("trial plan set experiment ID mismatch")
	}
	expectedSet, expectedPairs, err := Expand(manifest)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(set, expectedSet) {
		return fmt.Errorf("trial plan set does not match manifest")
	}
	if manifest.Design.Type == DesignUnpaired {
		if len(pairs) != 0 {
			return fmt.Errorf("unpaired experiment must not persist pairs")
		}
	} else if !reflect.DeepEqual(pairs, expectedPairs) {
		return fmt.Errorf("planned pairs do not match manifest or compatibility policy")
	}
	return nil
}

func WriteTrialPlans(apexDir, experimentID string, set *TrialPlanSet) error {
	lock, err := acquireExperimentParentLock(apexDir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if err := recoverPendingTransitionIfAnyLocked(apexDir, experimentID); err != nil {
		return err
	}
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return err
	}
	manifest, state := snapshot.manifest, snapshot.state
	if state.PlanningComplete {
		return ErrImmutable
	}
	if set == nil {
		return fmt.Errorf("trial plan set is required")
	}
	expectedSet, _, err := Expand(manifest)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(set, expectedSet) {
		return fmt.Errorf("trial plan set does not match manifest")
	}
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	if err := preflightTrialPlanPaths(root, set); err != nil {
		return err
	}
	return writeTrialPlansLocked(root, set)
}

func WritePairs(apexDir, experimentID string, pairs []PlannedPair) error {
	lock, err := acquireExperimentParentLock(apexDir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if err := recoverPendingTransitionIfAnyLocked(apexDir, experimentID); err != nil {
		return err
	}
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return err
	}
	manifest, state := snapshot.manifest, snapshot.state
	if state.PlanningComplete {
		return ErrImmutable
	}
	expectedSet, expectedPairs, err := Expand(manifest)
	if err != nil {
		return err
	}
	_ = expectedSet
	if manifest.Design.Type == DesignUnpaired {
		if len(pairs) != 0 {
			return fmt.Errorf("unpaired experiment must not persist pairs")
		}
	} else if !reflect.DeepEqual(pairs, expectedPairs) {
		return fmt.Errorf("planned pairs do not match manifest or compatibility policy")
	}
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	if err := preflightPairPaths(root, pairs); err != nil {
		return err
	}
	return writePairsLocked(root, pairs)
}

func WritePlanningComplete(apexDir, experimentID string, planHash string) error {
	lock, err := acquireExperimentParentLock(apexDir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if err := recoverPendingTransitionIfAnyLocked(apexDir, experimentID); err != nil {
		return err
	}
	if err := validateDigest("plan_hash", planHash); err != nil {
		return err
	}
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return err
	}
	manifest, state := snapshot.manifest, snapshot.state
	if state.PlanningComplete {
		return ErrImmutable
	}
	persistedSet, _, err := readPlanArtifacts(apexDir, experimentID, manifest)
	if err != nil {
		return err
	}
	if persistedSet.PlanHash != planHash {
		return fmt.Errorf("plan hash does not match persisted planning artifacts")
	}
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	if err := preflightMarkerPaths(root, true); err != nil {
		return err
	}
	completedAt := lifecycleTimestamp(state.UpdatedAt)
	if err := writePlanningCompleteLocked(root, manifest, persistedSet, completedAt); err != nil {
		return err
	}
	state.PlanningComplete = true
	state.UpdatedAt = completedAt
	return writeStateAtomic(root, state)
}

func preflightImmutablePlanningPaths(root string, set *TrialPlanSet, pairs []PlannedPair, includeMarker bool) error {
	if err := preflightTrialPlanPaths(root, set); err != nil {
		return err
	}
	if err := preflightPairPaths(root, pairs); err != nil {
		return err
	}
	if includeMarker {
		if err := preflightMarkerPaths(root, true); err != nil {
			return err
		}
	}
	return nil
}

func preflightTrialPlanPaths(root string, set *TrialPlanSet) error {
	paths := make([]string, 0, 2+len(set.Trials)*2)
	paths = append(paths,
		filepath.Join(root, PlansDirName, TrialsPlanFileName),
		filepath.Join(root, PlansDirName, "trials.sha256"),
	)
	for _, trial := range set.Trials {
		if err := ValidateIdentifier(trial.TrialID); err != nil {
			return err
		}
		paths = append(paths,
			filepath.Join(root, TrialsDirName, trial.TrialID+".json"),
			filepath.Join(root, TrialsDirName, trial.TrialID+".sha256"),
		)
	}
	return preflightAbsentPaths(paths)
}

func preflightPairPaths(root string, pairs []PlannedPair) error {
	paths := make([]string, 0, len(pairs)*2)
	for _, pair := range pairs {
		if err := ValidateIdentifier(pair.PairID); err != nil {
			return err
		}
		paths = append(paths,
			filepath.Join(root, PairsDirName, pair.PairID+".json"),
			filepath.Join(root, PairsDirName, pair.PairID+".sha256"),
		)
	}
	return preflightAbsentPaths(paths)
}

func preflightMarkerPaths(root string, check bool) error {
	if !check {
		return nil
	}
	return preflightAbsentPaths([]string{
		filepath.Join(root, PlansDirName, PlanningCompleteFileName),
		filepath.Join(root, PlansDirName, "planning-complete.sha256"),
	})
}

func preflightAbsentPaths(paths []string) error {
	for _, path := range paths {
		if err := ensureNoSymlinkComponents(path); err != nil {
			return fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		if _, err := os.Lstat(path); err == nil {
			return ErrImmutable
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func writeTrialPlansLocked(root string, set *TrialPlanSet) error {
	if err := preflightTrialPlanPaths(root, set); err != nil {
		return err
	}
	data, err := MarshalJSON(set)
	if err != nil {
		return err
	}
	if len(data) > MaxPlanJSONBytes {
		return fmt.Errorf("trial plans exceed %d bytes", MaxPlanJSONBytes)
	}
	planPath := filepath.Join(root, PlansDirName, TrialsPlanFileName)
	if err := writeAtomicRegular(planPath, data, 0o644); err != nil {
		return err
	}
	if err := writeHashAtomic(filepath.Join(root, PlansDirName, "trials.sha256"), data); err != nil {
		return err
	}
	for _, trial := range set.Trials {
		trialPath := filepath.Join(root, TrialsDirName, trial.TrialID+".json")
		trialData, err := MarshalJSON(trial)
		if err != nil {
			return err
		}
		if err := writeAtomicRegular(trialPath, trialData, 0o644); err != nil {
			return err
		}
		if err := writeHashAtomic(filepath.Join(root, TrialsDirName, trial.TrialID+".sha256"), trialData); err != nil {
			return err
		}
	}
	return nil
}

func writePairsLocked(root string, pairs []PlannedPair) error {
	if err := preflightPairPaths(root, pairs); err != nil {
		return err
	}
	for _, pair := range pairs {
		path := filepath.Join(root, PairsDirName, pair.PairID+".json")
		data, err := MarshalJSON(pair)
		if err != nil {
			return err
		}
		if err := writeAtomicRegular(path, data, 0o644); err != nil {
			return err
		}
		if err := writeHashAtomic(filepath.Join(root, PairsDirName, pair.PairID+".sha256"), data); err != nil {
			return err
		}
	}
	return nil
}

func lifecycleTimestamp(notBefore time.Time) time.Time {
	now := time.Now().UTC()
	if now.Before(notBefore) {
		return notBefore.UTC()
	}
	return now
}

func writePlanningCompleteLocked(root string, manifest *Experiment, set *TrialPlanSet, completedAt time.Time) error {
	if err := preflightMarkerPaths(root, true); err != nil {
		return err
	}
	marker := PlanningCompleteMarker{
		SchemaVersion:  PlanningCompleteSchemaVersion,
		ExperimentID:   manifest.ID,
		ExperimentHash: manifest.ManifestHash,
		PlanHash:       set.PlanHash,
		CompletedAt:    completedAt.UTC(),
	}
	data, err := MarshalJSON(marker)
	if err != nil {
		return err
	}
	path := filepath.Join(root, PlansDirName, PlanningCompleteFileName)
	if err := writeAtomicRegular(path, data, 0o644); err != nil {
		return err
	}
	return writeHashAtomic(filepath.Join(root, PlansDirName, "planning-complete.sha256"), data)
}

func readPlanningMarkerStrict(root, experimentID, experimentHash string) (*PlanningCompleteMarker, error) {
	path := filepath.Join(root, PlansDirName, PlanningCompleteFileName)
	data, err := readArtifact(path, 1<<20)
	if err != nil {
		return nil, err
	}
	if err := verifyHash(filepath.Join(root, PlansDirName, "planning-complete.sha256"), data); err != nil {
		return nil, err
	}
	var marker PlanningCompleteMarker
	if err := decodeStrictJSON(data, &marker); err != nil {
		return nil, fmt.Errorf("%w: cannot decode planning completion marker: %v", ErrCorrupt, err)
	}
	if marker.SchemaVersion != PlanningCompleteSchemaVersion ||
		marker.ExperimentID != experimentID ||
		marker.ExperimentHash != experimentHash ||
		marker.CompletedAt.IsZero() {
		return nil, fmt.Errorf("%w: planning completion marker mismatch", ErrCorrupt)
	}
	if err := validateDigest("marker.plan_hash", marker.PlanHash); err != nil {
		return nil, fmt.Errorf("%w: invalid planning completion marker plan hash", ErrCorrupt)
	}
	return &marker, nil
}

func ReadTrialPlansStrict(apexDir, experimentID string) (*TrialPlanSet, error) {
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	if !snapshot.state.PlanningComplete {
		return nil, fmt.Errorf("%w: planning completion marker missing", ErrIncomplete)
	}
	if snapshot.plans == nil {
		return nil, fmt.Errorf("%w: completed planning artifacts are missing", ErrCorrupt)
	}
	return snapshot.plans, nil
}

func validateActivationPreconditions(apexDir, experimentID string, state *ExperimentState) error {
	if state == nil || !state.PlanningComplete {
		return fmt.Errorf("%w: activation requires completed planning", ErrIncomplete)
	}
	if _, err := ReadTrialPlansStrict(apexDir, experimentID); err != nil {
		return fmt.Errorf("experiment cannot activate without immutable trial plans: %w", err)
	}
	return nil
}

func experimentHasArtifacts(root string) (bool, error) {
	rootEntries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	standardDirs := map[string]bool{
		StateDirName:     true,
		PlansDirName:     true,
		TrialsDirName:    true,
		PairsDirName:     true,
		AttemptsDirName:  true,
		ArtifactsDirName: true,
		ReportsDirName:   true,
	}
	for _, entry := range rootEntries {
		if standardDirs[entry.Name()] && entry.IsDir() {
			continue
		}
		return true, nil
	}
	for _, name := range []string{ManifestFileName, ManifestHashFileName} {
		present, err := pathExistsNoFollow(filepath.Join(root, name))
		if err != nil {
			return false, err
		}
		if present {
			return true, nil
		}
	}
	for _, name := range []string{StateDirName, PlansDirName, TrialsDirName, PairsDirName, AttemptsDirName, ArtifactsDirName, ReportsDirName} {
		dir := filepath.Join(root, name)
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return false, err
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return true, nil
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false, err
		}
		if len(entries) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func pathExistsNoFollow(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func readPlanArtifacts(apexDir, experimentID string, manifest *Experiment) (*TrialPlanSet, []PlannedPair, error) {
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range []string{PlansDirName, TrialsDirName, PairsDirName} {
		if err := ensureRealArtifactDirectory(filepath.Join(root, name)); err != nil {
			return nil, nil, err
		}
	}
	expectedSet, expectedPairs, err := Expand(manifest)
	if err != nil {
		return nil, nil, err
	}
	planPath := filepath.Join(root, PlansDirName, TrialsPlanFileName)
	data, err := readArtifact(planPath, MaxPlanJSONBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("%w: trial plan file is missing", ErrCorrupt)
		}
		return nil, nil, err
	}
	if err := verifyHash(filepath.Join(root, PlansDirName, "trials.sha256"), data); err != nil {
		return nil, nil, err
	}
	var set TrialPlanSet
	if err := decodeStrictJSON(data, &set); err != nil {
		return nil, nil, fmt.Errorf("%w: cannot decode trial plans: %v", ErrCorrupt, err)
	}
	if !reflect.DeepEqual(&set, expectedSet) {
		return nil, nil, fmt.Errorf("%w: trial plan set does not match experiment manifest and randomization policy", ErrCorrupt)
	}
	for _, expectedTrial := range expectedSet.Trials {
		path := filepath.Join(root, TrialsDirName, expectedTrial.TrialID+".json")
		trialData, err := readArtifact(path, 1<<20)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, nil, fmt.Errorf("%w: trial plan %q is missing", ErrCorrupt, expectedTrial.TrialID)
			}
			return nil, nil, err
		}
		if err := verifyHash(filepath.Join(root, TrialsDirName, expectedTrial.TrialID+".sha256"), trialData); err != nil {
			return nil, nil, err
		}
		var trial TrialPlan
		if err := decodeStrictJSON(trialData, &trial); err != nil {
			return nil, nil, fmt.Errorf("%w: cannot decode trial plan %q: %v", ErrCorrupt, expectedTrial.TrialID, err)
		}
		if !reflect.DeepEqual(&trial, &expectedTrial) {
			return nil, nil, fmt.Errorf("%w: persisted trial plan %q does not match semantic plan", ErrCorrupt, expectedTrial.TrialID)
		}
	}
	for _, expectedPair := range expectedPairs {
		path := filepath.Join(root, PairsDirName, expectedPair.PairID+".json")
		pairData, err := readArtifact(path, 1<<20)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, nil, fmt.Errorf("%w: pair %q is missing", ErrCorrupt, expectedPair.PairID)
			}
			return nil, nil, err
		}
		if err := verifyHash(filepath.Join(root, PairsDirName, expectedPair.PairID+".sha256"), pairData); err != nil {
			return nil, nil, err
		}
		var pair PlannedPair
		if err := decodeStrictJSON(pairData, &pair); err != nil {
			return nil, nil, fmt.Errorf("%w: cannot decode pair %q: %v", ErrCorrupt, expectedPair.PairID, err)
		}
		if err := validatePairRecord(&pair, manifest); err != nil {
			return nil, nil, err
		}
		if !reflect.DeepEqual(&pair, &expectedPair) {
			return nil, nil, fmt.Errorf("%w: persisted pair %q does not match semantic plan", ErrCorrupt, expectedPair.PairID)
		}
	}
	plansAllowed := map[string]bool{
		TrialsPlanFileName:         true,
		"trials.sha256":            true,
		PlanningCompleteFileName:   true,
		"planning-complete.sha256": true,
	}
	if err := verifyAllowedDirectoryEntries(filepath.Join(root, PlansDirName), plansAllowed); err != nil {
		return nil, nil, err
	}
	trialsAllowed := make(map[string]bool, len(expectedSet.Trials)*2)
	for _, trial := range expectedSet.Trials {
		trialsAllowed[trial.TrialID+".json"] = true
		trialsAllowed[trial.TrialID+".sha256"] = true
	}
	if err := verifyAllowedDirectoryEntries(filepath.Join(root, TrialsDirName), trialsAllowed); err != nil {
		return nil, nil, err
	}
	pairsAllowed := make(map[string]bool, len(expectedPairs)*2)
	for _, pair := range expectedPairs {
		pairsAllowed[pair.PairID+".json"] = true
		pairsAllowed[pair.PairID+".sha256"] = true
	}
	if err := verifyAllowedDirectoryEntries(filepath.Join(root, PairsDirName), pairsAllowed); err != nil {
		return nil, nil, err
	}
	return expectedSet, expectedPairs, nil
}

func ensureRealArtifactDirectory(dir string) error {
	if err := ensureNoSymlinkComponents(dir); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: required artifact directory is missing: %s", ErrCorrupt, dir)
		}
		return fmt.Errorf("%w: cannot inspect artifact directory %s: %v", ErrCorrupt, dir, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: artifact path is not a real directory: %s", ErrCorrupt, dir)
	}
	return nil
}

func verifyAllowedDirectoryEntries(dir string, allowed map[string]bool) error {
	if err := ensureRealArtifactDirectory(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("%w: cannot read artifact directory %s: %v", ErrCorrupt, dir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !allowed[name] {
			return fmt.Errorf("%w: unexpected artifact %q in %s", ErrCorrupt, name, dir)
		}
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("%w: cannot inspect artifact %q in %s: %v", ErrCorrupt, name, dir, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: artifact %q in %s is not a regular file", ErrCorrupt, name, dir)
		}
	}
	return nil
}

// validateIncompletePlanningTree validates the plans/, trials/, and pairs/
// layout while planning is incomplete. The documented writer protocol writes
// per-file artifacts in sequence, so an incomplete tree may contain any subset
// of canonical artifact files; every present file must match canonical
// expansion and every sidecar must pair with its artifact. Marker artifacts are
// forbidden without a completed state and marker JSON.
func validateIncompletePlanningTree(apexDir, experimentID string, manifest *Experiment) error {
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	expectedSet, expectedPairs, err := Expand(manifest)
	if err != nil {
		return err
	}
	plansDir := filepath.Join(root, PlansDirName)
	trialsDir := filepath.Join(root, TrialsDirName)
	pairsDir := filepath.Join(root, PairsDirName)
	for _, dir := range []string{plansDir, trialsDir, pairsDir} {
		if err := ensureRealArtifactDirectory(dir); err != nil {
			return err
		}
	}
	for _, name := range []string{PlanningCompleteFileName, "planning-complete.sha256"} {
		present, err := pathExistsNoFollow(filepath.Join(plansDir, name))
		if err != nil {
			return fmt.Errorf("%w: cannot inspect planning marker artifact %q: %v", ErrCorrupt, name, err)
		}
		if present {
			return fmt.Errorf("%w: planning marker artifact %q exists while planning is incomplete", ErrCorrupt, name)
		}
	}
	plansAllowed := map[string]bool{
		TrialsPlanFileName: true,
		"trials.sha256":    true,
	}
	if err := verifyAllowedDirectoryEntries(plansDir, plansAllowed); err != nil {
		return err
	}
	trialsAllowed := make(map[string]bool, len(expectedSet.Trials)*2)
	for _, trial := range expectedSet.Trials {
		trialsAllowed[trial.TrialID+".json"] = true
		trialsAllowed[trial.TrialID+".sha256"] = true
	}
	if err := verifyAllowedDirectoryEntries(trialsDir, trialsAllowed); err != nil {
		return err
	}
	pairsAllowed := make(map[string]bool, len(expectedPairs)*2)
	for _, pair := range expectedPairs {
		pairsAllowed[pair.PairID+".json"] = true
		pairsAllowed[pair.PairID+".sha256"] = true
	}
	if err := verifyAllowedDirectoryEntries(pairsDir, pairsAllowed); err != nil {
		return err
	}

	planPath := filepath.Join(plansDir, TrialsPlanFileName)
	planSidecar := filepath.Join(plansDir, "trials.sha256")
	if err := validatePartialArtifact(planPath, planSidecar, MaxPlanJSONBytes, func(data []byte) error {
		var set TrialPlanSet
		if err := decodeStrictJSON(data, &set); err != nil {
			return fmt.Errorf("%w: cannot decode trial plans: %v", ErrCorrupt, err)
		}
		if !reflect.DeepEqual(&set, expectedSet) {
			return fmt.Errorf("%w: trial plan set does not match experiment manifest and randomization policy", ErrCorrupt)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, expectedTrial := range expectedSet.Trials {
		expectedTrial := expectedTrial
		jsonPath := filepath.Join(trialsDir, expectedTrial.TrialID+".json")
		sidecarPath := filepath.Join(trialsDir, expectedTrial.TrialID+".sha256")
		if err := validatePartialArtifact(jsonPath, sidecarPath, 1<<20, func(data []byte) error {
			var trial TrialPlan
			if err := decodeStrictJSON(data, &trial); err != nil {
				return fmt.Errorf("%w: cannot decode trial plan %q: %v", ErrCorrupt, expectedTrial.TrialID, err)
			}
			if !reflect.DeepEqual(&trial, &expectedTrial) {
				return fmt.Errorf("%w: persisted trial plan %q does not match semantic plan", ErrCorrupt, expectedTrial.TrialID)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	for _, expectedPair := range expectedPairs {
		expectedPair := expectedPair
		jsonPath := filepath.Join(pairsDir, expectedPair.PairID+".json")
		sidecarPath := filepath.Join(pairsDir, expectedPair.PairID+".sha256")
		if err := validatePartialArtifact(jsonPath, sidecarPath, 1<<20, func(data []byte) error {
			var pair PlannedPair
			if err := decodeStrictJSON(data, &pair); err != nil {
				return fmt.Errorf("%w: cannot decode pair %q: %v", ErrCorrupt, expectedPair.PairID, err)
			}
			if err := validatePairRecord(&pair, manifest); err != nil {
				return err
			}
			if !reflect.DeepEqual(&pair, &expectedPair) {
				return fmt.Errorf("%w: persisted pair %q does not match semantic plan", ErrCorrupt, expectedPair.PairID)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func validatePartialArtifact(jsonPath, sidecarPath string, limit int64, validate func([]byte) error) error {
	jsonExists, err := pathExistsNoFollow(jsonPath)
	if err != nil {
		return fmt.Errorf("%w: cannot inspect artifact %s: %v", ErrCorrupt, jsonPath, err)
	}
	sidecarExists, err := pathExistsNoFollow(sidecarPath)
	if err != nil {
		return fmt.Errorf("%w: cannot inspect artifact sidecar %s: %v", ErrCorrupt, sidecarPath, err)
	}
	if sidecarExists && !jsonExists {
		return fmt.Errorf("%w: orphan artifact sidecar without JSON artifact: %s", ErrCorrupt, sidecarPath)
	}
	if !jsonExists {
		return nil
	}
	data, err := readArtifact(jsonPath, limit)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: artifact disappeared while reading: %s", ErrCorrupt, jsonPath)
		}
		return err
	}
	if sidecarExists {
		if err := verifyHash(sidecarPath, data); err != nil {
			return err
		}
	}
	return validate(data)
}

func validatePairRecord(pair *PlannedPair, manifest *Experiment) error {
	if pair.SchemaVersion != PairSchemaVersion {
		return fmt.Errorf("%w: unsupported pair schema_version %d", ErrCorrupt, pair.SchemaVersion)
	}
	if pair.ExperimentID != manifest.ID || pair.ExperimentHash != manifest.ManifestHash {
		return fmt.Errorf("%w: pair %q experiment identity mismatch", ErrCorrupt, pair.PairID)
	}
	if err := ValidateIdentifier(pair.PairID); err != nil {
		return fmt.Errorf("%w: invalid pair ID %q", ErrCorrupt, pair.PairID)
	}
	if pair.PairKey == "" || hasControl(pair.PairKey) {
		return fmt.Errorf("%w: invalid pair key for %q", ErrCorrupt, pair.PairID)
	}
	if len(pair.MatchedFactors) == 0 || len(pair.AllowedDifferences) == 0 {
		return fmt.Errorf("%w: pair %q lacks matching metadata", ErrCorrupt, pair.PairID)
	}
	if !reflect.DeepEqual(pair.MatchedFactors, manifest.Pairing.Match) ||
		!reflect.DeepEqual(pair.AllowedDifferences, manifest.Pairing.AllowedDiff) {
		return fmt.Errorf("%w: pair %q matching metadata differs from manifest", ErrCorrupt, pair.PairID)
	}
	switch pair.State {
	case PairValidated:
		if !pair.Valid || pair.Reason != "" {
			return fmt.Errorf("%w: validated pair %q is inconsistent", ErrCorrupt, pair.PairID)
		}
	case PairInvalid, PairIncomplete, PairPlanned:
		if pair.Valid || pair.Reason == "" {
			return fmt.Errorf("%w: unvalidated pair %q is inconsistent", ErrCorrupt, pair.PairID)
		}
	default:
		return fmt.Errorf("%w: unsupported pair state %q", ErrCorrupt, pair.State)
	}
	if err := validateDigest("compatibility_fingerprint", pair.CompatibilityFingerprint); err != nil {
		return fmt.Errorf("%w: pair %q compatibility fingerprint invalid", ErrCorrupt, pair.PairID)
	}
	expectedFingerprint, err := pairCompatibilityFingerprint(*pair)
	if err != nil {
		return err
	}
	if pair.CompatibilityFingerprint != expectedFingerprint {
		return fmt.Errorf("%w: pair %q compatibility fingerprint mismatch", ErrCorrupt, pair.PairID)
	}
	return nil
}

func Activate(apexDir, experimentID string, now time.Time) (*ExperimentState, error) {
	lock, err := acquireExperimentParentLock(apexDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()
	if err := recoverPendingTransitionIfAnyLocked(apexDir, experimentID); err != nil {
		return nil, err
	}
	state, err := ReadStateStrict(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	if state.Status == StatusActivated {
		return nil, fmt.Errorf("invalid experiment state transition %s -> %s", state.Status, StatusActivated)
	}
	if err := validateActivationPreconditions(apexDir, experimentID, state); err != nil {
		return nil, fmt.Errorf("experiment cannot activate without immutable trial plans: %w", err)
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if now.Before(state.UpdatedAt) {
		return nil, fmt.Errorf("activation timestamp %s predates current experiment state timestamp %s", now.Format(time.RFC3339Nano), state.UpdatedAt.Format(time.RFC3339Nano))
	}
	manifest, err := readManifestArtifact(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	if state.Status == StatusDraft {
		validated, err := commitStateEventTransition(apexDir, experimentID, manifest, state,
			ExperimentEvent{SchemaVersion: EventSchemaVersion, Time: now, Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated})
		if err != nil {
			return nil, err
		}
		state = validated
		if err := runPersistenceFaultHook("activate:after_validated_state_write"); err != nil {
			return nil, err
		}
		if err := runPersistenceFaultHook("activate:after_validated_event"); err != nil {
			return nil, err
		}
	}
	activated, err := commitStateEventTransition(apexDir, experimentID, manifest, state,
		ExperimentEvent{SchemaVersion: EventSchemaVersion, Time: now, Event: EventExperimentActivated, From: StatusValidated, To: StatusActivated})
	if err != nil {
		return nil, err
	}
	if err := runPersistenceFaultHook("activate:after_activated_state_write"); err != nil {
		return nil, err
	}
	return activated, nil
}

func writeStateAtomic(root string, state *ExperimentState) error {
	hash, err := stateHash(*state)
	if err != nil {
		return err
	}
	state.StateHash = hash
	data, err := MarshalJSON(state)
	if err != nil {
		return err
	}
	path := filepath.Join(root, StateDirName, StateFileName)
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	return writeAtomicRegular(path, data, 0o644)
}

func stateHash(s ExperimentState) (string, error) {
	copyState := s
	copyState.StateHash = ""
	return SHA256Canonical(copyState)
}

type validatedSnapshot struct {
	manifest *Experiment
	state    *ExperimentState
	plans    *TrialPlanSet
	pairs    []PlannedPair
}

func readStateFileStrict(root, experimentID string) (*ExperimentState, error) {
	if err := ensureNoSymlinkComponents(root); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if err := ensureNoSymlinkComponents(filepath.Join(root, StateDirName)); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	path := filepath.Join(root, StateDirName, StateFileName)
	data, err := readArtifact(path, MaxStateJSONBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			has, evidenceErr := experimentHasArtifacts(root)
			if evidenceErr != nil {
				return nil, fmt.Errorf("%w: %v", ErrCorrupt, evidenceErr)
			}
			if has {
				return nil, fmt.Errorf("%w: experiment state is missing but other experiment artifacts exist", ErrCorrupt)
			}
			return nil, ErrNotFound
		}
		return nil, err
	}
	var state ExperimentState
	if err := decodeStrictJSON(data, &state); err != nil {
		return nil, fmt.Errorf("%w: cannot decode experiment state: %v", ErrCorrupt, err)
	}
	if state.SchemaVersion != StateSchemaVersion {
		return nil, fmt.Errorf("%w: unsupported experiment state schema_version %d", ErrCorrupt, state.SchemaVersion)
	}
	if state.ExperimentID != experimentID {
		return nil, fmt.Errorf("%w: experiment state ID mismatch", ErrCorrupt)
	}
	switch state.Status {
	case StatusDraft, StatusValidated, StatusActivated:
	default:
		return nil, fmt.Errorf("%w: unsupported experiment status %q", ErrCorrupt, state.Status)
	}
	if state.UpdatedAt.IsZero() {
		return nil, fmt.Errorf("%w: experiment state timestamp is missing", ErrCorrupt)
	}
	if state.StateHash == "" {
		return nil, fmt.Errorf("%w: experiment state hash missing", ErrCorrupt)
	}
	gotHash, err := stateHash(state)
	if err != nil {
		return nil, err
	}
	if gotHash != state.StateHash {
		return nil, fmt.Errorf("%w: experiment state hash mismatch", ErrCorrupt)
	}
	return &state, nil
}

// loadValidatedSnapshot performs the non-recursive lifecycle, state, event,
// marker, and planning-artifact validation shared by every public strict reader.
func loadValidatedSnapshot(apexDir, experimentID string) (*validatedSnapshot, error) {
	manifest, err := readManifestArtifact(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	return loadValidatedSnapshotWithManifest(apexDir, experimentID, manifest)
}

func loadValidatedSnapshotWithManifest(apexDir, experimentID string, manifest *Experiment) (*validatedSnapshot, error) {
	root, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	if present, err := pathExistsNoFollow(transitionJournalPath(root)); err != nil {
		return nil, fmt.Errorf("%w: cannot inspect lifecycle transition journal: %v", ErrCorrupt, err)
	} else if present {
		return nil, fmt.Errorf("%w: lifecycle transition is pending recovery", ErrCorrupt)
	}
	state, err := readStateFileStrict(root, experimentID)
	if err != nil {
		return nil, err
	}
	if state.ManifestHash != manifest.ManifestHash {
		return nil, fmt.Errorf("%w: state manifest hash mismatch", ErrCorrupt)
	}
	events, err := readEventListRaw(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: experiment state has no event history", ErrCorrupt)
		}
		return nil, err
	}
	if len(events) == 0 {
		return nil, fmt.Errorf("%w: experiment state has no event history", ErrCorrupt)
	}
	if state.Status != events[len(events)-1].To {
		return nil, fmt.Errorf("%w: experiment state status disagrees with final event", ErrCorrupt)
	}
	if state.UpdatedAt.Before(events[len(events)-1].Time) {
		return nil, fmt.Errorf("%w: experiment state timestamp predates final event", ErrCorrupt)
	}
	marker, markerErr := readPlanningMarkerStrict(root, experimentID, manifest.ManifestHash)
	var plans *TrialPlanSet
	var pairs []PlannedPair
	switch {
	case markerErr == nil:
		if !state.PlanningComplete {
			return nil, fmt.Errorf("%w: planning marker exists but state planning_complete is false", ErrCorrupt)
		}
		set, pairList, err := readPlanArtifacts(apexDir, experimentID, manifest)
		if err != nil {
			return nil, err
		}
		if marker.PlanHash != set.PlanHash {
			return nil, fmt.Errorf("%w: planning completion marker plan hash mismatch", ErrCorrupt)
		}
		if marker.CompletedAt.After(state.UpdatedAt) {
			return nil, fmt.Errorf("%w: planning completion marker timestamp is newer than state", ErrCorrupt)
		}
		plans = set
		pairs = pairList
	case errors.Is(markerErr, fs.ErrNotExist):
		if state.PlanningComplete {
			return nil, fmt.Errorf("%w: state planning_complete is true without a planning marker", ErrCorrupt)
		}
		if err := validateIncompletePlanningTree(apexDir, experimentID, manifest); err != nil {
			return nil, err
		}
	default:
		return nil, markerErr
	}
	if state.Status == StatusActivated {
		if !state.PlanningComplete {
			return nil, fmt.Errorf("%w: activated experiment must have completed planning", ErrCorrupt)
		}
		if marker == nil {
			return nil, fmt.Errorf("%w: activated experiment lacks a planning completion marker", ErrCorrupt)
		}
	}
	return &validatedSnapshot{
		manifest: manifest,
		state:    state,
		plans:    plans,
		pairs:    pairs,
	}, nil
}

// ReadManifestStrict reads an experiment manifest only after validating the
// immutable manifest artifact and the complete lifecycle tree (state, events,
// planning marker, and canonical planning artifacts when present).
func ReadManifestStrict(apexDir, experimentID string) (*Experiment, error) {
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	return snapshot.manifest, nil
}

func ReadTrialStrict(apexDir, experimentID, trialID string) (*TrialPlan, error) {
	if err := ValidateIdentifier(trialID); err != nil {
		return nil, err
	}
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	if !snapshot.state.PlanningComplete {
		return nil, fmt.Errorf("%w: trial plan %q is unavailable before planning completion", ErrIncomplete, trialID)
	}
	if snapshot.plans == nil {
		return nil, fmt.Errorf("%w: completed planning artifacts are missing", ErrCorrupt)
	}
	for i := range snapshot.plans.Trials {
		if snapshot.plans.Trials[i].TrialID == trialID {
			trial := snapshot.plans.Trials[i]
			return &trial, nil
		}
	}
	return nil, ErrNotFound
}

func ReadPairStrict(apexDir, experimentID, pairID string) (*PlannedPair, error) {
	if err := ValidateIdentifier(pairID); err != nil {
		return nil, err
	}
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	if !snapshot.state.PlanningComplete {
		return nil, fmt.Errorf("%w: pair %q is unavailable before planning completion", ErrIncomplete, pairID)
	}
	for i := range snapshot.pairs {
		if snapshot.pairs[i].PairID == pairID {
			pair := snapshot.pairs[i]
			return &pair, nil
		}
	}
	return nil, fmt.Errorf("%w: pair %q does not belong to experiment", ErrCorrupt, pairID)
}

func ReadStateStrict(apexDir, experimentID string) (*ExperimentState, error) {
	snapshot, err := loadValidatedSnapshot(apexDir, experimentID)
	if err != nil {
		return nil, err
	}
	return snapshot.state, nil
}

func AppendEvent(root string, event ExperimentEvent) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	experimentID := filepath.Base(absRoot)
	if err := ValidateIdentifier(experimentID); err != nil {
		return err
	}
	parent := filepath.Dir(absRoot)
	apexDir := filepath.Dir(parent)
	expectedRoot, err := ExperimentRoot(apexDir, experimentID)
	if err != nil {
		return err
	}
	if expectedRoot != absRoot {
		return fmt.Errorf("event root does not match experiment layout")
	}
	lock, err := acquireExperimentLock(parent)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if err := recoverPendingTransitionIfAnyLocked(apexDir, experimentID); err != nil {
		return err
	}
	state, err := ReadStateStrict(apexDir, experimentID)
	if err != nil {
		return err
	}
	if event.SchemaVersion == 0 {
		event.SchemaVersion = EventSchemaVersion
	}
	if event.SchemaVersion != EventSchemaVersion {
		return fmt.Errorf("unsupported event schema_version %d", event.SchemaVersion)
	}
	if event.Time.IsZero() {
		return fmt.Errorf("event timestamp is required")
	}
	event.Time = event.Time.UTC()
	if event.From != state.Status {
		return fmt.Errorf("event from status %q does not match current status %q", event.From, state.Status)
	}
	if !ValidTransition(state.Status, event.To) {
		return fmt.Errorf("invalid experiment state transition %s -> %s", state.Status, event.To)
	}
	existing, err := readEventListRaw(absRoot)
	if err != nil {
		return err
	}
	expectedSequence := len(existing) + 1
	if event.Sequence != 0 && event.Sequence != expectedSequence {
		return fmt.Errorf("event sequence %d does not match expected sequence %d", event.Sequence, expectedSequence)
	}
	event.Sequence = expectedSequence
	candidate := append(append([]ExperimentEvent(nil), existing...), event)
	if err := validateEventHistory(candidate); err != nil {
		return err
	}
	if event.To == StatusActivated {
		if err := validateActivationPreconditions(apexDir, experimentID, state); err != nil {
			return err
		}
	}
	if event.Time.Before(state.UpdatedAt) {
		return fmt.Errorf("event timestamp %s predates current experiment state timestamp %s", event.Time.Format(time.RFC3339Nano), state.UpdatedAt.Format(time.RFC3339Nano))
	}
	manifest, err := readManifestArtifact(apexDir, experimentID)
	if err != nil {
		return err
	}
	_, err = commitStateEventTransition(apexDir, experimentID, manifest, state, event)
	return err
}

func readArtifact(path string, limit int64) ([]byte, error) {
	if err := ensureNoSymlinkComponents(path); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	data, err := readBoundedRegular(path, limit)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fs.ErrNotExist
		}
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return data, nil
}

// ReadBoundedRegularFile is the strict bounded regular-file reader used by the
// CLI for manifest and YAML inputs. It rejects symbolic-link paths, non-regular
// files, and files larger than limit.
func ReadBoundedRegularFile(path string, limit int64) ([]byte, error) {
	return readArtifact(path, limit)
}

func readBoundedRegular(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symbolic link", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	f, err := openFileNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%s changed while being opened", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	return data, nil
}

func writeAtomicRegular(path string, data []byte, perm os.FileMode) error {
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: target path is not a regular file: %s", ErrCorrupt, path)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".apex-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if filepath.Base(path) == StateFileName {
		if err := runPersistenceFaultHook("state:after_temp_write"); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if filepath.Base(path) == StateFileName {
		if err := runPersistenceFaultHook("state:before_rename"); err != nil {
			return err
		}
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	if filepath.Base(path) == StateFileName {
		if err := runPersistenceFaultHook("state:after_rename"); err != nil {
			cleanup = false
			return err
		}
	}
	if err := syncDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// WriteNewFileStrict creates a new file exclusively without following a
// symlink at the destination path and fsyncs the file and parent directory.
func WriteNewFileStrict(path string, data []byte, perm os.FileMode) error {
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := openFileNoFollow(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
	}()
	if _, err := f.Write(data); err != nil {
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

func writeHashAtomic(path string, data []byte) error {
	sum := sha256.Sum256(data)
	value := []byte(hex.EncodeToString(sum[:]) + "\n")
	return writeAtomicRegular(path, value, 0o644)
}

func verifyHash(path string, data []byte) error {
	value, err := readArtifact(path, 65)
	if err != nil {
		return fmt.Errorf("%w: cannot read experiment hash sidecar: %v", ErrCorrupt, err)
	}
	if len(value) != 65 || value[64] != '\n' || !digestPattern.MatchString(string(value[:64])) {
		return fmt.Errorf("%w: malformed experiment hash sidecar", ErrCorrupt)
	}
	sum := sha256.Sum256(data)
	if string(value[:64]) != hex.EncodeToString(sum[:]) {
		return fmt.Errorf("%w: experiment artifact hash mismatch", ErrCorrupt)
	}
	return nil
}

func ReadEventList(root string) ([]ExperimentEvent, error) {
	if present, err := pathExistsNoFollow(transitionJournalPath(root)); err != nil {
		return nil, fmt.Errorf("%w: cannot inspect lifecycle transition journal: %v", ErrCorrupt, err)
	} else if present {
		return nil, fmt.Errorf("%w: lifecycle transition is pending recovery", ErrCorrupt)
	}
	return readEventListRaw(root)
}

func readEventListRaw(root string) ([]ExperimentEvent, error) {
	path := eventFilePath(root)
	if err := ensureNoSymlinkComponents(path); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	data, err := readBoundedRegular(path, MaxEventFileBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fs.ErrNotExist
		}
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return decodeEventList(data)
}

func decodeEventList(data []byte) ([]ExperimentEvent, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: event history file is empty", ErrCorrupt)
	}
	if data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("%w: event history final line is not newline-terminated", ErrCorrupt)
	}
	events := make([]ExperimentEvent, 0)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			return nil, fmt.Errorf("%w: empty event line", ErrCorrupt)
		}
		var event ExperimentEvent
		if err := decodeStrictJSON(line, &event); err != nil {
			return nil, fmt.Errorf("%w: invalid event JSON: %v", ErrCorrupt, err)
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%w: cannot scan event history: %v", ErrCorrupt, err)
	}
	if err := validateEventHistory(events); err != nil {
		return nil, err
	}
	return events, nil
}

func validateEventHistory(events []ExperimentEvent) error {
	if len(events) == 0 {
		return fmt.Errorf("%w: event history is empty", ErrCorrupt)
	}
	current := Status("")
	for i := range events {
		event := events[i]
		if event.SchemaVersion != EventSchemaVersion {
			return fmt.Errorf("%w: unsupported event schema", ErrCorrupt)
		}
		if event.Sequence != i+1 {
			return fmt.Errorf("%w: event sequence gap or duplicate at %d", ErrCorrupt, i+1)
		}
		if event.Time.IsZero() {
			return fmt.Errorf("%w: event timestamp is missing", ErrCorrupt)
		}
		if event.Detail != "" && (len(event.Detail) > 1024 || hasControl(event.Detail)) {
			return fmt.Errorf("%w: event detail is invalid", ErrCorrupt)
		}
		if i > 0 && event.Time.Before(events[i-1].Time) {
			return fmt.Errorf("%w: event timestamp moved backwards", ErrCorrupt)
		}
		switch event.Event {
		case EventExperimentCreated:
			if i != 0 || current != "" || event.From != "" || event.To != StatusDraft {
				return fmt.Errorf("%w: invalid experiment creation event", ErrCorrupt)
			}
			current = StatusDraft
		case EventExperimentValidated:
			if current != StatusDraft || event.From != StatusDraft || event.To != StatusValidated || !ValidTransition(StatusDraft, StatusValidated) {
				return fmt.Errorf("%w: invalid experiment validation event", ErrCorrupt)
			}
			current = StatusValidated
		case EventExperimentActivated:
			if current != StatusValidated || event.From != StatusValidated || event.To != StatusActivated || !ValidTransition(StatusValidated, StatusActivated) {
				return fmt.Errorf("%w: invalid experiment activation event", ErrCorrupt)
			}
			current = StatusActivated
		default:
			return fmt.Errorf("%w: unsupported experiment event %q", ErrCorrupt, event.Event)
		}
	}
	return nil
}
