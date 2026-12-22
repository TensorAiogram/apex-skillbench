package opencode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystemConfigDetectionFailsClosed(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "managed-opencode")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifySystemConfigPaths([]string{path}); err == nil || !strings.Contains(err.Error(), "cannot be isolated") {
		t.Fatalf("system config detection = %v, want fail closed", err)
	}
	if err := verifySystemConfigPaths([]string{filepath.Join(root, "absent")}); err != nil {
		t.Fatalf("absent system config = %v", err)
	}
}

func TestAmbientAncestorInstructionsAndDiscoverySourcesAreRejected(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	work := filepath.Join(project, "submission")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyNoAmbientAncestors(work); err != nil {
		t.Fatalf("clean ancestors rejected: %v", err)
	}
	if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte("ambient"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyNoAmbientAncestors(work); err == nil || !strings.Contains(err.Error(), "AGENTS.md") {
		t.Fatalf("ancestor instructions were not rejected: %v", err)
	}
	if err := os.Remove(filepath.Join(project, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	legacySkillRoot := filepath.Join(project, ".opencode", "skill")
	if err := os.MkdirAll(legacySkillRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyNoAmbientAncestors(work); err == nil || !strings.Contains(err.Error(), filepath.Join(".opencode", "skill")) {
		t.Fatalf("ancestor legacy Skill root was not rejected: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(project, ".opencode")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".claude", "CLAUDE.md"), []byte("ambient"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyNoAmbientAncestors(work); err == nil || !strings.Contains(err.Error(), "CLAUDE.md") {
		t.Fatalf("global Claude instructions were not rejected: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(project, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, ".agents", "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyProjectDiscoverySources(work, nil); err == nil || !strings.Contains(err.Error(), ".agents/skills") {
		t.Fatalf("ambient project Skill source was not rejected: %v", err)
	}
}

func TestProjectDiscoveryRejectsInstructionFiles(t *testing.T) {
	cases := []string{
		"AGENTS.md",
		"CLAUDE.md",
		filepath.Join("nested", "AGENTS.md"),
		filepath.Join("nested", "CLAUDE.md"),
		filepath.Join("nested", "agents.MD"),
		filepath.Join("nested", "claude.md"),
	}
	for _, rel := range cases {
		t.Run(filepath.ToSlash(rel), func(t *testing.T) {
			work := t.TempDir()
			path := filepath.Join(work, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("implicit"), 0o644); err != nil {
				t.Fatal(err)
			}
			err := verifyProjectDiscoverySources(work, nil)
			if err == nil || !strings.Contains(err.Error(), filepath.ToSlash(rel)) {
				t.Fatalf("project discovery check = %v, want offending path %q", err, rel)
			}
		})
	}
}

func TestProjectSkillDiscoveryAllowsOnlyExplicitSkillIDs(t *testing.T) {
	work := t.TempDir()
	root := filepath.Join(work, ".opencode", "skills")
	if err := os.MkdirAll(filepath.Join(root, "allowed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyProjectDiscoverySources(work, []string{"allowed"}); err != nil {
		t.Fatalf("explicit Skill was rejected: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "ambient"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyProjectDiscoverySources(work, []string{"allowed"}); err == nil || !strings.Contains(err.Error(), "unlisted project Skill") {
		t.Fatalf("unlisted project Skill was not rejected: %v", err)
	}
	legacy := filepath.Join(work, ".opencode", "skill")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyProjectDiscoverySources(work, []string{"allowed"}); err == nil || !strings.Contains(err.Error(), filepath.Join(".opencode", "skill")) {
		t.Fatalf("project legacy Skill root was not rejected: %v", err)
	}
}

func TestPrivateEnvironmentRootIsRemoved(t *testing.T) {
	root, cleanup, err := createPrivateEnvironmentRoot()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "home")); err != nil || !info.IsDir() {
		t.Fatalf("private HOME missing: %v", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("private environment was not removed: %v", err)
	}
}
