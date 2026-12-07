package identitystore

import (
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestCredentialStoredJSONRoundTrip(t *testing.T) {
	// This is the representation written before the spec became a protobuf message.
	data := []byte(`{"metadata":{"name":"example","namespace":"policies","uid":"e005c169-f6f7-4896-b214-2d0741916a81","generation":2},"spec":{"description":"read only","source":{"secretRef":{"name":"api","key":"token"}},"targets":[{"method":"schemeToken","header":"Authorization","scheme":"Bearer"}]}}`)
	var stored CredentialObject
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Name != "example" || stored.Spec.GetSource().GetSecretRef().GetKey() != "token" || stored.Spec.GetTargets()[0].GetScheme() != "Bearer" {
		t.Fatalf("decoded %+v", stored)
	}
	encoded, err := json.Marshal(&stored)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip CredentialObject
	if err := json.Unmarshal(encoded, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.Name != stored.Name || roundTrip.Generation != stored.Generation || !proto.Equal(roundTrip.Spec, stored.Spec) {
		t.Fatalf("round trip = %+v", roundTrip)
	}
}
