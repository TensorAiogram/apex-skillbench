package evaluation

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

func resultWithChecks(status string, checks ...CheckResult) *Result {
	r := validEvaluationResult()
	r.Status = status
	r.Task.Checks = checks
	r.Task.Status = status
	return r
}

func checkWith(id, status string, weight int64) CheckResult {
	return CheckResult{ID: id, Type: "file_exists", Status: status, Severity: SeverityInfo, Weight: weight}
}

func TestEvidenceCoverageAndEligibilityDistinguishStatuses(t *testing.T) {
	r := resultWithChecks(StatusFailed,
		checkWith("passed", StatusPassed, 2),
		checkWith("failed", StatusFailed, 3),
		checkWith("skipped", StatusSkipped, 5),
		checkWith("unavailable", StatusUnavailable, 7),
		checkWith("errored", StatusError, 11),
	)
	coverage := ComputeEvidenceCoverage(r)
	if coverage.ExpectedChecks != 5 || coverage.ObservedChecks != 2 || coverage.PassedChecks != 1 || coverage.FailedChecks != 1 {
		t.Fatalf("coverage counts = %+v", coverage)
	}
	if coverage.SkippedChecks != 1 || coverage.UnavailableChecks != 1 || coverage.ErroredChecks != 1 {
		t.Fatalf("non-observed coverage counts = %+v", coverage)
	}
	if coverage.ObservedWeight != 5 {
		t.Fatalf("observed weight = %d, want 5", coverage.ObservedWeight)
	}
	if !coverage.CoverageAvailable || coverage.CoveragePercent == nil || *coverage.CoveragePercent != 40 {
		t.Fatalf("coverage percentage = %+v", coverage)
	}
	eligibility := ComputeAnalysisEligibility(r)
	if eligibility.Eligible {
		t.Fatalf("incomplete coverage marked eligible: %+v", eligibility)
	}
	wantReasons := []string{
		EligibilityReasonIncompleteCoverage,
		EligibilityReasonErroredChecks,
		EligibilityReasonSkippedChecks,
		EligibilityReasonUnavailableChecks,
	}
	if strings.Join(eligibility.Reasons, ",") != strings.Join(wantReasons, ",") {
		t.Fatalf("reasons = %v, want %v", eligibility.Reasons, wantReasons)
	}
}

func TestFailedObservedChecksRemainEligible(t *testing.T) {
	r := resultWithChecks(StatusFailed, checkWith("failed", StatusFailed, 4))
	coverage := ComputeEvidenceCoverage(r)
	if coverage.ObservedChecks != 1 || coverage.FailedChecks != 1 || coverage.ObservedWeight != 4 {
		t.Fatalf("failed check coverage = %+v", coverage)
	}
	eligibility := ComputeAnalysisEligibility(r)
	if !eligibility.Eligible || len(eligibility.Reasons) != 0 {
		t.Fatalf("failed-but-observed result ineligible: %+v", eligibility)
	}
}

func TestSkippedAndUnavailableChecksAreNotObservedSuccesses(t *testing.T) {
	r := resultWithChecks(StatusFailed,
		checkWith("passed", StatusPassed, 1),
		checkWith("skipped", StatusSkipped, 1),
		checkWith("unavailable", StatusUnavailable, 1),
	)
	coverage := ComputeEvidenceCoverage(r)
	if coverage.ExpectedChecks != 3 || coverage.ObservedChecks != 1 || coverage.PassedChecks != 1 || coverage.FailedChecks != 0 {
		t.Fatalf("observed counts = %+v", coverage)
	}
	if coverage.SkippedChecks != 1 || coverage.UnavailableChecks != 1 || coverage.ObservedWeight != 1 {
		t.Fatalf("coverage = %+v", coverage)
	}
	eligibility := ComputeAnalysisEligibility(r)
	if eligibility.Eligible {
		t.Fatalf("skipped/unavailable evidence marked eligible: %+v", eligibility)
	}
	for _, reason := range []string{EligibilityReasonIncompleteCoverage, EligibilityReasonSkippedChecks, EligibilityReasonUnavailableChecks} {
		if !containsString(eligibility.Reasons, reason) {
			t.Fatalf("missing reason %q in %v", reason, eligibility.Reasons)
		}
	}
	if containsString(eligibility.Reasons, EligibilityReasonNoObservedChecks) || containsString(eligibility.Reasons, EligibilityReasonZeroObservedWeight) {
		t.Fatalf("unexpected observed-absence reason in %v", eligibility.Reasons)
	}
}

