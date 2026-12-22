package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/skills"
)

const cliValidSkill = "---\nname: my-skill\ndescription: Summarizes PDF files.\n---\n\nInstructions.\n"

// writeSkillDir creates <parent>/<name>/SKILL.md containing content.
func writeSkillDir(t *testing.T, parent, name, content string) {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, skills.SkillFileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSkillValidateValidExitsZero(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "my-skill", cliValidSkill)

	stdout, stderr, code := runCLI(t, root, "skill", "validate", "my-skill")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d (stderr: %s)", code, core.ExitOK, stderr)
	}
	if !strings.Contains(stdout, "Status:  valid") {
		t.Fatalf("output does not report a valid status:\n%s", stdout)
	}
	if !strings.Contains(stdout, "does not show that a Skill is safe") {
		t.Fatalf("output is missing the safety note:\n%s", stdout)
	}
}

func TestSkillValidateWarningsExitsZero(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "my-skill", "---\nname: my-skill\ndescription: x\nfuture: 1\n---\nbody\n")

	stdout, _, code := runCLI(t, root, "skill", "validate", "my-skill")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	if !strings.Contains(stdout, "valid with warnings") {
		t.Fatalf("output does not report warnings:\n%s", stdout)
	}
}

func TestSkillValidateInvalidExitsOne(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "my-skill", "no frontmatter here\n")

	stdout, stderr, code := runCLI(t, root, "skill", "validate", "my-skill")
	if code != core.ExitFailure {
		t.Fatalf("exit code = %d, want %d", code, core.ExitFailure)
	}
	if !strings.Contains(stdout, "FM002") {
		t.Fatalf("output does not list the finding:\n%s", stdout)
	}
	if stderr != "" {
		t.Fatalf("an invalid report should not add a stderr message, got %q", stderr)
	}
}

func TestSkillValidateMissingDirectoryExitsOne(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "skill", "validate", "does-not-exist")
	if code != core.ExitFailure {
		t.Fatalf("exit code = %d, want %d", code, core.ExitFailure)
	}
}

func TestSkillValidateRequiresPath(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "skill", "validate")
	if code != core.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, core.ExitUsage)
	}
}

func TestSkillValidateRejectsTwoPaths(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "skill", "validate", "a", "b")
	if code != core.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, core.ExitUsage)
	}
}

func TestSkillValidateRejectsUnknownFlag(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "skill", "validate", "--bogus", "my-skill")
	if code != core.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, core.ExitUsage)
	}
}

func TestSkillRequiresSubcommand(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "skill")
	if code != core.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, core.ExitUsage)
	}
}

func TestSkillUnknownSubcommandIsUsageError(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "skill", "install", "my-skill")
	if code != core.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, core.ExitUsage)
	}
}

func TestSkillHelpFlagSucceeds(t *testing.T) {
	stdout, _, code := runCLI(t, t.TempDir(), "skill", "validate", "-h")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	if !strings.Contains(stdout, "apex skill validate") {
		t.Fatalf("help text missing usage: %q", stdout)
	}
}

func TestSkillValidateJSONValid(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "my-skill", cliValidSkill)

	stdout, _, code := runCLI(t, root, "skill", "validate", "--json", "my-skill")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	var report skills.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, stdout)
	}
	if report.SchemaVersion != skills.ReportSchemaVersion {
		t.Fatalf("schema_version = %d", report.SchemaVersion)
	}
	if report.Status != skills.StatusValid {
		t.Fatalf("status = %q, want valid", report.Status)
	}
	if report.Skill == nil || report.Skill.Name != "my-skill" {
		t.Fatalf("skill = %+v", report.Skill)
	}
}

func TestSkillValidateJSONInvalidExitsOne(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "my-skill", "---\nname: Bad_Name\ndescription: x\n---\nbody\n")

	stdout, _, code := runCLI(t, root, "skill", "validate", "my-skill", "--json")
	if code != core.ExitFailure {
		t.Fatalf("exit code = %d, want %d", code, core.ExitFailure)
	}
	var report skills.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	if report.Status != skills.StatusInvalid {
		t.Fatalf("status = %q, want invalid", report.Status)
	}
	found := false
	for _, f := range report.Findings {
		if f.RuleID == skills.RuleNameFormat {
			found = true
		}
	}
	if !found {
		t.Fatalf("JSON findings missing %s: %+v", skills.RuleNameFormat, report.Findings)
	}
}

func TestSkillInspectTextShowsDetails(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "my-skill", cliValidSkill)

	stdout, _, code := runCLI(t, root, "skill", "inspect", "my-skill")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	for _, want := range []string{"Name:", "my-skill", "Description:", "Content hash (SHA-256):", "Directory:", "Validation: valid"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("inspect output missing %q:\n%s", want, stdout)
		}
	}
}

func TestSkillInspectJSONIncludesHash(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "my-skill", cliValidSkill)

	stdout, _, code := runCLI(t, root, "skill", "inspect", "my-skill", "--json")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	var report skills.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	if report.Skill == nil || len(report.Skill.ContentHash) != 64 {
		t.Fatalf("expected a 64-character content hash, got %+v", report.Skill)
	}
}

func TestSkillInspectMissingDirectoryExitsOne(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "skill", "inspect", "nope")
	if code != core.ExitFailure {
		t.Fatalf("exit code = %d, want %d", code, core.ExitFailure)
	}
}

func TestSkillCommandIsRegistered(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "help")
	if code != core.ExitOK {
		t.Fatalf("help exit code = %d", code)
	}
	found := false
	for _, cmd := range Commands() {
		if cmd.Name == "skill" {
			found = true
		}
	}
	if !found {
		t.Fatal("skill command is not registered")
	}
}
