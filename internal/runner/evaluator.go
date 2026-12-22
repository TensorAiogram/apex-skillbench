package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

var (
	errPathMissing = errors.New("path does not exist")
	errPathSymlink = errors.New("path contains a symbolic link")
	errPathUnsafe  = errors.New("unsafe workspace path")
)

// CheckOptions configures one run of EvaluateChecks.
type CheckOptions struct {
	// AllowCommands must be true for command checks to execute. When any check
	// is a command and this is false, EvaluateChecks executes nothing and
	// returns ErrCommandsUnauthorized.
	AllowCommands bool
	// MaxOutputBytes bounds captured stdout and stderr independently. Values
	// <= 0 use DefaultMaxOutputBytes; values above MaxOutputBytesLimit are
	// clamped to that limit.
	MaxOutputBytes int64
	// StopOnFailure skips remaining checks after the first non-passed result.
	// The default (false) continues through all checks deterministically.
	StopOnFailure bool
	// OnResult, when set, is called after each check completes.
	OnResult func(CheckResult) error
}

// EvaluateChecks evaluates checks in order against workspaceDir. It uses an
// explicit continue-on-failure policy unless StopOnFailure is set. Command
// checks require opts.AllowCommands. Individual check failures, timeouts and
// execution errors are returned as structured CheckResults; the returned error
// is reserved for authorization refusal, invalid workspace roots, or OnResult
// failures.
func EvaluateChecks(ctx context.Context, workspaceDir string, checks []benchmark.Check, opts CheckOptions) ([]CheckResult, error) {
	if opts.MaxOutputBytes <= 0 {
		opts.MaxOutputBytes = DefaultMaxOutputBytes
	}
	if opts.MaxOutputBytes > MaxOutputBytesLimit {
		opts.MaxOutputBytes = MaxOutputBytesLimit
	}
	if !opts.AllowCommands {
		for _, c := range checks {
			if c.Type == benchmark.CheckCommand {
				return nil, fmt.Errorf("%w: task contains command checks; pass --allow-commands to authorize local command execution", ErrCommandsUnauthorized)
			}
		}
	}
	info, err := os.Lstat(workspaceDir)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot access workspace root: %v", ErrRunInvalid, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("%w: workspace root must be a real directory", ErrRunInvalid)
	}

	results := make([]CheckResult, 0, len(checks))
	stopped := false
	for i, c := range checks {
		id := checkID(c, i)
		if stopped || ctx.Err() != nil {
			message := "not run: stop_on_failure policy"
			if !stopped {
				message = skippedReason(ctx)
			}
			res := CheckResult{ID: id, Name: c.Name, Type: c.Type, Status: CheckSkipped, Message: message}
			results = append(results, res)
			if opts.OnResult != nil {
				if err := opts.OnResult(res); err != nil {
					return results, err
				}
			}
			continue
		}
		start := time.Now()
		res := evaluateCheck(ctx, workspaceDir, c, id, opts.MaxOutputBytes)
		res.DurationMS = time.Since(start).Milliseconds()
		results = append(results, res)
		if opts.OnResult != nil {
			if err := opts.OnResult(res); err != nil {
				return results, err
			}
		}
		if opts.StopOnFailure && res.Status != CheckPassed {
			stopped = true
		}
	}
	return results, nil
}

func checkID(c benchmark.Check, index int) string {
	if strings.TrimSpace(c.Name) != "" {
		return c.Name
	}
	return fmt.Sprintf("check-%d", index+1)
}

func skippedReason(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "not run: evaluation timed out"
	}
	return "not run: evaluation cancelled"
}