func TestZeroObservedWeightIsIneligible(t *testing.T) {
	r := resultWithChecks(StatusFailed, checkWith("zero", StatusFailed, 0))
	coverage := ComputeEvidenceCoverage(r)
	if coverage.ObservedChecks != 1 || coverage.ObservedWeight != 0 {
		t.Fatalf("coverage = %+v", coverage)
	}
	if !coverage.CoverageAvailable || coverage.CoveragePercent == nil || *coverage.CoveragePercent != 100 {
		t.Fatalf("coverage percent = %+v", coverage)
	}
	eligibility := ComputeAnalysisEligibility(r)
	if eligibility.Eligible {
		t.Fatalf("zero observed weight marked eligible: %+v", eligibility)
	}
	if len(eligibility.Reasons) != 1 || eligibility.Reasons[0] != EligibilityReasonZeroObservedWeight {
		t.Fatalf("reasons = %v, want [%s]", eligibility.Reasons, EligibilityReasonZeroObservedWeight)
	}
}

func TestNoChecksCoverageIsUnavailableNotMeasuredZero(t *testing.T) {
	r := resultWithChecks(StatusUnavailable)
	coverage := ComputeEvidenceCoverage(r)
	if coverage.ExpectedChecks != 0 || coverage.ObservedChecks != 0 {
		t.Fatalf("coverage counts = %+v", coverage)
	}
	if coverage.CoverageAvailable || coverage.CoveragePercent != nil {
		t.Fatalf("zero-denominator coverage exposed as measured percentage: %+v", coverage)
	}
	eligibility := ComputeAnalysisEligibility(r)
	if eligibility.Eligible {
		t.Fatalf("no-check result marked eligible: %+v", eligibility)
	}
	for _, reason := range []string{EligibilityReasonNoChecks, EligibilityReasonNoObservedChecks, EligibilityReasonZeroObservedWeight, EligibilityReasonEvaluationIncomplete} {
		if !containsString(eligibility.Reasons, reason) {
			t.Fatalf("missing reason %q in %v", reason, eligibility.Reasons)
		}
	}
}

