package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// scanDirectory walks root and returns the hashed entries and the findings for
// anything unsafe or unsupported. It never follows symbolic links, never reads a
// symlink's target contents, and never executes anything. root must already be a
// resolved absolute path. The returned error is non-nil only when root itself
// cannot be read.
func scanDirectory(root string) ([]Entry, []Finding, error) {
	sc := &scanner{root: root}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if path == root {
			return walkErr
		}

		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			sc.add(pathFinding(RuleReadError, SeverityError, path,
				"cannot determine a relative path", "Check the directory structure."))
			return nil
		}
		rel = filepath.ToSlash(rel)

		if walkErr != nil {
			sc.add(pathFinding(RuleReadError, SeverityError, rel,
				"cannot read entry: "+walkErr.Error(), "Check file permissions."))
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if hasUnsafeChars(d.Name()) {
			sc.add(pathFinding(RuleInvalidFileName, SeverityError, rel,
				"file name contains a control character or a backslash, so it is excluded from the content hash",
				"Rename the file to use ordinary printable characters."))
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if segments(rel) > MaxDepth {
			sc.add(pathFinding(RuleTooDeep, SeverityError, rel,
				fmt.Sprintf("entry is nested more than %d levels deep", MaxDepth),
				"Flatten the directory structure."))
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			return nil
		}

		info, statErr := os.Lstat(path)
		if statErr != nil {
			sc.add(pathFinding(RuleReadError, SeverityError, rel,
				"cannot inspect entry: "+statErr.Error(), "Check file permissions."))
			return nil
		}

		mode := info.Mode()
		switch {
		case mode&fs.ModeSymlink != 0:
			sc.addSymlink(path, rel)
		case mode.IsRegular():
			sc.addFile(path, rel, info.Size())
		default:
			sc.add(pathFinding(RuleUnsupportedFileType, SeverityError, rel,
				"unsupported file type; devices, sockets, pipes and similar entries are not allowed in a Skill",
				"Remove the entry from the Skill directory."))
		}
		return nil
	})
	if err != nil {
		return nil, sc.findings, err
	}

	sort.Slice(sc.entries, func(i, j int) bool {
		return sc.entries[i].Path < sc.entries[j].Path
	})
	return sc.entries, sc.findings, nil
}

type scanner struct {
	root         string
	entries      []Entry
	findings     []Finding
	capacityFull bool
}

func (s *scanner) add(f Finding) {
	s.findings = append(s.findings, f)
}

// hasCapacity reports whether another entry may be recorded. It reports the
// file-count limit once, at the first entry that exceeds it.
func (s *scanner) hasCapacity(rel string) bool {
	if len(s.entries) < MaxFiles {
		return true
	}
	if !s.capacityFull {
		s.capacityFull = true
		s.add(pathFinding(RuleTooManyFiles, SeverityError, rel,
			fmt.Sprintf("Skill directory has more than %d files and symlinks", MaxFiles),
			"Remove files that the Skill does not need."))
	}
	return false
}

func (s *scanner) addFile(path, rel string, size int64) {
	if !s.hasCapacity(rel) {
		return
	}
	if size > MaxFileBytes {
		s.add(pathFinding(RuleFileTooLarge, SeverityError, rel,
			fmt.Sprintf("file is %d bytes; the limit is %d bytes", size, MaxFileBytes),
			"Remove the file or reduce its size."))
	}

	sum, n, err := hashFile(path)
	if err != nil {
		s.add(pathFinding(RuleReadError, SeverityError, rel,
			"cannot read file: "+err.Error(), "Check file permissions."))
		return
	}
	s.entries = append(s.entries, Entry{Path: rel, Kind: KindFile, Size: n, SHA256: sum})
}

// addSymlink records a symlink and classifies its target. The target is never
// read, and it is never followed during the walk.
func (s *scanner) addSymlink(path, rel string) {
	if !s.hasCapacity(rel) {
		return
	}

	target, err := os.Readlink(path)
	if err != nil {
		s.add(pathFinding(RuleReadError, SeverityError, rel,
			"cannot read symlink: "+err.Error(), "Check file permissions."))
		return
	}
	if hasUnsafeChars(target) {
		s.add(pathFinding(RuleInvalidFileName, SeverityError, rel,
			"symlink target contains a control character or a backslash, so the symlink is excluded from the content hash",
			"Replace the symlink with a regular file."))
		return
	}

	s.entries = append(s.entries, Entry{Path: rel, Kind: KindSymlink, LinkTarget: target})

	if filepath.IsAbs(target) {
		s.add(pathFinding(RuleSymlinkAbsolute, SeverityError, rel,
			"symlink uses an absolute target, which depends on this machine",
			"Use a relative target inside the Skill directory, or replace the symlink with a file."))
		return
	}

	lexical := filepath.Clean(filepath.Join(filepath.Dir(path), target))
	if !within(s.root, lexical) {
		s.addOutside(rel)
		return
	}

	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		s.add(pathFinding(RuleSymlinkBroken, SeverityError, rel,
			"symlink target does not exist or cannot be resolved: "+err.Error(),
			"Fix or remove the symlink."))
		return
	}
	if !within(s.root, resolved) {
		s.addOutside(rel)
		return
	}

	s.add(pathFinding(RuleSymlinkInside, SeverityWarning, rel,
		"symlink found; APEX records the link itself and does not read its target",
		"Replace the symlink with a regular file if the Skill must be portable."))
}

func (s *scanner) addOutside(rel string) {
	s.add(pathFinding(RuleSymlinkOutside, SeverityError, rel,
		"symlink points outside the Skill directory",
		"Remove the symlink, or copy the target file into the Skill directory."))
}

// within reports whether p is root or lies beneath it. Both paths must be clean
// absolute paths.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// segments counts the path components of a slash-separated relative path.
func segments(rel string) int {
	return strings.Count(rel, "/") + 1
}

// hasUnsafeChars reports whether s contains control characters or backslashes.
// Such names would corrupt the line-based content manifest and are not portable.
func hasUnsafeChars(s string) bool {
	for _, r := range s {
		if r == '\\' || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// hashFile streams a file through SHA-256 and returns its digest and size.
func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
