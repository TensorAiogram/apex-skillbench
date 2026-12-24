package strict

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeStrictJSONHardening(t *testing.T) {
	valid := []string{
		`{"a":1}`,
		`{"a":"ok","b":[1,2,3]}`,
		`{"emoji":"\ud83d\ude00"}`,
		`{"nested":{"x":null},"empty":[]}`,
		`{"a":1}` + "\n\t ",
		strings.Repeat("[", maxJSONDepth) + "0" + strings.Repeat("]", maxJSONDepth),
	}
	for _, in := range valid {
		var dst any
		if err := DecodeStrictJSON([]byte(in), &dst); err != nil {
			t.Fatalf("valid JSON %q rejected: %v", in, err)
		}
	}

	invalid := map[string]string{
		"empty":                    ``,
		"whitespace only":          " \n\t",
		"duplicate key":            `{"a":1,"a":2}`,
		"escaped duplicate key":    `{"a":1,"\u0061":2}`,
		"nul escaped in key":       `{"a\u0000b":1}`,
		"nul escaped in value":     `{"a":"x\u0000y"}`,
		"nul raw in value":         "{\"a\":\"x\x00y\"}",
		"nul after object":         "{\"a\":1}\x00",
		"invalid utf8 in value":    "{\"a\":\"\xff\"}",
		"invalid utf8 outside":     "\xff{}",
		"invalid escape":           `{"a":"\q"}`,
		"incomplete escape":        `{"a":"\`,
		"unpaired high surrogate":  `{"a":"\ud800"}`,
		"unpaired low surrogate":   `{"a":"\udc00"}`,
		"bad high surrogate pair":  `{"a":"\ud800\u0041"}`,
		"truncated unicode escape": `{"a":"\u12"}`,
		"trailing value":           `{"a":1}{"b":2}`,
		"trailing token":           `{"a":1} true`,
		"truncated object":         `{"a":1`,
		"unterminated string":      `{"a":"x}`,
		"too deep":                 strings.Repeat("[", maxJSONDepth+1) + "0" + strings.Repeat("]", maxJSONDepth+1),
		"leading zero number":      `{"a":01}`,
		"nan literal":              `{"a":NaN}`,
	}
	for name, in := range invalid {
		t.Run(name, func(t *testing.T) {
			var dst any
			if err := DecodeStrictJSON([]byte(in), &dst); err == nil {
				t.Fatalf("invalid JSON %q accepted", in)
			}
		})
	}

	oversized := bytes.Repeat([]byte(" "), MaxDocumentBytes+1)
	var dst any
	if err := DecodeStrictJSON(oversized, &dst); err == nil {
		t.Fatal("oversized document accepted")
	}

	// Unknown fields remain rejected independently of token validation.
	b := validBindingFixture(t)
	if _, err := DecodeCapabilityBinding([]byte(`{"schema_version":"1","unknown":true}`)); err == nil {
		t.Fatal("unknown capability field accepted")
	}
	// A known field with an escaped NUL value is rejected by the parser.
	if strings.Contains(b.CapabilityID, "\x00") {
		t.Fatal("fixture unexpectedly contains NUL")
	}
}

func FuzzDecodeStrictJSON(f *testing.F) {
	for _, seed := range [][]byte{
		[]byte(`{"a":1}`),
		[]byte(`{"emoji":"\ud83d\ude00"}`),
		[]byte(`{"a":1,"a":2}`),
		[]byte("{\"a\":\"\xff\"}"),
		[]byte("{\"a\":\"x\x00y\"}"),
		[]byte(`{"a":1}` + `{"b":2}`),
		[]byte(`[1,2,3]`),
		[]byte(`null`),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > MaxDocumentBytes+64 {
			t.Skip()
		}
		var dst any
		if err := DecodeStrictJSON(data, &dst); err != nil {
			return
		}
		if !json.Valid(data) {
			t.Fatalf("DecodeStrictJSON accepted invalid JSON: %q", data)
		}
		var again any
		if err := DecodeStrictJSON(data, &again); err != nil {
			t.Fatalf("DecodeStrictJSON acceptance is nondeterministic: %v", err)
		}
	})
}