func TestMeasuredZeroIsDistinctFromUnavailableTelemetry(t *testing.T) {
	r := validEvaluationResult()
	r.Measurements["zero_metric"] = Measurement{Available: true, Source: "test", Value: Float64Pointer(0), Unit: "units"}
	r.Measurements["missing_metric"] = Measurement{Available: false, Source: "test", Unit: "units"}
	r.Task.Checks = []CheckResult{checkWith("skipped", StatusSkipped, 1)}
	r.Status = StatusSkipped
	if err := refreshResultHashes(r); err != nil {
		t.Fatal(err)
	}
	coverage := ComputeEvidenceCoverage(r)
	if !coverage.CoverageAvailable || coverage.CoveragePercent == nil || *coverage.CoveragePercent != 0 {
		t.Fatalf("measured zero coverage = %+v", coverage)
	}
	data, err := MarshalJSON(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Result
	if err := DecodeStrictJSON(data, &decoded); err != nil {
		t.Fatal(err)
	}
	zero, ok := decoded.Measurements["zero_metric"]
	if !ok || !zero.Available || zero.Value == nil || *zero.Value != 0 {
		t.Fatalf("measured zero lost availability: %+v", zero)
	}
	missing, ok := decoded.Measurements["missing_metric"]
	if !ok || missing.Available || missing.Value != nil {
		t.Fatalf("unavailable telemetry became a value: %+v", missing)
	}
	if !decoded.EvidenceCoverage.CoverageAvailable || decoded.EvidenceCoverage.CoveragePercent == nil || *decoded.EvidenceCoverage.CoveragePercent != 0 {
		t.Fatalf("decoded measured-zero coverage = %+v", decoded.EvidenceCoverage)
	}
}

func TestEligibilityReportViewAndPersistedLayout(t *testing.T) {
	r := validEvaluationResult()
	r.Task.Checks = []CheckResult{checkWith("skipped", StatusSkipped, 1)}
	r.Task.Passed = 0
	r.Status = StatusSkipped
	if err := refreshResultHashes(r); err != nil {
		t.Fatal(err)
	}
	report, err := MarshalJSON(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(report, []byte(`"evidence_coverage"`)) || !bytes.Contains(report, []byte(`"analysis_eligibility"`)) {
		t.Fatalf("report view missing coverage/eligibility: %s", report)
	}
	if !bytes.Contains(report, []byte(EligibilityReasonSkippedChecks)) {
		t.Fatalf("report view missing stable reason code: %s", report)
	}

	runDir := t.TempDir()
	if err := WriteEvaluationAtomically(runDir, r); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(filepath.Join(runDir, "evaluation.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(disk, []byte(`"evidence_coverage"`)) || bytes.Contains(disk, []byte(`"analysis_eligibility"`)) {
		t.Fatalf("persisted v2 layout expanded with derived report fields: %s", disk)
	}
	decoded, err := ReadEvaluationStrict(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.EvidenceCoverage.ObservedChecks != 0 || decoded.EvidenceCoverage.ExpectedChecks != 1 || decoded.EvidenceCoverage.SkippedChecks != 1 {
		t.Fatalf("derived coverage not recomputed on read: %+v", decoded.EvidenceCoverage)
	}
	if decoded.AnalysisEligibility.Eligible || !containsString(decoded.AnalysisEligibility.Reasons, EligibilityReasonSkippedChecks) {
		t.Fatalf("derived eligibility not recomputed on read: %+v", decoded.AnalysisEligibility)
	}
}

func TestComparisonEligibilityIsDistinctFromCompatibility(t *testing.T) {
	baseline := validEvaluationResult()
	baseline.RunID = "baseline-run"
	baseline.Status = StatusFailed
	baseline.Task.Status = StatusFailed
	baseline.Task.Checks = []CheckResult{
		checkWith("passed", StatusPassed, 1),
		checkWith("failed", StatusFailed, 1),
		checkWith("skipped", StatusSkipped, 1),
	}
	skill := validEvaluationResult()
	skill.RunID = "skill-run"
	skill.Skills = []SkillEvidence{{ID: "target", ContentHash: strings.Repeat("c", 64), Supplied: true, Available: true, Invocation: "unknown"}}
	comparison, err := Compare(baseline, skill, baseline.EvaluatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if !comparison.Valid {
		t.Fatalf("compatible configuration marked invalid: %+v", comparison.Findings)
	}
	if comparison.AnalysisEligibility.Eligible {
		t.Fatalf("incomplete baseline coverage marked eligible: %+v", comparison.AnalysisEligibility)
	}
	expectReasons := "baseline_incomplete_check_coverage,baseline_skipped_checks"
	if got := strings.Join(comparison.AnalysisEligibility.Reasons, ","); got != expectReasons {
		t.Fatalf("comparison eligibility reasons = %q, want %q", got, expectReasons)
	}
	if comparison.BaselineCoverage.ObservedChecks != 2 || comparison.BaselineCoverage.ExpectedChecks != 3 {
		t.Fatalf("baseline coverage = %+v", comparison.BaselineCoverage)
	}
	if comparison.SkillCoverage.ObservedChecks != 1 || comparison.SkillCoverage.ExpectedChecks != 1 {
		t.Fatalf("skill coverage = %+v", comparison.SkillCoverage)
	}
	markdown, err := RenderComparisonMarkdown(comparison)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Evidence Coverage and Analysis Eligibility", "Analysis eligible: **false**", "baseline_skipped_checks", "Compatibility validity and analysis eligibility are distinct"} {
		if !bytes.Contains(markdown, []byte(want)) {
			t.Fatalf("comparison markdown missing %q:\n%s", want, markdown)
		}
	}

	_, _, missing := ComputeComparisonEligibility(nil, skill)
	if missing.Eligible || !containsString(missing.Reasons, EligibilityReasonMissingBaseline) {
		t.Fatalf("missing baseline eligibility = %+v", missing)
	}
}

func cloneEvaluationResult(r *Result) *Result {
	clone := *r
	clone.Task.Checks = append([]CheckResult(nil), r.Task.Checks...)
	clone.Skills = append([]SkillEvidence(nil), r.Skills...)
	return &clone
}

func TestStrictReadRejectsMissingStaleAndInconsistentHashes(t *testing.T) {
	r := validEvaluationResult()
	if err := VerifyResultHashes(*r); err != nil {
		t.Fatalf("valid result hashes rejected: %v", err)
	}

	before := cloneEvaluationResult(r)
	missingStructural := cloneEvaluationResult(r)
	missingStructural.StructuralHash = ""
	if err := VerifyResultHashes(*missingStructural); err == nil || !strings.Contains(err.Error(), "missing structural_hash") {
		t.Fatalf("missing structural hash error = %v", err)
	}
	missingEvidence := cloneEvaluationResult(r)
	missingEvidence.EvidenceHash = ""
	if err := VerifyResultHashes(*missingEvidence); err == nil || !strings.Contains(err.Error(), "missing evidence_hash") {
		t.Fatalf("missing evidence hash error = %v", err)
	}
	malformed := cloneEvaluationResult(r)
	malformed.EvidenceHash = "not-a-hash"
	if err := VerifyResultHashes(*malformed); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("malformed evidence hash error = %v", err)
	}
	staleStructural := cloneEvaluationResult(r)
	staleStructural.Task.Checks[0].Weight = 2
	if err := VerifyResultHashes(*staleStructural); err == nil || !strings.Contains(err.Error(), "structural_hash mismatch") {
		t.Fatalf("stale structural hash error = %v", err)
	}
	staleEvidence := cloneEvaluationResult(r)
	staleEvidence.Task.Checks[0].Status = StatusFailed
	if err := VerifyResultHashes(*staleEvidence); err == nil || !strings.Contains(err.Error(), "evidence_hash mismatch") {
		t.Fatalf("stale evidence hash error = %v", err)
	}
	if r.StructuralHash != before.StructuralHash || r.EvidenceHash != before.EvidenceHash || r.Task.Checks[0].Weight != before.Task.Checks[0].Weight {
		t.Fatal("verification mutated result hashes or content")
	}

	runDir := t.TempDir()
	if err := WriteEvaluationAtomically(runDir, r); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(runDir, "evaluation.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// Sidecar checksum validation remains a separate layer.
	tampered := bytes.Replace(data, []byte(`"value": 1`), []byte(`"value": 2`), 1)
	if bytes.Equal(tampered, data) {
		t.Fatal("test fixture replacement did not match")
	}
	if err := os.WriteFile(path, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEvaluationStrict(runDir); err == nil || !strings.Contains(err.Error(), "artifact hash mismatch") {
		t.Fatalf("stale sidecar error = %v", err)
	}

	// With a refreshed sidecar, strict read must still reject stale content hashes
	// and must not rewrite/regenerate the artifact.
	if err := writeHashAtomically(filepath.Join(runDir, HashFileName), tampered); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEvaluationStrict(runDir); err == nil || !strings.Contains(err.Error(), "evidence_hash mismatch") {
		t.Fatalf("stale evidence hash read error = %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, tampered) {
		t.Fatal("strict read rewrote persisted artifact")
	}

	// Missing persisted hashes are rejected even when the sidecar matches.
	missing := *r
	missing.StructuralHash = ""
	missing.EvidenceHash = ""
	raw, err := marshalResultDiskJSON(&missing)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeHashAtomically(filepath.Join(runDir, HashFileName), raw); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEvaluationStrict(runDir); err == nil || !strings.Contains(err.Error(), "missing structural_hash") {
		t.Fatalf("missing persisted hash error = %v", err)
	}
}

func TestStrictReadRejectsLegacySchemaExplicitly(t *testing.T) {
	legacy := validEvaluationResult()
	legacy.SchemaVersion = LegacySchemaVersion
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	runDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runDir, "evaluation.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeHashAtomically(filepath.Join(runDir, HashFileName), data); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEvaluationStrict(runDir); err == nil || !strings.Contains(err.Error(), "legacy evaluation schema_version 1") {
		t.Fatalf("legacy strict read error = %v", err)
	}
}

func TestValidV2ArtifactWithEmptySkillSliceRoundTrips(t *testing.T) {
	r := validEvaluationResult()
	r.Skills = []SkillEvidence{}
	if err := refreshResultHashes(r); err != nil {
		t.Fatal(err)
	}
	runDir := t.TempDir()
	if err := WriteEvaluationAtomically(runDir, r); err != nil {
		t.Fatal(err)
	}
	got, err := ReadEvaluationStrict(runDir)
	if err != nil {
		t.Fatalf("valid v2 artifact with empty skill slice rejected: %v", err)
	}
	if got.EvidenceHash != r.EvidenceHash || got.StructuralHash != r.StructuralHash {
		t.Fatalf("hashes changed on read: got=%s/%s want=%s/%s", got.StructuralHash, got.EvidenceHash, r.StructuralHash, r.EvidenceHash)
	}
	if len(got.Skills) != 0 {
		t.Fatalf("skills = %+v", got.Skills)
	}
}

func TestWriteRejectsStaleHashesWithoutRegenerating(t *testing.T) {
	r := validEvaluationResult()
	r.Task.Checks[0].Status = StatusFailed
	err := WriteEvaluationAtomically(t.TempDir(), r)
	if err == nil || !strings.Contains(err.Error(), "evidence_hash mismatch") {
		t.Fatalf("stale write error = %v", err)
	}
}

func TestComparisonEligibilityRemainsIndependentOfCompatibility(t *testing.T) {
	baseline := validEvaluationResult()
	baseline.RunID = "baseline-run"
	skill := validEvaluationResult()
	skill.RunID = "skill-run"
	skill.Model = "different/model"
	skill.Skills = []SkillEvidence{{ID: "target", ContentHash: strings.Repeat("c", 64), Supplied: true, Available: true, Invocation: "unknown"}}

	comparison, err := Compare(baseline, skill, baseline.EvaluatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if comparison.Valid {
		t.Fatal("different model comparison was marked valid")
	}
	if !comparison.AnalysisEligibility.Eligible || len(comparison.AnalysisEligibility.Reasons) != 0 {
		t.Fatalf("compatibility failure changed analysis eligibility: %+v", comparison.AnalysisEligibility)
	}
	foundDifferentModel := false
	for _, finding := range comparison.Findings {
		if finding.Code == "different_model" {
			foundDifferentModel = true
		}
	}
	if !foundDifferentModel {
		t.Fatalf("missing compatibility finding: %+v", comparison.Findings)
	}
}

func TestBuildPreservesCheckTypesAndCoverageScoring(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	definitions := []benchmark.Check{
		{Name: "command", Type: benchmark.CheckCommand, Argv: []string{"true"}, ExpectExitCode: 0, Weight: 2},
		{Name: "exists", Type: benchmark.CheckFileExists, Path: "a.txt", Weight: 1},
		{Name: "contains", Type: benchmark.CheckFileContains, Path: "a.txt", Text: "x", Weight: 5},
		{Name: "json", Type: benchmark.CheckJSONEquals, Path: "a.json", Pointer: "/status", Value: "ok", Weight: 7},
	}
	inputs := []CheckInput{
		{ID: "command", Name: "command", Type: benchmark.CheckCommand, Status: "passed", DurationMS: 1},
		{ID: "exists", Name: "exists", Type: benchmark.CheckFileExists, Status: "failed", DurationMS: 1},
		{ID: "contains", Name: "contains", Type: benchmark.CheckFileContains, Status: "skipped"},
		{ID: "json", Name: "json", Type: benchmark.CheckJSONEquals, Status: "unavailable"},
	}
	result, err := Build(Options{Now: func() time.Time { return now }, Input: TaskInput{
		BenchmarkID: "suite", BenchmarkVersion: "1.0.0", TaskID: "task",
		DefinitionHash: strings.Repeat("d", 64), Category: string(benchmark.CategoryBugFix),
		FixtureManifestHash: strings.Repeat("a", 64), RunStatus: "COMPLETED", ResultsStatus: "COMPLETED",
		RunID: "run", Agent: Identity{ID: "agent", Version: "1.0.0"}, Model: "model",
		StartedAt: now.Add(-time.Second), CompletedAt: now,
		Checks: inputs, CheckDefinitions: definitions,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Task.Checks) != len(definitions) {
		t.Fatalf("checks = %+v", result.Task.Checks)
	}
	for i, check := range result.Task.Checks {
		if check.Type != string(definitions[i].Type) {
			t.Fatalf("check %d type = %q, want %q", i, check.Type, definitions[i].Type)
		}
	}
	if math.Abs(result.Task.Score-200.0/3.0) > 1e-9 || result.Task.MaximumScore != 3 || result.Status != StatusFailed {
		t.Fatalf("task scoring = %+v", result.Task)
	}
	coverage := result.EvidenceCoverage
	if coverage.ExpectedChecks != 4 || coverage.ObservedChecks != 2 || coverage.PassedChecks != 1 || coverage.FailedChecks != 1 ||
		coverage.SkippedChecks != 1 || coverage.UnavailableChecks != 1 || coverage.ObservedWeight != 3 {
		t.Fatalf("coverage = %+v", coverage)
	}
	if result.AnalysisEligibility.Eligible {
		t.Fatalf("incomplete build evidence marked eligible: %+v", result.AnalysisEligibility)
	}
	if err := VerifyResultHashes(*result); err != nil {
		t.Fatalf("built result hashes invalid: %v", err)
	}
}

func refreshResultHashes(r *Result) error {
	structural, err := StructuralHash(*r)
	if err != nil {
		return err
	}
	evidence, err := EvidenceHash(*r)
	if err != nil {
		return err
	}
	r.StructuralHash = structural
	r.EvidenceHash = evidence
	return nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
