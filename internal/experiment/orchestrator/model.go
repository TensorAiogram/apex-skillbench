// Package orchestrator defines the Phase 5C.1 orchestration metadata foundation.
// It deliberately does not execute trials, Agents, benchmarks, or providers.
package orchestrator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	SchemaVersion             = 1
	StateSchemaVersion        = 1
	ManifestSchemaVersion     = 1
	PolicySchemaVersion       = 1
	EventSchemaVersion        = 1
	TransactionSchemaVersion  = 1
	CancellationSchemaVersion = 1
	MaxManifestBytes          = 1 << 20
	MaxStateBytes             = 1 << 20
	MaxPolicyBytes            = 1 << 20
	MaxEventBytes             = 4 << 20
	MaxEventLineBytes         = 1 << 20
	MaxEventCount             = 100000
	MaxTransactionBytes       = 8 << 20
	MaxDetailBytes            = 1024
)

var (
	ErrNotFound   = errors.New("orchestration artifact not found")
	ErrCorrupt    = errors.New("corrupt orchestration artifact")
	ErrIncomplete = errors.New("incomplete orchestration metadata")
	ErrImmutable  = errors.New("orchestration artifact is immutable")
	ErrLocked     = errors.New("orchestration artifact is locked")
)

var orchestrationIDPattern = regexp.MustCompile(`^orch-[0-9a-f]{16}$`)
var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type Status string

const (
	StatusInitialized Status = "initialized"
	StatusReady       Status = "ready"
	StatusCancelling  Status = "cancelling"
	StatusCancelled   Status = "cancelled"
	StatusCorrupt     Status = "corrupt"
)

func ValidStatus(status Status) bool {
	switch status {
	case StatusInitialized, StatusReady, StatusCancelling, StatusCancelled, StatusCorrupt:
		return true
	default:
		return false
	}
}

func ValidTransition(from, to Status) bool {
	switch from {
	case StatusInitialized:
		return to == StatusReady || to == StatusCancelling || to == StatusCancelled || to == StatusCorrupt
	case StatusReady:
		return to == StatusCancelling || to == StatusCancelled || to == StatusCorrupt
	case StatusCancelling:
		return to == StatusCancelled || to == StatusCorrupt
	case StatusCancelled, StatusCorrupt:
		return false
	default:
		return false
	}
}

func validOrchestrationID(id string) bool {
	return orchestrationIDPattern.MatchString(id)
}

func validateDigest(field, value string) error {
	if value == "" || !digestPattern.MatchString(value) {
		return fmt.Errorf("%w: %s must be 64 lowercase hex characters", ErrCorrupt, field)
	}
	return nil
}

func hasControl(value string) bool {
	if !utf8.ValidString(value) {
		return true
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func marshalJSON(v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func sha256Bytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func canonicalHash(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return sha256Bytes(data), nil
}

func validIdentifier(id string) bool {
	if id == "" || len(id) > 96 {
		return false
	}
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			continue
		}
		return false
	}
	return !strings.HasPrefix(id, "-") && !strings.HasSuffix(id, "-") && !strings.Contains(id, "--")
}

func utcNow(now func() time.Time) time.Time {
	if now == nil {
		return time.Now().UTC()
	}
	return now().UTC()
}
