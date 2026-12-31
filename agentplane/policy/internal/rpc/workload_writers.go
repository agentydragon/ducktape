package rpc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/grpc"

	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

// WorkloadWriterNamespaces are the namespaces in which each writer service may manage workload registrations.
type WorkloadWriterNamespaces struct {
	Environments []string
	Actions      []string
	Standing     []string
}

func (s *Service) ConfigureWorkloadWriters(namespaces WorkloadWriterNamespaces) error {
	for _, namespace := range slices.Concat(namespaces.Environments, namespaces.Actions, namespaces.Standing) {
		if !slices.Contains(s.workloadNamespaces, namespace) {
			return fmt.Errorf("workload registration writer namespace must also be an issuer namespace: %q", namespace)
		}
	}
	s.workloadWriters = WorkloadWriterNamespaces{Environments: slices.Clone(namespaces.Environments), Actions: slices.Clone(namespaces.Actions), Standing: slices.Clone(namespaces.Standing)}
	return nil
}

func (s *Service) workloadWriterRule() (auth.Rule, error) {
	var serviceIDs []string
	if len(s.workloadWriters.Environments) != 0 {
		serviceIDs = append(serviceIDs, peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI)
	}
	if len(s.workloadWriters.Actions) != 0 {
		serviceIDs = append(serviceIDs, peertls.ActionsURI)
	}
	return auth.Services(serviceIDs)
}

// environmentWorkloadWriterRule admits only the Environment Controller: Actions revokes an exact box incarnation
// through RevokeActionBoxWorkloadRegistration, never by registration UID alone.
func (s *Service) environmentWorkloadWriterRule() (auth.Rule, error) {
	if len(s.workloadWriters.Environments) == 0 {
		return auth.Services(nil)
	}
	return auth.Services([]string{peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI})
}

func (s *Service) actionWorkloadWriterRule() (auth.Rule, error) {
	if len(s.workloadWriters.Actions) == 0 {
		return auth.Services(nil)
	}
	return auth.Services([]string{peertls.ActionsURI})
}

func (s *Service) workloadWriter(ctx context.Context, owner *policypb.WorkloadRegistrationOwner) (string, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return "", err
	}
	service, ok := admission.(auth.ServiceAdmission)
	if !ok {
		return "", status.Error(codes.PermissionDenied, "workload provisioner service required")
	}
	caller := service.Caller.SPIFFEID
	var allowed []string
	switch caller {
	case peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI:
		allowed = s.workloadWriters.Environments
	case peertls.ActionsURI:
		allowed = s.workloadWriters.Actions
	}
	if !slices.Contains(allowed, owner.GetNamespace()) {
		return "", status.Error(codes.PermissionDenied, "service cannot manage workload registrations in that namespace")
	}
	if len(owner.GetName()) > 200 || len(validation.IsDNS1123Subdomain(owner.GetName())) != 0 {
		return "", status.Error(codes.InvalidArgument, "invalid workload registration name")
	}
	return caller, nil
}

func workloadOwner(caller string, owner *policypb.WorkloadRegistrationOwner, expectedUID string) (requester.Owner, error) {
	result := requester.Owner{Namespace: owner.GetNamespace(), Name: owner.GetName(), ExpectedUID: types.UID(expectedUID)}
	if expectedUID != "" && !canonicaluuid.Valid(expectedUID) {
		return result, status.Error(codes.InvalidArgument, "invalid registration UID")
	}
	switch caller {
	case peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI:
		if !canonicaluuid.Valid(owner.GetEnvironmentUid()) {
			return result, status.Error(codes.InvalidArgument, "exact Environment UID is required")
		}
		result.Holder = registration.Environment{Name: owner.GetName(), UID: types.UID(owner.GetEnvironmentUid())}
	case peertls.ActionsURI:
		if owner.GetEnvironmentUid() != "" || !canonicaluuid.Valid(owner.GetSubject().GetUid()) ||
			(owner.GetSubject().GetName() != "" && len(validation.IsDNS1123Subdomain(owner.GetSubject().GetName())) != 0) {
			return result, status.Error(codes.InvalidArgument, "an Action box must name a pinned Identity and no Environment owner")
		}
		result.Holder = registration.ActionBox{Caller: registration.Identity{Name: owner.GetSubject().GetName(), UID: types.UID(owner.GetSubject().GetUid())}}
	default:
		return result, status.Error(codes.PermissionDenied, "workload provisioner service required")
	}
	return result, nil
}

