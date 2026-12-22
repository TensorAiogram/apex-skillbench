package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeSourceFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeSourceFile(t, root, "stats.py", "def mean(xs):\n    return sum(xs) / len(xs)\n")
	writeSourceFile(t, root, "tests/test_stats.py", "from stats import mean\n")
	writeSourceFile(t, root, "notes/read me.txt", "hello\n")
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestPrepareCopiesFixtureAndBuildsManifest(t *testing.T) {
	source := makeFixture(t)
	before := snapshotTree(t, source)
	dest := filepath.Join(t.TempDir(), "workspace")

	m, err := Prepare(dest, source, DefaultLimits())
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if m.SchemaVersion != ManifestSchemaVersion {
		t.Fatalf("schema version = %d", m.SchemaVersion)
	}
	if m.FileCount != 3 || len(m.Files) != 3 {
		t.Fatalf("file count = %d, files = %+v", m.FileCount, m.Files)
	}
	wantPaths := []string{"notes/read me.txt", "stats.py", "tests/test_stats.py"}
	for i, want := range wantPaths {
		if m.Files[i].Path != want {
			t.Fatalf("files[%d].Path = %q, want %q", i, m.Files[i].Path, want)
		}
	}
	got, err := os.ReadFile(filepath.Join(dest, "stats.py"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "def mean") {
		t.Fatalf("copied content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "empty")); err != nil {
		t.Fatalf("empty directory was not copied: %v", err)
	}

	if err := Verify(dest, m); err != nil {
		t.Fatalf("Verify after prepare: %v", err)
	}
	after := snapshotTree(t, source)
	if !equalSnapshots(before, after) {
		t.Fatalf("source fixture changed during preparation")
	}
}

func TestSnapshotMatchesPreparedManifestWithoutWriting(t *testing.T) {
	source := makeFixture(t)
	before := snapshotTree(t, source)
	want, err := Prepare(filepath.Join(t.TempDir(), "copy"), source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	got, err := Snapshot(source, DefaultLimits())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if got.ContentHash != want.ContentHash || got.FileCount != want.FileCount || got.TotalBytes != want.TotalBytes {
		t.Fatalf("snapshot differs from prepared manifest: got=%+v want=%+v", got, want)
	}
	if after := snapshotTree(t, source); !equalSnapshots(before, after) {
		t.Fatal("Snapshot modified source directory")
	}
}

func TestSnapshotRejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := Snapshot(root, DefaultLimits()); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("Snapshot with symlink = %v, want ErrUnsafe", err)
	}
}

func TestPrepareIsDeterministic(t *testing.T) {
	source := makeFixture(t)
	root := t.TempDir()
	m1, err := Prepare(filepath.Join(root, "one"), source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	m2, err := Prepare(filepath.Join(root, "two"), source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if m1.ContentHash != m2.ContentHash {
		t.Fatalf("manifest hashes differ: %s vs %s", m1.ContentHash, m2.ContentHash)
	}
	b1, err := MarshalManifest(m1)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := MarshalManifest(m2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("serialized manifests differ:\n%s\n%s", b1, b2)
	}

	// Changing any byte changes the manifest hash.
	writeSourceFile(t, source, "stats.py", "def mean(xs):\n    return 0\n")
	m3, err := Prepare(filepath.Join(root, "three"), source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if m3.ContentHash == m1.ContentHash {
		t.Fatal("content hash did not change after fixture content changed")
	}
}

func TestNewManifestIgnoresEntryOrder(t *testing.T) {
	a := Entry{Path: "a.txt", Size: 1, SHA256: strings.Repeat("0", 64)}
	b := Entry{Path: "b.txt", Size: 2, SHA256: strings.Repeat("1", 64)}
	m1 := newManifest([]Entry{a, b})
	m2 := newManifest([]Entry{b, a})
	if m1.ContentHash != m2.ContentHash {
		t.Fatalf("hash depends on input order")
	}
	if m1.Files[0].Path != "a.txt" || m1.Files[1].Path != "b.txt" {
		t.Fatalf("entries are not sorted: %+v", m1.Files)
	}
}

func TestManifestRoundTripAndDeterministicSerialization(t *testing.T) {
	source := makeFixture(t)
	m, err := Prepare(filepath.Join(t.TempDir(), "ws"), source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	data, err := MarshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := ReadManifest(path)
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if loaded.ContentHash != m.ContentHash || loaded.FileCount != m.FileCount || loaded.TotalBytes != m.TotalBytes {
		t.Fatalf("round trip mismatch: %+v vs %+v", loaded, m)
	}
	again, err := MarshalManifest(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, again) {
		t.Fatalf("manifest serialization is not deterministic")
	}
}

func TestManifestValidationRejectsCorruption(t *testing.T) {
	source := makeFixture(t)
	m, err := Prepare(filepath.Join(t.TempDir(), "ws"), source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]func(*Manifest){
		"version": func(m *Manifest) { m.SchemaVersion = 2 },
		"count":   func(m *Manifest) { m.FileCount++ },
		"total":   func(m *Manifest) { m.TotalBytes++ },
		"hash":    func(m *Manifest) { m.ContentHash = strings.Repeat("a", 64) },
		"unsorted": func(m *Manifest) {
			m.Files[0], m.Files[1] = m.Files[1], m.Files[0]
		},
		"unsafe path": func(m *Manifest) { m.Files[0].Path = "../escape" },
		"absolute path": func(m *Manifest) {
			m.Files[0].Path = "/etc/passwd"
		},
		"duplicate":  func(m *Manifest) { m.Files[1].Path = m.Files[0].Path },
		"bad digest": func(m *Manifest) { m.Files[0].SHA256 = "xyz" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			bad := m
			bad.Files = append([]Entry{}, m.Files...)
			mutate(&bad)
			if err := ValidateManifest(bad); !errors.Is(err, ErrManifest) {
				t.Fatalf("expected ErrManifest, got %v", err)
			}
		})
	}

	for name, content := range map[string]string{
		"malformed":   `{"schema_version": 1,`,
		"unknown":     `{"schema_version": 1, "files": [], "file_count": 0, "total_bytes": 0, "content_hash": "` + strings.Repeat("0", 64) + `", "extra": true}`,
		"trailing":    `{"schema_version": 1, "files": [], "file_count": 0, "total_bytes": 0, "content_hash": "` + strings.Repeat("0", 64) + `"} {}`,
		"wrong types": `{"schema_version": "one"}`,
	} {
		t.Run("json_"+name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "manifest.json")
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadManifest(p); !errors.Is(err, ErrManifest) {
				t.Fatalf("expected ErrManifest, got %v", err)
			}
		})
	}
}

func TestVerifyDetectsTampering(t *testing.T) {
	source := makeFixture(t)
	dest := filepath.Join(t.TempDir(), "ws")
	m, err := Prepare(dest, source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("changed content same size", func(t *testing.T) {
		path := filepath.Join(dest, "stats.py")
		orig, _ := os.ReadFile(path)
		if err := os.WriteFile(path, []byte(strings.Repeat("x", len(orig))), 0o644); err != nil {
			t.Fatal(err)
		}
		err := Verify(dest, m)
		if !errors.Is(err, ErrMismatch) {
			t.Fatalf("expected ErrMismatch, got %v", err)
		}
		if err := os.WriteFile(path, orig, 0o644); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("changed size", func(t *testing.T) {
		path := filepath.Join(dest, "stats.py")
		orig, _ := os.ReadFile(path)
		if err := os.WriteFile(path, append(orig, 'x'), 0o644); err != nil {
			t.Fatal(err)
		}
		err := Verify(dest, m)
		if !errors.Is(err, ErrMismatch) {
			t.Fatalf("expected ErrMismatch, got %v", err)
		}
		if err := os.WriteFile(path, orig, 0o644); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("unexpected file", func(t *testing.T) {
		p := filepath.Join(dest, "extra.txt")
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(p) })
		if err := Verify(dest, m); !errors.Is(err, ErrMismatch) {
			t.Fatalf("expected ErrMismatch, got %v", err)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(dest, "stats.py")
		orig, _ := os.ReadFile(path)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.WriteFile(path, orig, 0o644) }()
		if err := Verify(dest, m); !errors.Is(err, ErrMismatch) {
			t.Fatalf("expected ErrMismatch, got %v", err)
		}
	})

	t.Run("invalid manifest version", func(t *testing.T) {
		bad := m
		bad.SchemaVersion = 99
		if err := Verify(dest, bad); !errors.Is(err, ErrManifest) {
			t.Fatalf("expected ErrManifest, got %v", err)
		}
	})
}

func TestPrepareRejectsExistingDestinationWithoutOverwriting(t *testing.T) {
	source := makeFixture(t)
	dest := filepath.Join(t.TempDir(), "ws")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dest, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Prepare(dest, source, DefaultLimits())
	if !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists, got %v", err)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "keep" {
		t.Fatalf("existing destination was modified: %q, %v", got, err)
	}
}

func TestPrepareRejectsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires Unix-like permissions")
	}
	t.Run("file symlink", func(t *testing.T) {
		source := t.TempDir()
		outside := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(source, "link.txt")); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		dest := filepath.Join(t.TempDir(), "ws")
		_, err := Prepare(dest, source, DefaultLimits())
		if !errors.Is(err, ErrUnsafe) {
			t.Fatalf("expected ErrUnsafe, got %v", err)
		}
		if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("partial workspace was left behind: %v", statErr)
		}
	})
	t.Run("dangling symlink", func(t *testing.T) {
		source := t.TempDir()
		if err := os.Symlink(filepath.Join(source, "missing"), filepath.Join(source, "dangling")); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		dest := filepath.Join(t.TempDir(), "ws")
		if _, err := Prepare(dest, source, DefaultLimits()); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("expected ErrUnsafe, got %v", err)
		}
	})
	t.Run("source root symlink", func(t *testing.T) {
		real := makeFixture(t)
		parent := t.TempDir()
		link := filepath.Join(parent, "fixture-link")
		if err := os.Symlink(real, link); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		dest := filepath.Join(t.TempDir(), "ws")
		if _, err := Prepare(dest, link, DefaultLimits()); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("expected ErrUnsafe, got %v", err)
		}
	})
}

func TestPrepareRejectsUnsafeNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test relies on Unix filename rules")
	}
	cases := []string{"bad\\name.txt", "colon:name.txt", "line\nbreak.txt"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			source := t.TempDir()
			if err := os.WriteFile(filepath.Join(source, name), []byte("x"), 0o644); err != nil {
				t.Skipf("cannot create file %q: %v", name, err)
			}
			dest := filepath.Join(t.TempDir(), "ws")
			if _, err := Prepare(dest, source, DefaultLimits()); !errors.Is(err, ErrUnsafe) {
				t.Fatalf("expected ErrUnsafe, got %v", err)
			}
			if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("partial workspace was left behind: %v", err)
			}
		})
	}
}

func TestPrepareEnforcesLimitsAndCleansUp(t *testing.T) {
	t.Run("file count", func(t *testing.T) {
		source := t.TempDir()
		writeSourceFile(t, source, "a.txt", "a")
		writeSourceFile(t, source, "b.txt", "b")
		limits := DefaultLimits()
		limits.MaxFiles = 1
		dest := filepath.Join(t.TempDir(), "ws")
		if _, err := Prepare(dest, source, limits); !errors.Is(err, ErrLimit) {
			t.Fatalf("expected ErrLimit, got %v", err)
		}
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("partial workspace was left behind: %v", err)
		}
	})
	t.Run("per file bytes", func(t *testing.T) {
		source := t.TempDir()
		writeSourceFile(t, source, "a.txt", "12345")
		limits := DefaultLimits()
		limits.MaxFileBytes = 4
		dest := filepath.Join(t.TempDir(), "ws")
		if _, err := Prepare(dest, source, limits); !errors.Is(err, ErrLimit) {
			t.Fatalf("expected ErrLimit, got %v", err)
		}
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("partial workspace was left behind: %v", err)
		}
	})
	t.Run("total bytes", func(t *testing.T) {
		source := t.TempDir()
		writeSourceFile(t, source, "a.txt", "123")
		writeSourceFile(t, source, "b.txt", "456")
		limits := DefaultLimits()
		limits.MaxTotalBytes = 5
		dest := filepath.Join(t.TempDir(), "ws")
		if _, err := Prepare(dest, source, limits); !errors.Is(err, ErrLimit) {
			t.Fatalf("expected ErrLimit, got %v", err)
		}
	})
	t.Run("depth", func(t *testing.T) {
		source := t.TempDir()
		writeSourceFile(t, source, "a/b/c/file.txt", "x")
		limits := DefaultLimits()
		limits.MaxDepth = 3
		dest := filepath.Join(t.TempDir(), "ws")
		if _, err := Prepare(dest, source, limits); !errors.Is(err, ErrLimit) {
			t.Fatalf("expected ErrLimit, got %v", err)
		}
	})
	t.Run("invalid limits", func(t *testing.T) {
		if _, err := Prepare(filepath.Join(t.TempDir(), "ws"), t.TempDir(), Limits{}); !errors.Is(err, ErrInvalidLimits) {
			t.Fatalf("expected ErrInvalidLimits, got %v", err)
		}
	})
}

