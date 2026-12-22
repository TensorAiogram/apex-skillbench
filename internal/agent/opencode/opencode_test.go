package opencode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
)

const testDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func requirePOSIXShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake executable test uses a POSIX shell script")
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh is unavailable")
	}
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func writeScript(t *testing.T, script string) string {
	t.Helper()
	requirePOSIXShell(t)
	path := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake opencode: %v", err)
	}
	return path
}

func fakeScript(versionLine, helpLine, runBody string) string {
	return "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then\n" +
		"  printf '%s\\n' " + shQuote(versionLine) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"run\" ] && [ \"$2\" = \"--help\" ]; then\n" +
		"  printf '%s\\n' " + shQuote(helpLine) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		runBody + "\n"
}

const standardHelp = "Usage: opencode run [--format json] [--model model] [--agent agent] [--standalone]"

func TestAdapterSuccessConstructsVerifiedArgvAndPersistsResult(t *testing.T) {
	workDir := t.TempDir()
	skillDir := filepath.Join(workDir, ".opencode", "skills", "allowed-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	probeDir := t.TempDir()
	jsonlPath := filepath.Join(probeDir, "events.jsonl")
	logPath := filepath.Join(probeDir, "argv.bin")
	profileCopy := filepath.Join(probeDir, "profile.json")
	cwdPath := filepath.Join(probeDir, "cwd.txt")
	markerPath := filepath.Join(probeDir, "git-marker.txt")
	events := strings.Join([]string{
		`{"type":"step_start","sessionID":"ses_123","part":{"type":"step-start"}}`,
		`{"type":"text","sessionID":"ses_123","part":{"type":"text","text":"all done"}}`,
		`{"type":"tool_use","sessionID":"ses_123","part":{"type":"tool","tool":"skill","state":{"status":"completed","input":{"id":"allowed-skill"}}}}`,
		`{"type":"step_finish","sessionID":"ses_123","part":{"reason":"stop","cost":0.25,"tokens":{"input":10,"output":20,"reasoning":3,"cache":{"read":1,"write":2}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(jsonlPath, []byte(events), 0o644); err != nil {
		t.Fatal(err)
	}
	runBody := strings.Join([]string{
		"if [ \"$1\" = \"run\" ]; then",
		"  : > " + shQuote(logPath),
		"  for a in \"$@\"; do printf '%s\\0' \"$a\" >> " + shQuote(logPath) + "; done",
		"  cat \"$OPENCODE_CONFIG\" > " + shQuote(profileCopy),
		"  pwd > " + shQuote(cwdPath),
		"  if [ -d .git ]; then printf yes > " + shQuote(markerPath) + "; fi",
		"  cat " + shQuote(jsonlPath),
		"  exit 0",
		"fi",
	}, "\n")
	bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
	adapter := New(Options{Binary: bin})
	res, err := adapter.Run(context.Background(), agent.Request{
		Prompt:     "fix the bug --not-a-flag",
		WorkingDir: workDir,
		Model:      "fake/model",
		Skills:     []agent.SkillRef{{ID: "allowed-skill", ContentHash: testDigest}},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if res.Status != agent.StatusCompleted || res.Error != nil {
		t.Fatalf("result = %+v", res)
	}
	if res.Adapter.ID != AdapterID || res.Adapter.Version != "2.6.7" {
		t.Fatalf("adapter identity = %+v", res.Adapter)
	}
	if res.RequestedModel != "fake/model" || res.ResolvedModel != "" {
		t.Fatalf("models = requested %q resolved %q", res.RequestedModel, res.ResolvedModel)
	}
	if res.SessionID != "ses_123" || res.FinalResponse != "all done" || res.FinalResponseTruncated {
		t.Fatalf("response fields = %+v", res)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("exit code = %v", res.ExitCode)
	}
	if res.Capabilities.ProfilePermissions || !res.Capabilities.StructuredJSONL {
		t.Fatalf("capabilities = %+v", res.Capabilities)
	}
	if res.Usage == nil || res.Usage.InputTokens != 10 || res.Usage.OutputTokens != 20 ||
		*res.Usage.ReasoningTokens != 3 || *res.Usage.CacheReadTokens != 1 ||
		*res.Usage.CacheWriteTokens != 2 || *res.Usage.TotalCostUSD != 0.25 {
		t.Fatalf("usage = %+v", res.Usage)
	}
	if len(res.Skills) != 1 || res.Skills[0].ID != "allowed-skill" || !res.Skills[0].Available ||
		res.Skills[0].Invocation != agent.InvocationInvoked || res.Skills[0].ContentHash != testDigest {
		t.Fatalf("skills = %+v", res.Skills)
	}
	if err := agent.ValidateResult(res); err != nil {
		t.Fatalf("adapter result invalid: %v", err)
	}

	rawArgs, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("argv log missing: %v", err)
	}
	parts := strings.Split(strings.TrimSuffix(string(rawArgs), "\x00"), "\x00")
	wantArgs := []string{"run", "--format", "json", "--agent", "apex-benchmark", "--standalone", "--model", "fake/model", "--", "fix the bug --not-a-flag"}
	if len(parts) != len(wantArgs) {
		t.Fatalf("argv = %q, want %q", parts, wantArgs)
	}
	for i := range wantArgs {
		if parts[i] != wantArgs[i] {
			t.Fatalf("argv[%d] = %q, want %q (argv=%q)", i, parts[i], wantArgs[i], parts)
		}
	}
	cwdData, err := os.ReadFile(cwdPath)
	if err != nil {
		t.Fatalf("cwd log missing: %v", err)
	}
	gotCwd, _ := filepath.EvalSymlinks(strings.TrimSpace(string(cwdData)))
	wantCwd, _ := filepath.EvalSymlinks(workDir)
	if gotCwd != wantCwd {
		t.Fatalf("adapter cwd = %q, want %q", gotCwd, wantCwd)
	}
	if _, err := os.Stat(markerPath); err != nil {
		t.Fatalf("project root marker was not present during run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("temporary .git marker was not cleaned up: %v", err)
	}
	profileData, err := os.ReadFile(profileCopy)
	if err != nil {
		t.Fatalf("profile copy missing: %v", err)
	}
	cfg := decodeProfile(t, profileData)
	if _, ok := cfg.Agents["apex-benchmark"]; !ok {
		t.Fatalf("per-run profile lacks agent: %+v", cfg.Agents)
	}
	if got := lastRuleEffect(cfg.Permissions, "skill", "allowed-skill"); got != "allow" {
		t.Fatalf("profile allowed skill effect = %q", got)
	}
}

func minimalCompletedEvents() string {
	return `{"type":"step_start","sessionID":"ses_min"}` + "\n" +
		`{"type":"text","part":{"type":"text","text":"ok"}}` + "\n"
}

func TestDetectRunFeaturesLayouts(t *testing.T) {
	for _, tc := range []struct {
		name string
		help string
		want runFeatures
	}{
		{name: "column layout", help: "  --format choice   Output format (choices: default, json)\n  --agent string    Agent to use\n  --model string    Model to use\n  --standalone      Run standalone", want: runFeatures{formatJSON: true, agent: true, model: true, standalone: true}},
		{name: "compact stderr layout", help: "Usage: opencode run [--format json] [--agent agent] [--standalone]", want: runFeatures{formatJSON: true, agent: true, standalone: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runFeatures{formatJSON: supportsFormatJSON(tc.help), agent: hasHelpFlag(tc.help, "--agent"), model: hasHelpFlag(tc.help, "--model"), standalone: hasHelpFlag(tc.help, "--standalone")}
			if got != tc.want {
				t.Fatalf("features = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAdapterFailsClosedWhenStandaloneIsUnsupported(t *testing.T) {
	workDir := t.TempDir()
	bin := writeScript(t, fakeScript("opencode v2.6.7", "Usage: opencode run --format json --model --agent", "exit 99"))
	res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: workDir})
	if err != nil || res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "unsupported_capability" {
		t.Fatalf("result = %+v err=%v", res, err)
	}
	if !strings.Contains(res.Error.Message, "--standalone") {
		t.Fatalf("error does not explain isolation requirement: %q", res.Error.Message)
	}
}

func TestAdapterAcceptsCustomAgentProfileName(t *testing.T) {
	workDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "argv.log")
	runBody := "if [ \"$1\" = \"run\" ]; then\n" +
		"  for a in \"$@\"; do printf '%s\\n' \"$a\" >> " + shQuote(logPath) + "; done\n" +
		"  printf '%s\\n' " + shQuote(minimalCompletedEvents()) + "\n" +
		"  exit 0\n" +
		"fi"
	bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
	res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: workDir, Agent: "custom-agent"})
	if err != nil || res.Status != agent.StatusCompleted {
		t.Fatalf("result = %+v err=%v", res, err)
	}
	data, _ := os.ReadFile(logPath)
	if !strings.Contains(string(data), "--agent\ncustom-agent") {
		t.Fatalf("custom agent profile not passed: %q", data)
	}
}

func TestAdapterMissingExecutable(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-opencode")
	res, err := New(Options{Binary: missing}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "adapter_unavailable" {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Error.Message, "not found") && !strings.Contains(res.Error.Message, "no such file") {
		t.Fatalf("missing executable message = %q", res.Error.Message)
	}
	if res.Adapter.Version != "unavailable" {
		t.Fatalf("adapter version = %q", res.Adapter.Version)
	}
	if err := agent.ValidateResult(res); err != nil {
		t.Fatalf("result invalid: %v", err)
	}
}

func TestAdapterChecksRequiredRunFeatures(t *testing.T) {
	cases := []struct {
		name  string
		help  string
		model string
	}{
		{name: "missing json format", help: "Usage: run --agent --model --standalone"},
		{name: "format without json choice", help: "Usage: run --format text --agent --model --standalone"},
		{name: "missing agent", help: "Usage: run --format json --model --standalone"},
		{name: "missing requested model", help: "Usage: run --format json --agent --standalone", model: "vendor/model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin := writeScript(t, fakeScript("opencode v2.6.7", tc.help, "exit 99"))
			res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{
				Prompt: "hi", WorkingDir: t.TempDir(), Model: tc.model,
			})
			if err != nil || res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "unsupported_capability" {
				t.Fatalf("result = %+v err=%v", res, err)
			}
		})
	}
}

func TestAdapterVersionGate(t *testing.T) {
	cases := map[string]struct {
		version string
		code    string
	}{
		"old major":     {"opencode v1.9.0", "unsupported_version"},
		"unverified v2": {"opencode v2.7.0", "unsupported_version"},
		"unrecognized":  {"nonsense", "unsupported_version"},
		"empty version": {"", "unsupported_version"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			bin := writeScript(t, fakeScript(tc.version, standardHelp, "exit 99"))
			res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != tc.code {
				t.Fatalf("result = %+v", res)
			}
		})
	}
	t.Run("version command fails", func(t *testing.T) {
		script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then printf 'broken\\n' >&2; exit 7; fi\nexit 99\n"
		bin := writeScript(t, script)
		res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil || res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "adapter_unavailable" {
			t.Fatalf("result = %+v err=%v", res, err)
		}
		if !strings.Contains(res.Error.Message, "version") {
			t.Fatalf("message = %q", res.Error.Message)
		}
	})
}

func TestAdapterMalformedAndEmptyJSONL(t *testing.T) {
	t.Run("malformed", func(t *testing.T) {
		runBody := "if [ \"$1\" = \"run\" ]; then printf '{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"partial\"}}\\nnot-json\\n'; exit 0; fi"
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "malformed_jsonl" {
			t.Fatalf("result = %+v", res)
		}
		if res.FinalResponse != "partial" {
			t.Fatalf("final response before malformed line = %q", res.FinalResponse)
		}
	})
	t.Run("empty output", func(t *testing.T) {
		runBody := "if [ \"$1\" = \"run\" ]; then exit 0; fi"
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil || res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "empty_output" {
			t.Fatalf("result = %+v err=%v", res, err)
		}
	})
}

func TestAdapterErrorEventAndExitClassification(t *testing.T) {
	t.Run("event provider not configured", func(t *testing.T) {
		runBody := "if [ \"$1\" = \"run\" ]; then printf '%s\\n' " + shQuote(`{"type":"error","error":{"message":"model not found"}}`) + "; exit 0; fi"
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil || res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "provider_not_configured" {
			t.Fatalf("result = %+v err=%v", res, err)
		}
	})
	t.Run("exit auth error", func(t *testing.T) {
		runBody := "if [ \"$1\" = \"run\" ]; then printf '401 Unauthorized: missing API key\\n' >&2; exit 3; fi"
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil || res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "provider_auth_error" {
			t.Fatalf("result = %+v err=%v", res, err)
		}
		if res.ExitCode == nil || *res.ExitCode != 3 {
			t.Fatalf("exit code = %v", res.ExitCode)
		}
	})
	t.Run("exit provider error", func(t *testing.T) {
		runBody := "if [ \"$1\" = \"run\" ]; then printf 'upstream 503 service unavailable\\n' >&2; exit 1; fi"
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil || res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "provider_error" {
			t.Fatalf("result = %+v err=%v", res, err)
		}
	})
}

func TestAdapterRedactsCredentialsFromResponseAndErrors(t *testing.T) {
	const secret = "plain-secret-value-999"
	t.Setenv("OPENAI_API_KEY", secret)

	t.Run("final response", func(t *testing.T) {
		event := `{"type":"text","part":{"type":"text","text":"token ` + secret + ` and Bearer abcdefgh123456"}}`
		runBody := "if [ \"$1\" = \"run\" ]; then printf '%s\\n' " + shQuote(event) + "; exit 0; fi"
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil || res.Status != agent.StatusCompleted {
			t.Fatalf("result = %+v err=%v", res, err)
		}
		if strings.Contains(res.FinalResponse, secret) || strings.Contains(res.FinalResponse, "abcdefgh123456") {
			t.Fatalf("credential leaked in final response: %q", res.FinalResponse)
		}
		if !strings.Contains(res.FinalResponse, "[redacted]") {
			t.Fatalf("missing redaction marker: %q", res.FinalResponse)
		}
	})
	t.Run("stderr error", func(t *testing.T) {
		runBody := "if [ \"$1\" = \"run\" ]; then printf 'failed using %s\\n' \"$OPENAI_API_KEY\" >&2; exit 2; fi"
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil || res.Status != agent.StatusFailed || res.Error == nil {
			t.Fatalf("result = %+v err=%v", res, err)
		}
		if strings.Contains(res.Error.Message, secret) || !strings.Contains(res.Error.Message, "[redacted]") {
			t.Fatalf("credential leaked in error: %q", res.Error.Message)
		}
	})
}

func TestAdapterOutputLimit(t *testing.T) {
	workDir := t.TempDir()
	probeDir := t.TempDir()
	jsonlPath := filepath.Join(probeDir, "big.jsonl")
	big := `{"type":"text","part":{"type":"text","text":"` + strings.Repeat("x", 200) + `"}}` + "\n"
	if err := os.WriteFile(jsonlPath, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	runBody := "if [ \"$1\" = \"run\" ]; then cat " + shQuote(jsonlPath) + "; exit 0; fi"
	bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
	res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: workDir, MaxOutputBytes: 64})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "output_limit_exceeded" {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Error.Message, "64") {
		t.Fatalf("output limit message = %q", res.Error.Message)
	}
}

func TestAdapterTimeoutAndCancellation(t *testing.T) {
	runBody := "if [ \"$1\" = \"run\" ]; then sleep 5; exit 0; fi"

	t.Run("timeout", func(t *testing.T) {
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		start := time.Now()
		res, err := New(Options{Binary: bin}).Run(ctx, agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 4*time.Second {
			t.Fatalf("timeout took too long: %v", elapsed)
		}
		if res.Status != agent.StatusTimedOut || res.Error == nil || res.Error.Code != "agent_timeout" {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			time.Sleep(400 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		res, err := New(Options{Binary: bin}).Run(ctx, agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 4*time.Second {
			t.Fatalf("cancellation took too long: %v", elapsed)
		}
		if res.Status != agent.StatusCancelled || res.Error == nil || res.Error.Code != "agent_cancelled" {
			t.Fatalf("result = %+v", res)
		}
	})
}

func TestAdapterRemovesPrivateEnvironmentAfterCancellation(t *testing.T) {
	requirePOSIXShell(t)
	homePath := filepath.Join(t.TempDir(), "child-home.txt")
	runBody := "if [ \"$1\" = \"run\" ]; then printf '%s\\n' \"$HOME\" > " + shQuote(homePath) + "; sleep 5; exit 0; fi"
	bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	res, err := New(Options{Binary: bin}).Run(ctx, agent.Request{Prompt: "hi", WorkingDir: t.TempDir()})
	if err != nil || res.Status != agent.StatusTimedOut {
		t.Fatalf("result = %+v err=%v", res, err)
	}
	home, err := os.ReadFile(homePath)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(strings.TrimSpace(string(home)))
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("private environment survived timeout: %v", err)
	}
}

func TestAdapterRefusesIsolationWhenProjectRootExists(t *testing.T) {
	for _, marker := range []string{".git", ".hg"} {
		t.Run(marker, func(t *testing.T) {
			workDir := t.TempDir()
			if err := os.Mkdir(filepath.Join(workDir, marker), 0o755); err != nil {
				t.Fatal(err)
			}
			logPath := filepath.Join(t.TempDir(), "run-called")
			runBody := "if [ \"$1\" = \"run\" ]; then printf yes > " + shQuote(logPath) + "; exit 0; fi"
			bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
			res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: workDir})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "isolation_unenforceable" {
				t.Fatalf("result = %+v", res)
			}
			if _, err := os.Stat(logPath); !os.IsNotExist(err) {
				t.Fatalf("run command executed despite unenforceable isolation: %v", err)
			}
		})
	}
}

func TestAdapterNoSkillsProfileDeniesAllSkillActions(t *testing.T) {
	workDir := t.TempDir()
	probeDir := t.TempDir()
	profileCopy := filepath.Join(probeDir, "profile.json")
	events := `{"type":"tool_use","part":{"tool":"skill","state":{"status":"completed","input":{"id":"ambient-skill"}}}}` + "\n" + minimalCompletedEvents()
	jsonlPath := filepath.Join(probeDir, "events.jsonl")
	if err := os.WriteFile(jsonlPath, []byte(events), 0o644); err != nil {
		t.Fatal(err)
	}
	runBody := "if [ \"$1\" = \"run\" ]; then cat \"$OPENCODE_CONFIG\" > " + shQuote(profileCopy) + "; cat " + shQuote(jsonlPath) + "; exit 0; fi"
	bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
	res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: workDir})
	if err != nil || res.Status != agent.StatusCompleted {
		t.Fatalf("result = %+v err=%v", res, err)
	}
	if len(res.Skills) != 0 {
		t.Fatalf("ambient skill invocation was reported: %+v", res.Skills)
	}
	data, err := os.ReadFile(profileCopy)
	if err != nil {
		t.Fatal(err)
	}
	cfg := decodeProfile(t, data)
	if got := lastRuleEffect(cfg.Permissions, "skill", "ambient-skill"); got != "deny" {
		t.Fatalf("ambient skill effect = %q, want deny", got)
	}
	if got := lastRuleEffect(cfg.Permissions, "read", ".opencode/skills/ambient-skill/SKILL.md"); got != "deny" {
		t.Fatalf("ambient skill read effect = %q, want deny", got)
	}
}

func TestBuildRunArgsFlagOrderAndPromptSeparator(t *testing.T) {
	got := buildRunArgs("profile", true, "m", "--weird prompt")
	want := []string{"run", "--format", "json", "--agent", "profile", "--standalone", "--model", "m", "--", "--weird prompt"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	got = buildRunArgs("profile", false, "", "p")
	want = []string{"run", "--format", "json", "--agent", "profile", "--", "p"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestAdapterValidatesRequest(t *testing.T) {
	adapter := New(Options{Binary: "opencode"})
	cases := map[string]agent.Request{
		"missing working dir": {Prompt: "hi"},
		"missing prompt":      {WorkingDir: t.TempDir()},
		"invalid model":       {Prompt: "hi", WorkingDir: t.TempDir(), Model: "bad\nmodel"},
		"invalid agent":       {Prompt: "hi", WorkingDir: t.TempDir(), Agent: "../evil"},
		"invalid skill":       {Prompt: "hi", WorkingDir: t.TempDir(), Skills: []agent.SkillRef{{ID: "Bad_Skill"}}},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			res, err := adapter.Run(context.Background(), req)
			if err != nil {
				t.Fatalf("Run returned error: %v", err)
			}
			if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "invalid_request" {
				t.Fatalf("result = %+v", res)
			}
		})
	}
	t.Run("symlinked working dir", func(t *testing.T) {
		requirePOSIXShell(t)
		realDir := t.TempDir()
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(realDir, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		res, err := adapter.Run(context.Background(), agent.Request{Prompt: "hi", WorkingDir: link})
		if err != nil || res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "invalid_working_directory" {
			t.Fatalf("result = %+v err=%v", res, err)
		}
	})
}

func TestQualifiedVersionParsing(t *testing.T) {
	valid := []string{"2.0.0", "2.6.7", "2.6.7-rc1", "2.6.7+build.5"}
	for _, v := range valid {
		major, ok := versionMajor(v)
		if !ok || major != 2 {
			t.Errorf("versionMajor(%q) = %d, %v", v, major, ok)
		}
	}
	invalid := []string{"", "2", "v2.6.7", "2.x.7", "2..7", "2.6.", "two.6.7"}
	for _, v := range invalid {
		if _, ok := versionMajor(v); ok {
			t.Errorf("versionMajor(%q) unexpectedly accepted", v)
		}
	}
}

func TestBaseEnvironmentIsPrivateAndCredentialAllowlisted(t *testing.T) {
	t.Setenv("HOME", "/host/home")
	t.Setenv("XDG_CONFIG_HOME", "/host/config")
	t.Setenv("XDG_DATA_HOME", "/host/data")
	t.Setenv("XDG_CACHE_HOME", "/host/cache")
	t.Setenv("XDG_STATE_HOME", "/host/state")
	t.Setenv("OPENCODE_CONFIG", "/host/config/opencode.json")
	t.Setenv("OPENCODE_CONFIG_DIR", "/host/config/opencode")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "{\\\"ambient\\\":true}")
	t.Setenv("OPENAI_API_KEY", "key-value")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "not-allowed")
	t.Setenv("APEX_TEST_UNRELATED", "nope")
	env := baseEnvironment("/private/profile.json")
	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"OPENAI_API_KEY=key-value", "OPENCODE_CONFIG=/private/profile.json",
		"OPENCODE_CONFIG_DIR=/private/config/opencode", "OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_MODELS_FETCH=true",
		"OPENCODE_DISABLE_CLAUDE_CODE=true", "OPENCODE_DISABLE_CLAUDE_CODE_SKILLS=true",
		"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/private/home", "USERPROFILE=/private/home",
		"XDG_CONFIG_HOME=/private/config/xdg", "XDG_DATA_HOME=/private/data/xdg",
		"XDG_CACHE_HOME=/private/cache/xdg", "XDG_STATE_HOME=/private/state/xdg",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("environment missing %q", want)
		}
	}
	for _, forbidden := range []string{"AWS_SECRET_ACCESS_KEY", "APEX_TEST_UNRELATED", "OPENCODE_CONFIG_CONTENT", "/host/home", "/host/config", "/host/data", "/host/cache", "/host/state"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("environment contains forbidden host value %q", forbidden)
		}
	}
	if !strings.HasPrefix(joined, "PATH=") {
		t.Errorf("PATH should be first: %q", env)
	}
}

func TestAdapterUsesAndRemovesPrivateHomeAndXDGEnvironment(t *testing.T) {
	requirePOSIXShell(t)
	t.Setenv("HOME", "/host/home")
	t.Setenv("XDG_CONFIG_HOME", "/host/config")
	t.Setenv("XDG_DATA_HOME", "/host/data")
	t.Setenv("XDG_CACHE_HOME", "/host/cache")
	t.Setenv("XDG_STATE_HOME", "/host/state")
	t.Setenv("OPENAI_API_KEY", "fake-provider-key")
	t.Setenv("OPENAI_BASE_URL", "https://user:pass@provider.invalid/?api_key=hosted-secret")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "{\\\"ambient\\\":true}")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "must-not-pass")
	capture := filepath.Join(t.TempDir(), "child-env.txt")
	workDir := t.TempDir()
	runBody := "if [ \"$1\" = \"run\" ]; then\n" +
		"  env > " + shQuote(capture) + "\n" +
		"  printf '%s\\n' '{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"ok\"}}'\n" +
		"  exit 0\n" +
		"fi"
	bin := writeScript(t, fakeScript("opencode v2.6.7", standardHelp, runBody))
	res, err := New(Options{Binary: bin}).Run(context.Background(), agent.Request{Prompt: "hello", WorkingDir: workDir})
	if err != nil || res.Status != agent.StatusCompleted {
		t.Fatalf("result = %+v err=%v", res, err)
	}
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	childEnv := string(data)
	for _, forbidden := range []string{"/host/home", "/host/config", "/host/data", "/host/cache", "/host/state", "AWS_SECRET_ACCESS_KEY", "OPENCODE_CONFIG_CONTENT"} {
		if strings.Contains(childEnv, forbidden) {
			t.Errorf("host value leaked to OpenCode child: %q", forbidden)
		}
	}
	if !strings.Contains(childEnv, "OPENAI_API_KEY=fake-provider-key") {
		t.Fatal("explicitly allowlisted provider credential was not passed")
	}
	var privateHome string
	for _, line := range strings.Split(childEnv, "\n") {
		if strings.HasPrefix(line, "HOME=") {
			privateHome = strings.TrimPrefix(line, "HOME=")
		}
	}
	if privateHome == "" || privateHome == "/host/home" {
		t.Fatalf("child HOME was not private: %q", privateHome)
	}
	if _, err := os.Lstat(filepath.Dir(privateHome)); !os.IsNotExist(err) {
		t.Fatalf("private environment root still exists after execution: %v", err)
	}
}

func TestRedactSecretValuesLongestFirst(t *testing.T) {
	env := []string{"OPENAI_API_KEY=abcd", "ANTHROPIC_API_KEY=abcdefgh"}
	got := redactSecretValues("value abcdefgh end", env)
	if strings.Contains(got, "abcd") || strings.Contains(got, "efgh") {
		t.Fatalf("secret leaked: %q", got)
	}
	if got != "value [redacted] end" {
		t.Fatalf("redacted = %q", got)
	}
}

func TestSanitizeFinalResponseRedactsCredentialBearingURLs(t *testing.T) {
	url := "https://user:pass@provider.invalid/v1?api_key=url-secret"
	got, truncated := sanitizeFinalResponse("provider returned "+url, false, []string{"OPENAI_BASE_URL=" + url})
	if truncated {
		t.Fatal("short response unexpectedly truncated")
	}
	for _, secret := range []string{"user:pass", "url-secret", url} {
		if strings.Contains(got, secret) {
			t.Fatalf("credential-bearing URL component leaked (%q): %s", secret, got)
		}
	}
}

func TestSanitizeFinalResponseBoundsLength(t *testing.T) {
	env := []string{"OPENAI_API_KEY=abcd"}
	got, truncated := sanitizeFinalResponse(strings.Repeat("abcd", agent.MaxFinalResponseBytes), false, env)
	if !truncated {
		t.Fatal("response should be marked truncated")
	}
	if len(got) > agent.MaxFinalResponseBytes {
		t.Fatalf("response length = %d", len(got))
	}
}
