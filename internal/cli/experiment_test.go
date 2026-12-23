package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

func exampleExperimentPath(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs("../../benchmarks/examples/experiment-planning/experiment.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExperimentInitValidateInspect(t *testing.T) {
	workDir := t.TempDir()
	stdout, stderr, code := runCLI(t, workDir, "experiment", "init", "experiments/example.yaml")
	if code != core.ExitOK {
		t.Fatalf("init code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "Created experiment template") {
		t.Fatalf("unexpected init output: %q", stdout)
	}

	templatePath := filepath.Join(workDir, "experiments", "example.yaml")
	if _, err := os.Stat(templatePath); err != nil {
		t.Fatal(err)
	}

	_, stderr, code = runCLI(t, workDir, "experiment", "validate", templatePath, "--json")
	if code == core.ExitOK {
		t.Fatal("placeholder experiment template unexpectedly validated")
	}
	if !strings.Contains(stderr, "invalid") && !strings.Contains(stderr, "digest") {
		t.Fatalf("unexpected validation stderr: %q", stderr)
	}

	stdout, _, code = runCLI(t, workDir, "experiment", "validate", templatePath)
	if code != core.ExitFailure {
		t.Fatalf("validate code=%d stdout=%q", code, stdout)
	}
}

func TestExperimentCLIValidateAndInspectYAML(t *testing.T) {
	workDir := t.TempDir()
	example := exampleExperimentPath(t)
	stdout, stderr, code := runCLI(t, workDir, "experiment", "validate", example, "--json")
	if code != core.ExitOK {
		t.Fatalf("validate example code=%d stderr=%q", code, stderr)
	}
	var report struct {
		Status       string `json:"status"`
		Experiment   string `json:"experiment_id"`
		TrialCount   int    `json:"trial_count"`
		PairCount    int    `json:"pair_count"`
		ManifestHash string `json:"manifest_hash"`
		PlanHash     string `json:"plan_hash"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("validate JSON output: %v: %q", err, stdout)
	}
	if report.Status != "valid" || report.Experiment == "" || report.TrialCount != 8 || report.PairCount != 4 || report.ManifestHash == "" || report.PlanHash == "" {
		t.Fatalf("unexpected validate report: %+v", report)
	}

	stdout, stderr, code = runCLI(t, workDir, "experiment", "inspect", example, "--json")
	if code != core.ExitOK {
		t.Fatalf("inspect example code=%d stderr=%q", code, stderr)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("inspect JSON output: %v: %q", err, stdout)
	}
	if _, ok := view["experiment"]; !ok {
		t.Fatalf("inspect view lacks experiment: %+v", view)
	}
	if _, ok := view["trial_plan"]; !ok {
		t.Fatalf("inspect view lacks trial_plan: %+v", view)
	}
}

func TestExperimentCLIRejectsInvalidSeedAndAlgorithmVersion(t *testing.T) {
	workDir := t.TempDir()
	exampleData, err := os.ReadFile(exampleExperimentPath(t))
	if err != nil {
		t.Fatal(err)
	}
	example := string(exampleData)
	cases := []struct {
		name   string
		mutate func(string) string
	}{
		{"seedless", func(s string) string {
			return strings.Replace(s, "  seed: \"4f3cc65f2dd7420f9e2ce6fc8f7b6a7d\"\n", "", 1)
		}},
		{"unsupported algorithm version", func(s string) string {
			return strings.Replace(s, "  algorithm_version: 1", "  algorithm_version: 2", 1)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(workDir, tc.name+".yaml")
			if err := os.WriteFile(path, []byte(tc.mutate(example)), 0o644); err != nil {
				t.Fatal(err)
			}
			_, stderr, code := runCLI(t, workDir, "experiment", "validate", path, "--json")
			if code != core.ExitFailure {
				t.Fatalf("invalid experiment code=%d stderr=%q", code, stderr)
			}
			if !strings.Contains(stderr, "invalid") {
				t.Fatalf("unexpected stderr: %q", stderr)
			}
		})
	}
}

func TestExperimentCLIRejectsTraversalUnknownSubcommandAndDuplicateFlags(t *testing.T) {
	workDir := t.TempDir()
	_, _, code := runCLI(t, workDir, "experiment", "inspect", "../escape")
	if code != core.ExitUsage {
		t.Fatalf("traversal inspect code=%d", code)
	}
	_, stderr, code := runCLI(t, workDir, "experiment", "frobnicate")
	if code != core.ExitUsage || !strings.Contains(stderr, "unknown experiment subcommand") {
		t.Fatalf("unknown subcommand code=%d stderr=%q", code, stderr)
	}
	for _, args := range [][]string{
		{"experiment", "validate", "one.yaml", "--json", "--json"},
		{"experiment", "inspect", "id", "--json", "--json"},
	} {
		_, stderr, code = runCLI(t, workDir, args...)
		if code != core.ExitUsage || !strings.Contains(stderr, "duplicate flag") {
			t.Fatalf("duplicate flag %v code=%d stderr=%q", args, code, stderr)
		}
	}
}

func TestExperimentStrictArgumentParsing(t *testing.T) {
	workDir := t.TempDir()
	_, _, code := runCLI(t, workDir, "experiment", "validate", "one.yaml", "two.yaml")
	if code != core.ExitUsage {
		t.Fatalf("validate extra positional code=%d", code)
	}
	_, _, code = runCLI(t, workDir, "experiment", "inspect", "id", "--unknown")
	if code != core.ExitUsage {
		t.Fatalf("inspect unknown flag code=%d", code)
	}
	_, _, code = runCLI(t, workDir, "experiment", "init", "one.yaml", "two.yaml")
	if code != core.ExitUsage {
		t.Fatalf("init extra positional code=%d", code)
	}
}

func TestExperimentHelpAndInitRefuseOverwrite(t *testing.T) {
	workDir := t.TempDir()
	stdout, _, code := runCLI(t, workDir, "experiment", "help")
	if code != core.ExitOK || !strings.Contains(stdout, "experiment") {
		t.Fatalf("help code=%d stdout=%q", code, stdout)
	}
	_, _, code = runCLI(t, workDir, "experiment", "init", "custom.yaml")
	if code != core.ExitOK {
		t.Fatalf("first init code=%d", code)
	}
	_, _, code = runCLI(t, workDir, "experiment", "init", "custom.yaml")
	if code != core.ExitFailure {
		t.Fatalf("overwrite code=%d", code)
	}
}

func TestExperimentInspectMissingAndOversizedInput(t *testing.T) {
	workDir := t.TempDir()
	_, _, code := runCLI(t, workDir, "experiment", "inspect", "missing-experiment")
	if code != core.ExitFailure {
		t.Fatalf("missing experiment code=%d", code)
	}
	oversized := filepath.Join(workDir, "experiment.json")
	if err := os.WriteFile(oversized, make([]byte, 2<<20+1), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, code = runCLI(t, workDir, "experiment", "inspect", oversized)
	if code != core.ExitFailure {
		t.Fatalf("oversized manifest code=%d", code)
	}
}

func TestExperimentInspectPersistedIDAndCorruptionPropagation(t *testing.T) {
	workDir := t.TempDir()
	example := exampleExperimentPath(t)
	data, err := os.ReadFile(example)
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
	apexDir := filepath.Join(workDir, ".apex")
	if _, err := experiment.WriteManifest(apexDir, e); err != nil {
		t.Fatal(err)
	}
	if err := experiment.WritePlanningSet(apexDir, e.ID, set, pairs); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runCLI(t, workDir, "experiment", "inspect", e.ID, "--json")
	if code != core.ExitOK {
		t.Fatalf("inspect persisted ID code=%d stderr=%q", code, stderr)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("inspect JSON: %v: %q", err, stdout)
	}
	state, ok := view["state"].(map[string]any)
	if !ok || state["planning_complete"] != true {
		t.Fatalf("inspect state = %#v", view["state"])
	}
	if _, ok := view["trial_plan"]; !ok {
		t.Fatalf("inspect view lacks trial plan: %+v", view)
	}

	root, err := experiment.ExperimentRoot(apexDir, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	trialPath := filepath.Join(root, experiment.TrialsDirName, set.Trials[0].TrialID+".json")
	if err := os.Remove(trialPath); err != nil {
		t.Fatal(err)
	}
	_, _, code = runCLI(t, workDir, "experiment", "inspect", e.ID, "--json")
	if code == core.ExitOK {
		t.Fatal("inspect ID masked missing trial artifact after completion")
	}
}

func examplePersistedExperiment(t *testing.T) *experiment.Experiment {
	t.Helper()
	data, err := os.ReadFile(exampleExperimentPath(t))
	if err != nil {
		t.Fatal(err)
	}
	e, err := experiment.ParseYAML(data)
	if err != nil {
		t.Fatal(err)
	}
	for i := range e.Conditions {
		e.Conditions[i].Model.SamplingAvailable = true
		e.Conditions[i].Model.Sampling = map[string]any{"temperature": 0, "top_p": 1}
	}
	if err := experiment.Validate(e); err != nil {
		t.Fatal(err)
	}
	if err := e.FillFingerprints(); err != nil {
		t.Fatal(err)
	}
	return e
}

func writeMutatedManifestJSON(t *testing.T, dir, name string, mutate func(map[string]any)) string {
	t.Helper()
	e := examplePersistedExperiment(t)
	data, err := experiment.MarshalManifest(e)
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			t.Fatal(err)
		}
		mutate(obj)
		data, err = json.MarshalIndent(obj, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, name+".json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExperimentInspectJSONPersistedFingerprintTamper(t *testing.T) {
	workDir := t.TempDir()
	validPath := writeMutatedManifestJSON(t, workDir, "valid", nil)
	if stdout, stderr, code := runCLI(t, workDir, "experiment", "inspect", validPath, "--json"); code != core.ExitOK {
		t.Fatalf("valid persisted manifest inspect code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	condition := func(obj map[string]any, index int) map[string]any {
		return obj["conditions"].([]any)[index].(map[string]any)
	}
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"name tamper", func(obj map[string]any) {
			obj["name"] = "Tampered persisted name"
		}},
		{"missing manifest_hash", func(obj map[string]any) {
			delete(obj, "manifest_hash")
		}},
		{"malformed manifest_hash", func(obj map[string]any) {
			obj["manifest_hash"] = "not-a-digest"
		}},
		{"tampered manifest_hash", func(obj map[string]any) {
			obj["manifest_hash"] = strings.Repeat("0", 64)
		}},
		{"missing structural_hash", func(obj map[string]any) {
			delete(obj, "structural_hash")
		}},
		{"malformed structural_hash", func(obj map[string]any) {
			obj["structural_hash"] = "not-a-digest"
		}},
		{"tampered structural_hash", func(obj map[string]any) {
			obj["structural_hash"] = strings.Repeat("0", 64)
		}},
		{"missing condition agent fingerprint", func(obj map[string]any) {
			c := condition(obj, 0)
			delete(c["agent"].(map[string]any), "config_fingerprint")
		}},
		{"malformed condition agent fingerprint", func(obj map[string]any) {
			c := condition(obj, 0)
			c["agent"].(map[string]any)["config_fingerprint"] = "bad"
		}},
		{"tampered condition agent fingerprint", func(obj map[string]any) {
			c := condition(obj, 0)
			c["agent"].(map[string]any)["config_fingerprint"] = strings.Repeat("0", 64)
		}},
		{"missing condition environment fingerprint", func(obj map[string]any) {
			c := condition(obj, 0)
			delete(c["environment"].(map[string]any), "fingerprint")
		}},
		{"tampered condition environment fingerprint", func(obj map[string]any) {
			c := condition(obj, 0)
			c["environment"].(map[string]any)["fingerprint"] = strings.Repeat("0", 64)
		}},
		{"missing condition sampling fingerprint", func(obj map[string]any) {
			c := condition(obj, 0)
			delete(c["model"].(map[string]any), "sampling_fingerprint")
		}},
		{"malformed condition sampling fingerprint", func(obj map[string]any) {
			c := condition(obj, 0)
			c["model"].(map[string]any)["sampling_fingerprint"] = "bad"
		}},
		{"tampered condition sampling fingerprint", func(obj map[string]any) {
			c := condition(obj, 0)
			c["model"].(map[string]any)["sampling_fingerprint"] = strings.Repeat("0", 64)
		}},
		{"nested condition data changed with stale hashes", func(obj map[string]any) {
			for i := 0; i < 2; i++ {
				c := condition(obj, i)
				env := c["environment"].(map[string]any)
				metadata := env["metadata"].(map[string]any)
				metadata["os"] = "windows"
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeMutatedManifestJSON(t, workDir, strings.ReplaceAll(tc.name, " ", "-"), tc.mutate)
			_, stderr, code := runCLI(t, workDir, "experiment", "inspect", path, "--json")
			if code != core.ExitFailure {
				t.Fatalf("tampered JSON manifest inspect code=%d stderr=%q", code, stderr)
			}
			if !strings.Contains(stderr, "persisted experiment manifest is invalid") {
				t.Fatalf("tampered JSON manifest stderr = %q", stderr)
			}
		})
	}
}

func TestExperimentInspectManifestJSON(t *testing.T) {
	workDir := t.TempDir()
	manifestPath := filepath.Join(workDir, "experiment.json")
	if err := os.WriteFile(manifestPath, []byte(`{"schema_version":1,"id":"bad_id"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, code := runCLI(t, workDir, "experiment", "inspect", manifestPath, "--json")
	if code != core.ExitFailure {
		t.Fatalf("invalid manifest inspect code=%d", code)
	}

	var rejectTrailing any
	if err := json.Unmarshal([]byte(`{"a":1} trailing`), &rejectTrailing); err == nil {
		t.Fatal("test setup unexpectedly accepts trailing JSON")
	}
}

func TestExperimentInspectRejectsDuplicateJSONKey(t *testing.T) {
	workDir := t.TempDir()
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
	manifestData, err := experiment.MarshalManifest(e)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(workDir, "experiment.json")
	if err := os.WriteFile(manifestPath, manifestData, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runCLI(t, workDir, "experiment", "inspect", manifestPath, "--json")
	if code != core.ExitOK {
		t.Fatalf("valid JSON manifest inspect code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	duplicate := strings.Replace(string(manifestData), `"name": "Greeting skill planning example"`, `"name": "Greeting skill planning example",`+"\n  "+`"name": "Duplicate name"`, 1)
	if duplicate == string(manifestData) {
		t.Fatal("failed to construct duplicate JSON manifest")
	}
	if err := os.WriteFile(manifestPath, []byte(duplicate), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, code = runCLI(t, workDir, "experiment", "inspect", manifestPath, "--json")
	if code != core.ExitFailure {
		t.Fatalf("duplicate JSON key inspect code=%d", code)
	}
}
