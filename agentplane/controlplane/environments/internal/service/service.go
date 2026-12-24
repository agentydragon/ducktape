// Package service serves discovery and lifecycle operations for existing managed environments.
package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/hostresources"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxreader"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service/view"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const maxLimit = 100

// Service serves environment inventory and explicit lifecycle requests in one namespace. The client is uncached so every page and exact
// lookup starts from a current API-server view; ExecutionAccount rereads each candidate's UID and
// controller-owned account before it is returned.
type Service struct {
	environmentpb.UnimplementedEnvironmentServiceServer

	namespace  string
	objects    client.WithWatch
	identities auth.IdentityUIDReader
	claims     *sandboxclaims.Owner
	// records holds the Sandbox records and the templates.
	records            *recordstore.Store
	assignmentInterval time.Duration
	// writes reads and writes the Sandboxes management changes.
	writes recordstore.Records
	// sandboxObjects serves the Sandbox reads behind Get, List and Watch from records.
	sandboxObjects         client.Reader
	sandboxes              *sandboxreader.Reader
	runtime                runtimeconfig.Catalog
	lifecycle              *resume.Manager
	serviceReaders         sets.Set[string]
	serviceManagers        sets.Set[string]
	serviceLaunchers       sets.Set[string]
	wakeExecutors          sets.Set[string]
	templateWriters        sets.Set[string]
	collectionAuthInterval time.Duration
	runtimeDiagnostics     RuntimeDiagnostics
	hostResources          hostresources.Reader
	guestResources         GuestResources
	workloadInspector      requester.Inspector
	registrationWatch      policypb.PolicyServiceClient
	minimumIdleSuspend     time.Duration
}

// New serves namespace's Sandboxes; identities resolves the live incarnation of Identities in namespace.
func New(
	namespace string,
	objects client.WithWatch,
	identities auth.IdentityUIDReader,
	runtime runtimeconfig.Catalog,
	lifecycleManager *resume.Manager,
	options Options,
) (*Service, error) {
	if namespace == "" || objects == nil || identities == nil || lifecycleManager == nil || options.Claims == nil || options.Records == nil || options.MinimumIdleSuspendAfter <= 0 {
		return nil, errors.New("Sandbox namespace, uncached Kubernetes watch client, Identity reader, lifecycle manager, Identity claims, Sandbox records and a positive minimum idle suspend duration are required")
	}
	sandboxObjects := recordstore.Reader{Store: options.Records, Objects: objects}
	sandboxes, err := sandboxreader.New(namespace, sandboxObjects, identities)
	if err != nil {
		return nil, err
	}
	return &Service{
		assignmentInterval: options.assignmentInterval,
		namespace:          namespace, objects: objects, identities: identities, claims: options.Claims, records: options.Records,
		writes:         recordstore.Records{Objects: objects, Store: options.Records, IndependentVolumeDefaults: options.IndependentVolumeDefaults},
		sandboxObjects: sandboxObjects, sandboxes: sandboxes, runtime: runtime,
		lifecycle:              lifecycleManager,
		runtimeDiagnostics:     options.RuntimeDiagnostics,
		hostResources:          options.HostResources,
		guestResources:         options.GuestResources,
		workloadInspector:      options.WorkloadInspector,
		registrationWatch:      options.RegistrationWatch,
		minimumIdleSuspend:     options.MinimumIdleSuspendAfter,
		serviceReaders:         options.ServiceReaders,
		serviceManagers:        options.ServiceManagers,
		serviceLaunchers:       options.ServiceLaunchers,
		wakeExecutors:          options.WakeExecutors,
		templateWriters:        options.TemplateWriters,
		collectionAuthInterval: auth.DefaultRevalidationInterval,
	}, nil
}

