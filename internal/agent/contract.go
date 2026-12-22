// Package agent defines the provider-neutral Agent Adapter contract and shared
// bounded process helpers. It contains no provider-specific integration.
package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// SchemaVersion identifies the persisted layout of Result.
const SchemaVersion = 1

// Resource bounds for adapter metadata and results.
const (
	MaxFinalResponseBytes = 64 << 10
	MaxErrorBytes         = 2 << 10
	MaxSessionIDBytes     = 256
	MaxIdentityBytes      = 64
	MaxModelBytes         = 256
)

// Execution statuses reported by an adapter.
const (
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusTimedOut  = "timed_out"
	StatusCancelled = "cancelled"
)

// Skill invocation evidence states. Invocation is set only from verified
// adapter events; otherwise it remains unknown.
const (
	InvocationInvoked = "invoked"
	InvocationUnknown = "unknown"
)

// Identity identifies an adapter implementation and its detected version.
type Identity struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
}

// Capabilities describes optional adapter features. A false value means the
// adapter makes no claim to support the feature.
type Capabilities struct {
	PromptExecution    bool `json:"prompt_execution"`
	WorkingDirectory   bool `json:"working_directory"`
	ModelSelection     bool `json:"model_selection"`
	AgentSelection     bool `json:"agent_selection"`
	Timeout            bool `json:"timeout"`
	Cancellation       bool `json:"cancellation"`
	BoundedOutput      bool `json:"bounded_output"`
	SkillMounting      bool `json:"skill_mounting"`
	SessionID          bool `json:"session_id"`
	UsageMetrics       bool `json:"usage_metrics"`
	CostMetrics        bool `json:"cost_metrics"`
	StructuredJSONL    bool `json:"structured_jsonl"`
	ProfilePermissions bool `json:"profile_permissions"`
}

// SkillRef identifies a validated Skill made available to the run.
type SkillRef struct {
	ID          string `json:"id"`
	ContentHash string `json:"content_hash"`
}

// SkillResult distinguishes explicit supply and mount availability from
// discovery and invocation evidence. Discovery is nil when the adapter exposes
// no verified discovery event; invocation remains unknown without completed
// invocation evidence.
type SkillResult struct {
	ID          string `json:"id"`
	ContentHash string `json:"content_hash"`
	Supplied    bool   `json:"supplied"`
	Available   bool   `json:"available"`
	Discovered  *bool  `json:"discovered,omitempty"`
	Invocation  string `json:"invocation"`
}

// Request is one provider-neutral agent execution request.
type Request struct {
	Prompt         string
	WorkingDir     string
	Model          string
	Agent          string
	Skills         []SkillRef
	MaxOutputBytes int64
}

// ErrorInfo is a bounded, classified adapter or provider failure.
type ErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Usage holds only measured values reported by the adapter. Absent fields were
// not reliably reported and are never replaced with estimates.
type Usage struct {
	InputTokens      int64    `json:"input_tokens"`
	OutputTokens     int64    `json:"output_tokens"`
	ReasoningTokens  *int64   `json:"reasoning_tokens,omitempty"`
	CacheReadTokens  *int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64   `json:"cache_write_tokens,omitempty"`
	TotalCostUSD     *float64 `json:"total_cost_usd,omitempty"`
}

// Result is the versioned, structured outcome of one adapter execution.
type Result struct {
	SchemaVersion          int           `json:"schema_version"`
	Adapter                Identity      `json:"adapter"`
	Capabilities           Capabilities  `json:"capabilities"`
	Status                 string        `json:"status"`
	RequestedModel         string        `json:"requested_model,omitempty"`
	ResolvedModel          string        `json:"resolved_model,omitempty"`
	SessionID              string        `json:"session_id,omitempty"`
	StartedAt              time.Time     `json:"started_at"`
	CompletedAt            time.Time     `json:"completed_at"`
	ExitCode               *int          `json:"exit_code,omitempty"`
	FinalResponse          string        `json:"final_response,omitempty"`
	FinalResponseTruncated bool          `json:"final_response_truncated,omitempty"`
	Error                  *ErrorInfo    `json:"error,omitempty"`
	Skills                 []SkillResult `json:"skills,omitempty"`
	Usage                  *Usage        `json:"usage,omitempty"`
}

// Adapter is the provider-neutral execution contract.
type Adapter interface {
	ID() string
	Capabilities() Capabilities
	Run(ctx context.Context, req Request) (Result, error)
}

// Validation sentinel.
var ErrInvalidResult = errors.New("invalid agent result")

