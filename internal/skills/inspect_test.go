package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInspectValidSkill(t *testing.T) {
	report := Inspect(makeSkillDir(t, "my-skill", validSkillMD))
	requireStatus(t, report, StatusValid)
	if report.Skill == nil {
		t.Fatal("expected a Skill in the report")
	}
	if report.Skill.Name != "my-skill" || report.Skill.Description != "Summarizes PDF files." {
		t.Fatalf("skill = %+v", report.Skill)
	}
	if report.Skill.Directory.Files != 1 || report.Skill.Directory.Symlinks != 0 {
		t.Fatalf("directory summary = %+v", report.Skill.Directory)
	}
	if report.SchemaVersion != ReportSchemaVersion {
		t.Fatalf("schema version = %d", report.SchemaVersion)
	}
}

func TestInspectMissingSkillFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my-skill")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleSkillFileMissing)
}

func TestInspectEmptySkillFileIsInvalid(t *testing.T) {
	report := Inspect(makeSkillDir(t, "my-skill", ""))
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleFrontmatterMissing)
}

func TestInspectMissingFrontmatter(t *testing.T) {
	report := Inspect(makeSkillDir(t, "my-skill", "# No frontmatter here\n"))
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleFrontmatterMissing)
}

func TestInspectInvalidYAML(t *testing.T) {
	report := Inspect(makeSkillDir(t, "my-skill", "---\nname: [oops\n---\nbody\n"))
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleYAMLInvalid)
}

func TestInspectMissingRequiredMetadata(t *testing.T) {
	report := Inspect(makeSkillDir(t, "my-skill", "---\ndescription: Only a description.\n---\nbody\n"))
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleNameMissing)
}

func TestInspectDirectoryNameMismatch(t *testing.T) {
	report := Inspect(makeSkillDir(t, "other-name", validSkillMD))
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleNameDirMismatch)
}

func TestInspectUnknownFieldWarns(t *testing.T) {
	content := "---\nname: my-skill\ndescription: x\nfuture: 1\n---\nbody\n"
	report := Inspect(makeSkillDir(t, "my-skill", content))
	requireStatus(t, report, StatusValidWarnings)
	requireRule(t, report, RuleUnknownField)
}

func TestInspectEmptyBodyWarns(t *testing.T) {
	content := "---\nname: my-skill\ndescription: x\n---\n"
	report := Inspect(makeSkillDir(t, "my-skill", content))
	requireStatus(t, report, StatusValidWarnings)
	requireRule(t, report, RuleBodyEmpty)
}

func TestInspectMalformedUTF8IsInvalid(t *testing.T) {
	content := []byte("---\nname: my-skill\ndescription: x\n---\n\xff\xfe\n")
	dir := filepath.Join(t.TempDir(), "my-skill")
	writeTestFile(t, filepath.Join(dir, SkillFileName), string(content))
	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleNotUTF8)
}

func TestInspectAcceptsBOMAndCRLF(t *testing.T) {
	content := "\ufeff---\r\nname: my-skill\r\ndescription: x\r\n---\r\nBody.\r\n"
	report := Inspect(makeSkillDir(t, "my-skill", content))
	requireStatus(t, report, StatusValid)
}

func TestInspectOptionalMetadataIsPreserved(t *testing.T) {
	content := "---\nname: my-skill\ndescription: x\nlicense: MIT\nmetadata:\n  author: someone\n---\nbody\n"
	report := Inspect(makeSkillDir(t, "my-skill", content))
	requireStatus(t, report, StatusValid)
	if report.Skill.License != "MIT" || report.Skill.Metadata["author"] != "someone" {
		t.Fatalf("skill = %+v", report.Skill)
	}
}

func TestInspectNestedDirectoriesAreAllowed(t *testing.T) {
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	writeTestFile(t, filepath.Join(dir, "references", "deep", "guide.md"), "guide\n")
	writeTestFile(t, filepath.Join(dir, "assets", "logo.txt"), "logo\n")

	report := Inspect(dir)
	requireStatus(t, report, StatusValid)
	if report.Skill.Directory.Files != 3 {
		t.Fatalf("files = %d, want 3", report.Skill.Directory.Files)
	}
}

func TestInspectDepthLimit(t *testing.T) {
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	deep := filepath.Join(dir, "a", "b", "c", "d", "e", "f", "g", "h", "i")
	writeTestFile(t, filepath.Join(deep, "file.txt"), "too deep\n")

	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleTooDeep)
}

func TestInspectLargeFileIsRejected(t *testing.T) {
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	big := make([]byte, MaxFileBytes+1)
	if err := os.WriteFile(filepath.Join(dir, "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}

	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleFileTooLarge)
}

func TestInspectOversizeSkillFileIsRejected(t *testing.T) {
	content := "---\nname: my-skill\ndescription: x\n---\n" + strings.Repeat("x", MaxSkillFileBytes)
	report := Inspect(makeSkillDir(t, "my-skill", content))
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleFileTooLarge)
}

