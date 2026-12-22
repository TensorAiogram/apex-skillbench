package opencode

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
)

func testSkillRef(id string) agent.SkillRef {
	return agent.SkillRef{ID: id, ContentHash: strings.Repeat("a", 64)}
}

func TestParseJSONLVerifiedEvents(t *testing.T) {
	stdout := strings.Join([]string{
		`{"type":"step_start","sessionID":"ses_abc","part":{"type":"step-start"}}`,
		`{"type":"text","sessionID":"ses_abc","part":{"type":"text","text":"hello "}}`,
		`{"type":"text","sessionID":"ses_abc","part":{"type":"text","text":"world"}}`,
		`{"type":"tool_use","sessionID":"ses_abc","part":{"type":"tool","tool":"skill","state":{"status":"completed","input":{"id":"allowed-skill"}}}}`,
		`{"type":"tool_use","sessionID":"ses_abc","part":{"type":"tool","tool":"skill","state":{"status":"completed","input":{"id":"other-skill"}}}}`,
		`{"type":"step_finish","sessionID":"ses_abc","part":{"type":"step-finish","reason":"stop","cost":0.25,"tokens":{"input":10,"output":20,"reasoning":3,"cache":{"read":1,"write":2}}}}`,
	}, "\n") + "\n"
	parsed := parseJSONL(stdout, []agent.SkillRef{testSkillRef("allowed-skill")}, nil)
	if parsed.parseErr != nil {
		t.Fatalf("parse error: %v", parsed.parseErr)
	}
	if parsed.eventError != "" {
		t.Fatalf("event error: %q", parsed.eventError)
	}
	if parsed.sessionID != "ses_abc" {
		t.Fatalf("session id = %q", parsed.sessionID)
	}
	if parsed.finalResponse != "hello world" || parsed.finalResponseTruncated {
		t.Fatalf("final response = %q truncated=%v", parsed.finalResponse, parsed.finalResponseTruncated)
	}
	if parsed.eventCount != 6 {
		t.Fatalf("event count = %d", parsed.eventCount)
	}
	if len(parsed.skills) != 1 || parsed.skills[0].Invocation != agent.InvocationInvoked ||
		!parsed.skills[0].Supplied || !parsed.skills[0].Available || parsed.skills[0].Discovered == nil || !*parsed.skills[0].Discovered || parsed.skills[0].ContentHash != testSkillRef("allowed-skill").ContentHash {
		t.Fatalf("skills = %+v", parsed.skills)
	}
	if !parsed.usageOK || parsed.usage == nil {
		t.Fatalf("usage not parsed: %+v", parsed.usage)
	}
	if parsed.usage.InputTokens != 10 || parsed.usage.OutputTokens != 20 || *parsed.usage.ReasoningTokens != 3 ||
		*parsed.usage.CacheReadTokens != 1 || *parsed.usage.CacheWriteTokens != 2 || *parsed.usage.TotalCostUSD != 0.25 {
		t.Fatalf("usage = %+v", parsed.usage)
	}
}

func TestParseJSONLUsageIsOmittedWhenIncompleteOrInvalid(t *testing.T) {
	cases := map[string]string{
		"missing step":     `{"type":"text","text":"hi"}`,
		"missing tokens":   `{"type":"step_finish","part":{"cost":0.1,"tokens":{"input":1,"output":2}}}`,
		"missing cache":    `{"type":"step_finish","part":{"cost":0.1,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":1}}}}`,
		"negative token":   `{"type":"step_finish","part":{"cost":0.1,"tokens":{"input":-1,"output":2,"reasoning":0,"cache":{"read":1,"write":0}}}}`,
		"negative cost":    `{"type":"step_finish","part":{"cost":-0.1,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":1,"write":0}}}}`,
		"non-numeric cost": `{"type":"step_finish","part":{"cost":"free","tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":1,"write":0}}}}`,
	}
	for name, stdout := range cases {
		t.Run(name, func(t *testing.T) {
			parsed := parseJSONL(stdout, nil, nil)
			if parsed.parseErr != nil {
				t.Fatalf("parse error: %v", parsed.parseErr)
			}
			if parsed.usageOK || parsed.usage != nil {
				t.Fatalf("unreliable usage should be absent: ok=%v usage=%+v", parsed.usageOK, parsed.usage)
			}
		})
	}
}

func TestParseJSONLCombinesMultipleStepsAndRejectsPartialReliability(t *testing.T) {
	valid := strings.Join([]string{
		`{"type":"step_start"}`,
		`{"type":"step_finish","part":{"cost":0.25,"tokens":{"input":10,"output":20,"reasoning":1,"cache":{"read":2,"write":3}}}}`,
		`{"type":"step_start"}`,
		`{"type":"step_finish","part":{"cost":0.5,"tokens":{"input":5,"output":6,"reasoning":7,"cache":{"read":8,"write":9}}}}`,
	}, "\n")
	parsed := parseJSONL(valid, nil, nil)
	if !parsed.usageOK || parsed.usage == nil {
		t.Fatalf("usage = %+v ok=%v", parsed.usage, parsed.usageOK)
	}
	if parsed.usage.InputTokens != 15 || parsed.usage.OutputTokens != 26 ||
		*parsed.usage.ReasoningTokens != 8 || *parsed.usage.CacheReadTokens != 10 ||
		*parsed.usage.CacheWriteTokens != 12 || *parsed.usage.TotalCostUSD != 0.75 {
		t.Fatalf("aggregated usage = %+v", parsed.usage)
	}
	partial := valid + "\n" + `{"type":"step_finish","part":{"cost":0.1,"tokens":{"input":1,"output":2}}}`
	parsed = parseJSONL(partial, nil, nil)
	if parsed.usageOK || parsed.usage != nil {
		t.Fatalf("one unreliable step must suppress usage: %+v", parsed.usage)
	}
}