// Options supplies independent component roles and the optional replica-local Runtime transport.
type Options struct {
	// Claims holds the Identity claims of the Sandboxes the service binds; required.
	Claims *sandboxclaims.Owner
	// Records holds the Sandbox records and the templates; required, and listening.
	Records            *recordstore.Store
	assignmentInterval time.Duration
	RuntimeDiagnostics RuntimeDiagnostics
	HostResources      hostresources.Reader
	GuestResources     GuestResources
	// WorkloadInspector reads Sandbox registrations from PolicyService; nil answers GetEnvironmentIdentityRecord
	// with Unavailable.
	WorkloadInspector requester.Inspector
	RegistrationWatch policypb.PolicyServiceClient
	ServiceReaders    sets.Set[string]
	ServiceManagers   sets.Set[string]
	ServiceLaunchers  sets.Set[string]
	// WakeExecutors may call WakeEnvironment for the requester a waiting delivery names.
	WakeExecutors             sets.Set[string]
	IndependentVolumeDefaults bool
	// TemplateWriters may read and write templates.
	TemplateWriters sets.Set[string]
	// MinimumIdleSuspendAfter is the shortest idle suspend duration a caller may set; required.
	MinimumIdleSuspendAfter time.Duration
}

// ResumeEnvironment rechecks lifecycle authority and requests desired running state.
// Acceptance does not imply readiness and never starts a Session or replays execution.
func (s *Service) ResumeEnvironment(ctx context.Context, request *environmentpb.ResumeEnvironmentRequest) (*environmentpb.ResumeEnvironmentResponse, error) {
	if err := s.lifecycle.CheckResumeCaller(ctx); err != nil {
		return nil, err
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	return s.lifecycle.ResumeEnvironment(ctx, target, request.GetResumeToken())
}

// WakeEnvironment admits only a direct configured wake executor. The request's requester, never
// the executor's own grant, is whose automatic-wake policy applies.
func (s *Service) WakeEnvironment(ctx context.Context, request *environmentpb.WakeEnvironmentRequest) (*environmentpb.WakeEnvironmentResponse, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	executor, direct := admission.(auth.ServiceAdmission)
	if !direct {
		return nil, status.Error(codes.PermissionDenied, "caller is not a wake executor")
	}
	return s.wake(ctx, request, executor.Caller.SPIFFEID)
}

func (s *Service) wake(ctx context.Context, request *environmentpb.WakeEnvironmentRequest, executor string) (*environmentpb.WakeEnvironmentResponse, error) {
	if !s.wakeExecutors.Has(executor) {
		return nil, status.Error(codes.PermissionDenied, "caller is not a wake executor")
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	var requester lifecycle.WakeCaller
	switch subject := request.GetRequester().(type) {
	case *environmentpb.WakeEnvironmentRequest_RequesterIdentityUid:
		uid := subject.RequesterIdentityUid
		name, err := s.identityName(ctx, uid)
		if err != nil {
			return nil, err
		}
		requester = lifecycle.IdentityWakeCaller{Identity: &identitypb.Identity{Name: name, Uid: uid}}
	case *environmentpb.WakeEnvironmentRequest_ServiceSpiffeId:
		requester = lifecycle.ServiceWakeCaller{SPIFFEID: subject.ServiceSpiffeId}
	default:
		return nil, status.Error(codes.InvalidArgument, "requester is required")
	}
	return s.lifecycle.WakeEnvironment(ctx, target, requester, request.GetExpectedWakeGeneration())
}

// environmentCaller is the effective subject for the read-only environment inventory methods.
// A delegated actor remains only the credential for authenticating the request; its own reader
// role never becomes authority for the effective Identity.
type environmentCaller struct {
	localSessions bool
	service       *auth.ServicePrincipal
	identity      *auth.Identity
}

// environmentSubject is the admitted effective caller, refused unless it names a complete service
// or Identity.
func environmentSubject(ctx context.Context) (environmentCaller, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return environmentCaller{}, err
	}
	var caller environmentCaller
	switch admitted := admission.(type) {
	case auth.IdentityAdmission:
		identity := admitted.Caller.Identity
		caller = environmentCaller{identity: &identity}
	case auth.ServiceAdmission:
		caller = environmentCaller{service: &admitted.Caller}
	case auth.DelegatedServiceIdentityAdmission:
		identity := admitted.EffectiveCaller
		caller = environmentCaller{identity: &identity}
	default:
		return environmentCaller{}, status.Error(codes.Unauthenticated, "environment caller is not admitted")
	}
	if !caller.valid() {
		return environmentCaller{}, status.Error(codes.Unauthenticated, "effective environment identity is incomplete")
	}
	return caller, nil
}

func (caller environmentCaller) valid() bool {
	if caller.service != nil {
		return caller.service.SPIFFEID != ""
	}
	return caller.identity != nil && caller.identity.Name != "" && caller.identity.UID != ""
}

func (caller environmentCaller) isIdentity() bool { return caller.identity != nil }

func (s *Service) canReadSandbox(ctx context.Context, identity *auth.Identity, target *sandboxreader.Identity) (bool, error) {
	bound, found, err := s.sandboxes.ExecutionIdentity(ctx, target)
	if err != nil || !found {
		return false, err
	}
	return s.lifecycle.CanRead(ctx, &identitypb.EnvironmentTarget{Namespace: target.Namespace, Name: target.Name, Uid: target.Uid}, &identitypb.Identity{Name: identity.Name, Uid: identity.UID}, bound)
}

// broadReader applies only to direct credentials; delegated actors never lend their grants to a caller.
func (s *Service) broadReader(ctx context.Context, caller environmentCaller) bool {
	if caller.localSessions {
		return caller.service != nil && s.serviceReaders.Has(caller.service.SPIFFEID)
	}
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return false
	}
	switch admitted := admission.(type) {
	case auth.ServiceAdmission:
		return caller.service != nil && admitted.Caller == *caller.service && s.serviceReaders.Has(admitted.Caller.SPIFFEID)
	default:
		return false
	}
}

