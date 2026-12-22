// Package opencode implements the OpenCode CLI Agent Adapter.
//
// It invokes the installed OpenCode CLI with an argv array, a per-run Agent
// profile with explicit V2 permission rules, JSONL output parsing, bounded
// capture, and process-group termination on timeout or cancellation. It is not
// an operating-system sandbox.
package opencode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
)

// AdapterID is the stable provider-neutral identifier for this adapter.
const AdapterID = "opencode"

// VerifiedOpenCodeVersion is the only CLI release whose permission and
// discovery behavior has been probed for this adapter.
const VerifiedOpenCodeVersion = "2.6.7"

// DefaultAgentProfile is the per-run OpenCode Agent profile used unless the
// caller requests another validated profile name.
const DefaultAgentProfile = "apex-benchmark"

// MaxProfileBytes bounds the generated profile file.
const MaxProfileBytes = 1 << 20

// Options configures the OpenCode adapter.
type Options struct {
	// Binary is the opencode CLI path or bare executable name. When empty,
	// "opencode" is searched for.
	Binary string
}

// Adapter invokes an installed OpenCode CLI.
type Adapter struct {
	binary string
}

// New constructs an OpenCode adapter.
func New(opts Options) *Adapter {
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = "opencode"
	}
	return &Adapter{binary: bin}
}

// ID returns the stable adapter identifier.
func (a *Adapter) ID() string { return AdapterID }

// Capabilities returns the features this adapter implements.
func (a *Adapter) Capabilities() agent.Capabilities {
	return agent.Capabilities{
		PromptExecution:    true,
		WorkingDirectory:   true,
		ModelSelection:     true,
		AgentSelection:     true,
		Timeout:            true,
		Cancellation:       true,
		BoundedOutput:      true,
		SkillMounting:      true,
		SessionID:          true,
		UsageMetrics:       true,
		CostMetrics:        true,
		StructuredJSONL:    true,
		ProfilePermissions: false,
	}
}

