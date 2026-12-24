package strict

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Defensive representational bounds. These are NOT approved ceilings or
// defaults; every actual value must still be explicitly chosen and approved.
// They reject absurd values that would overflow unit conversions or make a
// policy nonsensical.
const (
	maxCPUQuotaMicrosecondsPerPeriod = int64(1_000_000_000_000)       // 10^12 microseconds
	maxMemoryOrStorageBytes          = int64(1) << 50                 // 1 PiB
	maxTasksOrOpenFiles              = int64(1) << 30                 // ~1.07 billion
	maxWallTimeSeconds               = int64(10 * 365 * 24 * 60 * 60) // 10 years
	maxIOBytesPerSecond              = int64(1) << 50                 // 1 PiB/s
)

// ResourcePolicySchemaVersion is the only supported resource policy schema.
const ResourcePolicySchemaVersion = "1"

// ResourcePolicy is a complete, versioned and explicitly approved policy.
// Every ceiling is a pointer with no default. Missing, zero (except swap, where
// zero explicitly means no swap) or unapproved values refuse execution. This
// package supplies no numeric ceiling and no fallback policy.
type ResourcePolicy struct {
	SchemaVersion string `json:"schema_version"`
	PolicyID      string `json:"policy_id"`
	Revision      uint64 `json:"revision"`
	Approved      bool   `json:"approved"`
	ApprovalRef   string `json:"approval_reference"`

	CPUQuotaMicrosecondsPerPeriod     *int64 `json:"cpu_quota_microseconds_per_period"`
	MemoryMaxBytes                    *int64 `json:"memory_max_bytes"`
	MemorySwapMaxBytes                *int64 `json:"memory_swap_max_bytes"`
	TasksMax                          *int64 `json:"tasks_max"`
	OpenFilesMax                      *int64 `json:"open_files_max"`
	FileSizeMaxBytes                  *int64 `json:"file_size_max_bytes"`
	WorkspaceMaxBytes                 *int64 `json:"workspace_max_bytes"`
	WallTimeSeconds                   *int64 `json:"wall_time_seconds"`
	OutputMaxBytes                    *int64 `json:"output_max_bytes"`
	IOReadBandwidthMaxBytesPerSecond  *int64 `json:"io_read_bandwidth_max_bytes_per_second"`
	IOWriteBandwidthMaxBytesPerSecond *int64 `json:"io_write_bandwidth_max_bytes_per_second"`
}

func requiredPositive(name string, v *int64, allowZero bool, max int64) error {
	if v == nil {
		return fmt.Errorf("strict: resource policy field %s is required and has no default", name)
	}
	if *v < 0 || (*v == 0 && !allowZero) {
		if allowZero {
			return fmt.Errorf("strict: resource policy field %s must be non-negative", name)
		}
		return fmt.Errorf("strict: resource policy field %s must be positive", name)
	}
	if *v > max {
		return fmt.Errorf("strict: resource policy field %s exceeds defensive schema bound %d", name, max)
	}
	return nil
}

// Validate checks completeness and approval-independent structural rules.
func (p ResourcePolicy) Validate() error {
	if p.SchemaVersion != ResourcePolicySchemaVersion {
		return fmt.Errorf("strict: resource policy schema_version must be %q", ResourcePolicySchemaVersion)
	}
	if !isSafeID(p.PolicyID, 1, 128) {
		return errors.New("strict: resource policy_id is invalid")
	}
	if p.Revision == 0 {
		return errors.New("strict: resource policy revision must be positive")
	}
	if p.Approved {
		if err := validateApprovalRef(p.ApprovalRef); err != nil {
			return err
		}
	}
	checks := []struct {
		name      string
		v         *int64
		allowZero bool
		max       int64
	}{
		{"cpu_quota_microseconds_per_period", p.CPUQuotaMicrosecondsPerPeriod, false, maxCPUQuotaMicrosecondsPerPeriod},
		{"memory_max_bytes", p.MemoryMaxBytes, false, maxMemoryOrStorageBytes},
		{"memory_swap_max_bytes", p.MemorySwapMaxBytes, true, maxMemoryOrStorageBytes},
		{"tasks_max", p.TasksMax, false, maxTasksOrOpenFiles},
		{"open_files_max", p.OpenFilesMax, false, maxTasksOrOpenFiles},
		{"file_size_max_bytes", p.FileSizeMaxBytes, false, maxMemoryOrStorageBytes},
		{"workspace_max_bytes", p.WorkspaceMaxBytes, false, maxMemoryOrStorageBytes},
		{"wall_time_seconds", p.WallTimeSeconds, false, maxWallTimeSeconds},
		{"output_max_bytes", p.OutputMaxBytes, false, maxMemoryOrStorageBytes},
		{"io_read_bandwidth_max_bytes_per_second", p.IOReadBandwidthMaxBytesPerSecond, false, maxIOBytesPerSecond},
		{"io_write_bandwidth_max_bytes_per_second", p.IOWriteBandwidthMaxBytesPerSecond, false, maxIOBytesPerSecond},
	}
	for _, c := range checks {
		if err := requiredPositive(c.name, c.v, c.allowZero, c.max); err != nil {
			return err
		}
	}
	return nil
}

func validateApprovalRef(ref string) error {
	if ref == "" || len(ref) > 256 || !hasOnlyPrintable(ref) || strings.TrimSpace(ref) == "" {
		return errors.New("strict: approved resource policy requires a printable nonblank approval_reference")
	}
	for _, r := range ref {
		if r == '\n' || r == '\r' || r == '\t' {
			return errors.New("strict: approval_reference must be a single line")
		}
	}
	return nil
}

// ExecutionAllowed is fail-closed. It performs structural validation and an
// explicit approval check, then refuses every request because no signed
// approval authority, policy loader or cgroup/rlimit enforcement exists in this
// package. Approved=true and ApprovalRef are structural declarations, not
// independently verified authorization. Validate inspects structure only.
func (p ResourcePolicy) ExecutionAllowed() error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("strict: resource policy refused: %w", err)
	}
	if !p.Approved {
		return errors.New("strict: resource policy is not explicitly approved; execution unavailable")
	}
	return errors.New("strict: resource policy is structurally complete and marked approved, but approval authenticity and runtime ceiling enforcement are not established; strict execution unavailable")
}

// RequireEnforceableApproval is an explicit refusal seam kept for callers that
// want to distinguish structural validation from enforceable authorization. It
// always refuses after structural validation for the same reason as
// ExecutionAllowed.
func (p ResourcePolicy) RequireEnforceableApproval() error {
	return p.ExecutionAllowed()
}

// Hash returns the canonical SHA-256 digest of the policy. It binds the
// approval status, reference and every ceiling value.
func (p ResourcePolicy) Hash() (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("strict: resource policy encoding: %w", err)
	}
	h := sha256.New()
	h.Write([]byte("apex.strict.resource.policy.v1\n"))
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ParseResourcePolicy strictly decodes a resource policy, rejecting duplicate
// keys, unknown fields and trailing data. Approval is still checked separately
// by ExecutionAllowed.
func ParseResourcePolicy(data []byte) (ResourcePolicy, error) {
	var p ResourcePolicy
	if err := DecodeStrictJSON(data, &p); err != nil {
		return ResourcePolicy{}, err
	}
	if err := p.Validate(); err != nil {
		return ResourcePolicy{}, err
	}
	return p, nil
}
