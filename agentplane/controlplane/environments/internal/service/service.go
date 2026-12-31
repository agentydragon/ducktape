// Package service serves discovery and lifecycle operations for existing managed environments.
package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentreader"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/hostresources"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service/view"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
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

// Service serves inventory and lifecycle requests for one Environment namespace.
type Service struct {
	environmentpb.UnimplementedEnvironmentServiceServer

	namespace  string
	objects    client.WithWatch
	identities auth.IdentityUIDReader
	claims     *environmentclaims.Owner
	// records holds the Environment records.
	records            *recordstore.Store
	watchWriteTimeout  time.Duration
	assignmentInterval time.Duration
	// writes reads and writes the Environments management changes.
	writes       recordstore.Records
	environments *environmentreader.Reader
	runtime      runtimeconfig.Catalog
	lifecycle    *resume.Manager
	// CLEANUP(added 2026-12-31): Remove this switch and the handler role checks after staging uses service_caller_methods.
	useMethodGrants        bool
	serviceReaders         sets.Set[string]
	serviceManagers        sets.Set[string]
	settingsWriters        sets.Set[string]
	poolListers            sets.Set[string]
	suspenders             sets.Set[string]
	volumeManagers         sets.Set[string]
	directCreators         sets.Set[string]
	deleters               sets.Set[string]
	wakeExecutors          sets.Set[string]
	storagePoolWriters     sets.Set[string]
	identityBinders        sets.Set[string]
	collectionAuthInterval time.Duration
	runtimeDiagnostics     RuntimeDiagnostics
	hostResources          hostresources.Reader
	guestResources         GuestResources
	workloadInspector      requester.Inspector
	registrationWatch      policypb.PolicyServiceClient
	minimumIdleSuspend     time.Duration
}

// New serves namespace's Environments; identities resolves the live incarnation of Identities in namespace.
func New(
	namespace string,
	objects client.WithWatch,
	identities auth.IdentityUIDReader,
	runtime runtimeconfig.Catalog,
	lifecycleManager *resume.Manager,
	options Options,
) (*Service, error) {
	if namespace == "" || objects == nil || identities == nil || lifecycleManager == nil || options.Claims == nil || options.Records == nil || options.MinimumIdleSuspendAfter <= 0 {
		return nil, errors.New("Environment namespace, uncached Kubernetes watch client, Identity reader, lifecycle manager, Identity claims, Environment records and a positive minimum idle suspend duration are required")
	}
	environments, err := environmentreader.New(namespace, options.Records, identities)
	if err != nil {
		return nil, err
	}
	managersAndActions := options.ServiceManagers.Union(sets.New(peertls.ActionsURI))
	return &Service{
		assignmentInterval: options.assignmentInterval,
		watchWriteTimeout:  options.WatchWriteTimeout,
		namespace:          namespace, objects: objects, identities: identities, claims: options.Claims, records: options.Records,
		writes:       recordstore.Records{Store: options.Records},
		environments: environments, runtime: runtime,
		lifecycle:              lifecycleManager,
		runtimeDiagnostics:     options.RuntimeDiagnostics,
		hostResources:          options.HostResources,
		guestResources:         options.GuestResources,
		workloadInspector:      options.WorkloadInspector,
		registrationWatch:      options.RegistrationWatch,
		minimumIdleSuspend:     options.MinimumIdleSuspendAfter,
		useMethodGrants:        options.UseMethodGrants,
		serviceReaders:         options.ServiceReaders,
		serviceManagers:        options.ServiceManagers,
		settingsWriters:        managersAndActions,
		poolListers:            managersAndActions,
		suspenders:             options.ServiceManagers.Union(options.Operators),
		volumeManagers:         options.VolumeManagers,
		directCreators:         options.DirectCreators,
		deleters:               options.Deleters,
		wakeExecutors:          options.WakeExecutors,
		storagePoolWriters:     options.StoragePoolWriters,
		identityBinders:        options.IdentityBinders,
		collectionAuthInterval: auth.DefaultRevalidationInterval,
	}, nil
}