func TestParseJSONLUsageRequiresCompleteBalancedAccounting(t *testing.T) {
	metric := `"cost":0,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}`
	validFinish := `{"type":"step_finish","part":{"cost":0,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}}`
	cases := map[string]struct {
		lines   []string
		wantUse bool
	}{
		"correctly paired step": {
			lines:   []string{`{"type":"step_start"}`, validFinish},
			wantUse: true,
		},
		"multiple balanced steps": {
			lines: []string{
				`{"type":"step_start"}`,
				`{"type":"step_finish","part":{"cost":0.25,"tokens":{"input":10,"output":20,"reasoning":1,"cache":{"read":2,"write":3}}}}`,
				`{"type":"step_start"}`,
				`{"type":"step_finish","part":{"cost":0.5,"tokens":{"input":5,"output":6,"reasoning":7,"cache":{"read":8,"write":9}}}}`,
			},
			wantUse: true,
		},
		"missing final finish": {
			lines: []string{`{"type":"step_start"}`, `{"type":"text","part":{"type":"text","text":"final answer"}}`},
		},
		"nested starts": {
			lines: []string{`{"type":"step_start"}`, `{"type":"step_start"}`, validFinish},
		},
		"finish before start then paired step": {
			lines: []string{validFinish, `{"type":"step_start"}`, validFinish},
		},
		"repeated finish": {
			lines: []string{`{"type":"step_start"}`, validFinish, validFinish},
		},
		"unmatched finish": {
			lines: []string{validFinish},
		},
		"mismatched step counts": {
			lines: []string{`{"type":"step_start"}`, `{"type":"step_start"}`, `{"type":"step_finish","part":{` + metric + `}}`},
		},
		"missing token field": {
			lines: []string{`{"type":"step_start"}`, `{"type":"step_finish","part":{"cost":0}}`},
		},
		"null cost": {
			lines: []string{`{"type":"step_start"}`, `{"type":"step_finish","part":{"cost":null,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}}`},
		},
		"missing cost": {
			lines: []string{`{"type":"step_start"}`, `{"type":"step_finish","part":{"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}}`},
		},
		"negative cost": {
			lines: []string{`{"type":"step_start"}`, `{"type":"step_finish","part":{"cost":-1,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}}`},
		},
		"string cost": {
			lines: []string{`{"type":"step_start"}`, `{"type":"step_finish","part":{"cost":"0","tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}}`},
		},
		"overflowing cost": {
			lines: []string{`{"type":"step_start"}`, `{"type":"step_finish","part":{"cost":1e999,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}}`},
		},
		"cost aggregation overflow": {
			lines: []string{
				`{"type":"step_start"}`,
				`{"type":"step_finish","part":{"cost":1e308,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}}`,
				`{"type":"step_start"}`,
				`{"type":"step_finish","part":{"cost":1e308,"tokens":{"input":1,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}}`,
			},
		},
		"token aggregation overflow": {
			lines: []string{
				`{"type":"step_start"}`,
				`{"type":"step_finish","part":{"cost":0,"tokens":{"input":9223372036854775807,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}}`,
				`{"type":"step_start"}`,
				`{"type":"step_finish","part":{"cost":0,"tokens":{"input":1,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}}`,
			},
		},
		"zero cost is observed": {
			lines:   []string{`{"type":"step_start"}`, `{"type":"step_finish","part":{"cost":0,"tokens":{"input":0,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}}`},
			wantUse: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			parsed := parseJSONL(strings.Join(tc.lines, "\n"), nil, nil)
			if parsed.parseErr != nil {
				t.Fatalf("unexpected parser error: %v", parsed.parseErr)
			}
			if parsed.usageOK != tc.wantUse || (parsed.usage != nil) != tc.wantUse {
				t.Fatalf("usageOK=%v usage=%+v", parsed.usageOK, parsed.usage)
			}
			if name == "multiple balanced steps" && (parsed.usage.InputTokens != 15 || parsed.usage.OutputTokens != 26 || *parsed.usage.TotalCostUSD != .75) {
				t.Fatalf("aggregated usage = %+v", parsed.usage)
			}
			if name == "zero cost is observed" && parsed.usage.TotalCostUSD == nil {
				t.Fatal("measured zero cost must be represented, not omitted")
			}
			if name == "missing final finish" && parsed.finalResponse != "final answer" {
				t.Fatalf("final response lost when usage is incomplete: %q", parsed.finalResponse)
			}
		})
	}
}

