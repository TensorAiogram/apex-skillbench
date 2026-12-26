package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/app"
	"github.com/apex-skillbench/apex-skillbench/internal/config"
	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

func runCLI(t *testing.T, workDir string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Execute(context.Background(), args, Env{Stdout: &out, Stderr: &errOut, WorkDir: workDir})
	return out.String(), errOut.String(), code
}

func TestVersionPrintsVersion(t *testing.T) {
	stdout, _, code := runCLI(t, t.TempDir(), "version")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	if !strings.Contains(stdout, "apex "+app.Version) {
		t.Fatalf("output %q does not contain version %q", stdout, app.Version)
	}
}

func TestVersionRejectsExtraArguments(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "version", "extra")
	if code != core.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, core.ExitUsage)
	}
}

func TestNoArgumentsPrintsUsage(t *testing.T) {
	stdout, _, code := runCLI(t, t.TempDir())
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	for _, want := range []string{"Usage:", "version", "init"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("usage output missing %q:\n%s", want, stdout)
		}
	}
}

func TestHelpFlagIsAccepted(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		_, _, code := runCLI(t, t.TempDir(), arg)
		if code != core.ExitOK {
			t.Fatalf("%s: exit code = %d, want %d", arg, code, core.ExitOK)
		}
	}
}

func TestHelpWithCommandPrintsCommandUsage(t *testing.T) {
	stdout, _, code := runCLI(t, t.TempDir(), "help", "version")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	if !strings.Contains(stdout, "Usage: apex version") {
		t.Fatalf("help output missing usage: %q", stdout)
	}

	_, stderr, code := runCLI(t, t.TempDir(), "help", "frobnicate")
	if code != core.ExitUsage || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("unknown help target: code=%d stderr=%q", code, stderr)
	}
	_, stderr, code = runCLI(t, t.TempDir(), "help", "version", "extra")
	if code != core.ExitUsage || !strings.Contains(stderr, "at most one command") {
		t.Fatalf("extra help arguments: code=%d stderr=%q", code, stderr)
	}
}

func TestUnknownCommandIsUsageError(t *testing.T) {
	_, stderr, code := runCLI(t, t.TempDir(), "frobnicate")
	if code != core.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, core.ExitUsage)
	}
	if !strings.Contains(stderr, "unknown command") {
		t.Fatalf("stderr %q does not mention unknown command", stderr)
	}
}

func TestInitCreatesProjectLayout(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, code := runCLI(t, dir, "init")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d (stderr: %s)", code, core.ExitOK, stderr)
	}
	if !strings.Contains(stdout, "Initialized APEX-SkillBench project") {
		t.Fatalf("unexpected output: %q", stdout)
	}

	root := filepath.Join(dir, config.DirName)
	for _, sub := range config.Layout {
		info, err := os.Stat(filepath.Join(root, sub))
		if err != nil || !info.IsDir() {
			t.Fatalf("expected directory %s to exist: %v", sub, err)
		}
	}

	cfg, err := config.Load(filepath.Join(root, config.FileName))
	if err != nil {
		t.Fatalf("generated configuration does not load: %v", err)
	}
	if cfg != config.Default() {
		t.Fatalf("generated configuration differs from defaults: %+v", cfg)
	}
}

func TestInitAcceptsDirectoryArgument(t *testing.T) {
	dir := t.TempDir()
	_, stderr, code := runCLI(t, dir, "init", "nested")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d (stderr: %s)", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "nested", config.DirName, config.FileName)); err != nil {
		t.Fatalf("configuration not created in nested directory: %v", err)
	}
}

func TestInitRefusesToOverwriteExistingProject(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init"); code != core.ExitOK {
		t.Fatalf("first init failed with exit code %d", code)
	}

	_, stderr, code := runCLI(t, dir, "init")
	if code != core.ExitFailure {
		t.Fatalf("second init exit code = %d, want %d", code, core.ExitFailure)
	}
	if !strings.Contains(stderr, "refusing to overwrite") {
		t.Fatalf("stderr %q does not explain the refusal", stderr)
	}
}

func TestInitRejectsTooManyArguments(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "init", "a", "b")
	if code != core.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, core.ExitUsage)
	}
}

func TestInitHelpSucceeds(t *testing.T) {
	_, _, code := runCLI(t, t.TempDir(), "init", "-h")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
}