func evaluateCheck(ctx context.Context, workspaceDir string, c benchmark.Check, id string, maxOutput int64) CheckResult {
	res := CheckResult{ID: id, Name: c.Name, Type: c.Type}
	if err := ValidateCheckDefinition(c); err != nil {
		res.Status = CheckError
		res.Error = "invalid check specification: " + err.Error()
		return res
	}
	switch c.Type {
	case benchmark.CheckCommand:
		evalCommandCheck(ctx, workspaceDir, c, &res, maxOutput)
	case benchmark.CheckFileExists:
		evalFileExists(workspaceDir, c, &res)
	case benchmark.CheckFileContains:
		evalFileContains(workspaceDir, c, &res)
	case benchmark.CheckJSONEquals:
		evalJSONEquals(workspaceDir, c, &res)
	default:
		res.Status = CheckError
		res.Error = fmt.Sprintf("unsupported check type %q", c.Type)
	}
	return res
}

// resolveWorkspacePath joins rel under root after checking benchmark path
// syntax, and rejects symlinks in every existing path component. It never
// follows a symlink.
func resolveWorkspacePath(root, rel string) (string, error) {
	if !benchmark.IsSafeRelativePath(rel) {
		return "", fmt.Errorf("%w: %q is not a safe relative path", errPathUnsafe, rel)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("%w: cannot resolve workspace root", errPathUnsafe)
	}
	parts := strings.Split(rel, "/")
	cur := absRoot
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		withinRel, relErr := filepath.Rel(absRoot, cur)
		if relErr != nil || withinRel == ".." || strings.HasPrefix(withinRel, ".."+string(filepath.Separator)) || filepath.IsAbs(withinRel) {
			return "", fmt.Errorf("%w: %q escapes the workspace", errPathUnsafe, rel)
		}
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", fmt.Errorf("%w: %q", errPathMissing, rel)
			}
			return "", fmt.Errorf("cannot inspect %q: %v", rel, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: %q", errPathSymlink, rel)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", fmt.Errorf("%w: %q", errPathMissing, rel)
		}
	}
	return cur, nil
}

func evalFileExists(workspaceDir string, c benchmark.Check, res *CheckResult) {
	target, err := resolveWorkspacePath(workspaceDir, c.Path)
	if err != nil {
		if errors.Is(err, errPathMissing) {
			res.Status = CheckFailed
			res.Message = "path does not exist: " + c.Path
			return
		}
		res.Status = CheckError
		res.Error = err.Error()
		return
	}
	info, err := os.Lstat(target)
	if err != nil {
		res.Status = CheckFailed
		res.Message = "path does not exist: " + c.Path
		return
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		res.Status = CheckError
		res.Error = fmt.Sprintf("path %q is a symbolic link; symlinks are not followed", c.Path)
		return
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		res.Status = CheckError
		res.Error = fmt.Sprintf("path %q is a special file", c.Path)
		return
	}
	res.Status = CheckPassed
}

func readCheckFile(workspaceDir string, c benchmark.Check, res *CheckResult) (string, bool) {
	target, err := resolveWorkspacePath(workspaceDir, c.Path)
	if err != nil {
		if errors.Is(err, errPathMissing) {
			res.Status = CheckFailed
			res.Message = "file does not exist: " + c.Path
			return "", false
		}
		res.Status = CheckError
		res.Error = err.Error()
		return "", false
	}
	info, err := os.Lstat(target)
	if err != nil {
		res.Status = CheckFailed
		res.Message = "file does not exist: " + c.Path
		return "", false
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		res.Status = CheckError
		res.Error = fmt.Sprintf("path %q is a symbolic link; symlinks are not followed", c.Path)
		return "", false
	}
	if info.IsDir() {
		res.Status = CheckFailed
		res.Message = fmt.Sprintf("path %q is a directory, not a regular file", c.Path)
		return "", false
	}
	if !info.Mode().IsRegular() {
		res.Status = CheckError
		res.Error = fmt.Sprintf("path %q is a special file", c.Path)
		return "", false
	}
	if info.Size() > MaxCheckFileBytes {
		res.Status = CheckError
		res.Error = fmt.Sprintf("file %q is %d bytes; the check read limit is %d bytes", c.Path, info.Size(), MaxCheckFileBytes)
		return "", false
	}
	data, err := readRegularFileBounded(target, MaxCheckFileBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			res.Status = CheckFailed
			res.Message = "file does not exist: " + c.Path
			return "", false
		}
		res.Status = CheckError
		res.Error = fmt.Sprintf("cannot read %q: %v", c.Path, err)
		return "", false
	}
	return string(data), true
}

