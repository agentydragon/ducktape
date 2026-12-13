package shellpreview

import (
	"bytes"
	"encoding/json"

	"mvdan.cc/sh/v3/syntax"
	"mvdan.cc/sh/v3/syntax/typedjson"
)

// statements is the parsed file with every position dropped, so a redraw that only moves text
// around compares equal to the text it came from.
func statements(file *syntax.File) (string, error) {
	var raw bytes.Buffer
	if err := typedjson.Encode(&raw, file); err != nil {
		return "", err
	}
	var tree any
	if err := json.Unmarshal(raw.Bytes(), &tree); err != nil {
		return "", err
	}
	out, err := json.Marshal(omit(tree))
	return string(out), err
}

// omit drops source positions so the comparison allows line breaks and indentation to change.
func omit(node any) any {
	switch value := node.(type) {
	case map[string]any:
		kept := make(map[string]any, len(value))
		for key, child := range value {
			if position, ok := child.(map[string]any); ok && isPosition(position) {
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
