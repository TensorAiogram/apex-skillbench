package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Snapshot computes the deterministic manifest for an existing directory
// without copying or modifying it. It applies the same path, symlink, special
// file, depth, count, and size limits as Prepare.
func Snapshot(root string, limits Limits) (Manifest, error) {
	if limits == (Limits{}) {
		limits = DefaultLimits()
	}
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return Manifest{}, fmt.Errorf("cannot resolve snapshot root: %w", err)
	}
	rootInfo, err := os.Lstat(absRoot)
	if err != nil {
		return Manifest{}, fmt.Errorf("cannot inspect snapshot root: %w", err)
	}
	if rootInfo.Mode()&fs.ModeSymlink != 0 || !rootInfo.IsDir() {
		return Manifest{}, unsafef("snapshot root must be a real directory")
	}
	absRoot, err = filepath.EvalSymlinks(absRoot)
	if err != nil {
		return Manifest{}, fmt.Errorf("cannot canonicalize snapshot root: %w", err)
	}

	entries := make([]Entry, 0)
	files := 0
	var total int64
	err = filepath.WalkDir(absRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("cannot inspect snapshot entry: %w", walkErr)
		}
		if path == absRoot {
			return nil
		}
		rel, err := filepath.Rel(absRoot, path)
		if err != nil || filepath.IsAbs(rel) {
			return unsafef("cannot compute relative snapshot path")
		}
		rel = filepath.ToSlash(rel)
		if err := checkName(rel); err != nil {
			return err
		}
		if pathDepth(rel) > limits.MaxDepth {
			return limitf("path %q exceeds the depth limit of %d", rel, limits.MaxDepth)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("cannot inspect snapshot entry %q: %w", rel, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return unsafef("snapshot contains a symbolic link at %q", rel)
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return unsafef("snapshot contains a special file at %q", rel)
		}
		if info.Size() > limits.MaxFileBytes {
			return limitf("file %q is %d bytes; the per-file limit is %d", rel, info.Size(), limits.MaxFileBytes)
		}
		if info.Size() > limits.MaxTotalBytes-total {
			return limitf("snapshot exceeds the total limit of %d bytes", limits.MaxTotalBytes)
		}
		files++
		if files > limits.MaxFiles {
			return limitf("snapshot has more than %d files", limits.MaxFiles)
		}
		item, err := hashSnapshotFile(path, rel, info, limits.MaxFileBytes)
		if err != nil {
			return err
		}
		total += item.Size
		entries = append(entries, item)
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}
	return newManifest(entries), nil
}

func hashSnapshotFile(path, rel string, expected os.FileInfo, maxBytes int64) (Entry, error) {
	file, err := os.Open(path)
	if err != nil {
		return Entry{}, fmt.Errorf("cannot open snapshot file %q: %w", rel, err)
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return Entry{}, fmt.Errorf("cannot inspect opened snapshot file %q: %w", rel, err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(expected, opened) || opened.Size() != expected.Size() {
		return Entry{}, unsafef("snapshot file %q changed while being opened", rel)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, maxBytes+1))
	if err != nil {
		return Entry{}, fmt.Errorf("cannot read snapshot file %q: %w", rel, err)
	}
	if n > maxBytes {
		return Entry{}, limitf("file %q exceeds the per-file limit of %d bytes", rel, maxBytes)
	}
	if n != expected.Size() {
		return Entry{}, unsafef("snapshot file %q changed size while being read", rel)
	}
	finished, err := file.Stat()
	if err != nil {
		return Entry{}, fmt.Errorf("cannot re-inspect snapshot file %q: %w", rel, err)
	}
	if !os.SameFile(opened, finished) || finished.Size() != opened.Size() || !finished.ModTime().Equal(opened.ModTime()) {
		return Entry{}, unsafef("snapshot file %q changed while being read", rel)
	}
	return Entry{Path: rel, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
