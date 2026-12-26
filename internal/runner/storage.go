package runner

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

// marshalJSON produces deterministic indented JSON with a trailing newline.
// Struct field order is fixed and encoding/json sorts map keys.
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// decodeStrictJSON decodes exactly one JSON value, rejecting unknown fields and
// trailing data.
func decodeStrictJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON data")
	}
	return nil
}

// readRegularFileBounded reads a regular, non-symlink file up to limit bytes.
func readRegularFileBounded(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symbolic link", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%s changed while being opened", path)
	}
	if opened.Size() > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if after.Size() != opened.Size() || after.ModTime() != opened.ModTime() {
		return nil, fmt.Errorf("%s changed while being read", path)
	}
	return data, nil
}

// writeFileAtomic writes data to path via a temporary file in the same
// directory followed by rename. Existing files are replaced atomically; callers
// that must not overwrite check existence first.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".apex-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	for len(data) > 0 {
		n, err := tmp.Write(data)
		if err != nil {
			_ = tmp.Close()
			return err
		}
		if n == 0 {
			_ = tmp.Close()
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// CreateRunDir creates a new run directory inside runsDir. It never overwrites
// an existing run and returns ErrRunExists on collision.
func CreateRunDir(runsDir, runID string) (string, error) {
	if !validIdentifier(runID, 96) {
		return "", fmt.Errorf("%w: invalid run id %q", ErrRunInvalid, runID)
	}
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		return "", fmt.Errorf("cannot create runs directory: %w", err)
	}
	runDir := filepath.Join(runsDir, runID)
	if err := os.Mkdir(runDir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("%w: %s", ErrRunExists, runDir)
		}
		return "", fmt.Errorf("cannot create run directory: %w", err)
	}
	return runDir, nil
}