func (s *Service) InspectWorkloadRegistration(ctx context.Context, request *policypb.InspectWorkloadRegistrationRequest) (*policypb.InspectWorkloadRegistrationResponse, error) {
	response, _, err := s.inspectWorkloadRegistration(ctx, request)
	return response, err
}

func (s *Service) inspectWorkloadRegistration(ctx context.Context, request *policypb.InspectWorkloadRegistrationRequest) (*policypb.InspectWorkloadRegistrationResponse, bool, error) {
	owner := request.GetOwner()
	caller, err := s.workloadWriter(ctx, owner)
	if err != nil {
		return nil, false, err
	}
	resolved, err := workloadOwner(caller, owner, request.GetExpectedRecordUid())
	if err != nil {
		return nil, false, err
	}
	record, err := s.registrationsFor(resolved).Get(ctx, resolved.Namespace, resolved.Name)
	if errors.Is(err, registration.ErrNotFound) {
		return nil, false, status.Error(codes.NotFound, "owned workload registration not found")
	} else if err != nil {
		return nil, false, unavailable(ctx, err)
	}
	view := requester.InspectRecord(&record, resolved)
	if view == nil {
		return nil, false, status.Error(codes.NotFound, "owned workload registration not found")
	}
	response := &policypb.InspectWorkloadRegistrationResponse{
		ResourceVersion: view.ResourceVersion, RecordUid: string(view.UID), CredentialId: view.CredentialID,
		RequestedPodUid: string(view.RequestedPodUID),
	}
	if view.Subject.Name != "" {
		response.Subject = &identitypb.Identity{Name: view.Subject.Name, Uid: string(view.Subject.UID)}
	}
	status := record.Status
	return response, status.ObservedGeneration == record.Generation && status.Ready != nil && status.Ready.True, nil
}

// Registration records retain the live Identity label. A legacy name is
// an additional check on the UID and never selects a replacement Identity.
func (s *Service) workloadIdentity(ctx context.Context, name, uid string) (registration.Identity, error) {
	identity, err := s.selectedIdentity(ctx, "", uid)
	if err != nil && status.Code(err) != codes.NotFound {
		return registration.Identity{}, err
	}
	if err != nil || (name != "" && name != identity.Name) {
		return registration.Identity{}, status.Error(codes.FailedPrecondition, "Identity incarnation is not live or its name differs")
	}
	if identity.OidcLogin != nil {
		return registration.Identity{}, status.Error(codes.FailedPrecondition, "an Identity with an OIDC login cannot hold workload credentials")
	}
	return registration.Identity{Name: identity.Name, UID: types.UID(identity.UID.String())}, nil
}

