package evaluation

import (
	"strings"
	"testing"
)

func TestMarkdownReportDoesNotExposeRawCheckOutput(t *testing.T) {
	r := validEvaluationResult()
	r.Task.Checks[0].Explanation = "explanation"
	data, err := RenderMarkdown(r)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, secret := range []string{"sk-live-secret", "OPENAI_API_KEY", "authorization: Bearer secret"} {
		if strings.Contains(text, secret) {
			t.Fatalf("report leaked %q", secret)
		}
	}
	if !strings.Contains(text, "Measurement Availability") {
		t.Fatalf("missing availability section: %s", text)
	}
}

func TestComparisonRejectsIncompatibleIdentity(t *testing.T) {
	base := validEvaluationResult()
	skill := validEvaluationResult()
	skill.RunID = "run-skill"
	skill.Model = "different/model"
	valid, findings := Compatible(base, skill)
	if valid {
		t.Fatal("different model comparison was accepted")
	}
	found := false
	for _, finding := range findings {
		if finding.Code == "different_model" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing different_model finding: %+v", findings)
	}
}

func TestComparisonMissingAndUnavailableMetrics(t *testing.T) {
	base := validEvaluationResult()
	skill := validEvaluationResult()
	skill.RunID = "run-skill"
	comparison, err := Compare(base, skill, validEvaluationResult().EvaluatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if comparison.Valid {
		t.Fatalf("pair with missing Skill evidence was marked valid: %+v", comparison.Findings)
	}
	if comparison.Metrics[MetricInputTokens].Available {
		t.Fatal("missing token metric should be unavailable")
	}
	if comparison.Metrics[MetricCostUSD].Available {
		t.Fatal("missing cost metric should be unavailable")
	}
}