func (s *Service) ListEnvironments(ctx context.Context, request *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error) {
	if request == nil || request.GetLimit() < 1 || request.GetLimit() > maxLimit {
		return nil, status.Errorf(codes.InvalidArgument, "limit must be between 1 and %d", maxLimit)
	}
	identity, err := environmentSubject(ctx)
	if err != nil {
		return nil, err
	}
	if s.broadReader(ctx, identity) {
		return s.listAll(ctx, request, identity)
	}
	if identity.identity == nil {
		if request.GetPageToken() != "" {
			return nil, status.Error(codes.InvalidArgument, "page token is not valid for this inventory")
		}
		return &environmentpb.ListEnvironmentsResponse{Items: []*environmentpb.EnvironmentDescriptor{}}, nil
	}
	return s.listIdentityEnvironments(ctx, request, identity)
}

// listIdentityEnvironments filters by self or explicit read access and then fences
// every descriptor against the exact Sandbox UID and Identity UID again after projection. The
// page token is only a lexical cursor; it cannot select or expose a Sandbox outside this Identity's
// live binding.
func (s *Service) listIdentityEnvironments(
	ctx context.Context,
	request *environmentpb.ListEnvironmentsRequest,
	caller environmentCaller,
) (*environmentpb.ListEnvironmentsResponse, error) {
	var list sandboxapi.SandboxList
	if err := s.sandboxObjects.List(ctx, &list, client.InNamespace(s.namespace)); err != nil {
		return nil, rpcerror.Withhold(ctx, codes.Unavailable, "Sandbox inventory is unavailable", err)
	}
	slices.SortFunc(list.Items, func(left, right sandboxapi.Sandbox) int {
		return strings.Compare(left.Name, right.Name)
	})
	response := &environmentpb.ListEnvironmentsResponse{Items: []*environmentpb.EnvironmentDescriptor{}}
	for i := range list.Items {
		object := &list.Items[i]
		if object.Name <= request.GetPageToken() || deleting(object) {
			continue
		}
		target := &sandboxreader.Identity{Namespace: object.Namespace, Name: object.Name, Uid: string(object.UID)}
		readable, err := s.canReadSandbox(ctx, caller.identity, target)
		if err != nil {
			slog.ErrorContext(ctx, "Environment inventory acting Identity read failed", "error", err)
			return nil, status.Error(codes.Unavailable, "Sandbox Identity is unavailable")
		}
		if !readable {
			continue
		}
		if len(response.Items) == int(request.GetLimit()) {
			response.NextPageToken = response.Items[len(response.Items)-1].GetName()
			break
		}
		descriptor, err := s.describe(ctx, object, caller)
		if err != nil {
			return nil, err
		}
		visible, err := s.revalidateDescriptor(ctx, descriptor, caller, false)
		if err != nil {
			return nil, rpcerror.Withhold(ctx, codes.Unavailable, "Sandbox Identity is unavailable", err)
		}
		if visible {
			response.Items = append(response.Items, descriptor)
		}
	}
	return response, nil
}

