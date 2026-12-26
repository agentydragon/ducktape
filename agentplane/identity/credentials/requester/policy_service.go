package requester

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
)

// policyServiceRequester sends the same request through the provisioner's service SVID. A
// deployment chooses this or the native requester; it never retries a failed RPC in Kubernetes.
type policyServiceRequester struct {
	policy policypb.PolicyServiceClient
}

func NewPolicyService(policy policypb.PolicyServiceClient) (Lifecycle, error) {
	if policy == nil {
		return nil, errors.New("PolicyService client is required")
	}
	return &policyServiceRequester{policy: policy}, nil
}

func policyOwner(owner Owner) (*policypb.WorkloadRegistrationOwner, error) {
	msg := &policypb.WorkloadRegistrationOwner{Namespace: owner.Namespace, Name: owner.Name}
	switch holder := owner.Holder.(type) {
	case registration.Environment:
		msg.EnvironmentUid = string(holder.UID)
	case registration.ActionBox:
		msg.Subject = &identitypb.Identity{Name: holder.Caller.Name, Uid: string(holder.Caller.UID)}
	default:
		return nil, fmt.Errorf("PolicyService registers no %T workloads through this requester", owner.Holder)
	}
	return msg, nil
}

func (r *policyServiceRequester) Inspect(ctx context.Context, owner Owner) (*Snapshot, error) {
	if err := checkOwner(owner); err != nil {
		return nil, err
	}
	msg, err := policyOwner(owner)
	if err != nil {
		return nil, err
	}
	response, err := r.policy.InspectWorkloadRegistration(ctx, &policypb.InspectWorkloadRegistrationRequest{
		Owner: msg, ExpectedRecordUid: string(owner.ExpectedUID),
	})
	if status.Code(err) == codes.NotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if response.GetRecordUid() == "" {
		return nil, errors.New("PolicyService returned a registration without its UID")
	}
	return &Snapshot{
		ResourceVersion: response.GetResourceVersion(), UID: types.UID(response.GetRecordUid()), CredentialID: response.GetCredentialId(),
		Subject:         registration.Identity{Name: response.GetSubject().GetName(), UID: types.UID(response.GetSubject().GetUid())},
		RequestedPodUID: types.UID(response.GetRequestedPodUid()),
	}, nil
}

func (r *policyServiceRequester) Ensure(ctx context.Context, request Request) (Credential, error) {
	if err := checkRequest(request); err != nil {
		return nil, err
	}
	owner, err := policyOwner(request.Owner)
	if err != nil {
		return nil, err
	}
	msg := &policypb.EnsureWorkloadRegistrationRequest{
		Owner: owner, ExpectedRecordUid: string(request.Owner.ExpectedUID),
		ExpectedCredentialId: request.ExpectedCredentialID, ExpectedResourceVersion: request.Owner.ExpectedVersion, RequireAbsent: request.RequireAbsent,
	}
	msg.Owner.Subject = &identitypb.Identity{Name: request.Subject.Name, Uid: string(request.Subject.UID)}
	switch binding := request.Binding.(type) {
	case registration.Pod:
		msg.Binding = &policypb.EnsureWorkloadRegistrationRequest_PodUid{PodUid: string(binding.UID)}
		msg.PodName = binding.Name
	case registration.VMI:
		msg.Binding = &policypb.EnsureWorkloadRegistrationRequest_VmiUid{VmiUid: string(binding.UID)}
		if binding.Launcher != nil {
			msg.PodName, msg.LauncherUid = binding.Launcher.Name, string(binding.Launcher.UID)
		}
	}
	response, err := r.policy.EnsureWorkloadRegistration(ctx, msg)
	if status.Code(err) == codes.Aborted {
		return nil, ErrRecordChanged
	}
	if err != nil {
		return nil, err
	}
	if issued := response.GetIssued(); issued != nil {
		return Issued{ID: issued.GetCredentialId(), URI: issued.GetUri(), SecretName: issued.GetSecretName(), Accepted: issued.GetAccepted()}, nil
	}
	if pending := response.GetPending(); pending != nil {
		return Pending{Reason: pending.GetReason(), Message: pending.GetMessage()}, nil
	}
	return nil, errors.New("PolicyService returned no issuance state")
}

func (r *policyServiceRequester) Revoke(ctx context.Context, owner Owner) error {
	if err := checkOwner(owner); err != nil {
		return err
	}
	msg, err := policyOwner(owner)
	if err != nil {
		return err
	}
	if _, actionBox := owner.Holder.(registration.ActionBox); actionBox {
		if owner.ExpectedPodUID == "" {
			return errors.New("Action box revocation requires its exact Pod and credential IDs")
		}
		_, err := r.policy.RevokeActionBoxWorkloadRegistration(ctx, &policypb.RevokeActionBoxWorkloadRegistrationRequest{
			Owner: msg, RecordUid: string(owner.ExpectedUID),
			PodUid: string(owner.ExpectedPodUID), CredentialId: owner.ExpectedCredentialID,
		})
		if status.Code(err) == codes.Aborted {
			return ErrRecordChanged
		}
		return err
	}
	if owner.ExpectedPodUID != "" {
		return errors.New("Pod-bound revocation is only supported for Action boxes")
	}
	_, err = r.policy.RevokeWorkloadRegistration(ctx, &policypb.RevokeWorkloadRegistrationRequest{
		ExpectedResourceVersion: owner.ExpectedVersion,
		Owner:                   msg, RecordUid: string(owner.ExpectedUID),
	})
	return err
}