var (
	identifierPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	errorCodePattern  = regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)*$`)
	digestPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidateResult checks that r is internally consistent, bounded, and uses
// only known fields and values.
func ValidateResult(r Result) error {
	if r.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: unsupported schema_version %d", ErrInvalidResult, r.SchemaVersion)
	}
	if err := validateIdentifier("adapter.id", r.Adapter.ID); err != nil {
		return err
	}
	if r.Adapter.Version == "" || len(r.Adapter.Version) > MaxIdentityBytes || hasUnsafeText(r.Adapter.Version) {
		return fmt.Errorf("%w: invalid adapter.version", ErrInvalidResult)
	}
	switch r.Status {
	case StatusCompleted, StatusFailed, StatusTimedOut, StatusCancelled:
	default:
		return fmt.Errorf("%w: unknown status %q", ErrInvalidResult, r.Status)
	}
	if r.StartedAt.IsZero() || r.CompletedAt.IsZero() {
		return fmt.Errorf("%w: started_at and completed_at are required", ErrInvalidResult)
	}
	if r.CompletedAt.Before(r.StartedAt) {
		return fmt.Errorf("%w: completed_at precedes started_at", ErrInvalidResult)
	}
	if r.RequestedModel != "" && !validOptionalText(r.RequestedModel, MaxModelBytes) {
		return fmt.Errorf("%w: invalid requested_model", ErrInvalidResult)
	}
	if r.ResolvedModel != "" && !validOptionalText(r.ResolvedModel, MaxModelBytes) {
		return fmt.Errorf("%w: invalid resolved_model", ErrInvalidResult)
	}
	if r.SessionID != "" && !validOptionalText(r.SessionID, MaxSessionIDBytes) {
		return fmt.Errorf("%w: invalid session_id", ErrInvalidResult)
	}
	if len(r.FinalResponse) > MaxFinalResponseBytes {
		return fmt.Errorf("%w: final_response exceeds %d bytes", ErrInvalidResult, MaxFinalResponseBytes)
	}
	if r.FinalResponseTruncated && len(r.FinalResponse) == 0 {
		return fmt.Errorf("%w: final_response_truncated without final_response", ErrInvalidResult)
	}
	if r.Error != nil {
		if r.Error.Code == "" || len(r.Error.Code) > MaxIdentityBytes || !errorCodePattern.MatchString(r.Error.Code) {
			return fmt.Errorf("%w: invalid error code %q", ErrInvalidResult, r.Error.Code)
		}
		if r.Error.Message == "" || len(r.Error.Message) > MaxErrorBytes {
			return fmt.Errorf("%w: invalid error message", ErrInvalidResult)
		}
	}
	if r.Status == StatusCompleted && r.Error != nil {
		return fmt.Errorf("%w: completed result must not include an error", ErrInvalidResult)
	}
	if r.Status != StatusCompleted && r.Error == nil {
		return fmt.Errorf("%w: non-completed result requires an error", ErrInvalidResult)
	}
	if r.ExitCode != nil && *r.ExitCode < 0 {
		return fmt.Errorf("%w: exit_code must be non-negative when recorded", ErrInvalidResult)
	}
	if r.Usage != nil {
		u := r.Usage
		if u.InputTokens < 0 || u.OutputTokens < 0 ||
			(u.ReasoningTokens != nil && *u.ReasoningTokens < 0) ||
			(u.CacheReadTokens != nil && *u.CacheReadTokens < 0) ||
			(u.CacheWriteTokens != nil && *u.CacheWriteTokens < 0) {
			return fmt.Errorf("%w: negative usage value", ErrInvalidResult)
		}
		if u.TotalCostUSD != nil && (math.IsNaN(*u.TotalCostUSD) || math.IsInf(*u.TotalCostUSD, 0) || *u.TotalCostUSD < 0) {
			return fmt.Errorf("%w: invalid total_cost_usd", ErrInvalidResult)
		}
	}
	seenSkills := make(map[string]bool, len(r.Skills))
	for _, s := range r.Skills {
		if err := validateIdentifier("skill.id", s.ID); err != nil {
			return err
		}
		if seenSkills[s.ID] {
			return fmt.Errorf("%w: duplicate skill %q", ErrInvalidResult, s.ID)
		}
		seenSkills[s.ID] = true
		if !digestPattern.MatchString(s.ContentHash) {
			return fmt.Errorf("%w: invalid content_hash for skill %q", ErrInvalidResult, s.ID)
		}
		if s.Available && !s.Supplied {
			return fmt.Errorf("%w: available skill %q was not explicitly supplied", ErrInvalidResult, s.ID)
		}
		if s.Discovered != nil && *s.Discovered && (!s.Supplied || !s.Available) {
			return fmt.Errorf("%w: discovered skill %q was not supplied and available", ErrInvalidResult, s.ID)
		}
		if s.Invocation != InvocationInvoked && s.Invocation != InvocationUnknown {
			return fmt.Errorf("%w: invalid invocation for skill %q", ErrInvalidResult, s.ID)
		}
		if s.Invocation == InvocationInvoked && (s.Discovered == nil || !*s.Discovered) {
			return fmt.Errorf("%w: invoked skill %q lacks discovery evidence", ErrInvalidResult, s.ID)
		}
	}
	return nil
}

func validateIdentifier(field, value string) error {
	if value == "" || len(value) > MaxIdentityBytes || !identifierPattern.MatchString(value) {
		return fmt.Errorf("%w: invalid %s %q", ErrInvalidResult, field, value)
	}
	return nil
}

func validOptionalText(s string, max int) bool {
	return len(s) <= max && s != "" && !hasUnsafeText(s)
}

func hasUnsafeText(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

var credentialPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)((?:api[_-]?key|secret|password|passwd|token|authorization)\s*[=:]\s*)[^\s"'&]+`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)(https?://)[^/@\s]+:[^/@\s]+@`), "${1}[redacted]@"},
	{regexp.MustCompile(`(?i)([?&](?:api[_-]?key|secret|password|passwd|token|authorization)=)[^&\s"']+`), "${1}[redacted]"},
	{regexp.MustCompile(`sk-[A-Za-z0-9_-]{4,}`), "[redacted]"},
}

// RedactSecrets removes common credential-looking tokens from s without
// trimming or truncating it. It is a best-effort scrubber, not a guarantee
// that arbitrary sensitive data is absent; callers must still bound output and
// avoid persisting credentials in the first place.
func RedactSecrets(s string) string {
	for _, pattern := range credentialPatterns {
		s = pattern.re.ReplaceAllString(s, pattern.repl)
	}
	return s
}

// SanitizeErrorMessage bounds and removes common credential-looking tokens
// from provider output before it is persisted or shown.
func SanitizeErrorMessage(s string) string {
	s = RedactSecrets(strings.TrimSpace(s))
	if len(s) > MaxErrorBytes {
		s = s[:MaxErrorBytes]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}