// listAll is used only by a direct, explicitly granted inventory reader. Its Kubernetes
// continuation may include names only that principal is authorized to discover.
func (s *Service) listAll(ctx context.Context, request *environmentpb.ListEnvironmentsRequest, caller environmentCaller) (*environmentpb.ListEnvironmentsResponse, error) {
	var list sandboxapi.SandboxList
	opts := []client.ListOption{client.InNamespace(s.namespace), client.Limit(int64(request.GetLimit()))}
	if request.GetPageToken() != "" {
		opts = append(opts, client.Continue(request.GetPageToken()))
	}
	if err := s.sandboxObjects.List(ctx, &list, opts...); err != nil {
		return nil, rpcerror.Withhold(ctx, codes.Unavailable, "Sandbox inventory is unavailable", err)
	}
	response := &environmentpb.ListEnvironmentsResponse{NextPageToken: list.Continue}
	for i := range list.Items {
		object := &list.Items[i]
		descriptor, err := s.describe(ctx, object, caller)
		if err != nil {
			return nil, err
		}
		visible, err := s.revalidateDescriptor(ctx, descriptor, caller, true)
		if err != nil {
			return nil, rpcerror.Withhold(ctx, codes.Unavailable, "Sandbox execution account is unavailable", err)
		}
		if !visible {
			continue
		}
		response.Items = append(response.Items, descriptor)
	}
	return response, nil
}

func (s *Service) GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentDescriptor, error) {
	identity, err := environmentSubject(ctx)
	if err != nil {
		return nil, err
	}
	descriptor, _, err := s.getEnvironment(ctx, request, identity)
	return descriptor, err
}

func (s *Service) GetEnvironmentByName(ctx context.Context, request *environmentpb.GetEnvironmentByNameRequest) (*environmentpb.EnvironmentDescriptor, error) {
	identity, err := environmentSubject(ctx)
	if err != nil {
		return nil, err
	}
	if request.GetName() == "" {
		return nil, status.Error(codes.InvalidArgument, "environment name is required")
	}
	descriptor, _, err := s.readEnvironment(ctx, request.GetName(), "", identity)
	return descriptor, err
}

func (s *Service) GetEnvironmentIdentityRecord(ctx context.Context, request *environmentpb.GetEnvironmentIdentityRecordRequest) (*environmentpb.GetEnvironmentIdentityRecordResponse, error) {
	descriptor, err := s.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: request.GetEnvironmentUid()})
	if err != nil {
		return nil, err
	}
	if s.workloadInspector == nil {
		return nil, status.Error(codes.Unavailable, "Environment credentials are not served here")
	}
	owner := requester.ForSandbox(s.namespace, descriptor.GetName(), types.UID(descriptor.GetUid()))
	record, err := s.workloadInspector.Inspect(ctx, owner)
	if err != nil {
		slog.ErrorContext(ctx, "Environment registration read failed", "error", err)
		return nil, status.Error(codes.Unavailable, "Environment credential is unavailable")
	}
	return environmentIdentityRecord(record), nil
}

func environmentIdentityRecord(record *requester.Snapshot) *environmentpb.GetEnvironmentIdentityRecordResponse {
	if record != nil && record.Subject.Name != "" {
		return &environmentpb.GetEnvironmentIdentityRecordResponse{Identity: &identitypb.Identity{Name: record.Subject.Name, Uid: string(record.Subject.UID)}}
	}
	return &environmentpb.GetEnvironmentIdentityRecordResponse{}
}

// getEnvironment returns both the full caller-authorized snapshot and the currently reported Pod
// name so a watch can observe that exact projection without following a stale incarnation.
func (s *Service) getEnvironment(
	ctx context.Context,
	request *environmentpb.GetEnvironmentRequest,
	identity environmentCaller,
) (*environmentpb.EnvironmentDescriptor, string, error) {
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, "", err
	}
	return s.readEnvironment(ctx, target.GetName(), target.GetUid(), identity)
}

