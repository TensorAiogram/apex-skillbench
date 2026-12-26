package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

const benchCLISuite = `schema_version: 1
id: cli-suite
name: CLI suite
tasks:
  - id: only-task
    name: Only task
    category: bug_fix
    input:
      instructions: Do it.
    expected:
      outcomes:
        - done
    evaluation:
      checks:
        - type: file_exists
          path: out.txt
`

// runBenchCLI executes the CLI in workDir and returns the exit status and output.
func runBenchCLI(t *testing.T, workDir string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), args, Env{Stdout: &stdout, Stderr: &stderr, WorkDir: workDir})
	return code, stdout.String(), stderr.String()
}

func benchExampleDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "benchmarks", "examples", "python-maintenance"))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func benchWriteSuite(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "suite.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBenchmarkIsRegistered(t *testing.T) {
	for _, cmd := range Commands() {
		if cmd.Name == "benchmark" {
			return
		}
	}
	t.Fatal("benchmark command is not registered")
}

func TestBenchmarkValidateExampleExitsZero(t *testing.T) {
	code, out, errOut := runBenchCLI(t, "", "benchmark", "validate", benchExampleDir(t))
	if code != core.ExitOK {
		t.Fatalf("exit = %d, want 0; stdout=%q stderr=%q", code, out, errOut)
	}
	if !strings.Contains(out, "Status:  valid") {
		t.Fatalf("expected a valid status line, got:\n%s", out)
	}
}

func TestBenchmarkValidateRelativeToWorkDir(t *testing.T) {
	code, _, errOut := runBenchCLI(t, filepath.Join("..", ".."), "benchmark", "validate",
		"benchmarks/examples/python-maintenance")
	if code != core.ExitOK {
		t.Fatalf("exit = %d, want 0; stderr=%q", code, errOut)
	}
}

func TestBenchmarkValidateInvalidExitsOne(t *testing.T) {
	dir := benchWriteSuite(t, strings.Replace(benchCLISuite, "schema_version: 1", "schema_version: 9", 1))
	code, out, _ := runBenchCLI(t, "", "benchmark", "validate", dir)
	if code != core.ExitFailure {
		t.Fatalf("exit = %d, want %d; out=%q", code, core.ExitFailure, out)
	}
	if !strings.Contains(out, "BEN011") {
		t.Fatalf("expected BEN011 in output:\n%s", out)
	}
}

func TestBenchmarkValidateJSONIsParseable(t *testing.T) {
	dir := benchWriteSuite(t, benchCLISuite)
	code, out, _ := runBenchCLI(t, "", "benchmark", "validate", dir, "--json")
	if code != core.ExitOK {
		t.Fatalf("exit = %d, want 0", code)
	}
	var decoded struct {
		SchemaVersion int    `json:"schema_version"`
		Status        string `json:"status"`
		Findings      []any  `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if decoded.SchemaVersion != 1 || decoded.Status == "" {
		t.Fatalf("unexpected JSON envelope: %+v", decoded)
	}
}

func TestBenchmarkInvalidJSONStillExitsOne(t *testing.T) {
	dir := benchWriteSuite(t, "tasks: [\n")
	code, out, _ := runBenchCLI(t, "", "benchmark", "validate", dir, "--json")
	if code != core.ExitFailure {
		t.Fatalf("exit = %d, want %d", code, core.ExitFailure)
	}
	if !strings.Contains(out, `"status": "invalid"`) {
		t.Fatalf("expected invalid status in JSON:\n%s", out)
	}
}

func TestBenchmarkInspectShowsTasks(t *testing.T) {
	code, out, _ := runBenchCLI(t, "", "benchmark", "inspect", benchExampleDir(t))
	if code != core.ExitOK {
		t.Fatalf("exit = %d, want 0", code)
	}
	for _, want := range []string{"python-maintenance", "fix-mean-bug", "add-median-tests", "clean-report"} {
		if !strings.Contains(out, want) {
			t.Errorf("inspect output is missing %q:\n%s", want, out)
		}
	}
}

func TestBenchmarkInspectJSONIncludesSuite(t *testing.T) {
	code, out, _ := runBenchCLI(t, "", "benchmark", "inspect", benchExampleDir(t), "--json")
	if code != core.ExitOK {
		t.Fatalf("exit = %d, want 0", code)
	}
	var decoded struct {
		Suite *struct {
			ID    string `json:"id"`
			Tasks []any  `json:"tasks"`
		} `json:"suite"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("output is not JSON: %v", err)
	}
	if decoded.Suite == nil || decoded.Suite.ID != "python-maintenance" || len(decoded.Suite.Tasks) != 3 {
		t.Fatalf("unexpected suite in JSON: %+v", decoded.Suite)
	}
}

func TestBenchmarkUsageErrorsExitTwo(t *testing.T) {
	cases := [][]string{
		{"benchmark"},
		{"benchmark", "run"},
		{"benchmark", "run", "inspect", "x"},
		{"benchmark", "validate"},
		{"benchmark", "validate", "a", "b"},
		{"benchmark", "validate", "--verbose", "x"},
	}
	for _, args := range cases {
		code, _, _ := runBenchCLI(t, "", args...)
		if code != core.ExitUsage {
			t.Errorf("args %v: exit = %d, want %d", args, code, core.ExitUsage)
		}
	}
}

func TestBenchmarkHelpExitsZero(t *testing.T) {
	code, out, _ := runBenchCLI(t, "", "benchmark", "validate", "-h")
	if code != core.ExitOK {
		t.Fatalf("exit = %d, want 0", code)
	}
	if !strings.Contains(out, "apex benchmark validate") {
		t.Fatalf("help text missing usage: %q", out)
	}
}
