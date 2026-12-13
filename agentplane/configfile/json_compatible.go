package configfile

import (
	"bytes"
	"encoding/json"
	"errors"

	"gopkg.in/yaml.v3"
)

// JSONCompatibleObject reads the YAML representation of a single JSON object.
// JSON settings pass through unchanged so existing JSON field tags, custom
// decoders, and scalar representations continue to work during the rollout.
func JSONCompatibleObject(contents []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(contents)
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed) {
		return trimmed, nil
	}
	var fields map[string]any
	if err := decodeOne(yaml.NewDecoder(bytes.NewReader(contents)), &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("settings file must contain one mapping")
	}
	return json.Marshal(fields)
}