// readEnvironment accepts an empty expected UID only for explicit name discovery. Even then the
// descriptor is authorized and revalidated against the exact record first read.
func (s *Service) readEnvironment(ctx context.Context, name, expectedUID string, identity environmentCaller) (*environmentpb.EnvironmentDescriptor, string, error) {
	view, err := s.sandboxes.Get(ctx, name)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, "", status.Error(codes.NotFound, "environment not found")
		}
		slog.ErrorContext(ctx, "Environment discovery Sandbox read failed", "error", err)
		return nil, "", status.Error(codes.Unavailable, "Sandbox inventory is unavailable")
	}
	broad := s.broadReader(ctx, identity)
	if expectedUID != "" && view.Identity.Uid != expectedUID {
		return nil, "", status.Error(codes.NotFound, "environment not found")
	}
	if deleting(view.Resource) && (!broad || expectedUID == "") {
		return nil, "", status.Error(codes.NotFound, "environment not found")
	}
	if !broad {
		if identity.identity == nil {
			return nil, "", status.Error(codes.NotFound, "environment not found")
		}
		readable, err := s.canReadSandbox(ctx, identity.identity, view.Identity)
		if err != nil {
			slog.ErrorContext(ctx, "Environment discovery owner read failed", "error", err)
			return nil, "", status.Error(codes.Unavailable, "Sandbox Identity is unavailable")
		}
		if !readable {
			return nil, "", status.Error(codes.NotFound, "environment not found")
		}
	}
	descriptor, err := s.describe(ctx, view.Resource, identity)
	if err != nil {
		return nil, "", err
	}
	visible, err := s.revalidateDescriptor(ctx, descriptor, identity, broad)
	if err != nil {
		slog.ErrorContext(ctx, "Environment discovery authorization recheck failed", "error", err)
		return nil, "", status.Error(codes.Unavailable, "Sandbox execution account is unavailable")
	}
	if !visible {
		return nil, "", status.Error(codes.NotFound, "environment not found")
	}
	podName := ""
	if incarnation := view.Resource.Status.Incarnation; incarnation != nil {
		podName = incarnation.Name
	}
	return descriptor, podName, nil
}

func deleting(object *sandboxapi.Sandbox) bool {
	return object.DeletionTimestamp != nil && !object.DeletionTimestamp.IsZero()
}

// revalidateDescriptor fences the authorization and target identity again after assembling the
// Pod-inclusive projection. The extra reads close the window in which the Sandbox or its owner
// could change while the Pod was being fetched. Broad readers still receive the current account
// fact when available, but never a descriptor for a replaced Sandbox UID. It reports whether the
// caller may still see the descriptor.
func (s *Service) revalidateDescriptor(
	ctx context.Context,
	descriptor *environmentpb.EnvironmentDescriptor,
	caller environmentCaller,
	broad bool,
) (bool, error) {
	if descriptor.GetName() == "" || descriptor.GetUid() == "" {
		return false, nil
	}
	current, err := s.sandboxes.Get(ctx, descriptor.GetName())
	if status.Code(err) == codes.NotFound || (err == nil && current.Identity.Uid != descriptor.GetUid()) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if deleting(current.Resource) && !broad {
		return false, nil
	}
	var execution *sandboxreader.ServiceAccountIdentity
	found := false
	if broad {
		execution, found, err = s.sandboxes.ExecutionAccount(ctx, current.Identity)
		if err != nil {
			return false, err
		}
	}
	if !broad {
		if caller.identity == nil {
			return false, nil
		}
		readable, err := s.canReadSandbox(ctx, caller.identity, current.Identity)
		if err != nil {
			return false, err
		}
		if !readable {
			return false, nil
		}
	}
	if found && !caller.isIdentity() {
		descriptor.ExecutionAccount = execution
	} else {
		descriptor.ExecutionAccount = nil
	}
	descriptor.IdentityName, descriptor.IdentityUid = nil, nil
	if ref := current.Resource.Spec.Identity; ref != nil {
		descriptor.IdentityName = &ref.Name
		if ref.UID != "" {
			descriptor.IdentityUid = &ref.UID
		}
	}
	return true, nil
}

