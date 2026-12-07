package rpc

import (
	"context"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func (s *Service) egressCredential(name string, wire *policypb.EgressCredentialSpec) (*identitystore.CredentialObject, error) {
	if err := checkedPolicyName(name); err != nil {
		return nil, err
	}
	if wire == nil {
		return nil, status.Error(codes.InvalidArgument, "credential spec is required")
	}
	if err := protovalidate.Validate(wire); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid credential definition: %v", err)
	}
	object := &identitystore.CredentialObject{ObjectMeta: newPolicyMeta(s.namespace, name), Spec: proto.CloneOf(wire)}
	if _, err := resources.CredentialFromAPI(&policypb.EgressCredential{Identity: identity(object.ObjectMeta), Spec: wire}); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid credential definition: %v", err)
	}
	return object, nil
}

func credentialMessage(object *identitystore.CredentialObject) (*policypb.EgressCredential, error) {
	return &policypb.EgressCredential{
		Identity: identity(object.ObjectMeta), Generation: object.Generation,
		ResourceVersion: object.ResourceVersion, Spec: proto.CloneOf(object.Spec),
	}, nil
}

func credentialRecordMessage(record identitystore.PolicyRecord) (*policypb.EgressCredential, error) {
	var object identitystore.CredentialObject
	if err := record.Decode(&object); err != nil {
		return nil, err
	}
	return credentialMessage(&object)
}

// Get is restricted to policy managers by Methods. Keyed lookups use the authenticated
// caller so a retried create cannot adopt a same-named foreign record.
func (s *Service) GetEgressCredential(ctx context.Context, req *policypb.GetEgressCredentialRequest) (*policypb.GetEgressCredentialResponse, error) {
	name := req.GetName()
	if err := checkedPolicyName(name); err != nil {
		return nil, err
	}
	var record identitystore.PolicyRecord
	var err error
	if req.GetCreateIdempotencyKey() == "" {
		record, err = s.policies.Policy(ctx, identitystore.Credential, name)
	} else {
		key, keyErr := policyCreateKey(ctx, req.GetCreateIdempotencyKey())
		if keyErr != nil {
			return nil, keyErr
		}
		record, err = s.policies.PolicyCreatedBy(ctx, identitystore.Credential, name, key)
	}
	if err != nil {
		return nil, policyError(ctx, err)
	}
	out, err := credentialRecordMessage(record)
	if err != nil {
		return nil, status.Error(codes.Internal, "invalid stored credential definition")
	}
	return &policypb.GetEgressCredentialResponse{Record: out}, nil
}

func (s *Service) CreateEgressCredential(ctx context.Context, req *policypb.CreateEgressCredentialRequest) (*policypb.CreateEgressCredentialResponse, error) {
	object, err := s.egressCredential(req.GetName(), req.GetSpec())
	if err != nil {
		return nil, err
	}
	record, err := createPolicy(ctx, s, identitystore.Credential, object, req.GetSpec(), req.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	out, err := credentialRecordMessage(record)
	if err != nil {
		return nil, status.Error(codes.Internal, "invalid stored credential definition")
	}
	return &policypb.CreateEgressCredentialResponse{Record: out}, nil
}

var errOwnedCredential = status.Error(codes.FailedPrecondition, "credential definition has a managed owner")

func (s *Service) UpdateEgressCredential(ctx context.Context, req *policypb.UpdateEgressCredentialRequest) (*policypb.UpdateEgressCredentialResponse, error) {
	desired, err := s.egressCredential(req.GetName(), req.GetSpec())
	if err != nil {
		return nil, err
	}
	record, err := updatePolicy(ctx, s, identitystore.Credential, req.GetRecordUid(), desired, func(current *identitystore.CredentialObject) (bool, error) {
		if len(current.OwnerReferences) != 0 {
			return false, errOwnedCredential
		}
		changed := !proto.Equal(current.Spec, desired.Spec)
		current.Spec = desired.Spec
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	out, err := credentialRecordMessage(record)
	if err != nil {
		return nil, status.Error(codes.Internal, "invalid stored credential definition")
	}
	return &policypb.UpdateEgressCredentialResponse{Record: out}, nil
}

func (s *Service) DeleteEgressCredential(ctx context.Context, req *policypb.DeleteEgressCredentialRequest) (*policypb.DeleteEgressCredentialResponse, error) {
	if err := checkedPolicyName(req.GetName()); err != nil {
		return nil, err
	}
	uid, err := parseRecordUID(req.GetRecordUid())
	if err != nil {
		return nil, err
	}
	err = s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Credential, req.GetName())
		if err != nil {
			return err
		}
		if record.UID != uid {
			return identitystore.ErrPolicyChanged
		}
		var object identitystore.CredentialObject
		if err := record.Decode(&object); err != nil {
			return status.Error(codes.Internal, "invalid stored credential definition")
		}
		if len(object.OwnerReferences) != 0 {
			return errOwnedCredential
		}
		return tx.Delete(record)
	})
	if err != nil {
		return nil, policyError(ctx, err)
	}
	return &policypb.DeleteEgressCredentialResponse{}, nil
}

func (s *Service) WatchEgressCredentials(_ *policypb.WatchEgressCredentialsRequest, stream grpc.ServerStreamingServer[policypb.WatchEgressCredentialsResponse]) error {
	admitted, err := auth.Admitted(stream.Context())
	if err != nil {
		return err
	}
	caller, ok := admitted.(auth.ServiceAdmission)
	if !ok || caller.Caller.SPIFFEID != peertls.EgressProxyURI || !s.readerServices.Has(peertls.EgressProxyURI) {
		return status.Error(codes.PermissionDenied, "only the configured egress proxy can watch credential definitions")
	}
	return servePolicyWatch(stream, s.policies, identitystore.Credential, nil, every, credentialMessage, "invalid stored credential definition",
		watchFrames[*policypb.EgressCredential, policypb.WatchEgressCredentialsResponse]{
			snapshot: func(items []*policypb.EgressCredential) *policypb.WatchEgressCredentialsResponse {
				return &policypb.WatchEgressCredentialsResponse{Frame: &policypb.WatchEgressCredentialsResponse_Snapshot{Snapshot: &policypb.EgressCredentialChunk{Credentials: items}}}
			},
			complete: func() *policypb.WatchEgressCredentialsResponse {
				return &policypb.WatchEgressCredentialsResponse{Frame: &policypb.WatchEgressCredentialsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}}
			},
			upsert: func(item *policypb.EgressCredential) *policypb.WatchEgressCredentialsResponse {
				return &policypb.WatchEgressCredentialsResponse{Frame: &policypb.WatchEgressCredentialsResponse_Upsert{Upsert: item}}
			},
			removed: func(id *policypb.PolicyResourceIdentity) *policypb.WatchEgressCredentialsResponse {
				return &policypb.WatchEgressCredentialsResponse{Frame: &policypb.WatchEgressCredentialsResponse_Removed{Removed: id}}
			},
		})
}
