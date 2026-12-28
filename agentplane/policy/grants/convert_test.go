package grants

import (
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
)

func TestPreserveConstraintsAndPositions(t *testing.T) {
	spec := &pb.PolicySetDeclaration{Rules: []*pb.Rule{
		{Type: "environment", Operations: []string{"bind_session", "read"}, Environments: []*pb.EnvironmentSelector{
			{BoundIdentity: &pb.BoundIdentitySelector{Self: true}, Sandbox: &pb.SandboxTarget{Uid: "sandbox"}},
			{BoundIdentity: &pb.BoundIdentitySelector{Uid: "identity"}},
		}},
		{Type: "storage_pool", Operations: []string{"read"}},
		{Type: "egress", Hosts: []string{"example.org"}, Paths: []string{"/public"}, CredentialRef: &pb.CredentialRef{Uid: "pin"}},
	}}
	got, err := Compile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if got.Grants[0].GetEnvironment().Operations[0] != pb.EnvironmentAccess_OPERATION_BIND_SESSION ||
		got.Grants[1].GetReadStoragePoolInventory() == nil || got.Grants[2].GetHttp().CredentialRef.Uid != "pin" {
		t.Fatalf("wrong grants: %v", got)
	}
	back, err := DigestInput(got)
	if err != nil || !proto.Equal(spec, back) {
		t.Fatalf("lost constraints: %v, %v", back, err)
	}
}

func TestRefuseLossyConversion(t *testing.T) {
	for _, r := range []*pb.Rule{
		{Type: "storage_pool", Operations: []string{"read"}, Targets: &pb.SandboxTargets{}},
		{Type: "storage_pool", Operations: []string{"write"}},
		{Type: "environment", Operations: []string{"read", "read"}},
		{Type: "session_access", Operations: []string{"resume"}},
	} {
		if _, err := Compile(&pb.PolicySetDeclaration{Rules: []*pb.Rule{r}}); err == nil {
			t.Errorf("accepted %v", r)
		}
	}
	future := &pb.ReadStoragePoolInventory{}
	future.ProtoReflect().SetUnknown([]byte{8, 1})
	for _, g := range []*pb.Grant{
		{},
		{Permission: &pb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: future}},
		{Permission: &pb.Grant_Environment{Environment: &pb.EnvironmentAccess{Operations: []pb.EnvironmentAccess_Operation{123}}}},
	} {
		if err := Check(g); err == nil {
			t.Errorf("reader accepted %v", g)
		}
		if _, err := DigestInput(&pb.PolicySetSpec{Grants: []*pb.Grant{g}}); err == nil {
			t.Errorf("accepted %v", g)
		}
	}
}
