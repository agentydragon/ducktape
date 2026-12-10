package admin

import (
	"context"
	"errors"
	"fmt"
	"testing"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"

	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/admin/egress_adminpb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestWatchCredentialsUpdatesAndHealth(t *testing.T) {
	index := policy.NewIndex()
	index.Health.MarkSynced()
	index.PutCredential(resources.Credential{
		UID: "uid-1", Name: "github", Description: "GitHub API access", Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "private-secret", Key: "private-key"}}},
		Targets: []*egressrulespb.Target{{Method: egressrulespb.Target_METHOD_SCHEME_TOKEN, Header: proto.String("Authorization"), Scheme: proto.String("Bearer")}},
	})
	client, _ := serveGRPC(t, ServiceOptions{Credentials: index, Index: index.Health})
	stream, err := client.WatchCredentials(context.Background(), &egressadminpb.WatchCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	receive := func() *egressadminpb.WatchCredentialsResponse {
		t.Helper()
		response, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	snapshot := receive()
	if len(snapshot.GetSnapshot().GetCredentials()) != 1 || snapshot.GetSnapshot().GetCredentials()[0].GetDescription() != "GitHub API access" || snapshot.GetSnapshot().GetCredentials()[0].GetTargets()[0].GetScheme() != "Bearer" {
		t.Fatalf("snapshot = %v", snapshot)
	}
	if done := receive().GetSnapshotComplete(); done == nil {
		t.Fatal("snapshot did not complete")
	}
	ref := snapshot.GetSnapshot().GetCredentials()[0].GetSource().GetSecretRef()
	if ref.GetName() != "private-secret" || ref.GetKey() != "private-key" {
		t.Fatalf("secret reference = %v", ref)
	}
	if account := snapshot.GetSnapshot().GetCredentials()[0].GetKubernetesServiceAccount(); account != nil {
		t.Fatalf("a Secret-backed credential names an account: %v", account)
	}
	index.PutCredential(resources.Credential{UID: "uid-1", Name: "github", Description: "Updated", Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "keys", Key: "token"}}}, Targets: []*egressrulespb.Target{{Method: egressrulespb.Target_METHOD_WHOLE_VALUE, Header: proto.String("x-api-key")}}})
	if got := receive().GetUpsert().GetDescription(); got != "Updated" {
		t.Fatalf("updated description = %q", got)
	}
	index.DeleteCredential("github")
	if got := receive().GetRemoved(); got.GetName() != "github" || got.GetUid() != "uid-1" {
		t.Fatalf("removal = %v", got)
	}
	index.Health.RecordFailure(policy.Credentials, errors.New("watch failed"))
	if _, err := stream.Recv(); status.Code(err) != codes.Unavailable {
		t.Fatalf("failed watch error = %v", err)
	}
}

func TestWatchCredentialsNamesTheAccountAnImpersonationCredentialActsAs(t *testing.T) {
	index := policy.NewIndex()
	index.Health.MarkSynced()
	index.PutCredential(resources.Credential{
		UID: "uid-1", Name: "k8s-account-fake-diagnostics", Description: "Act as the fake diagnostics account.",
		Source:  &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_{KubernetesServiceAccount: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount{Namespace: "fake-accounts", Name: "fake-diagnostics"}}},
		Targets: []*egressrulespb.Target{{Method: egressrulespb.Target_METHOD_SCHEME_TOKEN, Header: proto.String("Authorization"), Scheme: proto.String("Bearer")}},
	})
	client, _ := serveGRPC(t, ServiceOptions{Credentials: index, Index: index.Health})
	stream, err := client.WatchCredentials(context.Background(), &egressadminpb.WatchCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	response, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	want := &identitypb.ServiceAccount{Namespace: "fake-accounts", Name: "fake-diagnostics"}
	if got := response.GetSnapshot().GetCredentials()[0].GetKubernetesServiceAccount(); !proto.Equal(got, want) {
		t.Fatalf("account = %v, want %v", got, want)
	}
}

func TestWatchCredentialsChunksInitialSnapshot(t *testing.T) {
	index := policy.NewIndex()
	index.Health.MarkSynced()
	for i := range 130 {
		index.PutCredential(resources.Credential{
			UID: fmt.Sprintf("uid-%03d", i), Name: fmt.Sprintf("name-%03d", i), Description: "access",
			Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "keys", Key: "token"}}}, Targets: []*egressrulespb.Target{{Method: egressrulespb.Target_METHOD_WHOLE_VALUE, Header: proto.String("x-api-key")}},
		})
	}
	client, _ := serveGRPC(t, ServiceOptions{Credentials: index, Index: index.Health})
	stream, err := client.WatchCredentials(context.Background(), &egressadminpb.WatchCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{128, 2} {
		frame, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if got := len(frame.GetSnapshot().GetCredentials()); got != want {
			t.Fatalf("snapshot chunk size = %d, want %d", got, want)
		}
	}
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if frame.GetSnapshotComplete() == nil {
		t.Fatalf("missing snapshot completion: %v", frame)
	}
}