func TestPrepareRejectsFileSourceAndMissingSource(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(filepath.Join(root, "ws1"), file, DefaultLimits()); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("expected ErrUnsafe for file source, got %v", err)
	}
	if _, err := Prepare(filepath.Join(root, "ws2"), filepath.Join(root, "missing"), DefaultLimits()); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("expected ErrUnsafe for missing source, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "ws1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination created for invalid source: %v", err)
	}
}

func TestPrepareEmpty(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "ws")
	m, err := PrepareEmpty(dest)
	if err != nil {
		t.Fatalf("PrepareEmpty: %v", err)
	}
	if m.FileCount != 0 || m.TotalBytes != 0 || len(m.Files) != 0 {
		t.Fatalf("unexpected empty manifest: %+v", m)
	}
	if err := Verify(dest, m); err != nil {
		t.Fatalf("Verify empty: %v", err)
	}
	if _, err := PrepareEmpty(dest); !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists on second prepare, got %v", err)
	}
}

func TestVerifyRejectsSymlinkInWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires Unix-like permissions")
	}
	source := t.TempDir()
	writeSourceFile(t, source, "a.txt", "a")
	dest := filepath.Join(t.TempDir(), "ws")
	m, err := Prepare(dest, source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(dest, "link")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if err := Verify(dest, m); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("expected ErrUnsafe, got %v", err)
	}
}

