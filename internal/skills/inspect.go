package skills

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Inspect loads, parses and validates the Skill directory at dir and returns a
// Report. It reads files but never executes them, and it never follows unsafe
// symlinks. The Report's Path is dir exactly as supplied.
func Inspect(dir string) Report {
	report := Report{SchemaVersion: ReportSchemaVersion, Path: dir}

	info, err := os.Stat(dir)
	if err != nil {
		report.add(pathFinding(RuleDirNotFound, SeverityError, dir,
			"skill directory cannot be accessed: "+err.Error(),
			"Check that the path exists and is readable."))
		report.finalize()
		return report
	}
	if !info.IsDir() {
		report.add(pathFinding(RuleDirNotFound, SeverityError, dir,
			"path is not a directory",
			"Pass the directory that contains SKILL.md."))
		report.finalize()
		return report
	}

	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		report.add(pathFinding(RuleDirNotFound, SeverityError, dir,
			"cannot resolve skill directory: "+err.Error(),
			"Check that the path exists and is readable."))
		report.finalize()
		return report
	}

	entries, scanFindings, err := scanDirectory(root)
	report.add(scanFindings...)
	if err != nil {
		report.add(pathFinding(RuleReadError, SeverityError, dir,
			"cannot read skill directory: "+err.Error(),
			"Check directory permissions."))
		report.finalize()
		return report
	}

	skill := &Skill{
		ContentHash: ContentHash(entries),
		Directory:   summarize(entries),
	}
	report.Skill = skill
	report.add(checkSkillFile(root, entries, skill)...)
	report.finalize()
	return report
}

// summarize computes the directory-level totals for a set of entries.
func summarize(entries []Entry) DirectoryInfo {
	info := DirectoryInfo{Entries: entries}
	for _, e := range entries {
		switch e.Kind {
		case KindFile:
			info.Files++
			info.TotalBytes += e.Size
		case KindSymlink:
			info.Symlinks++
		}
	}
	return info
}

// checkSkillFile locates SKILL.md among the scanned entries, reads it under a
// size limit, and fills in the Skill fields that the frontmatter provides.
func checkSkillFile(root string, entries []Entry, skill *Skill) []Finding {
	entry, ok := findEntry(entries, SkillFileName)
	if !ok {
		return []Finding{pathFinding(RuleSkillFileMissing, SeverityError, SkillFileName,
			"SKILL.md is missing",
			"Create SKILL.md with a YAML frontmatter block that contains name and description.")}
	}
	if entry.Kind != KindFile {
		return []Finding{pathFinding(RuleSkillFileNotRegular, SeverityError, SkillFileName,
			"SKILL.md must be a regular file, not a symbolic link",
			"Replace the symlink with the file's contents.")}
	}
	if entry.Size > MaxSkillFileBytes {
		return []Finding{pathFinding(RuleFileTooLarge, SeverityError, SkillFileName,
			fmt.Sprintf("SKILL.md is %d bytes; the limit is %d bytes", entry.Size, MaxSkillFileBytes),
			"Move detailed reference material into separate files.")}
	}

	content, err := readSkillFile(filepath.Join(root, SkillFileName))
	if err != nil {
		return []Finding{pathFinding(RuleReadError, SeverityError, SkillFileName,
			"cannot read SKILL.md: "+err.Error(), "Check file permissions.")}
	}
	if len(content) > MaxSkillFileBytes {
		return []Finding{pathFinding(RuleFileTooLarge, SeverityError, SkillFileName,
			fmt.Sprintf("SKILL.md grew beyond the %d byte limit while it was being read", MaxSkillFileBytes),
			"Move detailed reference material into separate files.")}
	}

	doc, findings := ParseDocument(content)
	fields, fmFindings := ValidateFrontmatter(doc, filepath.Base(root))
	findings = append(findings, fmFindings...)
	findings = append(findings, ValidatePolicy(doc)...)

	skill.Name = fields.Name
	skill.Description = fields.Description
	skill.License = fields.License
	skill.Compatibility = fields.Compatibility
	skill.AllowedTools = fields.AllowedTools
	skill.Metadata = fields.Metadata
	skill.UnknownFields = fields.UnknownFields
	skill.BodyLines = doc.BodyLines
	return findings
}

func findEntry(entries []Entry, path string) (Entry, bool) {
	for _, e := range entries {
		if e.Path == path {
			return e, true
		}
	}
	return Entry{}, false
}

// readSkillFile reads SKILL.md, reading at most one byte beyond the limit so an
// oversized file is detected without loading all of it.
func readSkillFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, MaxSkillFileBytes+1))
}
