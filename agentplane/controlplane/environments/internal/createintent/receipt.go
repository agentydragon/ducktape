// Package createintent decodes legacy Environment creation receipts for retries and migration.
package createintent

import (
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"google.golang.org/protobuf/encoding/protojson"
)

type Receipt struct {
	Actor       *Actor          `json:"actor,omitempty"`
	Caller      *Caller         `json:"caller,omitempty"`
	Request     json.RawMessage `json:"request"`
	IdentityUID string          `json:"identity_uid,omitempty"`
}

type Actor struct {
	Kind            string `json:"kind"`
	ServiceSPIFFEID string `json:"service_spiffe_id,omitempty"`
}

type Caller struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// Decode requires both pins before discarding the pre-cutover routing name.
// Callers must compare the pins to the authenticated caller and requested Identity.
func Decode(recorded string) (*Receipt, *environmentpb.CreateEnvironmentRequest) {
	var intent Receipt
	if json.Unmarshal([]byte(recorded), &intent) != nil || intent.Caller != nil ||
		intent.Actor == nil || intent.Actor.Kind != "service" || intent.IdentityUID == "" {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(intent.Request, &fields) != nil || fields == nil {
		return nil, nil
	}
	delete(fields, "identity")
	canonical, err := json.Marshal(fields)
	if err != nil {
		return nil, nil
	}
	var request environmentpb.CreateEnvironmentRequest
	if protojson.Unmarshal(canonical, &request) != nil || request.GetActingIdentityUid() != "" {
		return nil, nil
	}
	return &intent, &request
}