func TestParseJSONLSkillInvocationRequiresCompletedKnownSkill(t *testing.T) {
	cases := map[string]string{
		"running":      `{"type":"tool_use","part":{"tool":"skill","state":{"status":"running","input":{"id":"allowed-skill"}}}}`,
		"failed":       `{"type":"tool_use","part":{"tool":"skill","state":{"status":"failed","input":{"id":"allowed-skill"}}}}`,
		"other tool":   `{"type":"tool_use","part":{"tool":"read","state":{"status":"completed","input":{"id":"allowed-skill"}}}}`,
		"missing id":   `{"type":"tool_use","part":{"tool":"skill","state":{"status":"completed","input":{}}}}`,
		"nonstring id": `{"type":"tool_use","part":{"tool":"skill","state":{"status":"completed","input":{"id":7}}}}`,
	}
	for name, stdout := range cases {
		t.Run(name, func(t *testing.T) {
			parsed := parseJSONL(stdout, []agent.SkillRef{testSkillRef("allowed-skill")}, nil)
			if parsed.parseErr != nil {
				t.Fatalf("parse error: %v", parsed.parseErr)
			}
			if parsed.skills[0].Invocation != agent.InvocationUnknown {
				t.Fatalf("invocation = %q, want unknown", parsed.skills[0].Invocation)
			}
			if name == "running" && (parsed.skills[0].Discovered == nil || !*parsed.skills[0].Discovered) {
				t.Fatal("running Skill tool event should establish discovery without invocation")
			}
		})
	}
}

func TestParseJSONLMalformedAndOversizedOutput(t *testing.T) {
	parsed := parseJSONL("{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"answer\"}}\nnot-json\n", nil, nil)
	if parsed.parseErr == nil || !strings.Contains(parsed.parseErr.Error(), "line 2") {
		t.Fatalf("parse error = %v", parsed.parseErr)
	}
	if parsed.finalResponse != "answer" {
		t.Fatalf("final response lost after later malformed JSONL: %q", parsed.finalResponse)
	}
	parsed = parseJSONL(`{"no_type":true}`+"\n", nil, nil)
	if parsed.parseErr == nil || !strings.Contains(parsed.parseErr.Error(), "no type") {
		t.Fatalf("missing type parse error = %v", parsed.parseErr)
	}
	huge := `{"type":"text","part":{"type":"text","text":"` + strings.Repeat("x", maxJSONLLineBytes) + `"}}` + "\n"
	parsed = parseJSONL(huge, nil, nil)
	if parsed.parseErr == nil || !strings.Contains(parsed.parseErr.Error(), "exceeds") {
		t.Fatalf("oversized line parse error = %v", parsed.parseErr)
	}
}

func TestParseJSONLErrorExtractionAndSanitization(t *testing.T) {
	cases := []string{
		`{"type":"error","error":{"message":"api_key=supersecret value"}}`,
		`{"type":"error","error":{"data":{"message":"api_key=supersecret value"}}}`,
		`{"type":"error","error":"api_key=supersecret value"}`,
		`{"type":"error","message":"api_key=supersecret value"}`,
	}
	for _, stdout := range cases {
		parsed := parseJSONL(stdout, nil, nil)
		if parsed.eventError == "" {
			t.Fatalf("no error extracted from %s", stdout)
		}
		if strings.Contains(parsed.eventError, "supersecret") || !strings.Contains(parsed.eventError, "[redacted]") {
			t.Fatalf("error not sanitized: %q", parsed.eventError)
		}
	}
}

func TestAppendFinalTextDoesNotSplitRune(t *testing.T) {
	out := parsedOutput{}
	appendFinalText(&out, strings.Repeat("a", agent.MaxFinalResponseBytes-1)+"日")
	if !utf8.ValidString(out.finalResponse) {
		t.Fatalf("final response split UTF-8: %q", out.finalResponse)
	}
	if !out.finalResponseTruncated {
		t.Fatal("oversized final response was not marked truncated")
	}
}

func TestParseJSONLTruncatesFinalResponse(t *testing.T) {
	chunk := strings.Repeat("a", 1000)
	var lines []string
	for i := 0; i < 70; i++ {
		lines = append(lines, `{"type":"text","part":{"type":"text","text":"`+chunk+`"}}`)
	}
	parsed := parseJSONL(strings.Join(lines, "\n"), nil, nil)
	if !parsed.finalResponseTruncated {
		t.Fatal("oversized final response was not marked truncated")
	}
	if len(parsed.finalResponse) != agent.MaxFinalResponseBytes {
		t.Fatalf("final response length = %d, want %d", len(parsed.finalResponse), agent.MaxFinalResponseBytes)
	}
}

func TestParseJSONLRejectsUnsafeSessionID(t *testing.T) {
	parsed := parseJSONL(`{"type":"step_start","sessionID":"bad\nsession"}`, nil, nil)
	if parsed.sessionID != "" {
		t.Fatalf("unsafe session id accepted: %q", parsed.sessionID)
	}
}