func (s *Service) describe(
	ctx context.Context,
	object *sandboxapi.Sandbox,
	caller environmentCaller,
) (*environmentpb.EnvironmentDescriptor, error) {
	var pod *corev1.Pod
	if incarnation := object.Status.Incarnation; incarnation != nil {
		candidate := &corev1.Pod{}
		err := s.objects.Get(ctx, types.NamespacedName{Namespace: object.Namespace, Name: incarnation.Name}, candidate)
		if err != nil && !apierrors.IsNotFound(err) {
			slog.ErrorContext(ctx, "Environment inventory Pod read failed", "error", err)
			return nil, status.Error(codes.Unavailable, "Sandbox inventory is unavailable")
		}
		if err == nil {
			pod = candidate
		}
	}
	descriptor, err := view.View(object, pod)
	if err != nil {
		slog.ErrorContext(ctx, "Environment inventory projection failed", "error", err)
		return nil, status.Error(codes.Unavailable, "Sandbox inventory is unavailable")
	}
	automaticWake := environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_UNSPECIFIED
	switch object.Status.OperatingMode {
	case sandboxapi.OperatingModeRunning:
		automaticWake = environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_REQUIRED
	case sandboxapi.OperatingModeSuspended:
		automaticWake = environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_AVAILABLE
	}
	target := &lifecycle.Target{Namespace: object.Namespace, Name: object.Name, Uid: string(object.UID)}
	var eligibility *environmentlifecyclepb.ResumeEligibility
	generation := object.Spec.WakeGeneration
	if !deleting(object) {
		var err error
		if caller.localSessions {
			eligibility, generation, err = s.lifecycle.InventoryEligibility(ctx, target, lifecycle.ServiceWakeCaller{SPIFFEID: caller.service.SPIFFEID})
		} else {
			eligibility, generation, err = s.lifecycle.Eligibility(ctx, target)
		}
		if caller.isIdentity() {
			// Self-read is implied even when policy watches cannot currently authorize a mutation.
			if err != nil && status.Code(err) != codes.Unavailable {
				return nil, err
			}
			if err != nil || eligibility.GetState() != environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_AVAILABLE {
				eligibility = nil
				generation = 0
			}
		} else if err != nil {
			return nil, err
		}
		if !caller.isIdentity() && object.Status.OperatingMode == sandboxapi.OperatingModeSuspended {
			wakeCaller := lifecycle.ServiceWakeCaller{SPIFFEID: caller.service.SPIFFEID}
			wake, err := s.lifecycle.AssessAutomaticWake(ctx, target, wakeCaller)
			if err != nil {
				return nil, rpcerror.Withhold(ctx, codes.Unavailable, "automatic wake eligibility is unavailable", err)
			}
			if wake.GetState() == environmentlifecyclepb.WakeState_WAKE_STATE_ELIGIBLE {
				automaticWake = environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_AVAILABLE
			}
		}
	}
	if caller.isIdentity() {
		automaticWake = environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_AVAILABLE
		if eligibility == nil {
			generation = 0
		}
	}
	descriptor.Actions = &environmentpb.EnvironmentActions{
		AutomaticWake: automaticWake, ResumeEligibility: eligibility, WakeGeneration: generation,
	}
	if eligibility.GetState() == environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_AVAILABLE {
		descriptor.Actions.ResumeToken = lifecycle.NewResumeToken(target, generation)
	}
	descriptor.ObservedState.ObservedAt = timestamppb.New(time.Now().UTC())
	descriptor.Configuration.Workspace = &environmentpb.WorkspaceGuidance{Availability: environmentpb.Availability_AVAILABILITY_UNAVAILABLE}
	descriptor.Configuration.Instructions = &environmentpb.TextFact{Availability: environmentpb.Availability_AVAILABILITY_ABSENT}
	descriptor.Configuration.ConfigurationsAvailability = environmentpb.Availability_AVAILABILITY_UNAVAILABLE
	template, known := s.runtime.Templates[object.Spec.Template]
	if !known {
		return descriptor, nil
	}
	if template.WorkspaceRoot == "" {
		descriptor.Configuration.Workspace.Availability = environmentpb.Availability_AVAILABILITY_ABSENT
	} else if template.WorkspaceProvenance == runtimeconfig.ProvenanceDeploymentConfig {
		descriptor.Configuration.Workspace.Availability = environmentpb.Availability_AVAILABILITY_CONFIGURED
		descriptor.Configuration.Workspace.Root = template.WorkspaceRoot
		descriptor.Configuration.Workspace.Provenance = environmentpb.Provenance_PROVENANCE_DEPLOYMENT_CONFIG
		descriptor.Configuration.Workspace.RootEnforced = template.WorkspaceRootEnforced
		descriptor.Configuration.Workspace.CreatesMissingCwd = template.CreatesMissingCWD
	}
	descriptor.Configuration.Configurations = configuredChoices(s.runtime.Models)
	if len(descriptor.Configuration.Configurations) == 0 {
		descriptor.Configuration.ConfigurationsAvailability = environmentpb.Availability_AVAILABILITY_ABSENT
	} else {
		descriptor.Configuration.ConfigurationsAvailability = environmentpb.Availability_AVAILABILITY_CONFIGURED
	}
	return descriptor, nil
}