// Options supplies independent component roles and the optional replica-local Runtime transport.
type Options struct {
	WatchWriteTimeout time.Duration
	// Claims holds the Identity claims of the Environments the service binds; required.
	Claims *environmentclaims.Owner
	// Records holds the Environment records; required, and listening.
	Records            *recordstore.Store
	assignmentInterval time.Duration
	RuntimeDiagnostics RuntimeDiagnostics
	HostResources      hostresources.Reader
	GuestResources     GuestResources
	// WorkloadInspector reads Environment registrations from PolicyService; nil answers GetEnvironmentIdentityRecord
	// with Unavailable.
	WorkloadInspector requester.Inspector
	RegistrationWatch policypb.PolicyServiceClient
	// UseMethodGrants means the interceptor and embedded Sessions enforce per-RPC direct service grants.
	UseMethodGrants bool
	ServiceReaders  sets.Set[string]
	ServiceManagers sets.Set[string]
	VolumeManagers  sets.Set[string]
	DirectCreators  sets.Set[string]
	Deleters        sets.Set[string]
	// Operators may suspend any Environment. Resume authority is the lifecycle manager's OperatorServiceCallers.
	Operators sets.Set[string]
	// WakeExecutors may call WakeEnvironment for the requester a waiting delivery names.
	WakeExecutors      sets.Set[string]
	StoragePoolWriters sets.Set[string]
	// IdentityBinders may set or clear any Environment's acting Identity.
	IdentityBinders sets.Set[string]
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
	if !s.useMethodGrants && !s.wakeExecutors.Has(executor) {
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
	return caller.identity != nil && caller.identity.UID != ""
}

func (caller environmentCaller) isIdentity() bool { return caller.identity != nil }

func (s *Service) canReadEnvironment(ctx context.Context, identity *auth.Identity, target *environmentreader.Identity) (bool, error) {
	bound, found, err := s.environments.ExecutionIdentity(ctx, target)
	if err != nil || !found {
		return false, err
	}
	return s.lifecycle.CanRead(ctx, &identitypb.EnvironmentTarget{Namespace: target.Namespace, Name: target.Name, Uid: target.Uid}, &identitypb.Identity{Uid: identity.UID}, bound)
}

// broadReader applies only to direct credentials; delegated actors never lend their grants to a caller.
func (s *Service) broadReader(ctx context.Context, caller environmentCaller) bool {
	if caller.localSessions {
		return caller.service != nil && (s.useMethodGrants || s.serviceReaders.Has(caller.service.SPIFFEID))
	}
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return false
	}
	switch admitted := admission.(type) {
	case auth.ServiceAdmission:
		return caller.service != nil && admitted.Caller == *caller.service &&
			(s.useMethodGrants || s.serviceReaders.Has(admitted.Caller.SPIFFEID))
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
// every descriptor against the exact Environment UID and Identity UID again after projection. The
// page token is only a lexical cursor; it cannot select or expose an Environment outside this Identity's
// live binding.
func (s *Service) listIdentityEnvironments(
	ctx context.Context,
	request *environmentpb.ListEnvironmentsRequest,
	caller environmentCaller,
) (*environmentpb.ListEnvironmentsResponse, error) {
	items, _, err := s.records.ListPage(ctx, s.namespace, request.GetPageToken(), 0)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Environment inventory is unavailable", err)
	}
	response := &environmentpb.ListEnvironmentsResponse{Items: []*environmentpb.EnvironmentDescriptor{}}
	for i := range items {
		object := &items[i]
		if deleting(object) {
			continue
		}
		target := &environmentreader.Identity{Namespace: object.Namespace, Name: object.Name, Uid: string(object.UID)}
		readable, err := s.canReadEnvironment(ctx, caller.identity, target)
		if err != nil {
			slog.ErrorContext(ctx, "Environment inventory acting Identity read failed", "error", err)
			return nil, status.Error(codes.Unavailable, "Environment Identity is unavailable")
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
			return nil, rpcerror.Fail(ctx, codes.Unavailable, "Environment Identity is unavailable", err)
		}
		if visible {
			response.Items = append(response.Items, descriptor)
		}
	}
	return response, nil
}

// listAll exposes the raw name cursor only to a broad inventory reader.
func (s *Service) listAll(ctx context.Context, request *environmentpb.ListEnvironmentsRequest, caller environmentCaller) (*environmentpb.ListEnvironmentsResponse, error) {
	items, next, err := s.records.ListPage(ctx, s.namespace, request.GetPageToken(), int64(request.GetLimit()))
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Environment inventory is unavailable", err)
	}
	response := &environmentpb.ListEnvironmentsResponse{NextPageToken: next}
	for i := range items {
		object := &items[i]
		descriptor, err := s.describe(ctx, object, caller)
		if err != nil {
			return nil, err
		}
		visible, err := s.revalidateDescriptor(ctx, descriptor, caller, true)
		if err != nil {
			return nil, rpcerror.Fail(ctx, codes.Unavailable, "Environment inventory is unavailable", err)
		}
		if !visible {
			continue
		}
		response.Items = append(response.Items, descriptor)
	}
	return response, nil
}

