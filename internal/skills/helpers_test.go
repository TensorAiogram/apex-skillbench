package skills

import (
	"os"
	"path/filepath"
	"testing"
)

// validSkillMD is a SKILL.md that satisfies every format and policy rule.
const validSkillMD = "---\nname: my-skill\ndescription: Summarizes PDF files.\n---\n\nUse this skill to summarize PDF files.\n"

// makeSkillDir creates <tmp>/<name>/SKILL.md containing content and returns the
// directory path. Each call uses a fresh temporary root.
func makeSkillDir(t *testing.T, name, content string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	writeTestFile(t, filepath.Join(dir, SkillFileName), content)
	return dir
}

// writeTestFile writes content to path, creating parent directories as needed.
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("creating directory for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

// renameFile moves oldPath to newPath.
func renameFile(oldPath, newPath string) error {
	return os.Rename(oldPath, newPath)
}

// hasRule reports whether the report contains a finding with the given rule ID.
func hasRule(r Report, ruleID string) bool {
	for _, f := range r.Findings {
		if f.RuleID == ruleID {
			return true
		}
	}
	return false
}

// requireRule fails the test unless the report contains the given rule.
func requireRule(t *testing.T, r Report, ruleID string) {
	t.Helper()
	if !hasRule(r, ruleID) {
		t.Fatalf("expected rule %s; findings: %+v", ruleID, r.Findings)
	}
}

// requireStatus fails the test unless the report has the given status.
func requireStatus(t *testing.T, r Report, want Status) {
	t.Helper()
	if r.Status != want {
		t.Fatalf("status = %q, want %q; findings: %+v", r.Status, want, r.Findings)
	}
}
