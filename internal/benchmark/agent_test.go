package benchmark

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

const agentBlock = `    agent:
      prompt: |
        Fix the bug in the fixture and leave the tests passing.
`

func withAgentBlock(t *testing.T, content string) string {
	t.Helper()
	return replaceOnce(t, content, "    input:\n      instructions: Do the thing.\n",
		"    input:\n      instructions: Do the thing.\n"+agentBlock)
}

func TestAgentTaskParsesPromptAndLeavesCommandOnlyUnchanged(t *testing.T) {
	commandOnly, issues := ParseSuite([]byte(minimalSuite))
	if len(issues) != 0 {
		t.Fatalf("command-only parse issues = %+v", issues)
	}
	if commandOnly.Tasks[0].Agent != nil {
		t.Fatalf("command-only task gained an agent definition: %+v", commandOnly.Tasks[0].Agent)
	}

	content := withAgentBlock(t, minimalSuite)
	suite, issues := ParseSuite([]byte(content))
	if len(issues) != 0 {
		t.Fatalf("agent parse issues = %+v", issues)
	}
	if suite.Tasks[0].Agent == nil {
		t.Fatal("agent block was not parsed")
	}
	want := "Fix the bug in the fixture and leave the tests passing.\n"
	if suite.Tasks[0].Agent.Prompt != want {
		t.Fatalf("prompt = %q, want %q", suite.Tasks[0].Agent.Prompt, want)
	}
	if got := parseAndValidate(content); errorCountOf(got) != 0 {
		t.Fatalf("agent suite validation errors = %+v", got)
	}
}

func TestAgentPromptIsNotDescriptionOrInstructions(t *testing.T) {
	// A task with only description/instructions and an empty prompt must be
	// rejected rather than falling back to other task text.
	content := replaceOnce(t, withAgentBlock(t, minimalSuite), "    agent:\n      prompt: |\n        Fix the bug in the fixture and leave the tests passing.\n",
		"    agent: {}\n")
	got := parseAndValidate(content)
	if !hasRule(got, RuleRequiredMissing) {
		t.Fatalf("empty agent block must report %s, got %+v", RuleRequiredMissing, got)
	}
}

func TestAgentPromptValidation(t *testing.T) {
	cases := []struct {
		name    string
		content string
		rule    string
	}{
		{
			name:    "whitespace prompt",
			content: replaceOnce(t, withAgentBlock(t, minimalSuite), "        Fix the bug in the fixture and leave the tests passing.\n", "        \n"),
			rule:    RuleRequiredMissing,
		},
		{
			name:    "prompt too long",
			content: replaceOnce(t, withAgentBlock(t, minimalSuite), "        Fix the bug in the fixture and leave the tests passing.\n", "        "+strings.Repeat("a", MaxAgentPromptBytes+1)+"\n"),
			rule:    RuleTooLong,
		},
		{
			name:    "wrong prompt type",
			content: replaceOnce(t, withAgentBlock(t, minimalSuite), "      prompt: |\n        Fix the bug in the fixture and leave the tests passing.\n", "      prompt: 7\n"),
			rule:    RuleWrongType,
		},
		{
			name:    "agent wrong type",
			content: replaceOnce(t, withAgentBlock(t, minimalSuite), "    agent:\n      prompt: |\n        Fix the bug in the fixture and leave the tests passing.\n", "    agent: not-a-mapping\n"),
			rule:    RuleWrongType,
		},
		{
			name:    "unknown agent field",
			content: replaceOnce(t, withAgentBlock(t, minimalSuite), "      prompt: |\n", "      description: not a prompt\n      prompt: |\n"),
			rule:    RuleUnknownField,
		},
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

func TestAgentPromptAtLimitIsValid(t *testing.T) {
	content := replaceOnce(t, withAgentBlock(t, minimalSuite), "        Fix the bug in the fixture and leave the tests passing.\n",
		"        "+strings.Repeat("a", MaxAgentPromptBytes-1)+"\n")
	got := parseAndValidate(content)
	if errorCountOf(got) != 0 {
		t.Fatalf("prompt at limit rejected: %+v", got)
	}
}

func TestAgentExampleSuiteIsValid(t *testing.T) {
	dir, err := filepath.Abs(filepath.Join("..", "..", "benchmarks", "examples", "agent-fix"))
	if err != nil {
		t.Fatal(err)
	}
	report := Inspect(dir)
	if report.Status != findings.StatusValid || report.Suite == nil {
		t.Fatalf("example agent suite report = %+v", report)
	}
	task := report.Suite.Tasks[0]
	if task.Agent == nil || strings.TrimSpace(task.Agent.Prompt) == "" {
		t.Fatalf("example task agent = %+v", task.Agent)
	}
	if task.Workspace == nil || task.Workspace.Fixture == "" {
		t.Fatalf("example task workspace = %+v", task.Workspace)
	}
}
