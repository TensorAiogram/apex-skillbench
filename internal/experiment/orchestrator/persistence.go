package orchestrator

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const (
	OrchestrationDirName      = "orchestration"
	ManifestFileName          = "manifest.json"
	ManifestHashFileName      = "manifest.sha256"
	StateDirName              = "state"
	StateFileName             = "state.json"
	EventsFileName            = "events.jsonl"
	TransactionFileName       = "transaction.json"
	PolicyDirName             = "policy"
	InitialPolicyFileName     = "initial.json"
	InitialPolicyHashFileName = "initial.sha256"
	CancellationFileName      = "cancellation.json"
	CancellationHashFileName  = "cancellation.sha256"
	ExecutionLockFileName     = "execution.lock"
	TransactionLockFileName   = "transaction.lock"
)

func decodeStrictJSON(data []byte, v any) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("JSON is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra struct{}
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON value")
		}
		return err
	}
	return nil
}

func ensureNoSymlinkComponents(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	vol := filepath.VolumeName(abs)
	cur := vol + string(filepath.Separator)
	if vol == "" {
		cur = string(filepath.Separator)
	}
	rel, err := filepath.Rel(cur, abs)
	if err != nil {
		return err
	}
	if rel == "." || rel == "" {
		return nil
	}
	for _, part := range stringsSplitSafe(rel) {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path contains symbolic link: %s", cur)
		}
	}
	return nil
}

func stringsSplitSafe(rel string) []string {
	if rel == "" || rel == "." {
		return nil
	}
	return splitBySeparator(rel)
}

func splitBySeparator(rel string) []string {
	var out []string
	for {
		part := filepath.Base(rel)
		if part == "." || part == "" {
			break
		}
		out = append([]string{part}, out...)
		parent := filepath.Dir(rel)
		if parent == "." || parent == rel {
			break
		}
		rel = parent
	}
	return out
}

func readBoundedRegular(path string, limit int64) ([]byte, error) {
	if err := ensureNoSymlinkComponents(path); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: symbolic link: %s", ErrCorrupt, path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: not a regular file: %s", ErrCorrupt, path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", ErrCorrupt, limit)
	}
	f, err := openFileNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		return nil, closeWithError(f, err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, closeWithError(f, fmt.Errorf("%w: file changed while opening", ErrCorrupt))
	}
	data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
	closeErr := f.Close()
	if readErr != nil || closeErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", ErrCorrupt, limit)
	}
	return data, nil
}

func verifyHash(path string, data []byte) error {
	value, err := readBoundedRegular(path, 65)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: hash sidecar missing", ErrIncomplete)
		}
		return fmt.Errorf("%w: cannot read hash sidecar: %v", ErrCorrupt, err)
	}
	if len(value) != 65 || value[64] != '\n' {
		return fmt.Errorf("%w: malformed hash sidecar", ErrCorrupt)
	}
	if string(value[:64]) != sha256Bytes(data) {
		return fmt.Errorf("%w: artifact hash mismatch", ErrCorrupt)
	}
	return nil
}

func readStrictJSON(path string, limit int64, v any) error {
	data, err := readBoundedRegular(path, limit)
	if err != nil {
		return err
	}
	if err := decodeStrictJSON(data, v); err != nil {
		return fmt.Errorf("%w: cannot decode JSON: %v", ErrCorrupt, err)
	}
	return nil
}

func readEvents(path string) ([]OrchestrationEvent, []byte, error) {
	data, err := readBoundedRegular(path, MaxEventBytes)
	if err != nil {
		return nil, nil, err
	}
	if len(data) == 0 {
		return nil, data, fmt.Errorf("%w: event log is empty", ErrCorrupt)
	}
	if data[len(data)-1] != '\n' {
		return nil, data, fmt.Errorf("%w: event log is not newline-terminated", ErrCorrupt)
	}
	var events []OrchestrationEvent
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64<<10), MaxEventLineBytes)
	for scanner.Scan() {
		if len(events) >= MaxEventCount {
			return nil, data, fmt.Errorf("%w: event count exceeds %d", ErrCorrupt, MaxEventCount)
		}
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			return nil, data, fmt.Errorf("%w: empty event line", ErrCorrupt)
		}
		var event OrchestrationEvent
		if err := decodeStrictJSON(line, &event); err != nil {
			return nil, data, fmt.Errorf("%w: invalid event JSON: %v", ErrCorrupt, err)
		}
		if err := event.Validate(); err != nil {
			return nil, data, err
		}
		if event.Sequence != int64(len(events)+1) {
			return nil, data, fmt.Errorf("%w: event sequence gap or duplicate", ErrCorrupt)
		}
		if len(events) > 0 && event.Time.Before(events[len(events)-1].Time) {
			return nil, data, fmt.Errorf("%w: event timestamp moved backwards", ErrCorrupt)
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, data, fmt.Errorf("%w: cannot scan event log: %v", ErrCorrupt, err)
	}
	return events, data, nil
}

func readEventPrefix(data []byte, expectedCount int) ([]OrchestrationEvent, []byte, error) {
	if len(data) == 0 {
		if expectedCount == 0 {
			return nil, data, nil
		}
		return nil, data, fmt.Errorf("%w: missing prior event prefix", ErrCorrupt)
	}
	if data[len(data)-1] != '\n' {
		return nil, data, fmt.Errorf("%w: prior event prefix is not newline-terminated", ErrCorrupt)
	}
	var events []OrchestrationEvent
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64<<10), MaxEventLineBytes)
	for scanner.Scan() {
		var event OrchestrationEvent
		line := scanner.Bytes()
		if err := decodeStrictJSON(line, &event); err != nil {
			return nil, data, fmt.Errorf("%w: invalid prior event: %v", ErrCorrupt, err)
		}
		if err := event.Validate(); err != nil {
			return nil, data, err
		}
		if event.Sequence != int64(len(events)+1) {
			return nil, data, ErrCorrupt
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, data, ErrCorrupt
	}
	if len(events) != expectedCount {
		return nil, data, ErrCorrupt
	}
	return events, data, nil
}
