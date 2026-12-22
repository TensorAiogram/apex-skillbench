package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Prepare copies the fixture directory source into a new directory dest and
// returns a deterministic manifest of the copied regular files.
//
// dest must not exist. It is created with Mkdir, so no existing directory or
// file is overwritten. On any error only dest (which this call created) is
// removed; source is never modified. Symlinks, special files, unsafe names,
// excessive depth and limit violations abort the copy.
func Prepare(dest, source string, limits Limits) (Manifest, error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return Manifest{}, fmt.Errorf("cannot resolve workspace destination: %w", err)
	}
	if err := ensureAbsent(absDest); err != nil {
		return Manifest{}, err
	}

	absSource, err := filepath.Abs(source)
	if err != nil {
		return Manifest{}, unsafef("cannot resolve fixture source: %v", err)
	}
	info, err := os.Lstat(absSource)
	if err != nil {
		return Manifest{}, unsafef("cannot inspect fixture source: %v", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return Manifest{}, unsafef("fixture source %q is a symbolic link", source)
	}
	if !info.IsDir() {
		return Manifest{}, unsafef("fixture source %q is not a directory", source)
	}

	if err := os.Mkdir(absDest, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return Manifest{}, fmt.Errorf("%w: %s", ErrExists, absDest)
		}
		return Manifest{}, fmt.Errorf("cannot create workspace: %w", err)
	}
	cleanup := func(cause error) (Manifest, error) {
		if removeErr := os.RemoveAll(absDest); removeErr != nil {
			return Manifest{}, errors.Join(cause, fmt.Errorf("cannot remove partial workspace: %w", removeErr))
		}
		return Manifest{}, cause
	}

	entries, err := copyTree(absSource, absDest, limits)
	if err != nil {
		return cleanup(err)
	}
	return newManifest(entries), nil
}

// PrepareEmpty creates a new empty workspace directory dest with an empty
// manifest. It is used for tasks that declare no fixture.
func PrepareEmpty(dest string) (Manifest, error) {
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return Manifest{}, fmt.Errorf("cannot resolve workspace destination: %w", err)
	}
	if err := ensureAbsent(absDest); err != nil {
		return Manifest{}, err
	}
	if err := os.Mkdir(absDest, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return Manifest{}, fmt.Errorf("%w: %s", ErrExists, absDest)
		}
		return Manifest{}, fmt.Errorf("cannot create workspace: %w", err)
	}
	return newManifest(nil), nil
}

func ensureAbsent(absDest string) error {
	_, err := os.Lstat(absDest)
	switch {
	case err == nil:
		return fmt.Errorf("%w: %s", ErrExists, absDest)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return fmt.Errorf("cannot inspect workspace destination: %w", err)
	}
}

func copyTree(absSource, absDest string, limits Limits) ([]Entry, error) {
	var entries []Entry
	files := 0
	var total int64

	err := filepath.WalkDir(absSource, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("cannot read fixture source: %w", walkErr)
		}
		if p == absSource {
			return nil
		}
		rel, err := filepath.Rel(absSource, p)
		if err != nil || filepath.IsAbs(rel) {
			return unsafef("cannot compute relative path for %q", p)
		}
		relSlash := filepath.ToSlash(rel)
		if err := checkName(relSlash); err != nil {
			return err
		}
		if pathDepth(relSlash) > limits.MaxDepth {
			return limitf("path %q exceeds the depth limit of %d", relSlash, limits.MaxDepth)
		}

		info, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("cannot inspect fixture entry %q: %w", relSlash, err)
		}
		mode := info.Mode()
		if mode&fs.ModeSymlink != 0 {
			return unsafef("fixture contains a symbolic link at %q", relSlash)
		}

		target := filepath.Join(absDest, filepath.FromSlash(relSlash))
		if !within(absDest, target) {
			return unsafef("fixture entry %q escapes the workspace root", relSlash)
		}

		if info.IsDir() {
			if err := os.Mkdir(target, 0o755); err != nil {
				return fmt.Errorf("cannot create workspace directory %q: %w", relSlash, err)
			}
			return nil
		}
		if !mode.IsRegular() {
			return unsafef("fixture contains a special file at %q", relSlash)
		}

		files++
		if files > limits.MaxFiles {
			return limitf("fixture has more than %d files", limits.MaxFiles)
		}
		if info.Size() > limits.MaxFileBytes {
			return limitf("file %q is %d bytes; the per-file limit is %d", relSlash, info.Size(), limits.MaxFileBytes)
		}
		if total+info.Size() > limits.MaxTotalBytes {
			return limitf("workspace would exceed the total limit of %d bytes", limits.MaxTotalBytes)
		}

		entry, err := copyRegularFile(p, target, relSlash, info, limits.MaxFileBytes)
		if err != nil {
			return err
		}
		total += entry.Size
		if total > limits.MaxTotalBytes {
			return limitf("workspace exceeds the total limit of %d bytes", limits.MaxTotalBytes)
		}
		entries = append(entries, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func copyRegularFile(src, dst, rel string, expected os.FileInfo, maxBytes int64) (Entry, error) {
	in, err := os.Open(src)
	if err != nil {
		return Entry{}, fmt.Errorf("cannot open fixture file %q: %w", rel, err)
	}
	defer func() { _ = in.Close() }()

	opened, err := in.Stat()
	if err != nil {
		return Entry{}, fmt.Errorf("cannot inspect opened fixture file %q: %w", rel, err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(expected, opened) {
		return Entry{}, unsafef("fixture file %q changed during copy", rel)
	}

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return Entry{}, fmt.Errorf("cannot create workspace file %q: %w", rel, err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()

	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, maxBytes+1))
	closeErr := out.Close()
	closed = true
	if copyErr != nil {
		return Entry{}, fmt.Errorf("cannot copy fixture file %q: %w", rel, copyErr)
	}
	if closeErr != nil {
		return Entry{}, fmt.Errorf("cannot finish writing workspace file %q: %w", rel, closeErr)
	}
	if n > maxBytes {
		return Entry{}, limitf("file %q exceeds the per-file limit of %d bytes", rel, maxBytes)
	}
	if n != expected.Size() {
		return Entry{}, unsafef("fixture file %q changed size during copy", rel)
	}
	return Entry{Path: rel, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

func pathDepth(rel string) int {
	return strings.Count(rel, "/") + 1
}
