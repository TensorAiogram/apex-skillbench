package agent

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"sync"
	"time"
	"unicode/utf8"
)

// ProcessOptions configures one bounded adapter subprocess.
type ProcessOptions struct {
	Path      string
	Args      []string
	Dir       string
	Env       []string
	MaxStdout int64
	MaxStderr int64
}

// ProcessOutcome is the bounded result of a subprocess.
type ProcessOutcome struct {
	Stdout          string
	Stderr          string
	StdoutTruncated bool
	StderrTruncated bool
	ExitCode        *int
	StartErr        error
	WaitErr         error
	TimedOut        bool
	Cancelled       bool
}

// RunProcess runs path with an argv array and no shell, in its own process
// group where supported, with bounded and drained stdout/stderr and termination
// of the process group on cancellation or timeout.
func RunProcess(ctx context.Context, opts ProcessOptions) ProcessOutcome {
	var out ProcessOutcome
	if opts.MaxStdout <= 0 {
		opts.MaxStdout = 1 << 20
	}
	if opts.MaxStderr <= 0 {
		opts.MaxStderr = 64 << 10
	}
	stdout := newLimitedBuffer(opts.MaxStdout)
	stderr := newLimitedBuffer(opts.MaxStderr)
	cmd := exec.CommandContext(ctx, opts.Path, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = opts.Env
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return terminateProcessTree(cmd) }
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	out.Stdout = stdout.String()
	out.Stderr = stderr.String()
	out.StdoutTruncated = stdout.Truncated()
	out.StderrTruncated = stderr.Truncated()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		out.TimedOut = true
	} else if ctx.Err() != nil {
		out.Cancelled = true
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code := exitErr.ExitCode()
			if code >= 0 {
				out.ExitCode = &code
			}
			out.WaitErr = err
		} else if cmd.Process == nil {
			out.StartErr = err
		} else {
			out.WaitErr = err
		}
	} else {
		code := 0
		out.ExitCode = &code
	}
	return out
}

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
	s := b.buf.String()
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func (b *limitedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
