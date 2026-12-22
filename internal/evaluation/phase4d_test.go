package evaluation

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestV2RequiresDefinitionHashAndLegacyIsRejected(t *testing.T) {
	r := validEvaluationResult()
	r.DefinitionHash = ""
	if err := ValidateResult(r); err == nil {
		t.Fatal("v2 result without definition hash accepted")
	}

	legacy := validEvaluationResult()
	legacy.SchemaVersion = LegacySchemaVersion
	legacy.DefinitionHash = strings.Repeat("d", 64)
	if err := ValidateResult(legacy); err == nil || !strings.Contains(err.Error(), "legacy") {
		t.Fatalf("legacy result error = %v", err)
	}
}

func TestStructuralAndEvidenceHashes(t *testing.T) {
	r := validEvaluationResult()
	strA, err := StructuralHash(*r)
	if err != nil {
		t.Fatal(err)
	}
	r.Task.Checks[0].DurationMS = &[]int64{10}[0]
	strB, err := StructuralHash(*r)
	if err != nil {
		t.Fatal(err)
	}
	if strA != strB {
		t.Fatal("structural hash changed because of runtime duration")
	}

	r.Task.Checks[0].Status = StatusFailed
	evA, err := EvidenceHash(*r)
	if err != nil {
		t.Fatal(err)
	}
	r.Task.Checks[0].Status = StatusPassed
	evB, err := EvidenceHash(*r)
	if err != nil {
		t.Fatal(err)
	}
	if evA == evB {
		t.Fatal("evidence hash did not change with check evidence")
	}
}

func TestComparisonSignedDeltaAndNoTargetSkillPolicy(t *testing.T) {
	base := validEvaluationResult()
	base.RunID = "run-base"
	base.Skills = nil
	treatment := validEvaluationResult()
	treatment.RunID = "run-treatment"
	treatment.Skills = []SkillEvidence{{ID: "target", ContentHash: strings.Repeat("c", 64), Supplied: true, Available: true}}
	treatment.Measurements[MetricInputTokens] = Measurement{Available: true, Source: "agent", Value: Float64Pointer(80), Unit: "tokens"}
	base.Measurements[MetricInputTokens] = Measurement{Available: true, Source: "agent", Value: Float64Pointer(100), Unit: "tokens"}

	comparison, err := Compare(base, treatment, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if !comparison.Valid {
		t.Fatalf("valid baseline/treatment comparison rejected: %+v", comparison.Findings)
	}
	metric := comparison.Metrics[MetricInputTokens]
	if !metric.Available || metric.Difference == nil || *metric.Difference != -20 {
		t.Fatalf("token reduction = %+v", metric)
	}
	if err := ValidateComparison(comparison); err != nil {
		t.Fatalf("signed comparison rejected: %v", err)
	}

	base.Skills = []SkillEvidence{{ID: "target", ContentHash: strings.Repeat("c", 64), Supplied: true, Available: true}}
	comparison, err = Compare(base, treatment, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if comparison.Valid {
		t.Fatal("baseline mounting target Skill was accepted")
	}
}

func TestComparisonIDTraversalRejected(t *testing.T) {
	apex := t.TempDir()
	for _, id := range []string{"", "../escape", "/tmp/escape", "comparison-x", "comparison-1234567890abcdef/child", `comparison-1234567890abcdef\\child`} {
		if _, err := ReadComparisonStrict(apex, id); err == nil {
			t.Fatalf("unsafe comparison ID accepted: %q", id)
		}
	}
	outside := filepath.Join(apex, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../outside", "/tmp/outside"} {
		if _, err := ReadComparisonStrict(apex, id); err == nil {
			t.Fatalf("traversal ID accepted: %q", id)
		}
	}
	got, err := os.ReadFile(outside)
	if err != nil || !bytes.Equal(got, []byte("keep")) {
		t.Fatal("outside file was modified")
	}
}

func TestUTF8Bounds(t *testing.T) {
	s := "abc日"
	got := boundedText(s, 4)
	if !bytes.Equal([]byte(got), []byte("abc")) {
		t.Fatalf("bounded text split rune: %q", got)
	}
}
