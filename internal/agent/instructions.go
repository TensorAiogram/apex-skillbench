package agent

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// VerifyNoProjectInstructions rejects implicit AGENTS.md and CLAUDE.md files
// anywhere in root. It uses case-insensitive name matching on every platform so
// the accepted submission format is deterministic across filesystems. The root
// itself must be a real directory; parent aliases are canonicalized, and the
// walk does not follow links. Nested symlinks, special files, and unreadable
// entries fail closed because they could conceal discovered files.
func VerifyNoProjectInstructions(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("cannot resolve submission root: %w", err)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return fmt.Errorf("cannot inspect submission root %q: %w", ".", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("submission root %q is not a real directory", ".")
	}
	// Canonicalize parent aliases (for example macOS /var) before walking. The
	// root itself is checked with Lstat above, and WalkDir never follows links
	// found inside the submission tree.
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return fmt.Errorf("cannot canonicalize submission root %q: %w", ".", err)
	}

	return filepath.WalkDir(abs, func(path string, entry fs.DirEntry, walkErr error) error {
		rel, relErr := filepath.Rel(abs, path)
		if relErr != nil {
			return fmt.Errorf("cannot determine relative submission path: %w", relErr)
		}
		rel = filepath.ToSlash(rel)
		if walkErr != nil {
			return fmt.Errorf("cannot inspect submission path %q: %w", rel, walkErr)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("cannot inspect submission path %q: %w", rel, err)
		}
		if entry.Type()&fs.ModeSymlink != 0 || info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("submission contains symlink at %q; instruction discovery cannot be verified", rel)
		}
		if entry.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("submission contains unsupported filesystem entry at %q", rel)
		}
		name := entry.Name()
		if strings.EqualFold(name, "AGENTS.md") || strings.EqualFold(name, "CLAUDE.md") {
			return fmt.Errorf("implicit instruction file %q is not allowed in submission", rel)
		}
		return nil
	})
}
