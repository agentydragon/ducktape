package admin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_adminpb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestWatchCredentialsRedactedUpdatesAndHealth(t *testing.T) {
	index := policy.NewIndex()
	index.Health.MarkSynced()
	index.PutCredential(resources.Credential{
		UID: "uid-1", Name: "github", Description: "GitHub API access", Source: resources.SecretKey{Name: "private-secret", Key: "private-key"},
		Targets: []resources.Target{resources.SchemeToken{Header: "Authorization", Scheme: "Bearer"}},
	})
	client, _ := serveGRPC(t, ServiceOptions{Credentials: index, Index: index.Health})
	stream, err := client.WatchCredentials(context.Background(), &egressadminpb.WatchCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	receive := func() *egressadminpb.WatchCredentialsResponse {
		t.Helper()
		return grpcstream.Recv(t, stream)
	}
	opening := grpcstream.Opening(t, stream)
	if len(opening) != 1 || opening[0].GetDescription() != "GitHub API access" || opening[0].GetTargets()[0].GetScheme() != "Bearer" {
		t.Fatalf("opening = %v", opening)
	}
	encoded, err := protojson.Marshal(opening[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private-secret") || strings.Contains(string(encoded), "private-key") {
		t.Fatalf("source leaked: %s", encoded)
	}
	if account := opening[0].GetKubernetesServiceAccount(); account != nil {
		t.Fatalf("a Secret-backed credential names an account: %v", account)
	}
	index.PutCredential(resources.Credential{UID: "uid-1", Name: "github", Description: "Updated", Source: resources.SecretKey{Name: "keys", Key: "token"}, Targets: []resources.Target{resources.WholeValue{Header: "x-api-key"}}})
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
		Source:  resources.KubernetesServiceAccount{Namespace: "fake-accounts", Name: "fake-diagnostics"},
		Targets: []resources.Target{resources.SchemeToken{Header: "Authorization", Scheme: "Bearer"}},
	})
	client, _ := serveGRPC(t, ServiceOptions{Credentials: index, Index: index.Health})
	stream, err := client.WatchCredentials(context.Background(), &egressadminpb.WatchCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	want := &identitypb.ServiceAccount{Namespace: "fake-accounts", Name: "fake-diagnostics"}
	if got := grpcstream.Upsert(t, stream).GetKubernetesServiceAccount(); !proto.Equal(got, want) {
		t.Fatalf("account = %v, want %v", got, want)
	}
}

func TestWatchCredentialsRefusesMissingOrUnresolvedUID(t *testing.T) {
	for name, uid := range map[string]string{
		"empty UID":      "",
		"unresolved UID": resolution.UnresolvedCredentialUID,
	} {
		t.Run(name, func(t *testing.T) {
			index := policy.NewIndex()
			index.Health.MarkSynced()
			index.PutCredential(resources.Credential{
				UID: uid, Name: "fake-credential", Description: "test credential",
				Source:  resources.SecretKey{Name: "fake-secret", Key: "token"},
				Targets: []resources.Target{resources.WholeValue{Header: "x-api-key"}},
			})
			client, _ := serveGRPC(t, ServiceOptions{Credentials: index, Index: index.Health})
			stream, err := client.WatchCredentials(context.Background(), &egressadminpb.WatchCredentialsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := stream.Recv(); status.Code(err) != codes.Unavailable {
				t.Fatalf("invalid credential UID status = %v, want Unavailable", err)
			}
		})
	}
}

func TestWatchCredentialsOpensWithEachCredentialAndRenewsOnDrain(t *testing.T) {
	index := policy.NewIndex()
	index.Health.MarkSynced()
	var want []string
	for i := range 3 {
		name := fmt.Sprintf("name-%03d", i)
		want = append(want, name)
		index.PutCredential(resources.Credential{
			UID: fmt.Sprintf("uid-%03d", i), Name: name, Description: "access",
			Source: resources.SecretKey{Name: "keys", Key: "token"}, Targets: []resources.Target{resources.WholeValue{Header: "x-api-key"}},
		})
	}
	client, service := serveGRPC(t, ServiceOptions{Credentials: index, Index: index.Health})
	stream, err := client.WatchCredentials(context.Background(), &egressadminpb.WatchCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, credential := range grpcstream.Opening(t, stream) {
		got = append(got, credential.GetName())
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("opening = %v, want one upsert of each of %v", got, want)
	}
	service.Drain()
	if frame := grpcstream.Recv(t, stream); frame.GetReconnectRequired() == nil {
		t.Fatalf("frame %v, want reconnect_required", frame)
	}
	grpcstream.WantEnd(t, "the watch after reconnect_required", stream, codes.OK)
}