func (s *Service) GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.GetEnvironmentResponse, error) {
	descriptor, err := s.environmentDescriptor(ctx, request.GetEnvironmentUid())
	if err != nil {
		return nil, err
	}
	return &environmentpb.GetEnvironmentResponse{Environment: descriptor}, nil
}

func (s *Service) environmentDescriptor(ctx context.Context, uid string) (*environmentpb.EnvironmentDescriptor, error) {
	identity, err := environmentSubject(ctx)
	if err != nil {
		return nil, err
	}
	descriptor, _, err := s.getEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: uid}, identity)
	return descriptor, err
}

func (s *Service) GetEnvironmentByName(ctx context.Context, request *environmentpb.GetEnvironmentByNameRequest) (*environmentpb.GetEnvironmentByNameResponse, error) {
	identity, err := environmentSubject(ctx)
	if err != nil {
		return nil, err
	}
	if request.GetName() == "" {
		return nil, status.Error(codes.InvalidArgument, "environment name is required")
	}
	descriptor, _, err := s.readEnvironment(ctx, request.GetName(), "", identity)
	if err != nil {
		return nil, err
	}
	return &environmentpb.GetEnvironmentByNameResponse{Environment: descriptor}, nil
}

func (s *Service) GetEnvironmentIdentityRecord(ctx context.Context, request *environmentpb.GetEnvironmentIdentityRecordRequest) (*environmentpb.GetEnvironmentIdentityRecordResponse, error) {
	descriptor, err := s.environmentDescriptor(ctx, request.GetEnvironmentUid())
	if err != nil {
		return nil, err
	}
	if s.workloadInspector == nil {
		return nil, status.Error(codes.Unavailable, "Environment credentials are not served here")
	}
	owner := requester.ForEnvironment(s.namespace, descriptor.GetName(), types.UID(descriptor.GetUid()))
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
	view, err := s.environments.Get(ctx, name)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, "", status.Error(codes.NotFound, "environment not found")
		}
		slog.ErrorContext(ctx, "Environment discovery Environment read failed", "error", err)
		return nil, "", status.Error(codes.Unavailable, "Environment inventory is unavailable")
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
		readable, err := s.canReadEnvironment(ctx, identity.identity, view.Identity)
		if err != nil {
			slog.ErrorContext(ctx, "Environment discovery owner read failed", "error", err)
			return nil, "", status.Error(codes.Unavailable, "Environment Identity is unavailable")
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
		return nil, "", status.Error(codes.Unavailable, "Environment inventory is unavailable")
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

func deleting(object *environmentapi.Environment) bool {
	return object.DeletionTimestamp != nil && !object.DeletionTimestamp.IsZero()
}

// revalidateDescriptor fences the authorization and target identity again after assembling the
// Pod-inclusive projection. The extra reads close the window in which the Environment or its owner
// could change while the Pod was being fetched.
func (s *Service) revalidateDescriptor(
	ctx context.Context,
	descriptor *environmentpb.EnvironmentDescriptor,
	caller environmentCaller,
	broad bool,
) (bool, error) {
	if descriptor.GetName() == "" || descriptor.GetUid() == "" {
		return false, nil
	}
	current, err := s.environments.Get(ctx, descriptor.GetName())
	if status.Code(err) == codes.NotFound || (err == nil && current.Identity.Uid != descriptor.GetUid()) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if deleting(current.Resource) && !broad {
		return false, nil
	}
	if !broad {
		if caller.identity == nil {
			return false, nil
		}
		readable, err := s.canReadEnvironment(ctx, caller.identity, current.Identity)
		if err != nil {
			return false, err
		}
		if !readable {
			return false, nil
		}
	}
	descriptor.IdentityUid = nil
	if ref := current.Resource.Spec.Identity; ref != nil {
		descriptor.IdentityUid = &ref.UID
	}
	return true, nil
}

func (s *Service) describe(
	ctx context.Context,
	object *environmentapi.Environment,
	caller environmentCaller,
) (*environmentpb.EnvironmentDescriptor, error) {
	var pod *corev1.Pod
	if incarnation := object.Status.Incarnation; incarnation != nil {
		candidate := &corev1.Pod{}
		err := s.objects.Get(ctx, types.NamespacedName{Namespace: object.Namespace, Name: incarnation.Name}, candidate)
		if err != nil && !apierrors.IsNotFound(err) {
			slog.ErrorContext(ctx, "Environment inventory Pod read failed", "error", err)
			return nil, status.Error(codes.Unavailable, "Environment inventory is unavailable")
		}
		if err == nil {
			pod = candidate
		}
	}
	descriptor, err := view.View(object, pod)
	if err != nil {
		slog.ErrorContext(ctx, "Environment inventory projection failed", "error", err)
		return nil, status.Error(codes.Unavailable, "Environment inventory is unavailable")
	}
	automaticWake := environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_UNSPECIFIED
	switch object.Status.OperatingMode {
	case environmentapi.OperatingModeRunning:
		automaticWake = environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_REQUIRED
	case environmentapi.OperatingModeSuspended:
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
		if !caller.isIdentity() && object.Status.OperatingMode == environmentapi.OperatingModeSuspended {
			wakeCaller := lifecycle.ServiceWakeCaller{SPIFFEID: caller.service.SPIFFEID}
			wake, err := s.lifecycle.AssessAutomaticWake(ctx, target, wakeCaller)
			if err != nil {
				return nil, rpcerror.Fail(ctx, codes.Unavailable, "automatic wake eligibility is unavailable", err)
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
	guidance := s.runtime.TypedSpecs
	if guidance == nil {
		return descriptor, nil
	}
	if guidance.WorkspaceRoot == "" {
		descriptor.Configuration.Workspace.Availability = environmentpb.Availability_AVAILABILITY_ABSENT
	} else if guidance.WorkspaceProvenance == runtimeconfig.ProvenanceDeploymentConfig {
		descriptor.Configuration.Workspace.Availability = environmentpb.Availability_AVAILABILITY_CONFIGURED
		descriptor.Configuration.Workspace.Root = guidance.WorkspaceRoot
		descriptor.Configuration.Workspace.Provenance = environmentpb.Provenance_PROVENANCE_DEPLOYMENT_CONFIG
		descriptor.Configuration.Workspace.RootEnforced = guidance.WorkspaceRootEnforced
		descriptor.Configuration.Workspace.CreatesMissingCwd = guidance.CreatesMissingCWD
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
	record, err := s.records.GetByUID(ctx, s.namespace, uid)
	if errors.Is(err, recordstore.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "environment not found")
	}
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "environment lookup failed", err)
	}
	return &identitypb.EnvironmentTarget{Namespace: record.Namespace, Name: record.Name, Uid: uid}, nil
}

type environmentRequest interface {
	GetEnvironmentUid() string
}

func (s *Service) requestTarget(ctx context.Context, request environmentRequest) (*identitypb.EnvironmentTarget, error) {
	return s.exactTarget(ctx, request.GetEnvironmentUid())
}

// WatchEnvironmentIdentityRecord projects only the subject owned by this exact Environment.
func (s *Service) WatchEnvironmentIdentityRecord(request *environmentpb.WatchEnvironmentIdentityRecordRequest, stream grpc.ServerStreamingServer[environmentpb.WatchEnvironmentIdentityRecordResponse]) error {
	ctx := stream.Context()
	environment, err := s.environmentDescriptor(ctx, request.GetEnvironmentUid())
	if err != nil {
		return err
	}
	if s.registrationWatch == nil {
		return status.Error(codes.Unavailable, "Environment credentials are not served here")
	}
	owner := &policypb.WorkloadRegistrationOwner{Namespace: s.namespace, Name: environment.Name, EnvironmentUid: environment.Uid}
	records, err := s.registrationWatch.WatchEnvironmentWorkloadIdentity(ctx, &policypb.WatchEnvironmentWorkloadIdentityRequest{Owner: owner})
	if err != nil {
		return watchFailure(ctx, err)
	}
	for {
		record, err := records.Recv()
		if err != nil {
			return watchFailure(ctx, err)
		}
		if _, err := s.environmentDescriptor(ctx, request.GetEnvironmentUid()); err != nil {
			return err
		}
		if err := sendEnvironmentWatch(ctx, s.watchWriteTimeout, stream.Send, &environmentpb.WatchEnvironmentIdentityRecordResponse{Identity: record.Subject}); err != nil {
			return err
		}
	}
}
