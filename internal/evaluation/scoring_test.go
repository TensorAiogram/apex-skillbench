package evaluation

import (
	"math"
	"testing"
)

func TestScoreTaskWeightsAndStatus(t *testing.T) {
	checks := []CheckResult{
		{ID: "one", Status: StatusPassed, Weight: 2},
		{ID: "two", Status: StatusFailed, Weight: 1},
		{ID: "three", Status: StatusSkipped, Weight: 100},
	}
	score, maximum, status, err := ScoreTask(checks)
	if err != nil || status != StatusFailed {
		t.Fatalf("score result: score=%v maximum=%v status=%q err=%v", score, maximum, status, err)
	}
	if math.Abs(score-66.66666666666667) > 1e-9 || maximum != 3 {
		t.Fatalf("score=%v maximum=%v", score, maximum)
	}

	passedDefault := []CheckResult{{ID: "default", Status: StatusPassed, Weight: 0}}
	score, maximum, status, err = ScoreTask(passedDefault)
	if err != nil || status != StatusPassed || score != 100 || maximum != 1 {
		t.Fatalf("default weight: score=%v maximum=%v status=%q err=%v", score, maximum, status, err)
	}
}

func TestScoreTaskUnavailableAndError(t *testing.T) {
	cases := []struct {
		name   string
		checks []CheckResult
		want   string
	}{
		{"unavailable", []CheckResult{{ID: "x", Status: StatusUnavailable, Weight: 1}}, StatusUnavailable},
		{"error", []CheckResult{{ID: "x", Status: StatusError, Weight: 1}}, StatusError},
		{"skipped", []CheckResult{{ID: "x", Status: StatusSkipped, Weight: 1}}, StatusSkipped},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, status, err := ScoreTask(tc.checks)
			if err != nil || status != tc.want {
				t.Fatalf("status=%q err=%v want=%q", status, err, tc.want)
			}
		})
	}

	for _, weight := range []int64{-1, MaxScorePerCheck + 1} {
		if _, _, _, err := ScoreTask([]CheckResult{{ID: "bad", Status: StatusPassed, Weight: weight}}); err == nil {
			t.Fatalf("invalid weight %d accepted", weight)
		}
	}
}

func TestSafeRatioAndStatusMapping(t *testing.T) {
	if _, ok := SafeRatio(1, 0); ok {
		t.Fatal("zero denominator accepted")
	}
	if _, ok := SafeRatio(math.NaN(), 1); ok {
		t.Fatal("NaN numerator accepted")
	}
	value, ok := SafeRatio(7, 2)
	if !ok || value != 3.5 {
		t.Fatalf("SafeRatio = %v, %v", value, ok)
	}
	cases := map[string]string{
		"passed": StatusPassed, "failed": StatusFailed, "skipped": StatusSkipped,
		"timed_out": StatusError, "error": StatusError, "unknown": StatusUnavailable,
	}
	for in, want := range cases {
		if got := CheckToStatus(in); got != want {
			t.Errorf("CheckToStatus(%q)=%q want %q", in, got, want)
		}
	}
}

func TestDeterministicHashExcludesVariableMetadata(t *testing.T) {
	r := Result{SchemaVersion: SchemaVersion, EvaluationID: "eval-1", RunID: "run-1", Status: StatusPassed,
		Task:         TaskResult{TaskID: "task", Status: StatusPassed, Score: 100, MaximumScore: 100},
		Measurements: map[string]Measurement{}, Findings: []Finding{}}
	a, err := DeterministicHash(r)
	if err != nil {
		t.Fatal(err)
	}
	r.EvaluatedAt = r.EvaluatedAt.Add(24 * 60 * 60 * 1_000_000_000)
	r.EvaluationID = "eval-2"
	r.DeterministicHash = "changed"
	b, err := DeterministicHash(r)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("deterministic hash changed with variable metadata: %s != %s", a, b)
	}
}