func evalFileContains(workspaceDir string, c benchmark.Check, res *CheckResult) {
	content, ok := readCheckFile(workspaceDir, c, res)
	if !ok {
		return
	}
	if strings.Contains(content, c.Text) {
		res.Status = CheckPassed
		return
	}
	res.Status = CheckFailed
	res.Message = fmt.Sprintf("file %q does not contain the expected text", c.Path)
}

func evalJSONEquals(workspaceDir string, c benchmark.Check, res *CheckResult) {
	content, ok := readCheckFile(workspaceDir, c, res)
	if !ok {
		return
	}
	value, err := parseJSON([]byte(content))
	if err != nil {
		res.Status = CheckFailed
		res.Message = fmt.Sprintf("file %q is not valid JSON: %v", c.Path, err)
		return
	}
	target, err := resolvePointer(value, c.Pointer)
	if err != nil {
		res.Status = CheckFailed
		res.Message = err.Error()
		return
	}
	actual, isString := target.(string)
	if !isString {
		res.Status = CheckFailed
		res.Message = fmt.Sprintf("value at %q is not a string", c.Pointer)
		return
	}
	if actual != c.Value {
		res.Status = CheckFailed
		res.Message = fmt.Sprintf("value at %q is %q, expected %q", c.Pointer, actual, c.Value)
		return
	}
	res.Status = CheckPassed
}

func parseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after JSON value")
	}
	return v, nil
}

// resolvePointer evaluates an RFC 6901 JSON Pointer against a decoded JSON
// value. Each reference token is decoded in one left-to-right pass, where ~1
// becomes '/' and ~0 becomes '~'. Any other '~' escape or a trailing '~' is
// rejected as an invalid pointer.
func resolvePointer(root any, pointer string) (any, error) {
	if !strings.HasPrefix(pointer, "/") {
		return nil, fmt.Errorf("invalid JSON pointer %q", pointer)
	}
	cur := root
	for _, raw := range strings.Split(pointer[1:], "/") {
		token, err := decodePointerToken(raw, pointer)
		if err != nil {
			return nil, err
		}
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[token]
			if !ok {
				return nil, fmt.Errorf("pointer %q does not exist", pointer)
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(token)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, fmt.Errorf("pointer %q does not exist", pointer)
			}
			cur = node[idx]
		default:
			return nil, fmt.Errorf("pointer %q does not exist", pointer)
		}
	}
	return cur, nil
}

// decodePointerToken decodes one RFC 6901 reference token. Escapes are
// decoded in a single pass so "~01" becomes "~1", not "/".
func decodePointerToken(raw, pointer string) (string, error) {
	if !strings.ContainsRune(raw, '~') {
		return raw, nil
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '~' {
			b.WriteByte(raw[i])
			continue
		}
		if i+1 >= len(raw) {
			return "", fmt.Errorf("invalid JSON pointer %q: trailing '~' in token %q", pointer, raw)
		}
		switch raw[i+1] {
		case '0':
			b.WriteByte('~')
		case '1':
			b.WriteByte('/')
		default:
			return "", fmt.Errorf("invalid JSON pointer %q: unsupported escape %q in token %q", pointer, raw[i:i+2], raw)
		}
		i++
	}
	return b.String(), nil
}