func configuredChoices(catalog runtimeconfig.ModelCatalog) []*environmentpb.RuntimeConfiguration {
	models := make(map[string]runtimeconfig.ModelOption, len(catalog.Models))
	for _, model := range catalog.Models {
		models[model.Model] = model
	}
	harnesses := make([]string, 0, len(catalog.Harnesses))
	for harness := range catalog.Harnesses {
		harnesses = append(harnesses, harness)
	}
	slices.Sort(harnesses)
	var result []*environmentpb.RuntimeConfiguration
	for _, harness := range harnesses {
		for _, modelID := range catalog.Harnesses[harness] {
			model, ok := models[modelID]
			if !ok {
				continue
			}
			result = append(result, &environmentpb.RuntimeConfiguration{
				Harness: harness, Model: model.Model, DisplayName: model.DisplayName,
				ReasoningEfforts: stringsOrEmpty(model.ReasoningEfforts),
				Provenance:       environmentpb.Provenance_PROVENANCE_DEPLOYMENT_CONFIG,
			})
		}
	}
	return result
}

func stringsOrEmpty(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

var _ environmentpb.EnvironmentServiceServer = (*Service)(nil)

// exactTarget resolves a routing name. Each operation rechecks the UID against the live object.
func (s *Service) exactTarget(ctx context.Context, uid string) (*identitypb.EnvironmentTarget, error) {
	if _, err := uuid.Parse(uid); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid environment UID")
	}
	name, err := s.records.NameByUID(ctx, s.namespace, uid)
	if apierrors.IsNotFound(err) {
		return nil, status.Error(codes.NotFound, "environment not found")
	}
	if err != nil {
		return nil, rpcerror.Withhold(ctx, codes.Unavailable, "environment lookup failed", err)
	}
	return &identitypb.EnvironmentTarget{Namespace: s.namespace, Name: name, Uid: uid}, nil
}

type environmentRequest interface {
	GetEnvironmentUid() string
}

func (s *Service) requestTarget(ctx context.Context, request environmentRequest) (*identitypb.EnvironmentTarget, error) {
	return s.exactTarget(ctx, request.GetEnvironmentUid())
}

// WatchEnvironmentIdentityRecord projects only the subject owned by this exact Environment.
func (s *Service) WatchEnvironmentIdentityRecord(request *environmentpb.GetEnvironmentIdentityRecordRequest, stream grpc.ServerStreamingServer[environmentpb.GetEnvironmentIdentityRecordResponse]) error {
	ctx := stream.Context()
	target := &environmentpb.GetEnvironmentRequest{EnvironmentUid: request.GetEnvironmentUid()}
	environment, err := s.GetEnvironment(ctx, target)
	if err != nil {
		return err
	}
	if s.registrationWatch == nil {
		return status.Error(codes.Unavailable, "Environment credentials are not served here")
	}
	owner := &policypb.WorkloadRegistrationOwner{Namespace: s.namespace, Name: environment.Name, EnvironmentUid: environment.Uid}
	records, err := s.registrationWatch.WatchSandboxWorkloadIdentity(ctx, &policypb.InspectWorkloadRegistrationRequest{Owner: owner})
	if err != nil {
		return watchFailure(ctx, err)
	}
	for {
		record, err := records.Recv()
		if err != nil {
			return watchFailure(ctx, err)
		}
		if _, err := s.GetEnvironment(ctx, target); err != nil {
			return err
		}
		if err := sendEnvironmentWatch(ctx, stream.Send, &environmentpb.GetEnvironmentIdentityRecordResponse{Identity: record.Subject}); err != nil {
			return err
		}
	}
}
