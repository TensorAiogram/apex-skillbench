package benchmark

import (
	"os"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

const minimalSuite = `schema_version: 1
id: example-suite
name: Example suite
tasks:
  - id: first-task
    name: First task
    category: bug_fix
    input:
      instructions: Do the thing.
    expected:
      outcomes:
        - it works
    evaluation:
      checks:
        - type: command
          argv:
            - python3
            - -V
`

// parseAndValidate runs both stages exactly as Inspect does, minus the filesystem.
func parseAndValidate(content string) []findings.Finding {
	suite, issues := ParseSuite([]byte(content))
	return append(issues, ValidateSuite(suite)...)
}

func hasRule(fs []findings.Finding, ruleID string) bool {
	for _, f := range fs {
		if f.RuleID == ruleID {
			return true
		}
	}
	return false
}

func errorCountOf(fs []findings.Finding) int {
	n, _ := findings.Counts(fs)
	return n
}

func replaceOnce(t *testing.T, content, old, replacement string) string {
	t.Helper()
	if strings.Count(content, old) != 1 {
		t.Fatalf("test setup: %q must occur exactly once", old)
	}
	return strings.Replace(content, old, replacement, 1)
}

func TestMinimalSuiteIsValid(t *testing.T) {
	got := parseAndValidate(minimalSuite)
	if n := errorCountOf(got); n != 0 {
		t.Fatalf("expected no errors, got %d: %+v", n, got)
	}
}

func TestParseReportsSyntaxAndShapeErrors(t *testing.T) {
	cases := []struct {
		name    string
		content string
		rule    string
	}{
		{"invalid yaml", "schema_version: [1", RuleYAMLSyntax},
		{"not a mapping", "- a\n- b\n", RuleNotMapping},
		{"unknown top-level field", minimalSuite + "bogus: 1\n", RuleUnknownField},
		{"string where integer expected", replaceOnce(t, minimalSuite, "schema_version: 1", `schema_version: "1"`), RuleWrongType},
		{"duplicate key", replaceOnce(t, minimalSuite, "name: Example suite", "name: Example suite\nname: Again"), RuleDuplicateKey},
		{"explicit zero timeout", replaceOnce(t, minimalSuite, "    input:\n", "    timeout_seconds: 0\n    input:\n"), RuleOutOfRange},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseAndValidate(tc.content)
			if !hasRule(got, tc.rule) {
				t.Fatalf("expected rule %s, got %+v", tc.rule, got)
			}
		})
	}
}

func TestParseRejectsInvalidUTF8(t *testing.T) {
	_, issues := ParseSuite([]byte{0xff, 0xfe, 0x00})
	if !hasRule(issues, RuleNotUTF8) {
		t.Fatalf("expected %s, got %+v", RuleNotUTF8, issues)
	}
}

func TestParseUnknownCheckFieldIsError(t *testing.T) {
	content := replaceOnce(t, minimalSuite, "          argv:\n", "          argv:\n          pth: typo\n")
	// "pth" is not a field of a command check, so the parser must reject it.
	if got := parseAndValidate(content); !hasRule(got, RuleUnknownField) {
		t.Fatalf("expected %s for misspelled check field, got %+v", RuleUnknownField, got)
	}
}

func TestValidateRequiredFields(t *testing.T) {
	got := parseAndValidate("tasks: []\n")
	if !hasRule(got, RuleSchemaMissing) {
		t.Errorf("expected %s for missing schema_version, got %+v", RuleSchemaMissing, got)
	}
	if !hasRule(got, RuleRequiredMissing) {
		t.Errorf("expected %s for missing required fields, got %+v", RuleRequiredMissing, got)
	}
}

func TestValidateRejectsUnsupportedSchemaVersion(t *testing.T) {
	got := parseAndValidate(replaceOnce(t, minimalSuite, "schema_version: 1", "schema_version: 2"))
	if !hasRule(got, RuleSchemaUnsupported) {
		t.Fatalf("expected %s, got %+v", RuleSchemaUnsupported, got)
	}
}

func TestValidateIdentifiers(t *testing.T) {
	got := parseAndValidate(replaceOnce(t, minimalSuite, "id: example-suite", "id: Example_Suite"))
	if !hasRule(got, RuleInvalidIdentifier) {
		t.Fatalf("expected %s, got %+v", RuleInvalidIdentifier, got)
	}
}

