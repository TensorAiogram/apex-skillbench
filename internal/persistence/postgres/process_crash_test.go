//go:build linux

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const processCrashModeEnv = "APEX_PG18_CRASH_MODE"

type crashEvidence struct {
	ExperimentID        string          `json:"experiment_id"`
	Boundary            string          `json:"boundary"`
	Status              string          `json:"status"`
	WorkerPID           int             `json:"worker_pid,omitempty"`
	WorkerStartTime     string          `json:"worker_start_time,omitempty"`
	WorkerExecutable    string          `json:"worker_executable,omitempty"`
	RecoveryPID         int             `json:"recovery_pid,omitempty"`
	RecoveryStartTime   string          `json:"recovery_start_time,omitempty"`
	RecoveryExecutable  string          `json:"recovery_executable,omitempty"`
	SIGKILLTimestamp    string          `json:"sigkill_timestamp,omitempty"`
	WorkerExitStatus    string          `json:"worker_exit_status,omitempty"`
	Marker              string          `json:"marker,omitempty"`
	Resolution          string          `json:"resolution,omitempty"`
	ResolutionError     string          `json:"resolution_error,omitempty"`
	StateBefore         json.RawMessage `json:"state_before,omitempty"`
	StateAfter          json.RawMessage `json:"state_after,omitempty"`
	DuplicateState      json.RawMessage `json:"duplicate_state,omitempty"`
	DuplicatePID        int             `json:"duplicate_pid,omitempty"`
	DuplicateStartTime  string          `json:"duplicate_start_time,omitempty"`
	DuplicateExecutable string          `json:"duplicate_executable,omitempty"`
	Limitations         []string        `json:"limitations,omitempty"`
}

func processStartTime(pid int) string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	s := string(data)
	closeParen := strings.LastIndex(s, ")")
	if closeParen < 0 {
		return ""
	}
	fields := strings.Fields(s[closeParen+1:])
	if len(fields) < 20 {
		return ""
	}
	return fields[19]
}

func executableIdentity(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("executable identity stat_t unavailable")
	}
	return fmt.Sprintf("%s dev=%d ino=%d mode=%s", abs, stat.Dev, stat.Ino, info.Mode()), nil
}

