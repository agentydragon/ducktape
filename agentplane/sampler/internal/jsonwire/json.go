package jsonwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"github.com/agentydragon/ducktape/agentplane/env/jsonrpc"
)

func DecodeJSONValue(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("JSON contains trailing data")
		}
		return nil, err
	}
	return value, nil
}

// Canonical encodes one JSON value with sorted object keys and the original
// number tokens. Its bytes determine stored provider content IDs.
func Canonical(data []byte) ([]byte, error) {
	value, err := DecodeJSONValue(data)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func Object(value any) (map[string]any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	if err := jsonrpc.UnmarshalObject(data, &object); err != nil {
		return nil, err
	}
	return object, nil
}
