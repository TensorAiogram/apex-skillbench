//go:build unix

package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

func waitPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for PID file %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func processTerminated(pid int) bool {
	err := syscall.Kill(pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return true
	}
	if err != nil {
		return false
	}
	// On Linux, an already-killed process can briefly remain as a zombie
	// waiting for its new parent to reap it. Treat zombies as terminated.
	data, readErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if readErr == nil {
		if idx := bytes.LastIndexByte(data, ')'); idx >= 0 && idx+2 < len(data) {
			state := data[idx+2]
			if state == 'Z' || state == 'X' {
				return true
			}
		}
	}
	return false
}

func waitProcessesTerminated(t *testing.T, pids ...int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		alive := 0
		for _, pid := range pids {
			if !processTerminated(pid) {
				alive++
			}
		}
		if alive == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("processes still alive after termination: %v", pids)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestProcessTreeTerminatesOnTimeout(t *testing.T) {
	root := t.TempDir()
	pidDir := t.TempDir()
	checks := []benchmark.Check{cmdCheck("spawnchild", helperArgv(t, "spawnchild", pidDir)...)}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	start := time.Now()
	results := mustEvaluate(t, ctx, root, checks, CheckOptions{AllowCommands: true})
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("process-tree timeout took too long: %v", elapsed)
	}
	if results[0].Status != CheckTimedOut || results[0].ExitCode != nil {
		t.Fatalf("result = %+v", results[0])
	}
	parentPID := waitPIDFile(t, filepath.Join(pidDir, "parent.pid"))
	childPID := waitPIDFile(t, filepath.Join(pidDir, "child.pid"))
	t.Cleanup(func() {
		_ = syscall.Kill(parentPID, syscall.SIGKILL)
		_ = syscall.Kill(childPID, syscall.SIGKILL)
	})
	waitProcessesTerminated(t, parentPID, childPID)
}

func TestProcessTreeTerminatesOnCancellation(t *testing.T) {
	root := t.TempDir()
	pidDir := t.TempDir()
	checks := []benchmark.Check{cmdCheck("spawnchild", helperArgv(t, "spawnchild", pidDir)...)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type outcome struct {
		results []CheckResult
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		results, err := EvaluateChecks(ctx, root, checks, CheckOptions{AllowCommands: true})
		done <- outcome{results: results, err: err}
	}()
	parentPID := waitPIDFile(t, filepath.Join(pidDir, "parent.pid"))
	childPID := waitPIDFile(t, filepath.Join(pidDir, "child.pid"))
	t.Cleanup(func() {
		_ = syscall.Kill(parentPID, syscall.SIGKILL)
		_ = syscall.Kill(childPID, syscall.SIGKILL)
	})
	cancel()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("EvaluateChecks: %v", got.err)
		}
		if len(got.results) != 1 || got.results[0].Status != CheckError || !strings.Contains(got.results[0].Error, "cancelled") {
			t.Fatalf("result = %+v", got.results)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("cancellation did not stop the process tree promptly")
	}
	waitProcessesTerminated(t, parentPID, childPID)
}