func writeProcessMarker(path, boundary string) error {
	payload := fmt.Sprintf("pid=%d start=%s boundary=%s", os.Getpid(), processStartTime(os.Getpid()), boundary)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(payload), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func waitProcessMarker(t *testing.T, path, boundary string, timeout time.Duration) (string, error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		b, err := os.ReadFile(path)
		if err == nil {
			text := string(b)
			if !strings.Contains(text, "boundary="+boundary) {
				return text, fmt.Errorf("marker boundary mismatch: %q", text)
			}
			return text, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("marker %s for boundary %s not reached: %w", path, boundary, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPG18ProcessCrashChild(t *testing.T) {
	mode := os.Getenv(processCrashModeEnv)
	if mode == "" {
		return
	}
	dsn := os.Getenv("APEX_POSTGRES_TEST_DSN")
	operationID := os.Getenv("APEX_PG18_CRASH_OPERATION")
	marker := os.Getenv("APEX_PG18_CRASH_MARKER")
	boundary := os.Getenv("APEX_PG18_CRASH_BOUNDARY")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := Open(ctx, Config{DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	pid := os.Getpid()
	start := processStartTime(pid)
	req := sampleCreation(t, operationID)

	switch mode {
	case "marker-before-begin-t1":
		if err := writeProcessMarker(marker, boundary); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(os.Stdout, "WORKER_PID=%d WORKER_START=%s BOUNDARY=%s\n", pid, start, boundary)
		select {}

	case "uncommitted-t1":
		exec := t1Executor{
			commit: defaultT1Executor.commit,
			beforeCommit: func(*sql.Tx) error {
				if err := writeProcessMarker(marker, boundary); err != nil {
					return err
				}
				fmt.Fprintf(os.Stdout, "WORKER_PID=%d WORKER_START=%s BOUNDARY=%s WRITES_STAGED=true\n", pid, start, boundary)
				select {}
			},
		}
		_, _ = createOperationWithExecutor(ctx, db, req, exec)
		t.Fatal("uncommitted worker unexpectedly returned")

	case "committed-before-ack-t1":
		exec := t1Executor{
			commit: func(tx *sql.Tx) error {
				if err := tx.Commit(); err != nil {
					return err
				}
				if err := writeProcessMarker(marker, boundary); err != nil {
					return err
				}
				fmt.Fprintf(os.Stdout, "WORKER_PID=%d WORKER_START=%s BOUNDARY=%s COMMIT=true ACK=false\n", pid, start, boundary)
				select {}
			},
		}
		_, _ = createOperationWithExecutor(ctx, db, req, exec)
		t.Fatal("committed-before-ack worker unexpectedly returned")

	case "unknown-after-commit-t1":
		exec := t1Executor{
			commit: func(tx *sql.Tx) error {
				if err := tx.Commit(); err != nil {
					return err
				}
				if err := writeProcessMarker(marker, boundary); err != nil {
					return err
				}
				fmt.Fprintf(os.Stdout, "WORKER_PID=%d WORKER_START=%s BOUNDARY=%s COMMIT=true UNKNOWN_ACK_BOUNDARY=true\n", pid, start, boundary)
				select {}
			},
		}
		_, _ = createOperationWithExecutor(ctx, db, req, exec)
		t.Fatal("UNKNOWN worker unexpectedly returned")

	case "recovery-t1":
		result, err := ResolveCreateOperation(ctx, db, req)
		fmt.Fprintf(os.Stdout, "RECOVERY_PID=%d RECOVERY_START=%s RESULT=%s REPLAYED=%t ERROR=%v\n", pid, start, result.Outcome, result.Replayed, err)

	case "duplicate-t1":
		result, err := CreateOperation(ctx, db, req)
		fmt.Fprintf(os.Stdout, "RECOVERY_PID=%d RECOVERY_START=%s RESULT=%s REPLAYED=%t ERROR=%v\n", pid, start, result.Outcome, result.Replayed, err)

	default:
		t.Fatalf("unknown process crash mode %q", mode)
	}
}

func startCrashChild(t *testing.T, dsn, mode, boundary, operationID, marker string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPG18ProcessCrashChild$")
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = append([]string{}, os.Environ()...)
	cmd.Env = append(cmd.Env,
		processCrashModeEnv+"="+mode,
		"APEX_POSTGRES_TEST_DSN="+dsn,
		"APEX_PG18_CRASH_OPERATION="+operationID,
		"APEX_PG18_CRASH_BOUNDARY="+boundary,
		"APEX_PG18_CRASH_MARKER="+marker,
	)
	cmd.Dir = filepath.Dir(os.Args[0])
	return cmd, stdout, stderr
}

func waitSIGKILL(t *testing.T, cmd *exec.Cmd) (string, string) {
	t.Helper()
	waitErr := cmd.Wait()
	if waitErr == nil {
		t.Fatal("worker exited without error after SIGKILL")
	}
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("worker wait did not produce ExitError: %v", waitErr)
	}
	state := cmd.ProcessState
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("worker not terminated by SIGKILL: %v", state)
	}
	return state.String(), "SIGKILL"
}

func readCreationState(t *testing.T, ctx context.Context, db *sql.DB, operationID string) json.RawMessage {
	t.Helper()
	var canonicalCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id=$1`, operationID).Scan(&canonicalCount); err != nil {
		b, _ := json.Marshal(map[string]any{"error": err.Error()})
		return b
	}
	var authorityCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_operations WHERE operation_id=$1`, operationID).Scan(&authorityCount); err != nil {
		b, _ := json.Marshal(map[string]any{"error": err.Error()})
		return b
	}
	var idemCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_idempotency_outcomes WHERE command_key=$1`, operationID).Scan(&idemCount); err != nil {
		b, _ := json.Marshal(map[string]any{"error": err.Error()})
		return b
	}
	var highText string
	var tip sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT journal_highest_sequence::text, journal_global_tip_digest FROM apex_store_state WHERE singleton=TRUE`).Scan(&highText, &tip); err != nil {
		b, _ := json.Marshal(map[string]any{"error": err.Error()})
		return b
	}
	var allocatorText string
	if err := db.QueryRowContext(ctx, `SELECT maximum::text FROM apex_sequence_allocators WHERE allocator_name='canonical_journal_sequence'`).Scan(&allocatorText); err != nil {
		b, _ := json.Marshal(map[string]any{"error": err.Error()})
		return b
	}
	tipValue := any(nil)
	if tip.Valid {
		tipValue = tip.String
	}
	b, _ := json.Marshal(map[string]any{
		"canonical_records":       canonicalCount,
		"operation_authority":     authorityCount,
		"idempotency_rows":        idemCount,
		"global_highest_sequence": highText,
		"global_tip_digest":       tipValue,
		"allocator_maximum":       allocatorText,
	})
	return b
}

func writeCrashEvidence(t *testing.T, evidenceDir, name string, e crashEvidence) {
	t.Helper()
	if err := os.MkdirAll(evidenceDir, 0700); err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evidenceDir, name+".json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPG18ProcessCrashController(t *testing.T) {
	if os.Getenv("APEX_POSTGRES_TEST_DSN") == "" {
		t.Skip("APEX_POSTGRES_TEST_DSN not configured")
	}
	if os.Getenv("APEX_POSTGRES_TEST_ALLOW_DESTRUCTIVE") != "1" {
		t.Skip("destructive live test not explicitly allowed")
	}
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dsn := os.Getenv("APEX_POSTGRES_TEST_DSN")
	evidenceDir := os.Getenv("APEX_PG18_CRASH_EVIDENCE_DIR")
	if evidenceDir == "" {
		evidenceDir = t.TempDir()
	}

	boundaries := []string{"before-begin-t1", "uncommitted-t1", "committed-before-ack-t1", "unknown-after-commit-t1"}
	for _, boundary := range boundaries {
		operationID := fmt.Sprintf("process-crash-%s-%d", boundary, time.Now().UnixNano())
		marker := filepath.Join(evidenceDir, operationID+".marker")
		mode := map[string]string{
			"before-begin-t1":         "marker-before-begin-t1",
			"uncommitted-t1":          "uncommitted-t1",
			"committed-before-ack-t1": "committed-before-ack-t1",
			"unknown-after-commit-t1": "unknown-after-commit-t1",
		}[boundary]

		before := readCreationState(t, ctx, db, operationID)
		cmd, stdout, stderr := startCrashChild(t, dsn, mode, boundary, operationID, marker)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start worker %s: %v", boundary, err)
		}
		workerPID := cmd.Process.Pid
		workerStart := processStartTime(workerPID)
		workerExecutable, err := executableIdentity(os.Args[0])
		if err != nil {
			t.Fatalf("worker executable identity: %v", err)
		}
		if workerStart == "" {
			t.Fatalf("worker start time unavailable for PID %d", workerPID)
		}
		workerMarker, markerErr := waitProcessMarker(t, marker, boundary, 20*time.Second)
		if markerErr != nil {
			evidence := crashEvidence{
				ExperimentID: operationID, Boundary: boundary, Status: "FAIL",
				WorkerPID: workerPID, WorkerStartTime: workerStart, WorkerExecutable: workerExecutable,
				ResolutionError: markerErr.Error(), StateBefore: before,
				Limitations: []string{"marker missing or mismatched; worker was not killed by this controller"},
			}
			writeCrashEvidence(t, evidenceDir, boundary, evidence)
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal(markerErr)
		}
		sigkillTime := time.Now().UTC().Format(time.RFC3339Nano)
		if err := syscall.Kill(workerPID, syscall.SIGKILL); err != nil {
			t.Fatalf("SIGKILL worker %d: %v", workerPID, err)
		}
		exitStatus, signalName := waitSIGKILL(t, cmd)
		after := readCreationState(t, ctx, db, operationID)

		recoveryCmd, recoveryOut, recoveryErr := startCrashChild(t, dsn, "recovery-t1", boundary, operationID, "")
		if err := recoveryCmd.Start(); err != nil {
			t.Fatalf("start recovery %s: %v", boundary, err)
		}
		recoveryPID := recoveryCmd.Process.Pid
		recoveryStart := processStartTime(recoveryPID)
		recoveryExecutable, err := executableIdentity(os.Args[0])
		if err != nil {
			t.Fatalf("recovery executable identity: %v", err)
		}
		if recoveryStart == "" || recoveryPID == workerPID || recoveryStart == workerStart {
			t.Fatalf("recovery process was not distinct: worker=%d/%s recovery=%d/%s", workerPID, workerStart, recoveryPID, recoveryStart)
		}
		if err := recoveryCmd.Wait(); err != nil {
			t.Fatalf("recovery process %s failed: %v stderr=%s", boundary, err, recoveryErr.String())
		}

		resolution := strings.TrimSpace(recoveryOut.String())
		status := "PASS"
		var resolutionError string
		switch boundary {
		case "before-begin-t1", "uncommitted-t1":
			if !strings.Contains(resolution, "RESULT=NOT_COMMITTED") {
				status = "FAIL"
				resolutionError = "expected NOT_COMMITTED resolution"
			}
		case "committed-before-ack-t1", "unknown-after-commit-t1":
			if !strings.Contains(resolution, "RESULT=COMMITTED") || !strings.Contains(resolution, "REPLAYED=true") {
				status = "FAIL"
				resolutionError = "expected COMMITTED replay resolution"
			}
		}

		if boundary == "before-begin-t1" || boundary == "uncommitted-t1" {
			var canonicalCount, authorityCount, idemCount int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id=$1`, operationID).Scan(&canonicalCount); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_operations WHERE operation_id=$1`, operationID).Scan(&authorityCount); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_idempotency_outcomes WHERE command_key=$1`, operationID).Scan(&idemCount); err != nil {
				t.Fatal(err)
			}
			if canonicalCount != 0 || authorityCount != 0 || idemCount != 0 {
				status = "FAIL"
				resolutionError = fmt.Sprintf("partial T1 state: canonical=%d authority=%d idempotency=%d", canonicalCount, authorityCount, idemCount)
			}
		}

		var duplicateState json.RawMessage
		var duplicatePID int
		var duplicateStart string
		var duplicateExecutable string
		if boundary == "committed-before-ack-t1" || boundary == "unknown-after-commit-t1" {
			result, err := VerifyOperationCreation(ctx, db, operationID)
			if err != nil || len(result.Records) != 2 {
				status = "FAIL"
				resolutionError = fmt.Sprintf("VerifyOperationCreation failed: %+v err=%v", result, err)
			} else {
				var canonicalCount, authorityCount, idemCount int
				if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id=$1`, operationID).Scan(&canonicalCount); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_operations WHERE operation_id=$1`, operationID).Scan(&authorityCount); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_idempotency_outcomes WHERE command_key=$1`, operationID).Scan(&idemCount); err != nil {
					t.Fatal(err)
				}
				if canonicalCount != 2 || authorityCount != 1 || idemCount != 1 {
					status = "FAIL"
					resolutionError = fmt.Sprintf("unexpected committed T1 state: canonical=%d authority=%d idempotency=%d", canonicalCount, authorityCount, idemCount)
				}
			}
			duplicateCmd, duplicateOut, duplicateErr := startCrashChild(t, dsn, "duplicate-t1", boundary, operationID, "")
			if err := duplicateCmd.Start(); err != nil {
				t.Fatalf("start duplicate recovery %s: %v", boundary, err)
			}
			duplicatePID = duplicateCmd.Process.Pid
			duplicateStart = processStartTime(duplicatePID)
			duplicateExecutable, err = executableIdentity(os.Args[0])
			if err != nil {
				t.Fatalf("duplicate executable identity: %v", err)
			}
			if err := duplicateCmd.Wait(); err != nil {
				status = "FAIL"
				resolutionError = fmt.Sprintf("duplicate process failed: %v stderr=%s", err, duplicateErr.String())
			} else {
				duplicateText := strings.TrimSpace(duplicateOut.String())
				if !strings.Contains(duplicateText, "RESULT=COMMITTED") || !strings.Contains(duplicateText, "REPLAYED=true") {
					status = "FAIL"
					resolutionError = "duplicate did not replay COMMITTED exactly"
				}
				duplicateState = readCreationState(t, ctx, db, operationID)
				if duplicatePID == workerPID || duplicateStart == "" || duplicateStart == workerStart || duplicateStart == recoveryStart {
					status = "FAIL"
					resolutionError = fmt.Sprintf("duplicate process was not distinct: pid=%d start=%s", duplicatePID, duplicateStart)
				}
			}
		}

		evidence := crashEvidence{
			ExperimentID: operationID, Boundary: boundary, Status: status,
			WorkerPID: workerPID, WorkerStartTime: workerStart, WorkerExecutable: workerExecutable,
			RecoveryPID: recoveryPID, RecoveryStartTime: recoveryStart, RecoveryExecutable: recoveryExecutable,
			SIGKILLTimestamp: sigkillTime, WorkerExitStatus: exitStatus + " / " + signalName,
			Marker: workerMarker, Resolution: resolution, ResolutionError: resolutionError,
			StateBefore: before, StateAfter: after, DuplicateState: duplicateState,
			DuplicatePID: duplicatePID, DuplicateStartTime: duplicateStart, DuplicateExecutable: duplicateExecutable,
			Limitations: []string{"process-crash only; no host crash, power loss, failover or physical restore"},
		}
		for name, raw := range map[string]json.RawMessage{"state_before": before, "state_after": after, "duplicate_state": duplicateState} {
			if len(raw) > 0 {
				var snapshot map[string]any
				if err := json.Unmarshal(raw, &snapshot); err != nil {
					status = "FAIL"
					resolutionError = fmt.Sprintf("%s is invalid JSON: %v", name, err)
				} else if _, hasError := snapshot["error"]; hasError {
					status = "FAIL"
					resolutionError = fmt.Sprintf("%s snapshot contains error: %v", name, snapshot["error"])
				}
			}
		}
		evidence.Status = status
		evidence.ResolutionError = resolutionError
		writeCrashEvidence(t, evidenceDir, boundary, evidence)
		_ = stdout.String()
		_ = stderr.String()

		if status != "PASS" {
			t.Fatalf("boundary %s failed: %s resolution=%q", boundary, resolutionError, resolution)
		}
	}

	manifest := map[string]any{
		"commit_sha":           os.Getenv("GITHUB_SHA"),
		"workflow_run_id":      os.Getenv("GITHUB_RUN_ID"),
		"workflow_run_attempt": os.Getenv("GITHUB_RUN_ATTEMPT"),
		"postgreSQL18":         true,
		"boundaries":           boundaries,
		"status":               "PASS",
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evidenceDir, "manifest.json"), manifestBytes, 0600); err != nil {
		t.Fatal(err)
	}
}
