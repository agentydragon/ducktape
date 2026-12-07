package policypb_test

import (
	"encoding/json"
	"testing"

	"buf.build/go/protovalidate"
	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	credential "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestCredentialValidation(t *testing.T) {
	valid := &credential.EgressCredentialSpec{
		Description: "cluster account",
		Source: &credential.EgressCredentialSpec_Source{Source: &credential.EgressCredentialSpec_Source_KubernetesServiceAccount_{
			KubernetesServiceAccount: &credential.EgressCredentialSpec_Source_KubernetesServiceAccount{Namespace: "accounts", Name: "reader"},
		}},
		Targets: []*credential.EgressCredentialSpec_Target{{Method: "schemeToken", Header: "Authorization", Scheme: "Bearer"}},
	}
	cases := []struct {
		name  string
		edit  func(*credential.EgressCredentialSpec)
		valid bool
	}{
		{"valid", func(*credential.EgressCredentialSpec) {}, true},
		{"missing source", func(c *credential.EgressCredentialSpec) { c.Source = nil }, false},
		{"missing target", func(c *credential.EgressCredentialSpec) { c.Targets = nil }, false},
		{"unknown method", func(c *credential.EgressCredentialSpec) { c.Targets[0].Method = "unknown" }, false},
		{"account in JSON", func(c *credential.EgressCredentialSpec) {
			c.Targets[0] = &credential.EgressCredentialSpec_Target{Method: "jsonField", Field: "token"}
		}, false},
		{"extra field", func(c *credential.EgressCredentialSpec) { c.Targets[0].Field = "token" }, false},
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
	message := &credential.EgressCredentialSpec{}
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