func TestVerifyEmptyManifestDetectsUnexpectedFile(t *testing.T) {
	root := t.TempDir()
	m := newManifest(nil)
	if err := Verify(root, m); err != nil {
		t.Fatalf("empty workspace should verify: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Verify(root, m); !errors.Is(err, ErrMismatch) {
		t.Fatalf("expected ErrMismatch, got %v", err)
	}
}

// snapshotTree records relative paths, contents hashes and modes of a fixture
// so tests can prove preparation never modifies source data.
type snapshotEntry struct {
	size int64
	hash string
	mode os.FileMode
}

func snapshotTree(t *testing.T, root string) map[string]snapshotEntry {
	t.Helper()
	out := make(map[string]snapshotEntry)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		entry := snapshotEntry{mode: info.Mode()}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			entry.size = info.Size()
			entry.hash = hex.EncodeToString(sum[:])
		}
		out[filepath.ToSlash(rel)] = entry
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func equalSnapshots(a, b map[string]snapshotEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestReadManifestRejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires Unix-like permissions")
	}
	source := makeFixture(t)
	m, err := Prepare(filepath.Join(t.TempDir(), "ws"), source, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	data, err := MarshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(real, data, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "manifest-link.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if _, err := ReadManifest(link); !errors.Is(err, ErrManifest) {
		t.Fatalf("expected ErrManifest for symlink manifest, got %v", err)
	}
}
