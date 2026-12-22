package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

// TestHelperProcess is invoked by evaluation tests as a controlled local
// subprocess via the test binary itself. It does nothing during a normal test
// run (no "--" marker).
func TestHelperProcess(t *testing.T) {
	marker := -1
	for i, a := range os.Args {
		if a == "--" {
			marker = i
			break
		}
	}
	if marker < 0 || marker+1 >= len(os.Args) {
		return
	}
	mode := os.Args[marker+1]
	args := os.Args[marker+2:]
	switch mode {
	case "exit":
		code, _ := strconv.Atoi(args[0])
		os.Exit(code)
	case "stdout":
		fmt.Fprint(os.Stdout, args[0])
		os.Exit(0)
	case "stderr":
		fmt.Fprint(os.Stderr, args[0])
		os.Exit(0)
	case "repeat":
		n, _ := strconv.Atoi(args[1])
		fmt.Fprint(os.Stdout, strings.Repeat(args[0], n))
		os.Exit(0)
	case "repeaterr":
		n, _ := strconv.Atoi(args[1])
		fmt.Fprint(os.Stderr, strings.Repeat(args[0], n))
		os.Exit(0)
	case "both":
		fmt.Fprint(os.Stdout, args[0])
		fmt.Fprint(os.Stderr, args[1])
		os.Exit(0)
	case "sleep":
		ms, _ := strconv.Atoi(args[0])
		time.Sleep(time.Duration(ms) * time.Millisecond)
		os.Exit(0)
	case "envdump":
		for _, kv := range os.Environ() {
			fmt.Println(kv)
		}
		os.Exit(0)
	case "pwd":
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Fprint(os.Stdout, wd)
		os.Exit(0)
	case "printargs":
		for _, a := range args {
			fmt.Printf("[%s]", a)
		}
		os.Exit(0)
	case "write":
		if err := os.WriteFile(args[0], []byte(args[1]), 0o644); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	case "waitfile":
		if err := os.WriteFile(args[0], []byte("started"), 0o644); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(args[1]); err == nil {
				os.Exit(0)
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.Exit(2)
	case "spawnchild":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		child := exec.Command(exe, "-test.run=TestHelperProcess", "--", "childsleep", filepath.Join(args[0], "child.pid"))
		if err := child.Start(); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		if err := os.WriteFile(filepath.Join(args[0], "parent.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		_ = child.Wait()
		os.Exit(0)
	case "childsleep":
		if err := os.WriteFile(args[0], []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "lockhold":
		lock, err := acquireRunLock(args[0])
		if err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		if err := os.WriteFile(args[1], []byte("ready"), 0o644); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		time.Sleep(30 * time.Second)
		_ = lock.Release()
		os.Exit(0)
	default:
		fmt.Fprintln(os.Stderr, "unknown helper mode", mode)
		os.Exit(2)
	}
}

func helperArgv(t *testing.T, args ...string) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	out := []string{exe, "-test.run=TestHelperProcess", "--"}
	return append(out, args...)
}

func cmdCheck(name string, argv ...string) benchmark.Check {
	return benchmark.Check{Name: name, Type: benchmark.CheckCommand, Argv: argv}
}

func mustEvaluate(t *testing.T, ctx context.Context, root string, checks []benchmark.Check, opts CheckOptions) []CheckResult {
	t.Helper()
	results, err := EvaluateChecks(ctx, root, checks, opts)
	if err != nil {
		t.Fatalf("EvaluateChecks: %v", err)
	}
	return results
}

func TestCommandCheckOutcomes(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		checks := []benchmark.Check{cmdCheck("ok", helperArgv(t, "exit", "0")...)}
		res := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed {
			t.Fatalf("result = %+v", res[0])
		}
		if res[0].ExitCode == nil || *res[0].ExitCode != 0 {
			t.Fatalf("exit code = %v, want 0", res[0].ExitCode)
		}
	})

	t.Run("expected nonzero exit", func(t *testing.T) {
		c := cmdCheck("seven", helperArgv(t, "exit", "7")...)
		c.ExpectExitCode = 7
		res := mustEvaluate(t, ctx, root, []benchmark.Check{c}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed || res[0].ExitCode == nil || *res[0].ExitCode != 7 {
			t.Fatalf("result = %+v", res[0])
		}
	})

	t.Run("unexpected exit", func(t *testing.T) {
		checks := []benchmark.Check{cmdCheck("bad", helperArgv(t, "exit", "3")...)}
		res := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckFailed {
			t.Fatalf("status = %q, want failed", res[0].Status)
		}
		if res[0].ExitCode == nil || *res[0].ExitCode != 3 {
			t.Fatalf("exit code = %v, want 3", res[0].ExitCode)
		}
		if !strings.Contains(res[0].Message, "expected 0") {
			t.Fatalf("message = %q", res[0].Message)
		}
	})

	t.Run("stdout contains", func(t *testing.T) {
		c := cmdCheck("contains", helperArgv(t, "stdout", "total=3")...)
		c.ExpectStdoutContains = "total=3"
		res := mustEvaluate(t, ctx, root, []benchmark.Check{c}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed || res[0].Stdout != "total=3" {
			t.Fatalf("result = %+v", res[0])
		}
		c.ExpectStdoutContains = "missing"
		res = mustEvaluate(t, ctx, root, []benchmark.Check{c}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckFailed {
			t.Fatalf("status = %q, want failed", res[0].Status)
		}
	})

	t.Run("stderr captured", func(t *testing.T) {
		checks := []benchmark.Check{cmdCheck("err", helperArgv(t, "both", "out", "err")...)}
		res := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed || res[0].Stdout != "out" || res[0].Stderr != "err" {
			t.Fatalf("result = %+v", res[0])
		}
	})

	t.Run("argv is not shell interpreted", func(t *testing.T) {
		arg := "a b; echo SHOULD_NOT_RUN"
		checks := []benchmark.Check{cmdCheck("args", helperArgv(t, "printargs", arg)...)}
		res := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
		want := "[" + arg + "]"
		if res[0].Status != CheckPassed || res[0].Stdout != want {
			t.Fatalf("stdout = %q, want %q", res[0].Stdout, want)
		}
	})

	t.Run("missing executable", func(t *testing.T) {
		checks := []benchmark.Check{cmdCheck("missing", "apex-no-such-command-xyz")}
		res := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckError || !strings.Contains(res[0].Error, "cannot execute command") {
			t.Fatalf("result = %+v", res[0])
		}
	})

	t.Run("malformed specification", func(t *testing.T) {
		res := mustEvaluate(t, ctx, root, []benchmark.Check{cmdCheck("empty")}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckError || !strings.Contains(res[0].Error, "invalid check specification") {
			t.Fatalf("result = %+v", res[0])
		}
	})

	t.Run("working directory is workspace", func(t *testing.T) {
		checks := []benchmark.Check{cmdCheck("pwd", helperArgv(t, "pwd")...)}
		res := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed {
			t.Fatalf("result = %+v", res[0])
		}
		want, _ := filepath.EvalSymlinks(root)
		got, _ := filepath.EvalSymlinks(strings.TrimSpace(res[0].Stdout))
		if got != want {
			t.Fatalf("command cwd = %q, want %q", got, want)
		}
	})
}

func TestCommandEnvironmentIsAllowlisted(t *testing.T) {
	t.Setenv("APEX_TEST_SECRET", "super-secret-value")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "another-secret")
	root := t.TempDir()
	checks := []benchmark.Check{cmdCheck("env", helperArgv(t, "envdump")...)}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{AllowCommands: true})
	if res[0].Status != CheckPassed {
		t.Fatalf("result = %+v", res[0])
	}
	if strings.Contains(res[0].Stdout, "APEX_TEST_SECRET") || strings.Contains(res[0].Stdout, "super-secret-value") {
		t.Fatalf("secret environment variable leaked to child:\n%s", res[0].Stdout)
	}
	if strings.Contains(res[0].Stdout, "AWS_SECRET_ACCESS_KEY") || strings.Contains(res[0].Stdout, "another-secret") {
		t.Fatalf("AWS secret leaked to child:\n%s", res[0].Stdout)
	}
	if !strings.Contains(res[0].Stdout, "PATH=") {
		t.Fatalf("PATH was not passed to child:\n%s", res[0].Stdout)
	}
}

func TestExecutableResolutionPolicy(t *testing.T) {
	t.Run("bare trusted executable", func(t *testing.T) {
		root := t.TempDir()
		var c benchmark.Check
		if runtime.GOOS == "windows" {
			c = cmdCheck("trusted", "cmd", "/C", "echo trusted-ok")
		} else {
			c = cmdCheck("trusted", "sh", "-c", "printf trusted-ok")
		}
		res := mustEvaluate(t, context.Background(), root, []benchmark.Check{c}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed || !strings.Contains(res[0].Stdout, "trusted-ok") {
			t.Fatalf("result = %+v", res[0])
		}
	})

	t.Run("inherited PATH entries are not searched", func(t *testing.T) {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", filepath.Dir(exe))
		marker := filepath.Join(t.TempDir(), "must-not-exist")
		base := filepath.Base(exe)
		checks := []benchmark.Check{cmdCheck("path-probe", base, "-test.run=TestHelperProcess", "--", "write", marker, "ran")}
		res := mustEvaluate(t, context.Background(), t.TempDir(), checks, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckError || !strings.Contains(res[0].Error, "not found in trusted search path") {
			t.Fatalf("result = %+v", res[0])
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("program from inherited PATH was executed: %v", err)
		}
	})

	t.Run("child PATH is fixed trusted path", func(t *testing.T) {
		t.Setenv("PATH", "/tmp/apex-untrusted-inherited-path")
		checks := []benchmark.Check{cmdCheck("env", helperArgv(t, "envdump")...)}
		res := mustEvaluate(t, context.Background(), t.TempDir(), checks, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed {
			t.Fatalf("result = %+v", res[0])
		}
		want := "PATH=" + trustedSearchPath()
		found := false
		for _, line := range strings.Split(strings.TrimSpace(res[0].Stdout), "\n") {
			if strings.HasPrefix(line, "PATH=") {
				found = true
				if line != want {
					t.Fatalf("child PATH = %q, want %q", line, want)
				}
			}
		}
		if !found {
			t.Fatalf("child environment missing PATH:\n%s", res[0].Stdout)
		}
		if strings.Contains(res[0].Stdout, "apex-untrusted-inherited-path") {
			t.Fatalf("inherited PATH leaked to child:\n%s", res[0].Stdout)
		}
	})

	t.Run("explicit absolute path", func(t *testing.T) {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		c := cmdCheck("explicit", exe, "-test.run=TestHelperProcess", "--", "stdout", "explicit-ok")
		res := mustEvaluate(t, context.Background(), t.TempDir(), []benchmark.Check{c}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed || res[0].Stdout != "explicit-ok" {
			t.Fatalf("result = %+v", res[0])
		}
	})

	t.Run("missing explicit executable", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "no-such-executable")
		c := cmdCheck("missing-explicit", missing)
		res := mustEvaluate(t, context.Background(), t.TempDir(), []benchmark.Check{c}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckError || !strings.Contains(res[0].Error, "cannot execute command") {
			t.Fatalf("result = %+v", res[0])
		}
	})

	t.Run("relative executable cannot escape workspace", func(t *testing.T) {
		c := cmdCheck("escape", "../outside")
		res := mustEvaluate(t, context.Background(), t.TempDir(), []benchmark.Check{c}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckError || !strings.Contains(res[0].Error, "stay inside the workspace") {
			t.Fatalf("result = %+v", res[0])
		}
	})

	t.Run("explicit relative path inside workspace", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("shell script fixture used on Unix")
		}
		root := t.TempDir()
		script := filepath.Join(root, "tool.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf relative-ok\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		c := cmdCheck("relative", "./tool.sh")
		res := mustEvaluate(t, context.Background(), root, []benchmark.Check{c}, CheckOptions{AllowCommands: true})
		if res[0].Status != CheckPassed || res[0].Stdout != "relative-ok" {
			t.Fatalf("result = %+v", res[0])
		}
	})
}

func TestCommandOutputLimits(t *testing.T) {
	root := t.TempDir()
	checks := []benchmark.Check{
		cmdCheck("stdout-limit", helperArgv(t, "repeat", "a", "10000")...),
		cmdCheck("stderr-limit", helperArgv(t, "repeaterr", "b", "10000")...),
	}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{AllowCommands: true, MaxOutputBytes: 64})
	if res[0].Status != CheckPassed || len(res[0].Stdout) != 64 || !res[0].StdoutTruncated || res[0].Stdout != strings.Repeat("a", 64) {
		t.Fatalf("stdout result = %+v", res[0])
	}
	if res[1].Status != CheckPassed || len(res[1].Stderr) != 64 || !res[1].StderrTruncated || res[1].Stderr != strings.Repeat("b", 64) {
		t.Fatalf("stderr result = %+v", res[1])
	}
}

func TestCommandTimeout(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	checks := []benchmark.Check{
		cmdCheck("slow", helperArgv(t, "sleep", "5000")...),
		cmdCheck("after", helperArgv(t, "exit", "0")...),
	}
	start := time.Now()
	res := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
	if time.Since(start) > 3*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
	if res[0].Status != CheckTimedOut {
		t.Fatalf("first status = %q, want timed_out (%+v)", res[0].Status, res[0])
	}
	if res[0].ExitCode != nil {
		t.Fatalf("timed out command should not report an exit code: %+v", res[0])
	}
	if res[0].TimeoutMS <= 0 {
		t.Fatalf("timeout_ms should be recorded: %+v", res[0])
	}
	if res[1].Status != CheckSkipped {
		t.Fatalf("remaining check status = %q, want skipped", res[1].Status)
	}
	if !strings.Contains(res[1].Message, "timed out") {
		t.Fatalf("skip message = %q", res[1].Message)
	}
}

func TestCommandCancellation(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	checks := []benchmark.Check{
		cmdCheck("slow", helperArgv(t, "sleep", "5000")...),
		cmdCheck("after", helperArgv(t, "exit", "0")...),
	}
	res := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
	if res[0].Status != CheckError || !strings.Contains(res[0].Error, "cancelled") {
		t.Fatalf("first result = %+v", res[0])
	}
	if res[1].Status != CheckSkipped || !strings.Contains(res[1].Message, "cancelled") {
		t.Fatalf("second result = %+v", res[1])
	}
}

func TestCommandAuthorizationRequired(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	checks := []benchmark.Check{
		{Type: benchmark.CheckFileExists, Path: "missing.txt"},
		cmdCheck("write", helperArgv(t, "write", marker, "ran")...),
	}
	results, err := EvaluateChecks(context.Background(), root, checks, CheckOptions{AllowCommands: false})
	if !errors.Is(err, ErrCommandsUnauthorized) {
		t.Fatalf("expected ErrCommandsUnauthorized, got %v", err)
	}
	if results != nil {
		t.Fatalf("no checks should run when unauthorized, got %+v", results)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("unauthorized command executed: %v", statErr)
	}
}

func TestFileExistsCheck(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "present.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	checks := []benchmark.Check{
		{Name: "file", Type: benchmark.CheckFileExists, Path: "present.txt"},
		{Name: "missing", Type: benchmark.CheckFileExists, Path: "missing.txt"},
		{Name: "directory", Type: benchmark.CheckFileExists, Path: "dir"},
		{Name: "unsafe", Type: benchmark.CheckFileExists, Path: "../outside"},
		{Name: "absolute", Type: benchmark.CheckFileExists, Path: "/etc/passwd"},
	}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{})
	statuses := []CheckStatus{CheckPassed, CheckFailed, CheckPassed, CheckError, CheckError}
	for i, want := range statuses {
		if res[i].Status != want {
			t.Errorf("%s: status = %q, want %q (%+v)", res[i].ID, res[i].Status, want, res[i])
		}
	}
}

func TestFileContainsCheck(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report.py"), []byte("print('total=3')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	checks := []benchmark.Check{
		{Name: "pass", Type: benchmark.CheckFileContains, Path: "report.py", Text: "total=3"},
		{Name: "wrong", Type: benchmark.CheckFileContains, Path: "report.py", Text: "missing"},
		{Name: "missing", Type: benchmark.CheckFileContains, Path: "nope.py", Text: "x"},
		{Name: "dir", Type: benchmark.CheckFileContains, Path: "adir", Text: "x"},
		{Name: "unsafe", Type: benchmark.CheckFileContains, Path: "../x", Text: "x"},
	}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{})
	statuses := []CheckStatus{CheckPassed, CheckFailed, CheckFailed, CheckFailed, CheckError}
	for i, want := range statuses {
		if res[i].Status != want {
			t.Errorf("%s: status = %q, want %q (%+v)", res[i].ID, res[i].Status, want, res[i])
		}
	}
}

func TestJSONEqualsCheck(t *testing.T) {
	root := t.TempDir()
	jsonContent := `{
  "status": "ok",
  "nested": {"a/b": {"m~n": "yes"}},
  "items": ["zero", "one"],
  "number": 3
}`
	if err := os.WriteFile(filepath.Join(root, "result.json"), []byte(jsonContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "broken.json"), []byte(`{"status": `), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "trailing.json"), []byte(`{"status":"ok"} extra`), 0o644); err != nil {
		t.Fatal(err)
	}
	checks := []benchmark.Check{
		{Name: "simple", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/status", Value: "ok"},
		{Name: "escaped", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/nested/a~1b/m~0n", Value: "yes"},
		{Name: "array", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/items/1", Value: "one"},
		{Name: "mismatch", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/status", Value: "no"},
		{Name: "not string", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/number", Value: "3"},
		{Name: "missing pointer", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/absent", Value: "x"},
		{Name: "missing file", Type: benchmark.CheckJSONEquals, Path: "absent.json", Pointer: "/status", Value: "ok"},
		{Name: "malformed", Type: benchmark.CheckJSONEquals, Path: "broken.json", Pointer: "/status", Value: "ok"},
		{Name: "trailing", Type: benchmark.CheckJSONEquals, Path: "trailing.json", Pointer: "/status", Value: "ok"},
		{Name: "invalid pointer", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "status", Value: "ok"},
		{Name: "unsafe path", Type: benchmark.CheckJSONEquals, Path: "../x.json", Pointer: "/status", Value: "ok"},
	}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{})
	statuses := []CheckStatus{
		CheckPassed, CheckPassed, CheckPassed,
		CheckFailed, CheckFailed, CheckFailed, CheckFailed, CheckFailed, CheckFailed,
		CheckError, CheckError,
	}
	for i, want := range statuses {
		if res[i].Status != want {
			t.Errorf("%s: status = %q, want %q (%+v)", res[i].Name, res[i].Status, want, res[i])
		}
	}
}

func TestFileChecksRejectSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires Unix-like permissions")
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	checks := []benchmark.Check{
		{Name: "exists-link", Type: benchmark.CheckFileExists, Path: "link.txt"},
		{Name: "contains-link", Type: benchmark.CheckFileContains, Path: "link.txt", Text: "secret"},
		{Name: "json-link", Type: benchmark.CheckJSONEquals, Path: "link.txt", Pointer: "/a", Value: "b"},
	}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{})
	for _, r := range res {
		if r.Status != CheckError || !strings.Contains(r.Error, "symbolic link") {
			t.Errorf("%s: expected symlink error, got %+v", r.Name, r)
		}
	}
}

func TestContinueOnFailurePolicy(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "present.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	checks := []benchmark.Check{
		{Name: "first", Type: benchmark.CheckFileExists, Path: "missing.txt"},
		{Name: "second", Type: benchmark.CheckFileExists, Path: "present.txt"},
	}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{})
	if len(res) != 2 || res[0].Status != CheckFailed || res[1].Status != CheckPassed {
		t.Fatalf("continue-on-failure results = %+v", res)
	}

	res = mustEvaluate(t, context.Background(), root, checks, CheckOptions{StopOnFailure: true})
	if len(res) != 2 || res[0].Status != CheckFailed || res[1].Status != CheckSkipped {
		t.Fatalf("stop-on-failure results = %+v", res)
	}
}

func TestCheckIDsAndOrder(t *testing.T) {
	root := t.TempDir()
	checks := []benchmark.Check{
		{Name: "named", Type: benchmark.CheckFileExists, Path: "x"},
		{Type: benchmark.CheckFileExists, Path: "y"},
	}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{})
	if res[0].ID != "named" || res[1].ID != "check-2" {
		t.Fatalf("ids = %q, %q", res[0].ID, res[1].ID)
	}
	if res[0].DurationMS < 0 || res[1].DurationMS < 0 {
		t.Fatalf("duration must be measured: %+v", res)
	}
	if res[0].ExitCode != nil || res[0].Stdout != "" {
		t.Fatalf("file check must not fabricate command measurements: %+v", res[0])
	}
}

func TestResolvePointerEscapes(t *testing.T) {
	doc := map[string]any{
		"a/b":     "slash",
		"m~n":     "tilde",
		"~1":      "literal-tilde-one",
		"a/b~c":   "both",
		"":        "empty-key",
		"nested":  map[string]any{"x~y/z": "deep"},
		"~":       "literal-tilde",
		"slash/~": "mixed",
	}
	valid := []struct {
		pointer string
		want    any
	}{
		{"/a~1b", "slash"},
		{"/m~0n", "tilde"},
		{"/~01", "literal-tilde-one"},
		{"/a~1b~0c", "both"},
		{"/", "empty-key"},
		{"/nested/x~0y~1z", "deep"},
		{"/~0", "literal-tilde"},
		{"/slash~1~0", "mixed"},
	}
	for _, tc := range valid {
		got, err := resolvePointer(doc, tc.pointer)
		if err != nil {
			t.Errorf("resolvePointer(%q): unexpected error: %v", tc.pointer, err)
			continue
		}
		if got != tc.want {
			t.Errorf("resolvePointer(%q) = %v, want %v", tc.pointer, got, tc.want)
		}
	}
	for _, pointer := range []string{"/bad~2", "/~", "/trailing~", "/ok~x", "/nested/bad~9", "status", ""} {
		if got, err := resolvePointer(doc, pointer); err == nil {
			t.Errorf("resolvePointer(%q) = %v, want error", pointer, got)
		}
	}
}

func TestJSONEqualsRejectsInvalidPointerEscapes(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "result.json"), []byte(`{"a/b": "ok", "m~n": "ok"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	checks := []benchmark.Check{
		{Name: "valid slash", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/a~1b", Value: "ok"},
		{Name: "valid tilde", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/m~0n", Value: "ok"},
		{Name: "invalid escape", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/a~2b", Value: "ok"},
		{Name: "trailing tilde", Type: benchmark.CheckJSONEquals, Path: "result.json", Pointer: "/m~n~", Value: "ok"},
	}
	res := mustEvaluate(t, context.Background(), root, checks, CheckOptions{})
	want := []CheckStatus{CheckPassed, CheckPassed, CheckError, CheckError}
	for i := range res {
		if res[i].Status != want[i] {
			t.Errorf("%s: status = %q, want %q (%+v)", res[i].Name, res[i].Status, want[i], res[i])
		}
		if want[i] == CheckError && !strings.Contains(res[i].Error, "not a valid JSON Pointer") {
			t.Errorf("%s: error = %q", res[i].Name, res[i].Error)
		}
	}
}
