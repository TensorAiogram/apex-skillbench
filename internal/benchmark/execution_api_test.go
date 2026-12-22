package benchmark

import (
	"fmt"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

func TestIsSafeRelativePath(t *testing.T) {
	valid := []string{
		"fixtures/task-one",
		"stats.py",
		"notes/read me.txt",
		"a/..b/c",
		"a/b.txt",
	}
	for _, p := range valid {
		if !IsSafeRelativePath(p) {
			t.Errorf("IsSafeRelativePath(%q) = false, want true", p)
		}
	}
	invalid := []string{
		"",
		"/etc/passwd",
		"C:/secret",
		"../outside",
		"a/../../b",
		"a/../b",
		"./fixtures",
		"a//b",
		"fixtures/task/",
		"fixtures\\win",
		"fixtures/\x00bad",
		"fixtures/\nbad",
		"fixtures/task:name",
	}
	for _, p := range invalid {
		if IsSafeRelativePath(p) {
			t.Errorf("IsSafeRelativePath(%q) = true, want false", p)
		}
	}
}

func TestValidateCheckUsesSharedRules(t *testing.T) {
	valid := []Check{
		{Name: "tests", Type: CheckCommand, Argv: []string{"python3", "-m", "pytest"}, ExpectExitCode: 0},
		{Name: "exists", Type: CheckFileExists, Path: "tests/test_stats.py"},
		{Name: "contains", Type: CheckFileContains, Path: "stats.py", Text: "def mean"},
		{Name: "json", Type: CheckJSONEquals, Path: "out/result.json", Pointer: "/status", Value: "ok"},
	}
	for i, c := range valid {
		if got := ValidateCheck(c); len(got) != 0 {
			t.Errorf("valid check %d produced findings: %+v", i, got)
		}
	}

	cases := []struct {
		name  string
		check Check
		rule  string
	}{
		{"missing type", Check{Path: "a.txt"}, RuleRequiredMissing},
		{"unknown type", Check{Type: "magic"}, RuleUnknownCheckType},
		{"command missing argv", Check{Type: CheckCommand}, RuleRequiredMissing},
		{"command empty program", Check{Type: CheckCommand, Argv: []string{""}}, RuleInvalidArgument},
		{"command control argument", Check{Type: CheckCommand, Argv: []string{"python3", "a\nb"}}, RuleInvalidArgument},
		{"command negative exit", Check{Type: CheckCommand, Argv: []string{"true"}, ExpectExitCode: -1}, RuleOutOfRange},
		{"file exists traversal", Check{Type: CheckFileExists, Path: "../outside"}, RuleTraversal},
		{"file contains missing text", Check{Type: CheckFileContains, Path: "a.txt"}, RuleRequiredMissing},
		{"json invalid pointer", Check{Type: CheckJSONEquals, Path: "a.json", Pointer: "status", Value: "ok"}, RuleInvalidPointer},
		{"json missing value", Check{Type: CheckJSONEquals, Path: "a.json", Pointer: "/status"}, RuleRequiredMissing},
		{"long name", Check{Name: string(make([]byte, MaxNameLength+1)), Type: CheckFileExists, Path: "a.txt"}, RuleTooLong},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidateCheck(tc.check)
			if !hasRule(got, tc.rule) {
				t.Fatalf("expected rule %s, got %+v", tc.rule, got)
			}
			errorCount, _ := findings.Counts(got)
			if errorCount == 0 {
				t.Fatalf("expected at least one error, got %+v", got)
			}
			for _, f := range got {
				if len(f.Field) < len("check.") || f.Field[:len("check.")] != "check." {
					t.Errorf("finding field %q does not use the check prefix", f.Field)
				}
			}
		})
	}
}

func TestValidateCheckWeight(t *testing.T) {
	for _, tc := range []struct {
		name   string
		weight int
		valid  bool
	}{
		{"omitted", 0, true},
		{"positive", 3, true},
		{"negative", -1, false},
		{"too large", MaxCheckWeight + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Check{Type: CheckFileExists, Path: "result.txt", Weight: tc.weight}
			got := ValidateCheck(c)
			hasError := false
			for _, finding := range got {
				if finding.Severity == findings.SeverityError {
					hasError = true
				}
			}
			if tc.valid == hasError {
				t.Fatalf("weight %d findings=%+v", tc.weight, got)
			}
		})
	}
}

func TestValidateCheckWeightBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name      string
		weight    int
		wantValid bool
	}{
		{"omitted", 0, true},
		{"positive", 3, true},
		{"negative", -1, false},
		{"too large", MaxCheckWeight + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidateCheck(Check{Type: CheckFileExists, Path: "result.txt", Weight: tc.weight})
			hasError := false
			for _, finding := range got {
				if finding.Severity == findings.SeverityError {
					hasError = true
				}
			}
			if tc.wantValid == hasError {
				t.Fatalf("weight %d findings=%+v", tc.weight, got)
			}
		})
	}
}

func TestValidateCheckShellIsWarningOnly(t *testing.T) {
	got := ValidateCheck(Check{Type: CheckCommand, Argv: []string{"sh", "-c", "true"}})
	var shellWarning bool
	for _, f := range got {
		if f.RuleID == RuleShellCommand {
			shellWarning = true
			if f.Severity != findings.SeverityWarning {
				t.Errorf("shell finding severity = %q, want warning", f.Severity)
			}
		}
	}
	if !shellWarning {
		t.Fatalf("expected %s warning, got %+v", RuleShellCommand, got)
	}
	errorCount, _ := findings.Counts(got)
	if errorCount != 0 {
		t.Fatalf("shell use must not be an error, got %d errors: %+v", errorCount, got)
	}
}

func TestTaskTimeoutCeiling(t *testing.T) {
	atCeiling := replaceOnce(t, minimalSuite, "    input:\n",
		fmt.Sprintf("    timeout_seconds: %d\n    input:\n", MaxTimeoutSeconds))
	if got := parseAndValidate(atCeiling); errorCountOf(got) != 0 {
		t.Fatalf("task timeout at %d seconds should be valid: %+v", MaxTimeoutSeconds, got)
	}
	overCeiling := replaceOnce(t, minimalSuite, "    input:\n",
		fmt.Sprintf("    timeout_seconds: %d\n    input:\n", MaxTimeoutSeconds+1))
	if got := parseAndValidate(overCeiling); !hasRule(got, RuleOutOfRange) {
		t.Fatalf("task timeout above %d seconds must be rejected: %+v", MaxTimeoutSeconds, got)
	}
}
