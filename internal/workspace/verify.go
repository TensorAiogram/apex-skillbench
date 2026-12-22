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
)

// Verify checks that the directory root matches manifest m and returns nil
// when it does. It detects a missing root or files, unexpected files, changed
// sizes or contents, symlinks, special files and invalid paths. It never
// follows symlinks. A mismatch wraps ErrMismatch; structural problems in the
// manifest wrap ErrManifest; unsafe entries wrap ErrUnsafe.
func Verify(root string, m Manifest) error {
	if err := ValidateManifest(m); err != nil {
		return err
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return mismatchf("cannot resolve workspace root: %v", err)
	}
	info, err := os.Lstat(absRoot)
	if err != nil {
		return mismatchf("workspace root cannot be inspected: %v", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return unsafef("workspace root %q is a symbolic link", root)
	}
	if !info.IsDir() {
		return mismatchf("workspace root %q is not a directory", root)
	}

	expected := make(map[string]Entry, len(m.Files))
	for _, e := range m.Files {
		expected[e.Path] = e
	}
	seen := make(map[string]bool, len(m.Files))

	err = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return mismatchf("cannot read workspace: %v", walkErr)
		}
		if p == absRoot {
			return nil
		}
		rel, err := filepath.Rel(absRoot, p)
		if err != nil || filepath.IsAbs(rel) {
			return unsafef("cannot compute relative path for workspace entry")
		}
		relSlash := filepath.ToSlash(rel)
		if err := checkName(relSlash); err != nil {
			return err
		}
		entryInfo, err := os.Lstat(p)
		if err != nil {
			return mismatchf("cannot inspect workspace entry %q: %v", relSlash, err)
		}
		mode := entryInfo.Mode()
		if mode&fs.ModeSymlink != 0 {
			return unsafef("workspace contains a symbolic link at %q", relSlash)
		}
		if entryInfo.IsDir() {
			return nil
		}
		if !mode.IsRegular() {
			return unsafef("workspace contains a special file at %q", relSlash)
		}

		want, ok := expected[relSlash]
		if !ok {
			return mismatchf("unexpected file %q in workspace", relSlash)
		}
		if entryInfo.Size() != want.Size {
			return mismatchf("file %q has size %d; manifest expects %d", relSlash, entryInfo.Size(), want.Size)
		}
		sum, n, err := hashFile(p, want.Size)
		if err != nil {
			return mismatchf("cannot read file %q: %v", relSlash, err)
		}
		if n != want.Size {
			return mismatchf("file %q changed size while being verified", relSlash)
		}
		if sum != want.SHA256 {
			return mismatchf("file %q content hash differs from manifest", relSlash)
		}
		seen[relSlash] = true
		return nil
	})
	if err != nil {
		return err
	}

	for _, e := range m.Files {
		if !seen[e.Path] {
			return mismatchf("file %q listed in manifest is missing", e.Path)
		}
	}
	return nil
}

// hashFile hashes at most size+1 bytes so a growing file is detected without
// reading an unbounded amount of data.
func hashFile(path string, size int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("not a regular file")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, size+1))
	if err != nil {
		return "", 0, err
	}
	if n > size {
		return "", 0, fmt.Errorf("file grew beyond %d bytes", size)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
