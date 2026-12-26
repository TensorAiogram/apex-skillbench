package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

func TestBareNonInteractiveWithBufferInputPrintsUsageWithoutLaunchingTUI(t *testing.T) {
	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Execute(context.Background(), nil, Env{
			Stdin:   strings.NewReader(""),
			Stdout:  &out,
			Stderr:  &errOut,
			WorkDir: t.TempDir(),
		})
	}()
	select {
	case code := <-done:
		if code != core.ExitOK {
			t.Fatalf("exit code = %d, want %d (stderr: %s)", code, core.ExitOK, errOut.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bare non-interactive invocation did not return")
	}
	for _, want := range []string{"Usage:", "version", "init", "tui"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("usage output missing %q:\n%s", want, out.String())
		}
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", errOut.String())
	}
}

func TestTUINonInteractiveFailsClearlyWithoutLaunching(t *testing.T) {
	for _, name := range []string{"nil stdin", "buffer stdin"} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			env := Env{Stdout: &out, Stderr: &errOut, WorkDir: t.TempDir()}
			if name == "buffer stdin" {
				env.Stdin = strings.NewReader("q\n")
			}
			done := make(chan int, 1)
			go func() {
				done <- Execute(context.Background(), []string{"tui"}, env)
			}()
			var code int
			select {
			case code = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("tui command did not return in a non-interactive environment")
			}
			if code != core.ExitFailure {
				t.Fatalf("exit code = %d, want %d", code, core.ExitFailure)
			}
			if !strings.Contains(errOut.String(), "interactive terminal required") {
				t.Fatalf("stderr = %q, want clear interactive terminal error", errOut.String())
			}
			if out.Len() != 0 {
				t.Fatalf("stdout = %q, want no TUI output", out.String())
			}
		})
	}
}

func TestTUIHelp(t *testing.T) {
	for _, args := range [][]string{{"tui", "--help"}, {"tui", "-h"}, {"help", "tui"}} {
		stdout, stderr, code := runCLI(t, t.TempDir(), args...)
		if code != core.ExitOK {
			t.Fatalf("%v: exit code = %d, want %d (stderr: %s)", args, code, core.ExitOK, stderr)
		}
		if !strings.Contains(stdout, "Usage: apex tui") {
			t.Fatalf("%v: stdout missing usage:\n%s", args, stdout)
		}
		if stderr != "" {
			t.Fatalf("%v: unexpected stderr %q", args, stderr)
		}
	}
}

func TestTUIRejectsArguments(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"tui", "extra"}, "unexpected argument"},
		{[]string{"tui", "--bogus"}, "unknown flag"},
	}
	for _, tc := range cases {
		_, stderr, code := runCLI(t, t.TempDir(), tc.args...)
		if code != core.ExitUsage {
			t.Fatalf("%v: exit code = %d, want %d", tc.args, code, core.ExitUsage)
		}
		if !strings.Contains(stderr, tc.want) {
			t.Fatalf("%v: stderr = %q, want %q", tc.args, stderr, tc.want)
		}
	}
}

func TestRootHelpListsTUICommand(t *testing.T) {
	stdout, _, code := runCLI(t, t.TempDir(), "--help")
	if code != core.ExitOK {
		t.Fatalf("exit code = %d, want %d", code, core.ExitOK)
	}
	if !strings.Contains(stdout, "tui") || !strings.Contains(stdout, "Launch the interactive terminal UI") {
		t.Fatalf("root usage missing tui command:\n%s", stdout)
	}
}
