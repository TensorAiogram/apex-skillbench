package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVerifyNoProjectInstructionsRejectsRootAndNestedFiles(t *testing.T) {
	cases := []struct {
		name string
		rel  string
	}{
		{name: "root AGENTS", rel: "AGENTS.md"},
		{name: "root CLAUDE", rel: "CLAUDE.md"},
		{name: "nested AGENTS", rel: filepath.Join("nested", "AGENTS.md")},
		{name: "nested CLAUDE", rel: filepath.Join("nested", "deeper", "CLAUDE.md")},
		{name: "AGENTS case variant", rel: filepath.Join("nested", "agents.MD")},
		{name: "CLAUDE case variant", rel: filepath.Join("nested", "claude.md")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, tc.rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("implicit instructions"), 0o644); err != nil {
				t.Fatal(err)
			}
			err := VerifyNoProjectInstructions(root)
			wantRel := filepath.ToSlash(tc.rel)
			if err == nil || !strings.Contains(err.Error(), wantRel) {
				t.Fatalf("VerifyNoProjectInstructions = %v, want offending path %q", err, wantRel)
			}
		})
	}
}

func TestVerifyNoProjectInstructionsAcceptsCleanTree(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "nested", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyNoProjectInstructions(root); err != nil {
		t.Fatalf("clean submission rejected: %v", err)
	}
}

func TestVerifyNoProjectInstructionsFailsClosedOnSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "AGENTS.md"), []byte("outside instructions"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := VerifyNoProjectInstructions(root); err == nil || !strings.Contains(err.Error(), "linked") {
		t.Fatalf("symlinked instruction path was not rejected: %v", err)
	}

	alias := filepath.Join(t.TempDir(), "submission-alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := VerifyNoProjectInstructions(alias); err == nil || !strings.Contains(err.Error(), "submission root") {
		t.Fatalf("symlinked root path was not rejected: %v", err)
	}
}
