package policypb_test

import (
	"testing"

	"buf.build/go/protovalidate"
	credential "github.com/agentydragon/ducktape/agentplane/policy/v1"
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
