package requester

import (
	"context"
	"errors"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// policyServiceRequester sends the same request through the provisioner's service SVID. A
// deployment chooses this or the native requester; it never retries a failed RPC in Kubernetes.
type policyServiceRequester struct {
	policy policypb.PolicyServiceClient
}

func NewPolicyService(policy policypb.PolicyServiceClient) (Requester, error) {
	if policy == nil {
		return nil, errors.New("PolicyService client is required")
	}
	return &policyServiceRequester{policy: policy}, nil
}

const (
	ActionBoxIdentityLabel    = "sandbox-actions.agentplane.allegedly.works/caller-identity"
	ActionBoxIdentityUIDLabel = "sandbox-actions.agentplane.allegedly.works/caller-identity-uid"
)

func policyOwner(owner Owner) *policypb.WorkloadRegistrationOwner {
	msg := &policypb.WorkloadRegistrationOwner{Namespace: owner.Namespace, Name: owner.Name}
	switch holder := owner.Holder.(type) {
	case Controller:
		msg.SandboxUid = string(holder.Reference.UID)
	case Unowned:
		msg.Subject = &identitypb.Identity{
			Name: holder.Labels[ActionBoxIdentityLabel], Uid: holder.Labels[ActionBoxIdentityUIDLabel],
		}
	}
	return msg
}

func (r *policyServiceRequester) Ensure(ctx context.Context, request Request) (Credential, error) {
	if _, err := specFor(request); err != nil {
		return nil, err
	}
	msg := &policypb.EnsureWorkloadRegistrationRequest{
		Owner: policyOwner(request.Owner), ExpectedRecordUid: string(request.Owner.ExpectedUID),
		ExpectedCredentialId: request.ExpectedCredentialID,
	}
	msg.Owner.Subject = &identitypb.Identity{Name: request.Subject.Name, Uid: string(request.Subject.UID)}
	switch binding := request.Binding.(type) {
	case Pod:
		msg.Binding = &policypb.EnsureWorkloadRegistrationRequest_PodUid{PodUid: string(binding.UID)}
		msg.PodName = binding.Name
	case VMI:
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
	_, err := r.policy.RevokeWorkloadRegistration(ctx, &policypb.RevokeWorkloadRegistrationRequest{
		Owner: policyOwner(owner), RecordUid: string(owner.ExpectedUID),
	})
	return err
}