// SaveRun validates and atomically writes run.json in runDir.
func SaveRun(runDir string, r Run) error {
	if err := ValidateRun(r); err != nil {
		return err
	}
	data, err := marshalJSON(r)
	if err != nil {
		return fmt.Errorf("cannot encode run metadata: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(runDir, RunFileName), data, 0o644); err != nil {
		return fmt.Errorf("cannot write run metadata: %w", err)
	}
	return nil
}

// LoadRun reads and validates run.json from runDir.
func LoadRun(runDir string) (*Run, error) {
	path := filepath.Join(runDir, RunFileName)
	data, err := readRegularFileBounded(path, MaxRunMetadataBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read %s: %v", ErrRunInvalid, RunFileName, err)
	}
	var r Run
	if err := decodeStrictJSON(data, &r); err != nil {
		return nil, fmt.Errorf("%w: cannot decode %s: %v", ErrRunInvalid, RunFileName, err)
	}
	if err := ValidateRun(r); err != nil {
		return nil, err
	}
	return &r, nil
}

// WriteDefinition serializes def, writes definition.json atomically, and
// returns the SHA-256 of the stored bytes.
func WriteDefinition(runDir string, def TaskDefinition) (string, error) {
	if err := ValidateDefinition(def); err != nil {
		return "", err
	}
	data, err := marshalJSON(def)
	if err != nil {
		return "", fmt.Errorf("cannot encode task definition: %w", err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if err := writeFileAtomic(filepath.Join(runDir, DefinitionFileName), data, 0o644); err != nil {
		return "", fmt.Errorf("cannot write task definition: %w", err)
	}
	return hash, nil
}

// LoadDefinition reads definition.json from runDir and verifies its hash,
// suite id, and task id against the run metadata.
func LoadDefinition(runDir string, r Run) (TaskDefinition, error) {
	path := filepath.Join(runDir, r.Files.Definition)
	data, err := readRegularFileBounded(path, MaxRunMetadataBytes)
	if err != nil {
		return TaskDefinition{}, fmt.Errorf("%w: cannot read definition: %v", ErrRunInvalid, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != r.DefinitionHash {
		return TaskDefinition{}, fmt.Errorf("%w: definition hash differs from run metadata", ErrDefinitionMismatch)
	}
	var def TaskDefinition
	if err := decodeStrictJSON(data, &def); err != nil {
		return TaskDefinition{}, fmt.Errorf("%w: cannot decode definition: %v", ErrRunInvalid, err)
	}
	if err := ValidateDefinition(def); err != nil {
		return TaskDefinition{}, err
	}
	if def.SuiteID != r.Suite.ID || def.SuiteVersion != r.Suite.Version || def.Task.ID != r.TaskID {
		return TaskDefinition{}, fmt.Errorf("%w: definition identity differs from run metadata", ErrDefinitionMismatch)
	}
	return def, nil
}

// Trace event names.
const (
	EventRunCreated          = "run_created"
	EventLifecycleTransition = "lifecycle_transition"
	EventWorkspacePrepared   = "workspace_prepared"
	EventEvaluationStarted   = "evaluation_started"
	EventCheckCompleted      = "check_completed"
	EventEvaluationFinished  = "evaluation_finished"
	EventAgentStarted        = "agent_started"
	EventAgentFinished       = "agent_finished"
)

// TraceEvent is one ordered entry in trace.jsonl. It intentionally records no
// command arguments, environment variables, stdout, stderr, or file contents.
type TraceEvent struct {
	SchemaVersion   int                 `json:"schema_version"`
	Sequence        int                 `json:"sequence"`
	Time            time.Time           `json:"time"`
	Event           string              `json:"event"`
	Status          Status              `json:"status,omitempty"`
	From            Status              `json:"from,omitempty"`
	To              Status              `json:"to,omitempty"`
	CheckID         string              `json:"check_id,omitempty"`
	CheckType       benchmark.CheckType `json:"check_type,omitempty"`
	CheckStatus     CheckStatus         `json:"check_status,omitempty"`
	DurationMS      *int64              `json:"duration_ms,omitempty"`
	ExitCode        *int                `json:"exit_code,omitempty"`
	OutputTruncated bool                `json:"output_truncated,omitempty"`
	FileCount       int                 `json:"file_count,omitempty"`
	TotalBytes      int64               `json:"total_bytes,omitempty"`
	Summary         *Summary            `json:"summary,omitempty"`
	Adapter         string              `json:"adapter,omitempty"`
	AgentStatus     AgentStatus         `json:"agent_status,omitempty"`
	AgentErrorCode  string              `json:"agent_error_code,omitempty"`
}

// ReadTrace reads and validates an ordered trace file. The total file size,
// per-line size, and event count are bounded before events are retained in
// memory, so an oversized or corrupt trace cannot exhaust memory.
func ReadTrace(path string) ([]TraceEvent, error) {
	data, err := readRegularFileBounded(path, MaxTraceFileBytes)
	if err != nil {
		return nil, fmt.Errorf("trace file must be a bounded regular file: %w", err)
	}

	events := make([]TraceEvent, 0)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), MaxTraceLineBytes)
	for scanner.Scan() {
		if len(events) >= MaxTraceEvents {
			return nil, fmt.Errorf("trace exceeds the maximum of %d events", MaxTraceEvents)
		}
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			return nil, fmt.Errorf("trace contains an empty line")
		}
		var ev TraceEvent
		if err := decodeStrictJSON(line, &ev); err != nil {
			return nil, fmt.Errorf("trace line %d is invalid: %v", len(events)+1, err)
		}
		if ev.SchemaVersion != TraceSchemaVersion {
			return nil, fmt.Errorf("trace line %d has unsupported schema_version %d", len(events)+1, ev.SchemaVersion)
		}
		if ev.Sequence != len(events)+1 {
			return nil, fmt.Errorf("trace line %d has sequence %d, expected %d", len(events)+1, ev.Sequence, len(events)+1)
		}
		if ev.Event == "" || ev.Time.IsZero() {
			return nil, fmt.Errorf("trace line %d is incomplete", len(events)+1)
		}
		events = append(events, ev)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("cannot read trace: %w", err)
	}
	return events, nil
}

// TraceWriter appends ordered JSON Lines trace events while enforcing the
// trace event-count and total-size limits.
type TraceWriter struct {
	mu   sync.Mutex
	file *os.File
	seq  int
	size int64
	now  func() time.Time
}

// OpenTraceWriter opens an existing trace file or creates a new one. An
// existing trace must be valid and ordered so sequence numbers continue.
func OpenTraceWriter(path string, now func() time.Time) (*TraceWriter, error) {
	if now == nil {
		now = time.Now
	}
	_, err := os.Lstat(path)
	var f *os.File
	var seq int
	var size int64
	switch {
	case err == nil:
		events, readErr := ReadTrace(path)
		if readErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrRunInvalid, readErr)
		}
		info, statErr := os.Lstat(path)
		if statErr != nil {
			return nil, fmt.Errorf("cannot inspect trace: %w", statErr)
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: trace file must be a regular file", ErrRunInvalid)
		}
		if info.Size() > MaxTraceFileBytes {
			return nil, fmt.Errorf("%w: trace exceeds %d bytes", ErrRunInvalid, MaxTraceFileBytes)
		}
		seq = len(events)
		size = info.Size()
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, fmt.Errorf("cannot open trace: %w", err)
		}
	case errors.Is(err, fs.ErrNotExist):
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return nil, fmt.Errorf("cannot create trace: %w", err)
		}
	default:
		return nil, fmt.Errorf("cannot inspect trace: %w", err)
	}
	return &TraceWriter{file: f, seq: seq, size: size, now: now}, nil
}

// Append writes one event with the next sequence number and timestamp. It
// refuses to exceed the trace event-count, per-line, or total-size limits.
func (w *TraceWriter) Append(ev TraceEvent) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seq >= MaxTraceEvents {
		return fmt.Errorf("trace would exceed the maximum of %d events", MaxTraceEvents)
	}
	ev.SchemaVersion = TraceSchemaVersion
	ev.Sequence = w.seq + 1
	ev.Time = w.now().UTC()
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if len(line) > MaxTraceLineBytes {
		return fmt.Errorf("trace event exceeds the maximum line size of %d bytes", MaxTraceLineBytes)
	}
	if w.size+int64(len(line)) > MaxTraceFileBytes {
		return fmt.Errorf("trace would exceed the maximum size of %d bytes", MaxTraceFileBytes)
	}
	if _, err := w.file.Write(line); err != nil {
		return err
	}
	w.seq++
	w.size += int64(len(line))
	return nil
}

// Close closes the trace file.
func (w *TraceWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
