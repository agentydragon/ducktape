package shellpreview

import (
	"bytes"
	"encoding/json"
	"sort"

	"mvdan.cc/sh/v3/syntax"
)

// statements is the parsed file with every position dropped, so a redraw that only moves text
// around compares equal to the text it came from.
func statements(file *syntax.File) (string, error) {
	raw, err := json.Marshal(file)
	if err != nil {
		return "", err
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return "", err
	}
	var out bytes.Buffer
	encode(&out, omit(tree))
	return out.String(), nil
}

// omit drops position objects and the Semicolon marker. The marker is how the parser records that
// two statements shared a line, which is exactly what a redraw is allowed to change.
func omit(node any) any {
	switch value := node.(type) {
	case map[string]any:
		if isPosition(value) {
			return nil
		}
		kept := make(map[string]any, len(value))
		for key, child := range value {
			if key == "Semicolon" {
				continue
			}
			kept[key] = omit(child)
		}
		return kept
	case []any:
		kept := make([]any, 0, len(value))
		for _, child := range value {
			kept = append(kept, omit(child))
		}
		return kept
	default:
		return value
	}
}

// isPosition recognizes the three-field object the encoder emits for a syntax.Pos, whether it
// appears as Pos, End, Left, Right or OpPos, without naming each field that can carry one.
func isPosition(value map[string]any) bool {
	if len(value) != 3 {
		return false
	}
	for _, key := range []string{"Offset", "Line", "Col"} {
		if _, ok := value[key]; !ok {
			return false
		}
	}
	return true
}

// encode writes a canonical form - sorted keys, no whitespace - so two trees holding the same
// statements compare byte for byte.
func encode(out *bytes.Buffer, node any) {
	switch value := node.(type) {
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			encode(out, key)
			out.WriteByte(':')
			encode(out, value[key])
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, child := range value {
			if i > 0 {
				out.WriteByte(',')
			}
			encode(out, child)
		}
		out.WriteByte(']')
	case string:
		encoded, _ := json.Marshal(value)
		out.Write(encoded)
	default:
		encoded, _ := json.Marshal(value)
		out.Write(encoded)
	}
}