func evalCommandCheck(ctx context.Context, workspaceDir string, c benchmark.Check, res *CheckResult, maxOutput int64) {
	if len(c.Argv) == 0 || c.Argv[0] == "" {
		res.Status = CheckError
		res.Error = "command check requires a non-empty argv"
		return
	}
	exe, err := resolveExecutable(workspaceDir, c.Argv[0])
	if err != nil {
		res.Status = CheckError
		res.Error = "cannot execute command: " + err.Error()
		return
	}
	stdout := newLimitedBuffer(maxOutput)
	stderr := newLimitedBuffer(maxOutput)

	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining > 0 {
			res.TimeoutMS = remaining.Milliseconds()
			if res.TimeoutMS == 0 {
				res.TimeoutMS = 1
			}
		}
	}

	cmd := exec.CommandContext(ctx, exe, c.Argv[1:]...)
	cmd.Dir = workspaceDir
	cmd.Env = minimalEnvironment()
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	configureCommandProcessGroup(cmd)
	cmd.Cancel = func() error { return terminateCommandProcessTree(cmd) }
	cmd.WaitDelay = 2 * time.Second

	runErr := cmd.Run()

	res.Stdout = stdout.String()
	res.Stderr = stderr.String()
	res.StdoutTruncated = stdout.Truncated()
	res.StderrTruncated = stderr.Truncated()

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.Status = CheckTimedOut
		res.ExitCode = nil
		res.Message = fmt.Sprintf("command timed out after %d ms", res.TimeoutMS)
		return
	}
	if ctx.Err() != nil {
		res.Status = CheckError
		res.ExitCode = nil
		res.Error = "command execution cancelled: " + ctx.Err().Error()
		return
	}

	if runErr == nil {
		code := 0
		res.ExitCode = &code
	} else {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			code := exitErr.ExitCode()
			if code < 0 {
				res.Status = CheckError
				res.Error = "command terminated without an exit code (for example by a signal)"
				return
			}
			res.ExitCode = &code
		} else {
			res.Status = CheckError
			res.Error = "cannot execute command: " + runErr.Error()
			return
		}
	}

	expected := c.ExpectExitCode
	if res.ExitCode == nil || *res.ExitCode != expected {
		res.Status = CheckFailed
		got := "none"
		if res.ExitCode != nil {
			got = strconv.Itoa(*res.ExitCode)
		}
		res.Message = fmt.Sprintf("exit code %s, expected %d", got, expected)
		return
	}
	if c.ExpectStdoutContains != "" && !strings.Contains(res.Stdout, c.ExpectStdoutContains) {
		res.Status = CheckFailed
		res.Message = fmt.Sprintf("stdout does not contain %q", c.ExpectStdoutContains)
		return
	}
	res.Status = CheckPassed
}

// minimalEnvironment returns a small allowlisted environment. PATH is set to
// the fixed trusted search path rather than inherited from the parent. HOME,
// API keys, cloud credentials, and other parent variables are never passed.
func minimalEnvironment() []string {
	env := []string{"PATH=" + trustedSearchPath()}
	if runtime.GOOS == "windows" {
		for _, key := range []string{"SystemRoot", "SystemDrive", "ComSpec", "PATHEXT"} {
			if v, ok := os.LookupEnv(key); ok {
				env = append(env, key+"="+v)
			}
		}
	}
	return env
}

// limitedBuffer keeps at most limit bytes and silently discards the rest while
// reporting successful writes so a child process is drained and never blocks.
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int64
	truncated bool
}

func newLimitedBuffer(limit int64) *limitedBuffer {
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if b.limit <= 0 {
		if n > 0 {
			b.truncated = true
		}
		return n, nil
	}
	remaining := b.limit - int64(b.buf.Len())
	if remaining <= 0 {
		if n > 0 {
			b.truncated = true
		}
		return n, nil
	}
	if int64(n) <= remaining {
		_, _ = b.buf.Write(p)
		return n, nil
	}
	_, _ = b.buf.Write(p[:remaining])
	b.truncated = true
	return n, nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *limitedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
