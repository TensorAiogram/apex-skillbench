package strict

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxDocumentBytes is a defensive parser bound, not a workload resource
// ceiling. Resource ceilings are explicitly approved in ResourcePolicy.
const MaxDocumentBytes = 1 << 20

// DecodeStrictJSON decodes one JSON value into dst, rejecting duplicate object
// keys, unknown fields and trailing data. It does not accept YAML or comments.
func DecodeStrictJSON(data []byte, dst any) error {
	if len(data) == 0 {
		return errors.New("strict: empty JSON document")
	}
	if len(data) > MaxDocumentBytes {
		return fmt.Errorf("strict: JSON document exceeds defensive parser bound of %d bytes", MaxDocumentBytes)
	}
	if !utf8.Valid(data) {
		return errors.New("strict: JSON document is not valid UTF-8")
	}
	if err := validateJSONEscapes(data); err != nil {
		return err
	}
	if err := validateJSONTokens(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("strict: decode JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("strict: trailing JSON value")
		}
		return fmt.Errorf("strict: trailing JSON data: %w", err)
	}
	return nil
}

func validateJSONTokens(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := validateJSONValue(dec, 0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return errors.New("strict: trailing JSON token")
		}
		return fmt.Errorf("strict: trailing JSON data: %w", err)
	}
	return nil
}

const maxJSONDepth = 64

// validateJSONEscapes rejects malformed escape sequences and unpaired UTF-16
// surrogate escapes that Go's JSON decoder would otherwise replace with
// U+FFFD. It only walks bytes inside JSON strings; the decoder performs full
// grammar validation.
func validateJSONEscapes(data []byte) error {
	inString := false
	for i := 0; i < len(data); i++ {
		b := data[i]
		if !inString {
			if b == '"' {
				inString = true
			}
			continue
		}
		switch b {
		case '"':
			inString = false
		case '\\':
			i++
			if i >= len(data) {
				return errors.New("strict: JSON string ends with an incomplete escape")
			}
			switch data[i] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				unit, ok := parseHex4(data, i+1)
				if !ok {
					return errors.New("strict: JSON unicode escape requires four hexadecimal digits")
				}
				i += 4
				switch {
				case unit >= 0xd800 && unit <= 0xdbff:
					if i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
						return errors.New("strict: JSON high surrogate is not followed by a low surrogate")
					}
					low, ok := parseHex4(data, i+3)
					if !ok || low < 0xdc00 || low > 0xdfff {
						return errors.New("strict: JSON high surrogate is not followed by a low surrogate")
					}
					i += 6
				case unit >= 0xdc00 && unit <= 0xdfff:
					return errors.New("strict: JSON contains an unpaired low surrogate")
				}
			default:
				return fmt.Errorf("strict: invalid JSON escape \\%c", data[i])
			}
		}
	}
	if inString {
		return errors.New("strict: JSON string is unterminated")
	}
	return nil
}

func parseHex4(data []byte, start int) (uint16, bool) {
	if start+4 > len(data) {
		return 0, false
	}
	var v uint16
	for j := 0; j < 4; j++ {
		c := data[start+j]
		var d uint16
		switch {
		case c >= '0' && c <= '9':
			d = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint16(c-'A') + 10
		default:
			return 0, false
		}
		v = v<<4 | d
	}
	return v, true
}

func validateJSONValue(dec *json.Decoder, depth int) error {
	if depth > maxJSONDepth {
		return errors.New("strict: JSON nesting too deep")
	}
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("strict: invalid JSON: %w", err)
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			seen := make(map[string]struct{})
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return fmt.Errorf("strict: invalid JSON object key: %w", err)
				}
				key, ok := keyTok.(string)
				if !ok {
					return errors.New("strict: object key is not a string")
				}
				if strings.ContainsRune(key, '\x00') {
					return errors.New("strict: JSON object key contains NUL")
				}
				if _, dup := seen[key]; dup {
					return fmt.Errorf("strict: duplicate JSON key %q", key)
				}
				seen[key] = struct{}{}
				if err := validateJSONValue(dec, depth+1); err != nil {
					return err
				}
			}
			end, err := dec.Token()
			if err != nil || end != json.Delim('}') {
				return errors.New("strict: malformed JSON object")
			}
		case '[':
			for dec.More() {
				if err := validateJSONValue(dec, depth+1); err != nil {
					return err
				}
			}
			end, err := dec.Token()
			if err != nil || end != json.Delim(']') {
				return errors.New("strict: malformed JSON array")
			}
		default:
			return fmt.Errorf("strict: unexpected JSON delimiter %q", v)
		}
	default:
		if s, ok := tok.(string); ok && strings.ContainsRune(s, '\x00') {
			return errors.New("strict: JSON string contains NUL")
		}
	}
	return nil
}

func hasOnlyPrintable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isLowerHex(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isSHA256Hex(s string) bool {
	return len(s) == 64 && isLowerHex(s, 64, 64)
}

func isSafeID(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	isAlnum := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
	}
	if !isAlnum(s[0]) || !isAlnum(s[len(s)-1]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isAlnum(c) {
			continue
		}
		switch c {
		case '-', '_', '.', ':':
		default:
			return false
		}
	}
	if strings.Contains(s, "..") {
		return false
	}
	return true
}
