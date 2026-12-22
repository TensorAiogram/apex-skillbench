package runner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func traceLine(seq int, now time.Time) string {
	data, _ := json.Marshal(TraceEvent{
		SchemaVersion: TraceSchemaVersion,
		Sequence:      seq,
		Time:          now,
		Event:         EventRunCreated,
	})
	return string(data)
}

func TestTraceTotalFileSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), TraceFileName)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxTraceFileBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTrace(path); err == nil {
		t.Fatal("ReadTrace accepted an oversized trace file")
	}
	if _, err := OpenTraceWriter(path, nil); err == nil {
		t.Fatal("OpenTraceWriter accepted an oversized trace file")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != MaxTraceFileBytes+1 {
		t.Fatalf("oversized trace was resized to %d bytes", info.Size())
	}
}

func TestTraceEventCountLimit(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var b strings.Builder
	for i := 1; i <= MaxTraceEvents+1; i++ {
		b.WriteString(traceLine(i, now))
		b.WriteByte('\n')
	}
	path := filepath.Join(t.TempDir(), TraceFileName)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTrace(path); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Fatalf("ReadTrace error = %v, want event count limit", err)
	}
	if _, err := OpenTraceWriter(path, nil); err == nil {
		t.Fatal("OpenTraceWriter accepted a trace over the event limit")
	}
}

func TestTraceWriterAppendLimits(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t.Run("event count", func(t *testing.T) {
		var b strings.Builder
		for i := 1; i <= MaxTraceEvents; i++ {
			b.WriteString(traceLine(i, now))
			b.WriteByte('\n')
		}
		path := filepath.Join(t.TempDir(), TraceFileName)
		before := []byte(b.String())
		if err := os.WriteFile(path, before, 0o644); err != nil {
			t.Fatal(err)
		}
		w, err := OpenTraceWriter(path, func() time.Time { return now })
		if err != nil {
			t.Fatalf("OpenTraceWriter: %v", err)
		}
		if err := w.Append(TraceEvent{Event: EventEvaluationStarted}); err == nil {
			t.Fatal("Append exceeded the event count limit")
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatal("failed Append modified the trace file")
		}
	})

	t.Run("line size", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), TraceFileName)
		w, err := OpenTraceWriter(path, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		huge := TraceEvent{Event: EventCheckCompleted, CheckID: strings.Repeat("a", MaxTraceLineBytes+1)}
		if err := w.Append(huge); err == nil {
			t.Fatal("Append accepted an oversized event line")
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != 0 {
			t.Fatalf("failed Append wrote %d bytes", info.Size())
		}
	})

	t.Run("total size", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), TraceFileName)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		w := &TraceWriter{file: f, size: MaxTraceFileBytes, now: func() time.Time { return now }}
		if err := w.Append(TraceEvent{Event: EventRunCreated}); err == nil {
			t.Fatal("Append exceeded the total trace size limit")
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != 0 {
			t.Fatalf("failed Append wrote %d bytes", info.Size())
		}
	})
}

func TestReadTraceRejectsOversizedLine(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), TraceFileName)
	content := fmt.Sprintf(`{"schema_version": 1, "sequence": 1, "time": %q, "event": "run_created", "padding": %q}`+"\n",
		now.Format(time.RFC3339Nano), strings.Repeat("x", MaxTraceLineBytes))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTrace(path); err == nil {
		t.Fatal("expected oversized line error")
	}
}
