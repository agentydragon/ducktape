package rpc

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func checkedEgressCredential(name string, spec *policypb.EgressCredentialSpec) error {
	if err := checkedPolicyName(name); err != nil {
		return err
	}
	if _, err := resources.CredentialFromAPI(&policypb.EgressCredential{Identity: &policypb.PolicyResourceIdentity{Name: name}, Spec: spec}); err != nil {
		// Never echo the submitted fields in errors or server logs.
		return status.Error(codes.InvalidArgument, "invalid credential source or presentation")
	}
	return nil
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
	out, err := credentialMessage(record, s.namespace)
	if err != nil {
		return nil, rpcerror.Withhold(ctx, codes.Internal, "invalid stored credential definition", err)
	}
	return &policypb.GetEgressCredentialResponse{Record: out}, nil
}

func (s *Service) CreateEgressCredential(ctx context.Context, req *policypb.CreateEgressCredentialRequest) (*policypb.CreateEgressCredentialResponse, error) {
	if err := checkedEgressCredential(req.GetName(), req.GetSpec()); err != nil {
		return nil, err
	}
	stored := &recordspb.EgressCredential{Generation: 1, Spec: proto.CloneOf(req.GetSpec())}
	record, err := createPolicy(ctx, s, identitystore.Credential, req.GetName(), stored, req.GetSpec(), req.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	out, err := credentialMessage(record, s.namespace)
	if err != nil {
		return nil, rpcerror.Withhold(ctx, codes.Internal, "invalid stored credential definition", err)
	}
	return &policypb.CreateEgressCredentialResponse{Record: out}, nil
}

var errOwnedCredential = status.Error(codes.FailedPrecondition, "credential definition has a managed owner")

func (s *Service) UpdateEgressCredential(ctx context.Context, req *policypb.UpdateEgressCredentialRequest) (*policypb.UpdateEgressCredentialResponse, error) {
	name, err := s.recordName(ctx, identitystore.Credential, req.GetName(), req.GetRecordUid())
	if err != nil {
		return nil, err
	}
	if err := checkedEgressCredential(name, req.GetSpec()); err != nil {
		return nil, err
	}
	desired := &recordspb.EgressCredential{Spec: proto.CloneOf(req.GetSpec())}
	record, err := updatePolicy(ctx, s, identitystore.Credential, name, req.GetRecordUid(), desired, func(current *recordspb.EgressCredential) (bool, error) {
		if len(current.GetOwnerReferences()) != 0 {
			return false, errOwnedCredential
		}
		changed := !proto.Equal(current.GetSpec(), desired.GetSpec())
		current.Spec = desired.GetSpec()
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	out, err := credentialMessage(record, s.namespace)
	if err != nil {
		return nil, rpcerror.Withhold(ctx, codes.Internal, "invalid stored credential definition", err)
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
		stored, err := storedAs[*recordspb.EgressCredential](record)
		if err != nil {
			return rpcerror.Withhold(ctx, codes.Internal, "invalid stored credential definition", err)
		}
		if len(stored.GetOwnerReferences()) != 0 {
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
	return servePolicyWatch(stream, s.policies, s.namespace, identitystore.Credential, nil, nil,
		credentialMessage, "invalid stored credential definition",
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
