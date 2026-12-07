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

func TestAccountCredentialStoredJSON(t *testing.T) {
	// Managed accounts wrote this shape before the protobuf-backed envelope.
	data := []byte(`{"metadata":{"name":"k8s-account-reader"},"spec":{"description":"account","source":{"kubernetesServiceAccount":{"namespace":"accounts","name":"reader"}},"targets":[{"method":"schemeToken","header":"Authorization","scheme":"Bearer"}]}}`)
	var stored CredentialObject
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	account := stored.Spec.GetSource().GetKubernetesServiceAccount()
	if account.GetNamespace() != "accounts" || account.GetName() != "reader" {
		t.Fatalf("account = %v", account)
	}
	encoded, err := json.Marshal(&stored)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	spec := decoded["spec"].(map[string]any)
	source := spec["source"].(map[string]any)
	accountJSON := source["kubernetesServiceAccount"].(map[string]any)
	if accountJSON["namespace"] != "accounts" || accountJSON["name"] != "reader" {
		t.Fatalf("stored account = %v", accountJSON)
	}
}