// Run executes one prompt with OpenCode. Errors that are part of an execution
// outcome are returned in Result; the error return is reserved for an adapter
// implementation failure.
func (a *Adapter) Run(ctx context.Context, req agent.Request) (agent.Result, error) {
	started := time.Now().UTC()
	identity := agent.Identity{ID: AdapterID, Version: "unavailable"}
	res := agent.Result{
		SchemaVersion:  agent.SchemaVersion,
		Adapter:        identity,
		Capabilities:   a.Capabilities(),
		Status:         agent.StatusFailed,
		RequestedModel: req.Model,
		StartedAt:      started,
		CompletedAt:    started,
	}
	sanitize := func(s string) string { return agent.SanitizeErrorMessage(s) }
	fail := func(code, message string) (agent.Result, error) {
		res.Status = agent.StatusFailed
		res.Error = &agent.ErrorInfo{Code: code, Message: sanitize(message)}
		res.CompletedAt = time.Now().UTC()
		return res, nil
	}

	if strings.TrimSpace(req.WorkingDir) == "" {
		return fail("invalid_request", "working directory is required")
	}
	info, err := os.Lstat(req.WorkingDir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fail("invalid_working_directory", "working directory must be a real directory")
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return fail("invalid_request", "agent prompt is required")
	}
	if req.Model != "" && !validOptionalArgument(req.Model, agent.MaxModelBytes) {
		return fail("invalid_request", "invalid model argument")
	}
	profileName := req.Agent
	if profileName == "" {
		profileName = DefaultAgentProfile
	}
	if !validProfileName(profileName) {
		return fail("invalid_request", "invalid agent profile name")
	}
	allowedSkills := make([]string, 0, len(req.Skills))
	seenSkills := make(map[string]bool, len(req.Skills))
	for _, s := range req.Skills {
		if !validSkillID(s.ID) {
			return fail("invalid_request", "invalid skill id in request")
		}
		if seenSkills[s.ID] {
			return fail("invalid_request", "duplicate skill id in request")
		}
		seenSkills[s.ID] = true
		allowedSkills = append(allowedSkills, s.ID)
	}

	if err := verifyIsolationInputs(req.WorkingDir, allowedSkills); err != nil {
		return fail("isolation_unenforceable", err.Error())
	}
	profileDir, cleanupEnvironment, err := createPrivateEnvironmentRoot()
	if err != nil {
		return fail("isolation_unenforceable", err.Error())
	}
	defer cleanupEnvironment()
	profilePath := filepath.Join(profileDir, "opencode.json")
	profileData, err := buildProfile(profileName, allowedSkills)
	if err != nil {
		return fail("adapter_profile_error", err.Error())
	}
	if len(profileData) > MaxProfileBytes {
		return fail("adapter_profile_error", "generated profile exceeds its size bound")
	}
	if err := os.WriteFile(profilePath, profileData, 0o600); err != nil {
		return fail("adapter_profile_error", "cannot write per-run profile: "+err.Error())
	}

	bin, err := a.resolveBinary(req.WorkingDir)
	if err != nil {
		return fail("adapter_unavailable", err.Error())
	}
	env := baseEnvironment(profilePath)
	sanitize = func(s string) string { return sanitizeOutput(s, env) }
	cleanupRoot, err := createProjectRoot(req.WorkingDir)
	if err != nil {
		return fail("isolation_unenforceable", err.Error())
	}
	defer func() { _ = cleanupRoot() }()

	detected, versionErr := detectVersion(ctx, bin, req.WorkingDir, env)
	if versionErr != "" {
		if detected == "agent_timeout" {
			res.Status = agent.StatusTimedOut
			res.Error = &agent.ErrorInfo{Code: detected, Message: versionErr}
			res.CompletedAt = time.Now().UTC()
			return res, nil
		}
		if detected == "agent_cancelled" {
			res.Status = agent.StatusCancelled
			res.Error = &agent.ErrorInfo{Code: detected, Message: versionErr}
			res.CompletedAt = time.Now().UTC()
			return res, nil
		}
		return fail(detected, versionErr)
	}
	res.Adapter.Version = detected
	version := detected
	res.Capabilities = a.Capabilities()
	if version != VerifiedOpenCodeVersion {
		return fail("unsupported_version",
			fmt.Sprintf("OpenCode version %q is not verified; this adapter currently enforces the benchmark policy only with v%s", version, VerifiedOpenCodeVersion))
	}

	features, featureErr := detectRunFeatures(ctx, bin, req.WorkingDir, env)
	if ctx.Err() != nil {
		return contextFailure(res, ctx.Err())
	}
	if featureErr != nil {
		return fail("unsupported_capability", sanitize(featureErr.Error()))
	}
	if !features.formatJSON || !features.agent {
		return fail("unsupported_capability", "OpenCode run --help must advertise --format json and --agent")
	}
	if req.Model != "" && !features.model {
		return fail("unsupported_capability", "a model was requested but OpenCode run --help does not advertise --model")
	}
	if !features.standalone {
		return fail("unsupported_capability", "OpenCode run --help does not advertise --standalone; private environment isolation cannot be guaranteed without it")
	}

	// Flag order matches the invocation verified against OpenCode v2.6.7.
	args := buildRunArgs(profileName, features.standalone, req.Model, req.Prompt)

	maxOut := req.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = 1 << 20
	}
	if maxOut > 64<<20 {
		maxOut = 64 << 20
	}
	outcome := agent.RunProcess(ctx, agent.ProcessOptions{
		Path:      bin,
		Args:      args,
		Dir:       req.WorkingDir,
		Env:       env,
		MaxStdout: maxOut,
		MaxStderr: 64 << 10,
	})
	res.ExitCode = outcome.ExitCode
	if outcome.TimedOut {
		res.Status = agent.StatusTimedOut
		res.Error = &agent.ErrorInfo{Code: "agent_timeout", Message: "OpenCode execution timed out"}
		res.CompletedAt = time.Now().UTC()
		return res, nil
	}
	if outcome.Cancelled {
		res.Status = agent.StatusCancelled
		res.Error = &agent.ErrorInfo{Code: "agent_cancelled", Message: "OpenCode execution was cancelled"}
		res.CompletedAt = time.Now().UTC()
		return res, nil
	}
	if outcome.StartErr != nil {
		res.Error = &agent.ErrorInfo{Code: "adapter_unavailable", Message: sanitize(outcome.StartErr.Error())}
		res.CompletedAt = time.Now().UTC()
		return res, nil
	}

	parsed := parseJSONL(outcome.Stdout, req.Skills, sanitize)
	res.SessionID = parsed.sessionID
	res.FinalResponse, res.FinalResponseTruncated = sanitizeFinalResponse(parsed.finalResponse, parsed.finalResponseTruncated, env)
	res.Skills = parsed.skills
	if parsed.usageOK {
		res.Usage = parsed.usage
	}

	exitOK := outcome.ExitCode != nil && *outcome.ExitCode == 0
	switch {
	case outcome.StdoutTruncated:
		res.Error = &agent.ErrorInfo{Code: "output_limit_exceeded", Message: fmt.Sprintf("OpenCode stdout exceeded the %d byte output limit", maxOut)}
	case !exitOK:
		if parsed.eventError != "" {
			res.Error = &agent.ErrorInfo{Code: classifyMessage(parsed.eventError), Message: parsed.eventError}
			if strings.TrimSpace(outcome.Stderr) != "" {
				res.Error.Message = sanitize(res.Error.Message + " (" + strings.TrimSpace(outcome.Stderr) + ")")
			}
		} else if strings.TrimSpace(outcome.Stderr) != "" || outcome.WaitErr != nil {
			code, msg := classifyFailure(outcome.Stderr, outcome.WaitErr, outcome.ExitCode, sanitize)
			res.Error = &agent.ErrorInfo{Code: code, Message: msg}
		} else if parsed.parseErr != nil {
			res.Error = &agent.ErrorInfo{Code: "malformed_jsonl", Message: sanitize(parsed.parseErr.Error())}
		} else if parsed.eventCount == 0 {
			res.Error = &agent.ErrorInfo{Code: "empty_output", Message: "OpenCode produced no JSONL events"}
		} else {
			res.Error = &agent.ErrorInfo{Code: "opencode_failed", Message: "OpenCode exited without a diagnostic"}
		}
	case parsed.parseErr != nil:
		res.Error = &agent.ErrorInfo{Code: "malformed_jsonl", Message: sanitize(parsed.parseErr.Error())}
	case parsed.eventError != "":
		res.Error = &agent.ErrorInfo{Code: classifyMessage(parsed.eventError), Message: parsed.eventError}
	case parsed.eventCount == 0:
		res.Error = &agent.ErrorInfo{Code: "empty_output", Message: "OpenCode produced no JSONL events"}
	default:
		res.Status = agent.StatusCompleted
		res.Error = nil
	}
	if res.Error != nil {
		res.Status = agent.StatusFailed
	}
	res.CompletedAt = time.Now().UTC()
	return res, nil
}

