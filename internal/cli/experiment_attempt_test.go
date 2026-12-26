package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
	"github.com/apex-skillbench/apex-skillbench/internal/experiment/execution"
)

func plannedExperimentForAttemptCLI(t *testing.T) (workDir, apexDir, experimentID string, planSet *experiment.TrialPlanSet) {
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
	return workDir, apexDir, e.ID, set
}

func openAttemptCLIStore(t *testing.T, apexDir, experimentID string) *execution.Store {
	t.Helper()
	store, err := execution.Open(apexDir, experimentID)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	counter := 0
	store.Now = func() time.Time {
		counter++
		return base.Add(time.Duration(counter) * time.Second)
	}
	return store
}

func attemptCLIStoreBytes(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte)
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			out[path] = nil
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[path] = data
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func compareAttemptCLIStore(t *testing.T, before, after map[string][]byte) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("store entry count changed: before=%d after=%d", len(before), len(after))
	}
	for path, data := range before {
		got, ok := after[path]
		if !ok {
			t.Fatalf("store path disappeared: %s", path)
		}
		if !bytes.Equal(data, got) {
			t.Fatalf("store bytes changed: %s", path)
		}
	}
}

func TestExperimentAttemptHelpAndRejectedCommands(t *testing.T) {
	workDir := t.TempDir()
	stdout, stderr, code := runCLI(t, workDir, "experiment", "attempt", "--help")
	if code != core.ExitOK || !strings.Contains(stdout, "attempt list <experiment-id>") || !strings.Contains(stdout, "attempt recover <experiment-id> <attempt-id>") || stderr != "" {
		t.Fatalf("help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, _, code = runCLI(t, workDir, "experiment", "attempt", "list", "some-id", "--help")
	if code != core.ExitOK || !strings.Contains(stdout, "recover") {
		t.Fatalf("list help code=%d stdout=%q", code, stdout)
	}
	for _, forbidden := range []string{"start", "retry", "force", "force-unlock", "mark-stopped"} {
		_, stderr, code := runCLI(t, workDir, "experiment", "attempt", forbidden, "some-id")
		if code != core.ExitUsage || !strings.Contains(stderr, "unknown attempt subcommand") {
			t.Fatalf("forbidden %q code=%d stderr=%q", forbidden, code, stderr)
		}
	}
	_, stderr, code = runCLI(t, workDir, "experiment", "attempt", "list")
	if code != core.ExitUsage || !strings.Contains(stderr, "missing experiment ID") {
		t.Fatalf("missing id code=%d stderr=%q", code, stderr)
	}
	for _, command := range []string{"show", "verify", "recover"} {
		_, stderr, code = runCLI(t, workDir, "experiment", "attempt", command, "some-id")
		if code != core.ExitUsage || !strings.Contains(stderr, "requires an attempt ID") {
			t.Fatalf("%s missing attempt code=%d stderr=%q", command, code, stderr)
		}
	}
	_, stderr, code = runCLI(t, workDir, "experiment", "attempt", "list", "some-id", "attempt-id")
	if code != core.ExitUsage || !strings.Contains(stderr, "does not accept") {
		t.Fatalf("list extra attempt code=%d stderr=%q", code, stderr)
	}
	_, stderr, code = runCLI(t, workDir, "experiment", "attempt", "verify", "some-id", "--bogus")
	if code != core.ExitUsage || !strings.Contains(stderr, "unknown attempt flag") {
		t.Fatalf("bogus flag code=%d stderr=%q", code, stderr)
	}
}

func TestExperimentAttemptListShowVerifyReadOnly(t *testing.T) {
	workDir, apexDir, experimentID, planSet := plannedExperimentForAttemptCLI(t)
	store := openAttemptCLIStore(t, apexDir, experimentID)
	admission, err := store.Admit(planSet.Trials[0].TrialID)
	if err != nil {
		t.Fatal(err)
	}
	before := attemptCLIStoreBytes(t, store.Root)

	// Text listing works with the flag anywhere after the subcommand.
	stdout, stderr, code := runCLI(t, workDir, "experiment", "attempt", "list", experimentID)
	if code != core.ExitOK || stderr != "" || !strings.Contains(stdout, admission.AttemptID) || !strings.Contains(stdout, "ADMITTED") {
		t.Fatalf("list code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, workDir, "experiment", "attempt", "list", "--json", experimentID)
	if code != core.ExitOK || stderr != "" {
		t.Fatalf("list json code=%d stderr=%q", code, stderr)
	}
	var views []execution.AttemptView
	if err := json.Unmarshal([]byte(stdout), &views); err != nil || len(views) != 1 || views[0].AttemptID != admission.AttemptID || views[0].State != execution.AttemptAdmitted {
		t.Fatalf("list json views=%+v err=%v output=%q", views, err, stdout)
	}
	compareAttemptCLIStore(t, before, attemptCLIStoreBytes(t, store.Root))

	// Show accepts flags before or after positionals.
	stdout, stderr, code = runCLI(t, workDir, "experiment", "attempt", "show", "--json", experimentID, admission.AttemptID)
	if code != core.ExitOK || stderr != "" {
		t.Fatalf("show json code=%d stderr=%q", code, stderr)
	}
	var detail execution.AttemptDetail
	if err := json.Unmarshal([]byte(stdout), &detail); err != nil || detail.Attempt.AttemptID != admission.AttemptID || detail.Admission == nil || detail.Admission.AdmissionHash != admission.AdmissionHash {
		t.Fatalf("show detail=%+v err=%v output=%q", detail, err, stdout)
	}
	stdout, stderr, code = runCLI(t, workDir, "experiment", "attempt", "show", experimentID, admission.AttemptID)
	if code != core.ExitOK || stderr != "" || !strings.Contains(stdout, admission.AttemptID) || !strings.Contains(stdout, "ADMITTED") {
		t.Fatalf("show text code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	compareAttemptCLIStore(t, before, attemptCLIStoreBytes(t, store.Root))

	// Verify text and JSON.
	stdout, stderr, code = runCLI(t, workDir, "experiment", "attempt", "verify", experimentID, admission.AttemptID)
	if code != core.ExitOK || stderr != "" || !strings.Contains(stdout, "Execution store valid: true") || !strings.Contains(stdout, "Gate: IDLE") {
		t.Fatalf("verify text code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, workDir, "experiment", "attempt", "verify", experimentID, admission.AttemptID, "--json")
	if code != core.ExitOK || stderr != "" {
		t.Fatalf("verify json code=%d stderr=%q", code, stderr)
	}
	var verifyView struct {
		Attempt      execution.AttemptDetail `json:"attempt"`
		Verification execution.Verification  `json:"verification"`
	}
	if err := json.Unmarshal([]byte(stdout), &verifyView); err != nil || !verifyView.Verification.Valid || verifyView.Verification.AttemptCount != 1 || verifyView.Verification.GateStatus != execution.GateIdle || verifyView.Attempt.Attempt.AttemptID != admission.AttemptID {
		t.Fatalf("verify json=%+v err=%v output=%q", verifyView, err, stdout)
	}
	compareAttemptCLIStore(t, before, attemptCLIStoreBytes(t, store.Root))

	// Unknown show and unknown recover attempt ID make no changes.
	stdout, stderr, code = runCLI(t, workDir, "experiment", "attempt", "show", experimentID, "attempt-0000000000000000", "--json")
	if code != core.ExitFailure || stdout != "" || !strings.Contains(stderr, "no mutation") || !strings.Contains(stderr, "not found") {
		t.Fatalf("unknown show code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, workDir, "experiment", "attempt", "recover", experimentID, "attempt-0000000000000000", "--json")
	if code != core.ExitFailure || stdout != "" || !strings.Contains(stderr, "no mutation") || !strings.Contains(stderr, "not found") {
		t.Fatalf("recover unknown attempt code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	compareAttemptCLIStore(t, before, attemptCLIStoreBytes(t, store.Root))

	// Read-only commands on a missing store do not create the store.
	missingApex := filepath.Join(t.TempDir(), ".apex")
	missingStore := openAttemptCLIStore(t, missingApex, experimentID)
	stdout, stderr, code = runCLI(t, t.TempDir(), "experiment", "attempt", "list", experimentID)
	if code != core.ExitFailure || stdout != "" || stderr == "" {
		t.Fatalf("list missing store code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Lstat(missingStore.Root); !os.IsNotExist(err) {
		t.Fatalf("read-only command created store: %v", err)
	}
}

func TestExperimentAttemptRecoverConflictsWithLiveOwner(t *testing.T) {
	workDir, apexDir, experimentID, planSet := plannedExperimentForAttemptCLI(t)
	store := openAttemptCLIStore(t, apexDir, experimentID)
	admission, err := store.Admit(planSet.Trials[0].TrialID)
	if err != nil {
		t.Fatal(err)
	}
	ownership, err := store.Claim(admission.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	before := attemptCLIStoreBytes(t, store.Root)
	// Read-only commands still succeed while the execution gate is held.
	if _, stderr, code := runCLI(t, workDir, "experiment", "attempt", "verify", experimentID, admission.AttemptID, "--json"); code != core.ExitOK {
		t.Fatalf("verify while active code=%d stderr=%q", code, stderr)
	}
	if stdout, stderr, code := runCLI(t, workDir, "experiment", "attempt", "show", experimentID, admission.AttemptID, "--json"); code != core.ExitOK || !strings.Contains(stdout, "CLAIMED") {
		t.Fatalf("show while active code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code := runCLI(t, workDir, "experiment", "attempt", "recover", experimentID, admission.AttemptID, "--json")
	if code != core.ExitFailure || stdout != "" || !strings.Contains(stderr, "gate lock is held") {
		t.Fatalf("recover while active code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	compareAttemptCLIStore(t, before, attemptCLIStoreBytes(t, store.Root))
	if err := ownership.Abort("cli contention test"); err != nil {
		t.Fatal(err)
	}
}

func TestExperimentAttemptRecoverCommittedAbortedAndClean(t *testing.T) {
	workDir, apexDir, experimentID, planSet := plannedExperimentForAttemptCLI(t)
	store := openAttemptCLIStore(t, apexDir, experimentID)
	admission, err := store.Admit(planSet.Trials[0].TrialID)
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runCLI(t, workDir, "experiment", "attempt", "recover", experimentID, admission.AttemptID, "--json")
	if code != core.ExitOK || stderr != "" {
		t.Fatalf("recover abort code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var result execution.RecoveryResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil || result.Outcome != execution.RecoveryOutcomeAborted || !result.Mutated || result.GateStatus != execution.GateIdle {
		t.Fatalf("recover abort result=%+v err=%v output=%q", result, err, stdout)
	}
	stdout, _, code = runCLI(t, workDir, "experiment", "attempt", "recover", experimentID, admission.AttemptID)
	if code != core.ExitOK || !strings.Contains(stdout, "Recovery outcome: clean") || !strings.Contains(stdout, "Mutated: false") {
		t.Fatalf("recover clean code=%d stdout=%q", code, stdout)
	}
	// The attempt is now terminally ABORTED and visible read-only.
	stdout, _, code = runCLI(t, workDir, "experiment", "attempt", "show", experimentID, admission.AttemptID, "--json")
	if code != core.ExitOK || !strings.Contains(stdout, `"state": "ABORTED"`) {
		t.Fatalf("show aborted code=%d stdout=%q", code, stdout)
	}
}

func TestExperimentAttemptRecoverCommittedIndeterminateAndHalted(t *testing.T) {
	workDir, apexDir, experimentID, planSet := plannedExperimentForAttemptCLI(t)
	store := openAttemptCLIStore(t, apexDir, experimentID)
	admission, err := store.Admit(planSet.Trials[0].TrialID)
	if err != nil {
		t.Fatal(err)
	}
	expRoot, err := experiment.ExperimentRoot(apexDir, experimentID)
	if err != nil {
		t.Fatal(err)
	}
	artifactsDir := filepath.Join(expRoot, experiment.ArtifactsDirName)
	if err := os.MkdirAll(artifactsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(artifactsDir, "runner-started.log")
	if err := os.WriteFile(artifact, []byte("evidence\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// First recovery commits INDETERMINATE/HALTED, prints its result, and
	// exits non-zero with a committed-outcome error.
	stdout, stderr, code := runCLI(t, workDir, "experiment", "attempt", "recover", experimentID, admission.AttemptID, "--json")
	if code != core.ExitFailure || !strings.Contains(stderr, "recovery committed INDETERMINATE/HALTED") {
		t.Fatalf("halt code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var result execution.RecoveryResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil || result.Outcome != execution.RecoveryOutcomeIndeterminate || !result.Mutated || result.GateStatus != execution.GateHalted {
		t.Fatalf("halt result=%+v err=%v output=%q", result, err, stdout)
	}
	// Evidence is preserved.
	if data, err := os.ReadFile(artifact); err != nil || string(data) != "evidence\n" {
		t.Fatalf("artifact evidence changed: %q err=%v", data, err)
	}
	// Second recovery is already halted: no mutation and clearly distinct.
	before := attemptCLIStoreBytes(t, store.Root)
	stdout, stderr, code = runCLI(t, workDir, "experiment", "attempt", "recover", experimentID, admission.AttemptID, "--json")
	if code != core.ExitFailure || !strings.Contains(stderr, "no mutation") || !strings.Contains(stderr, "recovery committed INDETERMINATE/HALTED") {
		t.Fatalf("second halt code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	result = execution.RecoveryResult{}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil || result.Outcome != execution.RecoveryOutcomeIndeterminate || result.Mutated || result.GateStatus != execution.GateHalted {
		t.Fatalf("second halt result=%+v err=%v output=%q", result, err, stdout)
	}
	compareAttemptCLIStore(t, before, attemptCLIStoreBytes(t, store.Root))
	// Verify reports HALTED while list/show remain readable.
	stdout, _, code = runCLI(t, workDir, "experiment", "attempt", "verify", experimentID, admission.AttemptID, "--json")
	if code != core.ExitOK || !strings.Contains(stdout, `"gate_status": "HALTED"`) {
		t.Fatalf("verify halted code=%d stdout=%q", code, stdout)
	}
}

func TestExperimentAttemptCorruptStoreErrorsNoMutation(t *testing.T) {
	workDir, apexDir, experimentID, planSet := plannedExperimentForAttemptCLI(t)
	store := openAttemptCLIStore(t, apexDir, experimentID)
	admission, err := store.Admit(planSet.Trials[0].TrialID)
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(store.Root, execution.StateDirName, execution.StateFileName)
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0xff
	if err := os.WriteFile(statePath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	before := attemptCLIStoreBytes(t, store.Root)
	for _, subcommand := range []string{"list", "verify", "recover"} {
		args := []string{"experiment", "attempt", subcommand, experimentID}
		if subcommand != "list" {
			args = append(args, admission.AttemptID)
		}
		args = append(args, "--json")
		var out, errOut bytes.Buffer
		code := Execute(context.Background(), args, Env{Stdout: &out, Stderr: &errOut, WorkDir: workDir})
		if code != core.ExitFailure || out.Len() != 0 || !strings.Contains(errOut.String(), "no mutation") || !strings.Contains(errOut.String(), "corrupt") {
			t.Fatalf("%s corrupt code=%d stdout=%q stderr=%q", subcommand, code, out.String(), errOut.String())
		}
		compareAttemptCLIStore(t, before, attemptCLIStoreBytes(t, store.Root))
	}
	// Corrupt evidence in the execution-facing artifact layout also fails
	// closed without committing a recovery state transition.
	workDir, apexDir, experimentID, planSet = plannedExperimentForAttemptCLI(t)
	store = openAttemptCLIStore(t, apexDir, experimentID)
	admission, err = store.Admit(planSet.Trials[0].TrialID)
	if err != nil {
		t.Fatal(err)
	}
	expRoot, err := experiment.ExperimentRoot(apexDir, experimentID)
	if err != nil {
		t.Fatal(err)
	}
	artifactsDir := filepath.Join(expRoot, experiment.ArtifactsDirName)
	if err := os.RemoveAll(artifactsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), artifactsDir); err != nil {
		t.Fatal(err)
	}
	before = attemptCLIStoreBytes(t, store.Root)
	stdout, stderr, code := runCLI(t, workDir, "experiment", "attempt", "recover", experimentID, admission.AttemptID, "--json")
	if code != core.ExitFailure || stdout != "" || !strings.Contains(stderr, "no mutation") || !strings.Contains(stderr, "corrupt") {
		t.Fatalf("symlink artifact recover code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	compareAttemptCLIStore(t, before, attemptCLIStoreBytes(t, store.Root))
}