func (s *Service) EnsureWorkloadRegistration(ctx context.Context, request *policypb.EnsureWorkloadRegistrationRequest) (*policypb.EnsureWorkloadRegistrationResponse, error) {
	owner := request.GetOwner()
	caller, err := s.workloadWriter(ctx, owner)
	if err != nil {
		return nil, err
	}
	resolved, err := workloadOwner(caller, owner, request.GetExpectedRecordUid())
	if err != nil {
		return nil, err
	}
	ref := owner.GetSubject()
	if !canonicaluuid.Valid(ref.GetUid()) || (ref.GetName() != "" && len(validation.IsDNS1123Subdomain(ref.GetName())) != 0) {
		return nil, status.Error(codes.InvalidArgument, "a valid Identity UID and optional valid name are required")
	}
	subject, err := s.workloadIdentity(ctx, ref.GetName(), ref.GetUid())
	if err != nil {
		return nil, err
	}
	if caller == peertls.ActionsURI {
		resolved.Holder = registration.ActionBox{Caller: subject}
	}
	if peertls.IsEnvironmentController(caller) {
		environment, err := s.environment(ctx, owner.GetEnvironmentUid())
		if err != nil {
			return nil, err
		}
		if environment.name != resolved.Name {
			return nil, errEnvironmentNotFound
		}
		// A deleting Environment is still served: its Environment Runtime runs once more to seal its
		// Sessions, with the credential registered here. Its controller revokes after teardown.
		if !environment.actsAs(string(subject.UID)) {
			return nil, status.Error(codes.FailedPrecondition, "Environment does not name that Identity")
		}
	}
	binding, err := registrationBinding(caller, request)
	if err != nil {
		return nil, err
	}
	records := s.registrationsFor(resolved)
	resolved.ExpectedVersion = request.GetExpectedResourceVersion()
	credential, err := requester.ForRecords(records).Ensure(ctx, requester.Request{
		RequireAbsent: request.GetRequireAbsent(),
		Owner:         resolved, Subject: subject,
		Binding: binding, ExpectedCredentialID: request.GetExpectedCredentialId(),
		RequireExisting: binding != nil, WaitForGC: true,
	})
	if errors.Is(err, requester.ErrRecordChanged) {
		return nil, status.Error(codes.Aborted, "workload registration was replaced or rotated")
	}
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	switch result := credential.(type) {
	case requester.Issued:
		return &policypb.EnsureWorkloadRegistrationResponse{State: &policypb.EnsureWorkloadRegistrationResponse_Issued_{
			Issued: &policypb.EnsureWorkloadRegistrationResponse_Issued{
				CredentialId: result.ID, Uri: result.URI, SecretName: result.SecretName, Accepted: result.Accepted,
			},
		}}, nil
	case requester.Pending:
		return &policypb.EnsureWorkloadRegistrationResponse{State: &policypb.EnsureWorkloadRegistrationResponse_Pending_{
			Pending: &policypb.EnsureWorkloadRegistrationResponse_Pending{Reason: result.Reason, Message: result.Message},
		}}, nil
	default:
		return nil, status.Error(codes.Internal, "invalid workload issuance state")
	}
}

func registrationBinding(caller string, request *policypb.EnsureWorkloadRegistrationRequest) (registration.Binding, error) {
	invalid := status.Error(codes.InvalidArgument, "invalid workload binding")
	podName, launcherUID := request.GetPodName(), request.GetLauncherUid()
	switch binding := request.GetBinding().(type) {
	case nil:
		if podName != "" || launcherUID != "" {
			return nil, invalid
		}
		return nil, nil
	case *policypb.EnsureWorkloadRegistrationRequest_PodUid:
		if !canonicaluuid.Valid(binding.PodUid) || len(validation.IsDNS1123Subdomain(podName)) != 0 || launcherUID != "" {
			return nil, invalid
		}
		if caller == peertls.ActionsURI && (request.GetExpectedRecordUid() == "" ||
			request.GetExpectedCredentialId() == "" || podName != request.GetOwner().GetName()) {
			return nil, invalid
		}
		return registration.Pod{Name: podName, UID: types.UID(binding.PodUid)}, nil
	case *policypb.EnsureWorkloadRegistrationRequest_VmiUid:
		if !peertls.IsEnvironmentController(caller) || !canonicaluuid.Valid(binding.VmiUid) || (podName == "") != (launcherUID == "") {
			return nil, invalid
		}
		vmi := registration.VMI{UID: types.UID(binding.VmiUid)}
		if launcherUID != "" {
			if len(validation.IsDNS1123Subdomain(podName)) != 0 || !canonicaluuid.Valid(launcherUID) {
				return nil, invalid
			}
			vmi.Launcher = &registration.Pod{Name: podName, UID: types.UID(launcherUID)}
		}
		return vmi, nil
	default:
		return nil, invalid
	}
}

