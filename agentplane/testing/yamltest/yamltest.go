// Package yamltest provides helpers for testing YAML decoders.
package yamltest

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
)

// JSONInput normalizes a JSON document so yaml.v3 sees Unicode code points rather than surrogate pairs.
func JSONInput(t testing.TB, document json.RawMessage) string {
	t.Helper()
	value := jsonassert.Decode[any](t, document)
	written, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(written)
}
