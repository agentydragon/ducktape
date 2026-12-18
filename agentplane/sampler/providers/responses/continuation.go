package responses

import (
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/continuation"
)

// ContinuationShape continues a stored response with `previous_response_id`. `client_metadata` names the turn, so a
// continuation may change it. Settings validation allows continuation only on routes that store responses.
var ContinuationShape = continuation.Shape{
	History:  "input",
	Volatile: []string{"client_metadata"},
	Open:     func(wire []byte) ([]byte, bool, error) { return wire, true, nil },
	Item:     func(record json.RawMessage) (json.RawMessage, error) { return record, nil },
	Continue: func(request map[string]json.RawMessage, previousID string) (err error) {
		request["previous_response_id"], err = json.Marshal(previousID)
		return err
	},
}
