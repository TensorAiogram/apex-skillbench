package opencode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
)

const maxJSONLLineBytes = 1 << 20

type rawEvent struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionID"`
	Message   string          `json:"message"`
	Error     json.RawMessage `json:"error"`
	Part      rawPart         `json:"part"`
}

type rawPart struct {
	Type   string          `json:"type"`
	Text   string          `json:"text"`
	Tool   string          `json:"tool"`
	Reason string          `json:"reason"`
	Cost   json.RawMessage `json:"cost"`
	Tokens json.RawMessage `json:"tokens"`
	State  rawState        `json:"state"`
}

type rawState struct {
	Status string                     `json:"status"`
	Input  map[string]json.RawMessage `json:"input"`
}

type rawTokens struct {
	Input     *int64 `json:"input"`
	Output    *int64 `json:"output"`
	Reasoning *int64 `json:"reasoning"`
	Cache     *struct {
		Read  *int64 `json:"read"`
		Write *int64 `json:"write"`
	} `json:"cache"`
}

type parsedOutput struct {
	sessionID              string
	finalResponse          string
	finalResponseTruncated bool
	eventCount             int
	eventError             string
	parseErr               error
	skills                 []agent.SkillResult
	usage                  *agent.Usage
	usageOK                bool
}

func parseJSONL(stdout string, requestedSkills []agent.SkillRef, sanitize func(string) string) parsedOutput {
	if sanitize == nil {
		sanitize = agent.SanitizeErrorMessage
	}
	out := parsedOutput{skills: make([]agent.SkillResult, 0, len(requestedSkills))}
	skillIndex := make(map[string]int, len(requestedSkills))
	for _, s := range requestedSkills {
		skillIndex[s.ID] = len(out.skills)
		out.skills = append(out.skills, agent.SkillResult{
			ID:          s.ID,
			ContentHash: s.ContentHash,
			Supplied:    true,
			Available:   true,
			Invocation:  agent.InvocationUnknown,
		})
	}

	scanner := bufio.NewScanner(bytes.NewReader([]byte(stdout)))
	scanner.Buffer(make([]byte, 0, 64*1024), maxJSONLLineBytes)
	lineNo := 0
	usageReliable := true
	haveStep := false
	stepOpen := false
	var usage agent.Usage
	var costTotal float64
	for scanner.Scan() {
		lineNo++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev rawEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			out.parseErr = fmt.Errorf("malformed JSONL at line %d: %v", lineNo, err)
			out.usageOK = false
			return out
		}
		if ev.Type == "" {
			out.parseErr = fmt.Errorf("JSONL event at line %d has no type", lineNo)
			out.usageOK = false
			return out
		}
		out.eventCount++
		if out.sessionID == "" && validSessionID(ev.SessionID) {
			out.sessionID = ev.SessionID
		}
		switch ev.Type {
		case "step_start":
			haveStep = true
			if stepOpen {
				usageReliable = false
			} else {
				stepOpen = true
			}
		case "text":
			if ev.Part.Type != "" && ev.Part.Type != "text" {
				continue
			}
			if ev.Part.Text != "" {
				appendFinalText(&out, ev.Part.Text)
			}
		case "tool_use":
			if ev.Part.Tool == "skill" {
				if rawID, ok := ev.Part.State.Input["id"]; ok {
					var id string
					if err := json.Unmarshal(rawID, &id); err == nil {
						if idx, found := skillIndex[id]; found {
							discovered := true
							out.skills[idx].Discovered = &discovered
							if ev.Part.State.Status == "completed" {
								out.skills[idx].Invocation = agent.InvocationInvoked
							}
						}
					}
				}
			}
		case "step_finish":
			if !stepOpen {
				usageReliable = false
				break
			}
			stepOpen = false
			if !parseStepMetrics(ev.Part.Tokens, ev.Part.Cost, &usage, &costTotal) {
				usageReliable = false
			}
		case "error":
			if out.eventError == "" {
				msg := extractErrorMessage(ev)
				if msg == "" {
					msg = "OpenCode reported an error event"
				}
				out.eventError = sanitize(msg)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			out.parseErr = fmt.Errorf("JSONL line exceeds %d bytes", maxJSONLLineBytes)
		} else {
			out.parseErr = fmt.Errorf("cannot parse JSONL output: %v", err)
		}
		out.usageOK = false
		return out
	}
	if !haveStep || stepOpen {
		usageReliable = false
	}
	if out.parseErr == nil && usageReliable {
		usage.TotalCostUSD = &costTotal
		out.usage = &usage
		out.usageOK = true
	}
	return out
}

