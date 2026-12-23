package experiment

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// DecodeStrictJSON decodes one JSON value, rejecting invalid UTF-8, duplicate
// object keys, unknown fields, and trailing JSON data.
func DecodeStrictJSON(data []byte, v any) error {
	return decodeStrictJSON(data, v)
}

func rejectDuplicateJSONKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	type frame struct {
		object    bool
		expectKey bool
		keys      map[string]bool
	}
	stack := make([]*frame, 0, 8)
	for {
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if len(stack) == 0 {
			if delim, ok := token.(json.Delim); ok {
				switch delim {
				case '{':
					stack = append(stack, &frame{object: true, expectKey: true, keys: make(map[string]bool)})
				case '[':
					stack = append(stack, &frame{})
				default:
					return fmt.Errorf("unexpected JSON delimiter %q", delim)
				}
			}
			continue
		}
		top := stack[len(stack)-1]
		if delim, ok := token.(json.Delim); ok {
			switch delim {
			case '{':
				stack = append(stack, &frame{object: true, expectKey: true, keys: make(map[string]bool)})
			case '[':
				stack = append(stack, &frame{})
			case '}', ']':
				stack = stack[:len(stack)-1]
				if len(stack) > 0 {
					parent := stack[len(stack)-1]
					if parent.object {
						parent.expectKey = true
					}
				}
			default:
				return fmt.Errorf("unexpected JSON delimiter %q", delim)
			}
			continue
		}
		if top.object {
			if top.expectKey {
				key, ok := token.(string)
				if !ok {
					return fmt.Errorf("JSON object key is not a string")
				}
				if top.keys[key] {
					return fmt.Errorf("duplicate JSON key %q", key)
				}
				top.keys[key] = true
				top.expectKey = false
			} else {
				top.expectKey = true
			}
		}
	}
}