// buildRunArgs constructs the OpenCode argv. The prompt is always the final
// argument after "--" and is never interpreted as a flag.
func buildRunArgs(profileName string, standalone bool, model, prompt string) []string {
	// Flag order matches the invocation verified against OpenCode v2.6.7.
	args := []string{"run", "--format", "json", "--agent", profileName}
	if standalone {
		args = append(args, "--standalone")
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	return append(args, "--", prompt)
}

func sanitizeFinalResponse(s string, alreadyTruncated bool, env []string) (string, bool) {
	s = agent.RedactSecrets(redactSecretValues(s, env))
	if len(s) > agent.MaxFinalResponseBytes {
		s = s[:agent.MaxFinalResponseBytes]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		alreadyTruncated = true
	}
	return s, alreadyTruncated
}

func contextFailure(res agent.Result, err error) (agent.Result, error) {
	if errors.Is(err, context.DeadlineExceeded) {
		res.Status = agent.StatusTimedOut
		res.Error = &agent.ErrorInfo{Code: "agent_timeout", Message: "OpenCode execution timed out"}
	} else {
		res.Status = agent.StatusCancelled
		res.Error = &agent.ErrorInfo{Code: "agent_cancelled", Message: "OpenCode execution was cancelled"}
	}
	res.CompletedAt = time.Now().UTC()
	return res, nil
}

func (a *Adapter) resolveBinary(workDir string) (string, error) {
	bin := a.binary
	if strings.TrimSpace(bin) == "" {
		return "", errors.New("opencode executable is not configured")
	}
	if strings.ContainsRune(bin, 0) {
		return "", errors.New("opencode executable contains an invalid character")
	}
	if filepath.IsAbs(bin) {
		if _, err := exec.LookPath(bin); err != nil {
			return "", fmt.Errorf("opencode executable %q was not found or is not executable", bin)
		}
		return bin, nil
	}
	if strings.ContainsAny(bin, `/\`) {
		abs, err := filepath.Abs(bin)
		if err != nil {
			return "", fmt.Errorf("cannot resolve opencode executable: %w", err)
		}
		if _, err := exec.LookPath(abs); err != nil {
			return "", fmt.Errorf("opencode executable %q was not found or is not executable", bin)
		}
		return abs, nil
	}
	if path, err := exec.LookPath(bin); err == nil {
		return path, nil
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidate := filepath.Join(home, ".opencode", "bin", bin)
		if runtime.GOOS == "windows" {
			candidate += ".exe"
		}
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("opencode executable %q was not found; install OpenCode or pass --opencode-bin", bin)
}

func detectVersion(ctx context.Context, bin, workDir string, env []string) (string, string) {
	vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := agent.RunProcess(vctx, agent.ProcessOptions{
		Path: bin, Args: []string{"--version"}, Dir: workDir, Env: env,
		MaxStdout: 64 << 10, MaxStderr: 64 << 10,
	})
	if out.TimedOut {
		return "agent_timeout", "OpenCode version detection timed out"
	}
	if out.Cancelled {
		return "agent_cancelled", "OpenCode version detection was cancelled"
	}
	if out.StartErr != nil {
		return "adapter_unavailable", "cannot execute OpenCode: " + out.StartErr.Error()
	}
	if out.ExitCode == nil || *out.ExitCode != 0 {
		msg := strings.TrimSpace(out.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(out.Stdout)
		}
		return "adapter_unavailable", "OpenCode --version failed: " + msg
	}
	line := firstNonEmptyLine(out.Stdout)
	version := ""
	for _, field := range strings.Fields(line) {
		candidate := strings.TrimPrefix(strings.TrimSpace(field), "v")
		candidate = strings.TrimSuffix(candidate, ",")
		if _, ok := versionMajor(candidate); ok {
			version = candidate
			break
		}
	}
	if version == "" {
		if strings.TrimSpace(line) == "" {
			return "unsupported_version", "OpenCode --version produced no version"
		}
		return "unsupported_version", "OpenCode reported an unrecognized version: " + line
	}
	if len(version) > agent.MaxIdentityBytes {
		return "unsupported_version", "OpenCode version string is too long"
	}
	return version, ""
}

type runFeatures struct {
	formatJSON bool
	agent      bool
	model      bool
	standalone bool
}

func detectRunFeatures(ctx context.Context, bin, workDir string, env []string) (runFeatures, error) {
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := agent.RunProcess(hctx, agent.ProcessOptions{
		Path: bin, Args: []string{"run", "--help"}, Dir: workDir, Env: env,
		MaxStdout: 128 << 10, MaxStderr: 64 << 10,
	})
	if out.TimedOut {
		return runFeatures{}, errors.New("OpenCode run --help feature detection timed out")
	}
	if out.Cancelled {
		return runFeatures{}, errors.New("OpenCode run --help feature detection was cancelled")
	}
	if out.StartErr != nil {
		return runFeatures{}, fmt.Errorf("cannot inspect OpenCode run capabilities: %w", out.StartErr)
	}
	if out.ExitCode == nil || *out.ExitCode != 0 {
		message := strings.TrimSpace(out.Stderr)
		if message == "" {
			message = strings.TrimSpace(out.Stdout)
		}
		return runFeatures{}, fmt.Errorf("OpenCode run --help failed: %s", message)
	}
	help := out.Stdout
	if help != "" && out.Stderr != "" {
		help += "\n"
	}
	help += out.Stderr
	return runFeatures{
		formatJSON: supportsFormatJSON(help),
		agent:      hasHelpFlag(help, "--agent"),
		model:      hasHelpFlag(help, "--model"),
		standalone: hasHelpFlag(help, "--standalone"),
	}, nil
}

func supportsFormatJSON(help string) bool {
	for _, line := range strings.Split(help, "\n") {
		if !hasHelpFlag(line, "--format") {
			continue
		}
		for _, field := range strings.Fields(line) {
			if strings.Trim(field, " ,:;()[]") == "json" {
				return true
			}
		}
	}
	return false
}

func hasHelpFlag(help, flag string) bool {
	for _, field := range strings.Fields(help) {
		field = strings.Trim(field, " ,:;()[]")
		if field == flag {
			return true
		}
	}
	return false
}

func versionMajor(version string) (int, bool) {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return 0, false
	}
	if !allDigits(parts[0]) || !allDigits(parts[1]) {
		return 0, false
	}
	if len(parts) == 3 {
		// Accept a pre-release/build suffix on the patch component.
		patch := parts[2]
		if i := strings.IndexAny(patch, "-+"); i >= 0 {
			patch = patch[:i]
		}
		if !allDigits(patch) {
			return 0, false
		}
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, false
	}
	return major, true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line != "" {
			return line
		}
	}
	return ""
}

func validProfileName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
		if i == 0 && (r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func validSkillID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			continue
		}
		if r == '-' && i > 0 && i < len(id)-1 {
			continue
		}
		return false
	}
	return !strings.Contains(id, "--") && id[0] != '-' && id[len(id)-1] != '-'
}

func validOptionalArgument(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// createProjectRoot creates a temporary minimal valid .git directory so
// OpenCode resolves the project root to the submission directory. All writes
// are explicit files inside a new directory; cleanup removes only the marker
// created here.
func createProjectRoot(workDir string) (func() error, error) {
	for _, name := range []string{".git", ".hg"} {
		if _, err := os.Lstat(filepath.Join(workDir, name)); err == nil {
			return nil, fmt.Errorf("submission already contains %s, so a private project root cannot be created without modifying it", name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("cannot inspect submission for %s: %w", name, err)
		}
	}
	gitDir := filepath.Join(workDir, ".git")
	if err := os.Mkdir(gitDir, 0o700); err != nil {
		return nil, fmt.Errorf("cannot create internal project marker: %w", err)
	}
	cleanup := func() error { return os.RemoveAll(gitDir) }
	fail := func(err error) (func() error, error) {
		_ = cleanup()
		return nil, err
	}
	for _, dir := range []string{"objects", "refs", "refs/heads"} {
		if err := os.Mkdir(filepath.Join(gitDir, filepath.FromSlash(dir)), 0o700); err != nil {
			return fail(fmt.Errorf("cannot create internal project marker: %w", err))
		}
	}
	files := map[string]string{
		"HEAD":                    "ref: refs/heads/main\n",
		"config":                  "[core]\n\trepositoryformatversion = 0\n\tfilemode = true\n\tbare = false\n",
		"apex-benchmark-internal": "temporary APEX-SkillBench project root marker\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(gitDir, name), []byte(content), 0o600); err != nil {
			return fail(fmt.Errorf("cannot write internal project marker: %w", err))
		}
	}
	return cleanup, nil
}

func classifyFailure(stderr string, waitErr error, exitCode *int, sanitize func(string) string) (string, string) {
	msg := strings.TrimSpace(stderr)
	if msg == "" && waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			msg = exitErr.Error()
		} else {
			msg = waitErr.Error()
		}
	}
	if msg == "" {
		msg = "OpenCode exited without a diagnostic"
	}
	if exitCode != nil {
		msg = fmt.Sprintf("OpenCode exited with code %d: %s", *exitCode, msg)
	}
	if sanitize == nil {
		sanitize = agent.SanitizeErrorMessage
	}
	return classifyMessage(msg), sanitize(msg)
}

// sanitizeOutput removes exact values of allowlisted credential environment
// variables and then applies the provider-neutral pattern-based sanitizer.
func sanitizeOutput(s string, env []string) string {
	return agent.SanitizeErrorMessage(redactSecretValues(s, env))
}

func redactSecretValues(s string, env []string) string {
	var values []string
	for _, entry := range env {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToUpper(entry[:eq])
		if !strings.Contains(key, "API_KEY") && !strings.Contains(key, "TOKEN") &&
			!strings.Contains(key, "SECRET") && !strings.Contains(key, "PASSWORD") &&
			!strings.Contains(key, "BASE_URL") && !strings.Contains(key, "ENDPOINT") && !strings.Contains(key, "_HOST") {
			continue
		}
		value := entry[eq+1:]
		if value == "" {
			continue
		}
		values = append(values, value)
	}
	// Replace longer values first so a shorter credential that happens to be a
	// substring does not leave part of a longer secret behind.
	sort.SliceStable(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, value := range values {
		s = strings.ReplaceAll(s, value, "[redacted]")
	}
	return s
}

func classifyMessage(message string) string {
	lower := strings.ToLower(message)
	authHints := []string{"unauthorized", "authentication", "authorization", "invalid api key", "missing api key", "api key", "credential", "not logged in", "login required", "401", "403"}
	for _, hint := range authHints {
		if strings.Contains(lower, hint) {
			return "provider_auth_error"
		}
	}
	configHints := []string{"no provider", "provider not found", "missing provider", "provider is not configured", "not configured", "no models", "model not found", "unknown model", "no such model", "model is required", "no model selected"}
	for _, hint := range configHints {
		if strings.Contains(lower, hint) {
			return "provider_not_configured"
		}
	}
	providerHints := []string{"provider", "unsupported model", "rate limit", "quota", "429", "connection", "network", "econn", "enotfound", "upstream", "service unavailable", "502", "503", "504", "timed out"}
	for _, hint := range providerHints {
		if strings.Contains(lower, hint) {
			return "provider_error"
		}
	}
	return "opencode_failed"
}