func appendFinalText(out *parsedOutput, text string) {
	remaining := agent.MaxFinalResponseBytes - len(out.finalResponse)
	if remaining <= 0 {
		out.finalResponseTruncated = true
		return
	}
	if len(text) > remaining {
		piece := text[:remaining]
		for len(piece) > 0 && !utf8.ValidString(piece) {
			piece = piece[:len(piece)-1]
		}
		out.finalResponse += piece
		out.finalResponseTruncated = true
		return
	}
	out.finalResponse += text
}

func parseStepMetrics(tokensRaw, costRaw json.RawMessage, usage *agent.Usage, costTotal *float64) bool {
	tokensRaw = bytes.TrimSpace(tokensRaw)
	costRaw = bytes.TrimSpace(costRaw)
	if len(tokensRaw) == 0 || len(costRaw) == 0 || bytes.Equal(costRaw, []byte("null")) {
		return false
	}
	var tok rawTokens
	if err := json.Unmarshal(tokensRaw, &tok); err != nil {
		return false
	}
	if tok.Input == nil || tok.Output == nil || tok.Reasoning == nil || tok.Cache == nil ||
		tok.Cache.Read == nil || tok.Cache.Write == nil {
		return false
	}
	values := []*int64{tok.Input, tok.Output, tok.Reasoning, tok.Cache.Read, tok.Cache.Write}
	for _, value := range values {
		if *value < 0 {
			return false
		}
	}
	var cost float64
	if err := json.Unmarshal(costRaw, &cost); err != nil || math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		return false
	}
	if !addNonnegativeInt64(usage.InputTokens, *tok.Input, &usage.InputTokens) ||
		!addNonnegativeInt64(usage.OutputTokens, *tok.Output, &usage.OutputTokens) {
		return false
	}
	reasoning := int64(0)
	cacheRead := int64(0)
	cacheWrite := int64(0)
	if usage.ReasoningTokens != nil {
		reasoning = *usage.ReasoningTokens
	}
	if usage.CacheReadTokens != nil {
		cacheRead = *usage.CacheReadTokens
	}
	if usage.CacheWriteTokens != nil {
		cacheWrite = *usage.CacheWriteTokens
	}
	if !addNonnegativeInt64(reasoning, *tok.Reasoning, &reasoning) ||
		!addNonnegativeInt64(cacheRead, *tok.Cache.Read, &cacheRead) ||
		!addNonnegativeInt64(cacheWrite, *tok.Cache.Write, &cacheWrite) {
		return false
	}
	costSum := *costTotal + cost
	if math.IsNaN(costSum) || math.IsInf(costSum, 0) || costSum < *costTotal {
		return false
	}
	usage.ReasoningTokens = &reasoning
	usage.CacheReadTokens = &cacheRead
	usage.CacheWriteTokens = &cacheWrite
	*costTotal = costSum
	return true
}

func addNonnegativeInt64(current, value int64, result *int64) bool {
	if current < 0 || value < 0 || current > int64(^uint64(0)>>1)-value {
		return false
	}
	*result = current + value
	return true
}

func extractErrorMessage(ev rawEvent) string {
	if len(ev.Error) > 0 && string(ev.Error) != "null" {
		var obj struct {
			Message string `json:"message"`
			Data    struct {
				Message string `json:"message"`
			} `json:"data"`
		}
		if err := json.Unmarshal(ev.Error, &obj); err == nil {
			if obj.Message != "" {
				return obj.Message
			}
			if obj.Data.Message != "" {
				return obj.Data.Message
			}
		}
		var s string
		if err := json.Unmarshal(ev.Error, &s); err == nil && s != "" {
			return s
		}
	}
	return ev.Message
}

func validSessionID(id string) bool {
	if id == "" || len(id) > agent.MaxSessionIDBytes {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	if strings.TrimSpace(id) != id {
		return false
	}
	return true
}
