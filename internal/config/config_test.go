package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

func TestDefaultIsValid(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("default configuration is invalid: %v", err)
	}
}

func TestWriteNewThenLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)

	want := Default()
	want.Runner.TimeoutSeconds = 42

	if err := want.WriteNew(path); err != nil {
		t.Fatalf("WriteNew: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got != want {
		t.Fatalf("round trip mismatch: got %+v, want %+v", got, want)
	}
}

func TestLoadEmptyFileUsesDefaults(t *testing.T) {
	got, err := Load(writeTempConfig(t, ""))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got != Default() {
		t.Fatalf("empty file should yield defaults, got %+v", got)
	}
}

func TestLoadRejectsUnknownKey(t *testing.T) {
	_, err := Load(writeTempConfig(t, "schema_version: 1\nbogus: true\n"))
	assertCode(t, err, core.CodeConfig)
}

func TestLoadRejectsOutOfRangeTimeout(t *testing.T) {
	_, err := Load(writeTempConfig(t, "schema_version: 1\nrunner:\n  timeout_seconds: 0\n"))
	assertCode(t, err, core.CodeConfig)
}

func TestLoadRejectsUnsupportedSchemaVersion(t *testing.T) {
	_, err := Load(writeTempConfig(t, "schema_version: 99\n"))
	assertCode(t, err, core.CodeConfig)
}

func TestLoadRejectsEnabledPythonWithoutCommand(t *testing.T) {
	content := "schema_version: 1\nevaluator:\n  python_enabled: true\n  python_command: \"  \"\n"
	_, err := Load(writeTempConfig(t, content))
	assertCode(t, err, core.CodeConfig)
}

func TestLoadMissingFileIsConfigError(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "absent.yaml"))
	assertCode(t, err, core.CodeConfig)
}

func TestWriteNewRefusesToOverwrite(t *testing.T) {
	path := writeTempConfig(t, "original content\n")

	err := Default().WriteNew(path)
	assertCode(t, err, core.CodeExists)

	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("reading file: %v", readErr)
	}
	if string(data) != "original content\n" {
		t.Fatalf("existing file was modified: %q", data)
	}
}

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing temp configuration: %v", err)
	}
	return path
}

func assertCode(t *testing.T, err error, want core.Code) {
	t.Helper()
	var coreErr *core.Error
	if !errors.As(err, &coreErr) {
		t.Fatalf("expected *core.Error with code %q, got %v", want, err)
	}
	if coreErr.Code != want {
		t.Fatalf("error code = %q, want %q (error: %v)", coreErr.Code, want, err)
	}
}

func TestRunnerTimeoutCeilingIsIntentionalAndEnforced(t *testing.T) {
	cfg := Default()
	cfg.Runner.TimeoutSeconds = maxTimeoutSeconds
	if err := cfg.Validate(); err != nil {
		t.Fatalf("runner timeout at %d seconds should be accepted: %v", maxTimeoutSeconds, err)
	}
	cfg.Runner.TimeoutSeconds = maxTimeoutSeconds + 1
	if err := cfg.Validate(); err == nil {
		t.Fatalf("runner timeout above %d seconds must be rejected", maxTimeoutSeconds)
	} else {
		assertCode(t, err, core.CodeConfig)
	}
}
