package rpc

import (
	"context"

	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func (s *Service) egressCredential(name string, wire *policypb.EgressCredentialSpec) (*egressapi.EgressCredential, error) {
	if err := checkedPolicyName(name); err != nil {
		return nil, err
	}
	object := &egressapi.EgressCredential{ObjectMeta: newPolicyMeta(s.namespace, name)}
	if err := decodeSpec(wire, &object.Spec); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid credential spec")
	}
	if _, err := resources.CredentialFromAPI(&policypb.EgressCredential{Identity: &policypb.PolicyResourceIdentity{Name: name}, Spec: wire}); err != nil {
		// Never echo the submitted fields in errors or server logs.
		return nil, status.Error(codes.InvalidArgument, "invalid credential source or presentation")
	}
	return object, nil
}

func credentialMessage(object *egressapi.EgressCredential) (*policypb.EgressCredential, error) {
	spec, err := resourceproto.Encode(object.Spec, &policypb.EgressCredentialSpec{})
	if err != nil {
		return nil, err
	}
	return &policypb.EgressCredential{
		Identity: identity(object.ObjectMeta), Generation: object.Generation,
		ResourceVersion: object.ResourceVersion, Spec: spec,
	}, nil
}

func credentialRecordMessage(record identitystore.PolicyRecord, namespace string) (*policypb.EgressCredential, error) {
	var object egressapi.EgressCredential
	if err := DecodePolicy(record, namespace, &object); err != nil {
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
	out, err := credentialRecordMessage(record, s.namespace)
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
	out, err := credentialRecordMessage(record, s.namespace)
	if err != nil {
		return nil, status.Error(codes.Internal, "invalid stored credential definition")
	}
	return &policypb.CreateEgressCredentialResponse{Record: out}, nil
}

var errOwnedCredential = status.Error(codes.FailedPrecondition, "credential definition has a managed owner")

func (s *Service) UpdateEgressCredential(ctx context.Context, req *policypb.UpdateEgressCredentialRequest) (*policypb.UpdateEgressCredentialResponse, error) {
	name, err := s.recordName(ctx, identitystore.Credential, req.GetName(), req.GetRecordUid())
	if err != nil {
		return nil, err
	}
	desired, err := s.egressCredential(name, req.GetSpec())
	if err != nil {
		return nil, err
	}
	record, err := updatePolicy(ctx, s, identitystore.Credential, req.GetRecordUid(), desired, func(current *egressapi.EgressCredential) (bool, error) {
		if len(current.OwnerReferences) != 0 {
			return false, errOwnedCredential
		}
		previous, err := credentialMessage(current)
		if err != nil {
			return false, status.Error(codes.Internal, "invalid stored credential definition")
		}
		current.Spec = desired.Spec
		return !proto.Equal(previous.GetSpec(), req.GetSpec()), nil
	})
	if err != nil {
		return nil, err
	}
	out, err := credentialRecordMessage(record, s.namespace)
	if err != nil {
		return nil, status.Error(codes.Internal, "invalid stored credential definition")
	}
	return &policypb.UpdateEgressCredentialResponse{Record: out}, nil
}

func (s *Service) DeleteEgressCredential(ctx context.Context, req *policypb.DeleteEgressCredentialRequest) (*policypb.DeleteEgressCredentialResponse, error) {
	name, err := s.recordName(ctx, identitystore.Credential, req.GetName(), req.GetRecordUid())
	if err != nil {
		return nil, err
	}
	if err := checkedPolicyName(name); err != nil {
		return nil, err
	}
	uid, err := parseRecordUID(req.GetRecordUid())
	if err != nil {
		return nil, err
	}
	err = s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Credential, name)
		if err != nil {
			return err
		}
		if record.UID != uid {
			return identitystore.ErrPolicyChanged
		}
		var object egressapi.EgressCredential
		if err := DecodePolicy(record, s.namespace, &object); err != nil {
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
	return servePolicyWatch(stream, s.policies, s.namespace, identitystore.Credential, nil,
		func(_ identitystore.PolicyRecord, _ *egressapi.EgressCredential) bool { return true },
		func(_ identitystore.PolicyRecord, credential *egressapi.EgressCredential) (*policypb.EgressCredential, error) {
			return credentialMessage(credential)
		}, "invalid stored credential definition",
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
