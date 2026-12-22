package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestProcessHelperProcess is invoked by process tests as a controlled local
// subprocess through the test binary itself. It does nothing during a normal
// test run (no "--" marker).
func TestProcessHelperProcess(t *testing.T) {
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
	case "spawnchild":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		child := exec.Command(exe, "-test.run=TestProcessHelperProcess", "--", "childsleep", filepath.Join(args[0], "child.pid"))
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
	default:
		fmt.Fprintln(os.Stderr, "unknown helper mode", mode)
		os.Exit(2)
	}
}

func helperArgv(t *testing.T, args ...string) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return append([]string{exe, "-test.run=TestProcessHelperProcess", "--"}, args...)
}

func TestLimitedBufferReturnsValidUTF8(t *testing.T) {
	b := newLimitedBuffer(4)
	_, _ = b.Write([]byte("abc日"))
	got := b.String()
	if !strings.Contains(got, "abc") || len(got) > 4 {
		t.Fatalf("bounded UTF-8 output = %q", got)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("bounded output split UTF-8 rune: %q", got)
	}
}

func TestRunProcessCapturesAndBoundsOutput(t *testing.T) {
	argv := helperArgv(t, "both", "stdout-text", "stderr-text")
	out := RunProcess(context.Background(), ProcessOptions{
		Path: argv[0], Args: argv[1:], Dir: t.TempDir(), Env: []string{"PATH=/usr/bin:/bin"},
		MaxStdout: 1024, MaxStderr: 1024,
	})
	if out.StartErr != nil || out.WaitErr != nil {
		t.Fatalf("RunProcess error: start=%v wait=%v", out.StartErr, out.WaitErr)
	}
	if out.ExitCode == nil || *out.ExitCode != 0 {
		t.Fatalf("exit code = %v", out.ExitCode)
	}
	if out.Stdout != "stdout-text" || out.Stderr != "stderr-text" {
		t.Fatalf("stdout=%q stderr=%q", out.Stdout, out.Stderr)
	}
	if out.StdoutTruncated || out.StderrTruncated {
		t.Fatal("unexpected truncation")
	}

	argv = helperArgv(t, "repeat", "a", "1000")
	out = RunProcess(context.Background(), ProcessOptions{
		Path: argv[0], Args: argv[1:], Dir: t.TempDir(), MaxStdout: 32, MaxStderr: 32,
	})
	if !out.StdoutTruncated || out.Stdout != strings.Repeat("a", 32) {
		t.Fatalf("bounded stdout = %q truncated=%v", out.Stdout, out.StdoutTruncated)
	}
	argv = helperArgv(t, "repeaterr", "b", "1000")
	out = RunProcess(context.Background(), ProcessOptions{
		Path: argv[0], Args: argv[1:], Dir: t.TempDir(), MaxStdout: 32, MaxStderr: 16,
	})
	if !out.StderrTruncated || out.Stderr != strings.Repeat("b", 16) {
		t.Fatalf("bounded stderr = %q truncated=%v", out.Stderr, out.StderrTruncated)
	}
}

func TestRunProcessExitCodeAndMissingExecutable(t *testing.T) {
	argv := helperArgv(t, "exit", "3")
	out := RunProcess(context.Background(), ProcessOptions{
		Path: argv[0], Args: argv[1:], Dir: t.TempDir(),
	})
	if out.ExitCode == nil || *out.ExitCode != 3 || out.WaitErr == nil {
		t.Fatalf("exit outcome = %+v", out)
	}
	var pathErr *os.PathError
	missing := filepath.Join(t.TempDir(), "no-such-binary")
	out = RunProcess(context.Background(), ProcessOptions{Path: missing})
	if out.StartErr == nil {
		t.Fatalf("missing executable produced no start error: %+v", out)
	}
	if !errors.As(out.StartErr, &pathErr) {
		t.Fatalf("missing executable error = %T %v, want an *os.PathError", out.StartErr, out.StartErr)
	}
	if out.ExitCode != nil {
		t.Fatalf("missing executable reported exit code %v", *out.ExitCode)
	}
}

func TestRunProcessTimeoutAndCancellation(t *testing.T) {
	argv := helperArgv(t, "sleep", "5000")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	out := RunProcess(ctx, ProcessOptions{
		Path: argv[0], Args: argv[1:], Dir: t.TempDir(),
	})
	if time.Since(start) > 4*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
	if !out.TimedOut || out.Cancelled {
		t.Fatalf("timeout outcome = %+v", out)
	}

	argv = helperArgv(t, "sleep", "5000")
	ctx, cancel = context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	out = RunProcess(ctx, ProcessOptions{
		Path: argv[0], Args: argv[1:], Dir: t.TempDir(),
	})
	cancel()
	if time.Since(start) > 4*time.Second {
		t.Fatalf("cancellation took too long: %v", time.Since(start))
	}
	if !out.Cancelled || out.TimedOut {
		t.Fatalf("cancellation outcome = %+v", out)
	}
}
