package credential_schema_test

import (
	"encoding/json"
	"testing"

	"buf.build/go/protovalidate"
	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	credential "github.com/agentydragon/ducktape/agentplane/egress/x/credential_schema"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestCredentialValidation(t *testing.T) {
	valid := &credential.Credential{
		Description: "cluster account",
		Source: &credential.Credential_Source{Source: &credential.Credential_Source_KubernetesServiceAccount{
			KubernetesServiceAccount: &credential.Credential_KubernetesServiceAccount{Namespace: "accounts", Name: "reader"},
		}},
		Targets: []*credential.Credential_Target{{Method: "schemeToken", Header: "Authorization", Scheme: "Bearer"}},
	}
	cases := []struct {
		name  string
		edit  func(*credential.Credential)
		valid bool
	}{
		{"valid", func(*credential.Credential) {}, true},
		{"missing source", func(c *credential.Credential) { c.Source = nil }, false},
		{"missing target", func(c *credential.Credential) { c.Targets = nil }, false},
		{"unknown method", func(c *credential.Credential) { c.Targets[0].Method = "unknown" }, false},
		{"account in JSON", func(c *credential.Credential) {
			c.Targets[0] = &credential.Credential_Target{Method: "jsonField", Field: "token"}
		}, false},
		{"extra field", func(c *credential.Credential) { c.Targets[0].Field = "token" }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := proto.CloneOf(valid)
			tc.edit(c)
			if err := protovalidate.Validate(c); (err == nil) != tc.valid {
				t.Fatalf("Validate() = %v, want valid %v", err, tc.valid)
			}
		})
	}
}

// Crossplane currently embeds this Go spec and converts its JSON into a service message.
func TestCrossplaneShapeConvertsToProto(t *testing.T) {
	spec := egressapi.EgressCredentialSpec{
		Description: "read-only API",
		Source:      egressapi.CredentialSource{SecretRef: &egressapi.SecretKeyRef{Name: "api-key", Key: "token"}},
		Targets:     []egressapi.Target{{Method: egressapi.SchemeToken, Header: "Authorization", Scheme: "Bearer"}},
	}
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	message := &credential.Credential{}
	if err := protojson.Unmarshal(data, message); err != nil {
		t.Fatalf("convert provider spec: %v", err)
	}
	if err := protovalidate.Validate(message); err != nil {
		t.Fatalf("validate converted provider spec: %v", err)
	}
	if message.GetSource().GetSecretRef().GetName() != "api-key" || message.GetTargets()[0].GetScheme() != "Bearer" {
		t.Fatalf("converted spec lost values: %v", message)
	}
}
