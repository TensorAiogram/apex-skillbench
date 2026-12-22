package benchmark

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func skipWithoutSymlinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlink tests require a Unix-like system")
	}
}

// suiteWithFixture returns a one-task suite that uses the given fixture path.
func suiteWithFixture(fixture string) string {
	return strings.Replace(minimalSuite, "    input:\n",
		"    workspace:\n      fixture: "+fixture+"\n    input:\n", 1)
}

func TestInspectExampleSuiteIsValid(t *testing.T) {
	report := Inspect("../../benchmarks/examples/python-maintenance")
	if report.Status != findings.StatusValid {
		t.Fatalf("example suite status = %q, findings: %+v", report.Status, report.Findings)
	}
	if report.Suite == nil || len(report.Suite.Tasks) != 3 {
		t.Fatalf("expected parsed suite with 3 tasks, got %+v", report.Suite)
	}
	if report.SchemaVersion != ReportSchemaVersion {
		t.Fatalf("schema_version = %d, want %d", report.SchemaVersion, ReportSchemaVersion)
	}
}

func TestInspectAcceptsSuiteFileDirectly(t *testing.T) {
	report := Inspect(filepath.Join("..", "..", "benchmarks", "examples", "python-maintenance", SuiteFileName))
	if report.Status != findings.StatusValid {
		t.Fatalf("status = %q, findings: %+v", report.Status, report.Findings)
	}
}

func TestInspectMissingPath(t *testing.T) {
	report := Inspect(filepath.Join(t.TempDir(), "does-not-exist"))
	if report.Status != findings.StatusInvalid || !hasRule(report.Findings, RuleSuiteMissing) {
		t.Fatalf("expected invalid with %s, got %+v", RuleSuiteMissing, report)
	}
}

func TestInspectDirectoryWithoutSuiteFile(t *testing.T) {
	report := Inspect(t.TempDir())
	if !hasRule(report.Findings, RuleSuiteMissing) {
		t.Fatalf("expected %s, got %+v", RuleSuiteMissing, report.Findings)
	}
}

func TestInspectRejectsOversizedSuite(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, SuiteFileName), strings.Repeat("#", MaxSuiteFileBytes+1))
	report := Inspect(dir)
	if !hasRule(report.Findings, RuleSuiteTooLarge) {
		t.Fatalf("expected %s, got %+v", RuleSuiteTooLarge, report.Findings)
	}
}

func TestInspectMissingFixture(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, SuiteFileName), suiteWithFixture("fixtures/absent"))
	report := Inspect(dir)
	if !hasRule(report.Findings, RuleFixtureMissing) {
		t.Fatalf("expected %s, got %+v", RuleFixtureMissing, report.Findings)
	}
}

func TestInspectRejectsSymlinkedFixture(t *testing.T) {
	skipWithoutSymlinks(t)
	dir := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), "not part of the suite")
	writeFile(t, filepath.Join(dir, SuiteFileName), suiteWithFixture("fixtures/link"))
	if err := os.MkdirAll(filepath.Join(dir, "fixtures"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "fixtures", "link")); err != nil {
		t.Fatal(err)
	}
	report := Inspect(dir)
	if !hasRule(report.Findings, RuleFixtureSymlink) {
		t.Fatalf("expected %s, got %+v", RuleFixtureSymlink, report.Findings)
	}
}

func TestInspectRejectsFixtureThroughEscapingParent(t *testing.T) {
	skipWithoutSymlinks(t)
	dir := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "x", "file.txt"), "outside")
	// The fixture itself is a real directory, but its parent is a symlink that
	// leads outside the suite. Only resolving the whole path reveals this.
	if err := os.Symlink(outside, filepath.Join(dir, "fixtures")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, SuiteFileName), suiteWithFixture("fixtures/x"))
	report := Inspect(dir)
	if !hasRule(report.Findings, RuleFixtureEscape) {
		t.Fatalf("expected %s, got %+v", RuleFixtureEscape, report.Findings)
	}
}

func TestInspectRejectsSymlinkedSuiteFile(t *testing.T) {
	skipWithoutSymlinks(t)
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target.yaml")
	writeFile(t, target, minimalSuite)
	if err := os.Symlink(target, filepath.Join(dir, SuiteFileName)); err != nil {
		t.Fatal(err)
	}
	report := Inspect(dir)
	if !hasRule(report.Findings, RuleSuiteNotRegular) {
		t.Fatalf("expected %s, got %+v", RuleSuiteNotRegular, report.Findings)
	}
}

func TestInspectRejectsTooManyFixtureFiles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, SuiteFileName), suiteWithFixture("fixtures/many"))
	for i := 0; i <= MaxFixtureFiles; i++ {
		writeFile(t, filepath.Join(dir, "fixtures", "many", fmt.Sprintf("f%03d.txt", i)), "x")
	}
	report := Inspect(dir)
	if !hasRule(report.Findings, RuleFixtureLimit) {
		t.Fatalf("expected %s, got %+v", RuleFixtureLimit, report.Findings)
	}
}

// TestInspectDoesNotExecuteChecks is the core safety property of this phase: a
// check that would create a file must not run during validation.
func TestInspectDoesNotExecuteChecks(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran.txt")
	content := strings.Replace(minimalSuite, "            - python3\n            - -V\n",
		"            - touch\n            - "+marker+"\n", 1)
	writeFile(t, filepath.Join(dir, SuiteFileName), content)

	report := Inspect(dir)
	if report.Status == findings.StatusInvalid {
		t.Fatalf("test suite should be well formed, got %+v", report.Findings)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("validation executed a command from the suite")
	}
}

func TestSortIsStableAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, SuiteFileName), "tasks: []\n")
	first := Inspect(dir)
	second := Inspect(dir)
	if len(first.Findings) != len(second.Findings) {
		t.Fatalf("finding counts differ: %d vs %d", len(first.Findings), len(second.Findings))
	}
	for i := range first.Findings {
		if first.Findings[i] != second.Findings[i] {
			t.Fatalf("finding %d differs between runs", i)
		}
	}
}