func (s *Service) RevokeWorkloadRegistration(ctx context.Context, request *policypb.RevokeWorkloadRegistrationRequest) (*policypb.RevokeWorkloadRegistrationResponse, error) {
	owner := request.GetOwner()
	caller, err := s.workloadWriter(ctx, owner)
	if err != nil {
		return nil, err
	}
	resolved, err := workloadOwner(caller, owner, request.GetRecordUid())
	if err != nil {
		return nil, err
	}
	records := s.registrationsFor(resolved)
	resolved.ExpectedVersion = request.GetExpectedResourceVersion()
	if err := requester.ForRecords(records).Revoke(ctx, resolved); err != nil {
		if errors.Is(err, requester.ErrRecordChanged) {
			return nil, status.Error(codes.Aborted, "workload registration changed")
		}
		return nil, unavailable(ctx, err)
	}
	return &policypb.RevokeWorkloadRegistrationResponse{}, nil
}

func (s *Service) RevokeActionBoxWorkloadRegistration(
	ctx context.Context, request *policypb.RevokeActionBoxWorkloadRegistrationRequest,
) (*policypb.RevokeActionBoxWorkloadRegistrationResponse, error) {
	owner := request.GetOwner()
	caller, err := s.workloadWriter(ctx, owner)
	if err != nil {
		return nil, err
	}
	if caller != peertls.ActionsURI {
		return nil, status.Error(codes.PermissionDenied, "Action Service required for box revocation")
	}
	if request.GetRecordUid() == "" || request.GetPodUid() == "" || request.GetCredentialId() == "" {
		return nil, status.Error(codes.InvalidArgument, "exact registration, Pod and credential IDs are required")
	}
	resolved, err := workloadOwner(caller, owner, request.GetRecordUid())
	if err != nil {
		return nil, err
	}
	resolved.ExpectedPodUID = types.UID(request.GetPodUid())
	resolved.ExpectedCredentialID = request.GetCredentialId()
	records := s.registrationsFor(resolved)
	if err := requester.ForRecords(records).Revoke(ctx, resolved); err != nil {
		if errors.Is(err, requester.ErrRecordChanged) {
			return nil, status.Error(codes.Aborted, "workload registration changed before box revocation")
		}
		return nil, unavailable(ctx, err)
	}
	return &policypb.RevokeActionBoxWorkloadRegistrationResponse{}, nil
}

// WatchEnvironmentWorkloadIdentity follows the same owner checks as inspection.
// Reconfirm unchanged subjects periodically so the relay can recheck its reader.
func (s *Service) WatchEnvironmentWorkloadIdentity(request *policypb.WatchEnvironmentWorkloadIdentityRequest, stream grpc.ServerStreamingServer[policypb.WatchEnvironmentWorkloadIdentityResponse]) error {
	ctx := stream.Context()
	owner := request.GetOwner()
	inspect := &policypb.InspectWorkloadRegistrationRequest{Owner: owner}
	changes, stop, err := s.policies.SubscribeRegistration(owner.GetEnvironmentUid())
	if err != nil {
		return unavailable(ctx, err)
	}
	defer stop()
	ticker := time.NewTicker(auth.DefaultRevalidationInterval)
	defer ticker.Stop()
	var previous *policypb.WatchEnvironmentWorkloadIdentityResponse
	for {
		record, ready, err := s.inspectWorkloadRegistration(ctx, inspect)
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		current := &policypb.WatchEnvironmentWorkloadIdentityResponse{Subject: record.GetSubject(), CredentialReady: ready}
		if !proto.Equal(current, previous) {
			if err := send(ctx, s.WatchWriteTimeout, stream, current); err != nil {
				return err
			}
			previous = current
		}
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-ticker.C:
			previous = nil
		case <-changes:
		}
	}
}