func TestInspectTooManyFiles(t *testing.T) {
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	for i := 0; i < MaxFiles; i++ {
		writeTestFile(t, filepath.Join(dir, "files", fileNameFor(i)), "x")
	}
	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleTooManyFiles)
}

func TestInspectNonexistentPath(t *testing.T) {
	report := Inspect(filepath.Join(t.TempDir(), "absent"))
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleDirNotFound)
}

func TestInspectPathIsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SKILL.md")
	writeTestFile(t, path, validSkillMD)
	report := Inspect(path)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleDirNotFound)
}

func TestInspectSymlinkInsideIsWarning(t *testing.T) {
	skipWithoutSymlinks(t)
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	writeTestFile(t, filepath.Join(dir, "refs", "guide.md"), "guide\n")
	mustSymlink(t, filepath.Join("refs", "guide.md"), filepath.Join(dir, "guide-link.md"))

	report := Inspect(dir)
	requireStatus(t, report, StatusValidWarnings)
	requireRule(t, report, RuleSymlinkInside)
	if report.Skill.Directory.Symlinks != 1 {
		t.Fatalf("symlinks = %d, want 1", report.Skill.Directory.Symlinks)
	}
}

func TestInspectSymlinkOutsideIsRejected(t *testing.T) {
	skipWithoutSymlinks(t)
	parent := t.TempDir()
	writeTestFile(t, filepath.Join(parent, "secret.txt"), "do not read\n")
	dir := filepath.Join(parent, "my-skill")
	writeTestFile(t, filepath.Join(dir, SkillFileName), validSkillMD)
	mustSymlink(t, filepath.Join("..", "secret.txt"), filepath.Join(dir, "escape.txt"))

	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleSymlinkOutside)
}

func TestInspectDanglingSymlinkOutsideIsRejected(t *testing.T) {
	skipWithoutSymlinks(t)
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	mustSymlink(t, filepath.Join("..", "..", "nonexistent-target"), filepath.Join(dir, "dangling.txt"))

	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleSymlinkOutside)
}

func TestInspectAbsoluteSymlinkIsRejected(t *testing.T) {
	skipWithoutSymlinks(t)
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	outside := filepath.Join(t.TempDir(), "file.txt")
	writeTestFile(t, outside, "outside\n")
	mustSymlink(t, outside, filepath.Join(dir, "absolute.txt"))

	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleSymlinkAbsolute)
}

func TestInspectBrokenSymlinkIsRejected(t *testing.T) {
	skipWithoutSymlinks(t)
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	mustSymlink(t, "missing.md", filepath.Join(dir, "broken.md"))

	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleSymlinkBroken)
}

func TestInspectSkillFileSymlinkIsRejected(t *testing.T) {
	skipWithoutSymlinks(t)
	dir := filepath.Join(t.TempDir(), "my-skill")
	writeTestFile(t, filepath.Join(dir, "real.md"), validSkillMD)
	mustSymlink(t, "real.md", filepath.Join(dir, SkillFileName))

	report := Inspect(dir)
	requireStatus(t, report, StatusInvalid)
	requireRule(t, report, RuleSkillFileNotRegular)
	if hasRule(report, RuleSkillFileMissing) {
		t.Fatal("a symlinked SKILL.md must not be reported as missing")
	}
}

func TestInspectDoesNotExecuteScripts(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "executed.marker")
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	script := "#!/bin/sh\ntouch " + marker + "\n"
	writeTestFile(t, filepath.Join(dir, "scripts", "run.sh"), script)

	report := Inspect(dir)
	requireStatus(t, report, StatusValid)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("Inspect executed a script inside the Skill directory")
	}
}

func TestInspectNeverFollowsSymlinkedSkillRoot(t *testing.T) {
	skipWithoutSymlinks(t)
	real := makeSkillDir(t, "my-skill", validSkillMD)
	link := filepath.Join(t.TempDir(), "my-skill")
	mustSymlink(t, real, link)

	report := Inspect(link)
	if report.Skill == nil {
		t.Fatalf("expected a Skill when the root is reached via a symlink: %+v", report.Findings)
	}
	requireStatus(t, report, StatusValid)
}

func TestInspectRepeatedRunsReturnSameHash(t *testing.T) {
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	first := Inspect(dir).Skill.ContentHash
	second := Inspect(dir).Skill.ContentHash
	if first != second {
		t.Fatalf("hash of an unchanged directory changed: %s vs %s", first, second)
	}
}

func fileNameFor(i int) string {
	return fmt.Sprintf("f%04d.txt", i)
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("creating symlink %s -> %s: %v", link, target, err)
	}
}

func skipWithoutSymlinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlink tests require Unix-like permissions")
	}
}
