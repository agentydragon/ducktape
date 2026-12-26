package policy

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
)

func egressCredentialOperations(service policypb.PolicyServiceClient) records.Operations[*v1alpha1.EgressCredential, *policypb.EgressCredentialSpec] {
	return records.Operations[*v1alpha1.EgressCredential, *policypb.EgressCredentialSpec]{
		Kind: v1alpha1.EgressCredentialGroupVersionKind,
		Desired: func(_ context.Context, cr *v1alpha1.EgressCredential, _ *policypb.EgressCredentialSpec) (*policypb.EgressCredentialSpec, error) {
			return resourceproto.Encode(cr.Spec.ForProvider, &policypb.EgressCredentialSpec{})
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*policypb.EgressCredentialSpec], error) {
			response, err := service.GetEgressCredential(ctx, &policypb.GetEgressCredentialRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			return records.Record[*policypb.EgressCredentialSpec]{
				Key: keyOf(got.GetIdentity()), Spec: got.GetSpec(),
			}, err
		},
		Create: func(ctx context.Context, name, key string, spec *policypb.EgressCredentialSpec) error {
			_, err := service.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, key records.Key, spec *policypb.EgressCredentialSpec) error {
			_, err := service.UpdateEgressCredential(ctx, &policypb.UpdateEgressCredentialRequest{Name: key.Name, RecordUid: key.UID, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, key records.Key) error {
			_, err := service.DeleteEgressCredential(ctx, &policypb.DeleteEgressCredentialRequest{Name: key.Name, RecordUid: key.UID})
			return err
		},
	}
}
