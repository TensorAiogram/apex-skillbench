package agent

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

const testHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func validResult() Result {
	started := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	return Result{
		SchemaVersion: SchemaVersion,
		Adapter:       Identity{ID: "fake-adapter", Version: "1.2.3"},
		Capabilities: Capabilities{
			PromptExecution:  true,
			WorkingDirectory: true,
		},
		Status:         StatusCompleted,
		RequestedModel: "fake/model",
		SessionID:      "session-1",
		StartedAt:      started,
		CompletedAt:    started.Add(time.Second),
		FinalResponse:  "done",
		Skills: []SkillResult{{
			ID:          "allowed-skill",
			ContentHash: testHash,
			Supplied:    true,
			Available:   true,
			Invocation:  InvocationUnknown,
		}},
	}
}

func TestValidateResultAcceptsValidResults(t *testing.T) {
	zero := 0
	reasoning := int64(3)
	cost := 0.25
	valid := []Result{
		func() Result { r := validResult(); return r }(),
		func() Result {
			r := validResult()
			r.Status = StatusFailed
			r.Error = &ErrorInfo{Code: "provider_error", Message: "provider failed"}
			r.ExitCode = &zero
			r.Usage = &Usage{InputTokens: 10, OutputTokens: 20, ReasoningTokens: &reasoning, TotalCostUSD: &cost}
			return r
		}(),
		func() Result {
			r := validResult()
			r.Status = StatusTimedOut
			r.Error = &ErrorInfo{Code: "agent_timeout", Message: "timed out"}
			return r
		}(),
		func() Result {
			r := validResult()
			r.Status = StatusCancelled
			r.Error = &ErrorInfo{Code: "agent_cancelled", Message: "cancelled"}
			r.FinalResponse = ""
			return r
		}(),
	}
	for i, r := range valid {
		if err := ValidateResult(r); err != nil {
			t.Errorf("valid result %d rejected: %v", i, err)
		}
	}
}

func TestValidateResultRejectsInvalidResults(t *testing.T) {
	started := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	negative := -1
	nan := math.NaN()
	longResponse := strings.Repeat("a", MaxFinalResponseBytes+1)
	longError := strings.Repeat("e", MaxErrorBytes+1)
	cases := []struct {
		name   string
		mutate func(*Result)
	}{
		{"wrong schema", func(r *Result) { r.SchemaVersion = 2 }},
		{"invalid adapter id", func(r *Result) { r.Adapter.ID = "Fake_Adapter" }},
		{"missing version", func(r *Result) { r.Adapter.Version = "" }},
		{"unsafe version", func(r *Result) { r.Adapter.Version = "1.0\n2.0" }},
		{"unknown status", func(r *Result) { r.Status = "maybe" }},
		{"missing started", func(r *Result) { r.StartedAt = time.Time{} }},
		{"missing completed", func(r *Result) { r.CompletedAt = time.Time{} }},
		{"completed before started", func(r *Result) { r.CompletedAt = started.Add(-time.Second) }},
		{"completed with error", func(r *Result) { r.Error = &ErrorInfo{Code: "x", Message: "y"} }},
		{"failed without error", func(r *Result) { r.Status = StatusFailed }},
		{"empty error message", func(r *Result) {
			r.Status = StatusFailed
			r.Error = &ErrorInfo{Code: "x", Message: ""}
		}},
		{"error too long", func(r *Result) {
			r.Status = StatusFailed
			r.Error = &ErrorInfo{Code: "x", Message: longError}
		}},
		{"invalid error code", func(r *Result) {
			r.Status = StatusFailed
			r.Error = &ErrorInfo{Code: "bad code", Message: "x"}
		}},
		{"response too long", func(r *Result) { r.FinalResponse = longResponse }},
		{"truncated without response", func(r *Result) {
			r.FinalResponse = ""
			r.FinalResponseTruncated = true
		}},
		{"negative exit code", func(r *Result) { r.ExitCode = &negative }},
		{"unsafe model", func(r *Result) { r.RequestedModel = "bad\nmodel" }},
		{"session too long", func(r *Result) { r.SessionID = strings.Repeat("s", MaxSessionIDBytes+1) }},
		{"negative usage", func(r *Result) { r.Usage = &Usage{InputTokens: -1, OutputTokens: 0} }},
		{"nan cost", func(r *Result) { r.Usage = &Usage{TotalCostUSD: &nan} }},
		{"invalid skill id", func(r *Result) { r.Skills[0].ID = "Bad_Skill" }},
		{"invalid skill hash", func(r *Result) { r.Skills[0].ContentHash = "short" }},
		{"invalid invocation", func(r *Result) { r.Skills[0].Invocation = "maybe" }},
		{"available but not supplied", func(r *Result) { r.Skills[0].Supplied = false }},
		{"invocation without discovery", func(r *Result) { r.Skills[0].Invocation = InvocationInvoked }},
		{"discovered but unavailable", func(r *Result) {
			discovered := true
			r.Skills[0].Discovered = &discovered
			r.Skills[0].Available = false
		}},
		{"duplicate skill", func(r *Result) { r.Skills = append(r.Skills, r.Skills[0]) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := validResult()
			tc.mutate(&r)
			err := ValidateResult(r)
			if err == nil {
				t.Fatalf("expected rejection, got valid: %+v", r)
			}
			if !errors.Is(err, ErrInvalidResult) {
				t.Fatalf("error = %v, want ErrInvalidResult", err)
			}
		})
	}
}

func TestSanitizeErrorMessage(t *testing.T) {
	raw := "  Authorization: Bearer tok_abcdef123456 api_key=supersecret sk-1234567890 token: mytoken https://user:pass@provider.invalid/v1?api_key=url-secret  "
	got := SanitizeErrorMessage(raw)
	for _, leaked := range []string{"tok_abcdef123456", "supersecret", "sk-1234567890", "mytoken", "user:pass", "url-secret"} {
		if strings.Contains(got, leaked) {
			t.Errorf("sanitized message still contains %q: %q", leaked, got)
		}
	}
	if !strings.Contains(got, "[redacted]") {
		t.Errorf("sanitized message missing redaction marker: %q", got)
	}
	if strings.HasPrefix(got, " ") || strings.HasSuffix(got, " ") {
		t.Errorf("sanitized message was not trimmed: %q", got)
	}
	huge := strings.Repeat("x", MaxErrorBytes*2)
	if got := SanitizeErrorMessage(huge); len(got) > MaxErrorBytes {
		t.Fatalf("sanitized message length = %d, want <= %d", len(got), MaxErrorBytes)
	}
}

func TestResultJSONUsesStableFieldNames(t *testing.T) {
	data, err := json.Marshal(validResult())
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		"schema_version", "adapter", "capabilities", "status", "requested_model",
		"started_at", "completed_at", "final_response", "skills",
	} {
		if _, ok := decoded[field]; !ok {
			t.Errorf("result JSON missing field %q: %s", field, data)
		}
	}
	skillList, ok := decoded["skills"].([]any)
	if !ok || len(skillList) != 1 {
		t.Fatalf("skills JSON = %#v", decoded["skills"])
	}
	skillJSON, ok := skillList[0].(map[string]any)
	if !ok || skillJSON["supplied"] != true || skillJSON["available"] != true {
		t.Fatalf("Skill evidence JSON = %#v", skillList[0])
	}
	if _, ok := decoded["resolved_model"]; ok {
		t.Errorf("unmeasured resolved_model must be omitted: %s", data)
	}
	if _, ok := decoded["usage"]; ok {
		t.Errorf("unmeasured usage must be omitted: %s", data)
	}
}
