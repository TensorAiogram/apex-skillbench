package evaluation

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func validEvaluationResult() *Result {
	r := &Result{
		SchemaVersion: SchemaVersion, EvaluationID: "eval-test", BenchmarkID: "suite",
		BenchmarkVersion: "1.0.0", TaskID: "task", DefinitionHash: strings.Repeat("d", 64), RunID: "run-test",
		Agent: Identity{ID: "fake-agent", Version: "1.0.0"}, Model: "fake/model",
		FixtureManifestHash: strings.Repeat("a", 64), SubmissionManifestHash: strings.Repeat("b", 64),
		EvaluatedAt: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC), Status: StatusPassed,
		Task:         TaskResult{TaskID: "task", Category: "bug_fix", Status: StatusPassed, Score: 100, MaximumScore: 100, Checks: []CheckResult{{ID: "check", Type: "file_exists", Status: StatusPassed, Severity: SeverityInfo, Weight: 1}}, Passed: 1},
		Aggregate:    Aggregate{TotalTasks: 1, CompletedTasks: 1, PassedTasks: 1, TotalChecks: 1, PassedChecks: 1, AverageTaskScore: 100, CheckPassRate: 100, TaskSuccessRate: 100},
		Categories:   []CategoryResult{{Category: "bug_fix", Tasks: 1, PassedTasks: 1, AverageScore: 100, SuccessRate: 100}},
		Measurements: map[string]Measurement{MetricPassedChecks: {Available: true, Source: "evaluator", Value: Float64Pointer(1), Unit: "checks"}},
		Findings:     []Finding{},
	}
	str, _ := StructuralHash(*r)
	ev, _ := EvidenceHash(*r)
	r.StructuralHash = str
	r.EvidenceHash = ev
	return r
}

func TestEvaluationPersistenceRoundTripAndTamper(t *testing.T) {
	runDir := t.TempDir()
	want := validEvaluationResult()
	hash, err := DeterministicHash(*want)
	if err != nil {
		t.Fatal(err)
	}
	want.DeterministicHash = hash
	if err := WriteEvaluationAtomically(runDir, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadEvaluationStrict(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if got.DeterministicHash != want.DeterministicHash || got.RunID != want.RunID {
		t.Fatalf("got=%+v", got)
	}
	path := filepath.Join(runDir, "evaluation.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(data, []byte(`"status": "passed"`), []byte(`"status": "failed"`), 1)
	if err := os.WriteFile(path, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEvaluationStrict(runDir); err == nil {
		t.Fatal("tampered evaluation result accepted")
	}
}

func TestComparisonPersistenceAndMarkdown(t *testing.T) {
	apexDir := t.TempDir()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	base := validEvaluationResult()
	skill := validEvaluationResult()
	skill.RunID = "run-skill"
	skill.Skills = []SkillEvidence{{ID: "helper", ContentHash: strings.Repeat("c", 64), Supplied: true, Available: true, Invocation: "unknown"}}
	comparison, err := Compare(base, skill, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteComparisonAtomically(apexDir, comparison); err != nil {
		t.Fatal(err)
	}
	got, err := ReadComparisonStrict(apexDir, comparison.ComparisonID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ComparisonID != comparison.ComparisonID || got.Valid != comparison.Valid {
		t.Fatalf("comparison=%+v", got)
	}
	markdown, err := RenderComparisonMarkdown(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(markdown, []byte("A low-sample comparison does not establish statistical significance")) {
		t.Fatalf("missing significance limitation: %s", markdown)
	}
}

func TestEvaluationPersistenceRejectsMismatchedHashAndPartialWrite(t *testing.T) {
	runDir := t.TempDir()
	r := validEvaluationResult()
	hash, err := DeterministicHash(*r)
	if err != nil {
		t.Fatal(err)
	}
	r.DeterministicHash = hash
	if err := WriteEvaluationAtomically(runDir, r); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, HashFileName), []byte(strings.Repeat("0", 64)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEvaluationStrict(runDir); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("mismatched hash accepted: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "evaluation.json"), []byte(`{"partial"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEvaluationStrict(runDir); err == nil {
		t.Fatal("partial evaluation artifact accepted")
	}
}

func TestLegacyEvaluationSchemaIsExplicitlyRejected(t *testing.T) {
	legacy := validEvaluationResult()
	legacy.SchemaVersion = LegacySchemaVersion
	legacy.DefinitionHash = strings.Repeat("d", 64)
	data, err := MarshalJSON(legacy)
	if err == nil {
		_ = data
		t.Fatal("legacy write unexpectedly validated")
	}
}

func TestEvaluationAndComparisonRejectMalformedReports(t *testing.T) {
	r := validEvaluationResult()
	r.EvaluatedAt = time.Time{}
	if err := ValidateResult(r); err == nil {
		t.Fatal("invalid evaluation accepted")
	}
	c := &ComparisonResult{SchemaVersion: ComparisonSchemaVersion, ComparisonID: "comparison-x", BenchmarkID: "suite", ComparedAt: time.Now(), BaselineRunIDs: nil, SkillRunIDs: nil, SampleCount: 0}
	if err := ValidateComparison(c); err == nil {
		t.Fatal("invalid comparison accepted")
	}
}