func TestValidateDuplicateTaskIDs(t *testing.T) {
	content := `schema_version: 1
id: dup-suite
name: Duplicate ids
tasks:
  - id: same
    name: One
    category: bug_fix
    input:
      instructions: first
    expected:
      outcomes:
        - one
    evaluation:
      checks:
        - type: file_exists
          path: a.txt
  - id: same
    name: Two
    category: bug_fix
    input:
      instructions: second
    expected:
      outcomes:
        - two
    evaluation:
      checks:
        - type: file_exists
          path: b.txt
`
	if got := parseAndValidate(content); !hasRule(got, RuleDuplicateTaskID) {
		t.Fatalf("expected %s, got %+v", RuleDuplicateTaskID, got)
	}
}

func TestValidateCategoryAndDifficulty(t *testing.T) {
	bad := replaceOnce(t, minimalSuite, "category: bug_fix", "category: nonsense")
	if got := parseAndValidate(bad); !hasRule(got, RuleInvalidCategory) {
		t.Errorf("expected %s, got %+v", RuleInvalidCategory, got)
	}

	hard := replaceOnce(t, minimalSuite, "    category: bug_fix\n", "    category: bug_fix\n    difficulty: impossible\n")
	if got := parseAndValidate(hard); !hasRule(got, RuleInvalidDifficulty) {
		t.Errorf("expected %s, got %+v", RuleInvalidDifficulty, got)
	}
}

func TestValidateUnknownCheckType(t *testing.T) {
	got := parseAndValidate(replaceOnce(t, minimalSuite, "type: command", "type: magic"))
	if !hasRule(got, RuleUnknownCheckType) {
		t.Fatalf("expected %s, got %+v", RuleUnknownCheckType, got)
	}
}

func TestShellArgvIsWarningNotError(t *testing.T) {
	got := parseAndValidate(replaceOnce(t, minimalSuite, "            - python3\n", "            - sh\n"))
	var found bool
	for _, f := range got {
		if f.RuleID == RuleShellCommand {
			found = true
			if f.Severity != findings.SeverityWarning {
				t.Fatalf("shell warning must have warning severity, got %q", f.Severity)
			}
		}
	}
	if !found {
		t.Fatalf("expected %s, got %+v", RuleShellCommand, got)
	}
	if n := errorCountOf(got); n != 0 {
		t.Fatalf("shell use must not be an error, got %d errors", n)
	}
}

func TestCheckRelativePathRules(t *testing.T) {
	cases := []struct {
		path string
		rule string
	}{
		{"", RuleRequiredMissing},
		{"/etc/passwd", RuleAbsolutePath},
		{"C:/secret", RuleAbsolutePath},
		{"../outside", RuleTraversal},
		{"fixtures/../../x", RuleTraversal},
		{"a//b", RuleInvalidPath},
		{"fixtures\\win", RuleInvalidPath},
		{"./fixtures", RuleInvalidPath},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			got := checkRelativePath("field", tc.path)
			if !hasRule(got, tc.rule) {
				t.Fatalf("path %q: expected %s, got %+v", tc.path, tc.rule, got)
			}
		})
	}
	if got := checkRelativePath("field", "fixtures/task-one"); len(got) != 0 {
		t.Fatalf("valid relative path was rejected: %+v", got)
	}
}

func TestValidPointer(t *testing.T) {
	cases := []struct {
		pointer string
		want    bool
	}{
		{"/status", true},
		{"/a/b", true},
		{"/a~0b", true},
		{"/a~1b", true},
		{"/", true},
		{"status", false},
		{"", false},
		{"/a~2", false},
		{"/trailing~", false},
	}
	for _, tc := range cases {
		if got := validPointer(tc.pointer); got != tc.want {
			t.Errorf("validPointer(%q) = %v, want %v", tc.pointer, got, tc.want)
		}
	}
}

func TestExampleSuiteParsesAndValidates(t *testing.T) {
	content, err := os.ReadFile("../../benchmarks/examples/python-maintenance/suite.yaml")
	if err != nil {
		t.Fatalf("reading example suite: %v", err)
	}
	suite, parseIssues := ParseSuite(content)
	if len(parseIssues) != 0 {
		t.Fatalf("example suite has parse findings: %+v", parseIssues)
	}
	if issues := ValidateSuite(suite); len(issues) != 0 {
		t.Fatalf("example suite has validation findings: %+v", issues)
	}
	if got := len(suite.Tasks); got != 3 {
		t.Fatalf("example suite should have 3 tasks, got %d", got)
	}
}
