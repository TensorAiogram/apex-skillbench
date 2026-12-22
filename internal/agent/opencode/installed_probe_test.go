package opencode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
)

// TestInstalledOpenCodeProfileLoadProbe is opt-in so normal tests stay fully
// deterministic and do not depend on a workstation installation. It calls only
// `debug paths` and `debug agents` (no prompt, provider, model, or actual tool
// operation) and verifies private path resolution plus profile loading. It does
// not establish runtime enforcement of individual tool permissions.
func TestInstalledOpenCodeProfileLoadProbe(t *testing.T) {
	bin := os.Getenv("APEX_OPENCODE_PROBE")
	if bin == "" {
		t.Skip("set APEX_OPENCODE_PROBE to run the non-model installed-CLI probe")
	}
	adapter := New(Options{Binary: bin})
	resolved, err := adapter.resolveBinary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, cleanup, err := createPrivateEnvironmentRoot()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	work := t.TempDir()
	removeMarker, err := createProjectRoot(work)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = removeMarker() }()

	profilePath := filepath.Join(root, "opencode.json")
	profile, err := buildProfile("apex-benchmark", []string{"probe-skill"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilePath, profile, 0o600); err != nil {
		t.Fatal(err)
	}
	env := baseEnvironment(profilePath)
	paths := agent.RunProcess(context.Background(), agent.ProcessOptions{
		Path: resolved, Args: []string{"debug", "paths"}, Dir: work, Env: env,
		MaxStdout: 128 << 10, MaxStderr: 64 << 10,
	})
	if paths.StartErr != nil || paths.ExitCode == nil || *paths.ExitCode != 0 {
		t.Fatalf("installed OpenCode debug paths failed: exit=%v err=%v stderr=%s", paths.ExitCode, paths.WaitErr, paths.Stderr)
	}
	seenPaths := map[string]bool{}
	for _, line := range strings.Split(paths.Stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || !map[string]bool{"home": true, "data": true, "cache": true, "config": true, "state": true, "tmp": true}[fields[0]] {
			continue
		}
		seenPaths[fields[0]] = true
		rel, err := filepath.Rel(root, fields[1])
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			t.Fatalf("OpenCode %s path escaped private root: %q", fields[0], fields[1])
		}
	}
	for _, key := range []string{"home", "data", "cache", "config", "state", "tmp"} {
		if !seenPaths[key] {
			t.Errorf("debug paths omitted %s", key)
		}
	}
	out := agent.RunProcess(context.Background(), agent.ProcessOptions{
		Path: resolved, Args: []string{"--standalone", "debug", "agents"}, Dir: work, Env: env,
		MaxStdout: 2 << 20, MaxStderr: 64 << 10,
	})
	if out.StartErr != nil || out.ExitCode == nil || *out.ExitCode != 0 || out.TimedOut || out.Cancelled {
		t.Fatalf("installed OpenCode debug agents failed: exit=%v err=%v stderr=%s", out.ExitCode, out.WaitErr, out.Stderr)
	}
	var agents []struct {
		ID          string        `json:"id"`
		Permissions []profileRule `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(out.Stdout), &agents); err != nil {
		t.Fatalf("decode debug agents output: %v", err)
	}
	var rules []profileRule
	for _, item := range agents {
		if item.ID == "apex-benchmark" {
			rules = item.Permissions
			break
		}
	}
	if len(rules) == 0 {
		t.Fatal("installed CLI did not expose generated apex-benchmark profile")
	}
	for _, tc := range []struct{ action, resource, want string }{
		{"read", "src/main.go", "allow"},
		{"edit", "src/main.go", "allow"},
		{"glob", "src/**/*.go", "deny"},
		{"grep", ".*", "deny"},
		{"shell", "ls", "deny"},
		{"external_directory", "/etc/passwd", "deny"},
		{"subagent", "explore", "deny"},
		{"websearch", "query", "deny"},
		{"skill", "ambient-skill", "deny"},
		{"skill", "probe-skill", "allow"},
		{"read", ".opencode/skill/legacy/SKILL.md", "deny"},
		{"edit", ".opencode/skill/legacy/SKILL.md", "deny"},
	} {
		if got := lastRuleEffect(rules, tc.action, tc.resource); got != tc.want {
			t.Errorf("installed profile effect(%s,%s)=%q, want %q", tc.action, tc.resource, got, tc.want)
		}
	}
}
