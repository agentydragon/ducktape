// Package rpc serves the PolicyService.
package rpc

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/sandboxreader"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	recheckInterval = 5 * time.Second
	writeTimeout    = 5 * time.Second
	snapshotChunk   = 64
)

type Service struct {
	policypb.UnimplementedPolicyServiceServer
	namespace string
	// workloadNamespaces are where the workload-identity issuer serves WorkloadCredentials; none
	// when it is off, since no record is issued then.
	workloadNamespaces       []string
	objects                  client.WithWatch
	workloadResolver         *resolver.Resolver
	workloadReaderNamespaces map[string][]string
	selectWorkloadAuthority  bool
	workloadWriters          WorkloadWriterNamespaces
	// identities serves the Policy Controller database.
	identities            identityBackend
	policies              *identitystore.Store
	sandboxes             *sandboxreader.Reader
	readerServiceIDs      []string
	readerServices        sets.Set[string]
	writerServices        []string
	policyManagerServices []string
	// claimOwners are the owner services' SPIFFE IDs: only the claim methods. A claim's owner kind comes from
	// the caller's entry here, never from a request field.
	claimOwners map[string]ClaimOwnerKind
}

// ClaimOwnerKind is the kind of object that claims an Identity; claims of different kinds never collide.
type ClaimOwnerKind string

const (
	ClaimOwnerSandbox    ClaimOwnerKind = "sandbox"
	ClaimOwnerSession    ClaimOwnerKind = "session"
	ClaimOwnerConnection ClaimOwnerKind = "connection"
)

// Validate rejects a kind outside the closed set.
func (k ClaimOwnerKind) Validate() error {
	switch k {
	case ClaimOwnerSandbox, ClaimOwnerSession, ClaimOwnerConnection:
		return nil
	}
	return fmt.Errorf("unknown claim owner kind %q", string(k))
}

// ValidateClaimOwners checks the service IDs and kinds of the claim owners.
func ValidateClaimOwners(claimOwners map[string]ClaimOwnerKind) error {
	if err := auth.ValidateServiceCallers(slices.Sorted(maps.Keys(claimOwners))); err != nil {
		return errors.New("invalid PolicyService claim owner service")
	}
	for _, kind := range claimOwners {
		if err := kind.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// New serves PolicyService from the database. A nil Kubernetes client disables live Sandbox checks and workload credential inventory.
func New(
	namespace string,
	workloadNamespaces []string,
	objects client.WithWatch,
	readerServices, writerServices, policyManagerServices []string,
	claimOwners map[string]ClaimOwnerKind,
	records *identitystore.Store,
) (*Service, error) {
	if namespace == "" {
		return nil, errors.New("policy namespace is required")
	}
	if objects == nil && len(workloadNamespaces) != 0 {
		return nil, errors.New("workload credential namespaces require a Kubernetes client")
	}
	if err := auth.ValidateServiceCallers(readerServices); err != nil {
		return nil, errors.New("invalid PolicyService reader service allowlist")
	}
	if err := auth.ValidateServiceCallers(writerServices); err != nil {
		return nil, errors.New("invalid PolicyService writer service allowlist")
	}
	if err := auth.ValidateServiceCallers(policyManagerServices); err != nil {
		return nil, errors.New("invalid PolicyService policy manager allowlist")
	}
	if err := ValidateClaimOwners(claimOwners); err != nil {
		return nil, err
	}
	if records == nil {
		return nil, errors.New("database policy and Identity storage are required")
	}
	identities := &databaseIdentities{store: records, namespace: namespace}
	var sandboxes *sandboxreader.Reader
	if objects != nil {
		var err error
		sandboxes, err = sandboxreader.New(namespace, objects, identities)
		if err != nil {
			return nil, err
		}
	}
	return &Service{
		namespace: namespace, workloadNamespaces: slices.Sorted(slices.Values(workloadNamespaces)), objects: objects,
		identities: identities, sandboxes: sandboxes, policies: records,
		readerServiceIDs: slices.Clone(readerServices), readerServices: sets.New(readerServices...), writerServices: slices.Clone(writerServices),
		claimOwners: maps.Clone(claimOwners), policyManagerServices: slices.Clone(policyManagerServices),
	}, nil
}

// Start runs the database-backed Identity watch service.
func (s *Service) Start(ctx context.Context) error {
	s.identities.run(ctx)
	return nil
}

// Ready reports whether the policy store can serve initial snapshots.
func (s *Service) Ready() bool { return s.identities.ready() }

// Readyz is the controller-runtime health check for the policy watch snapshot.
func (s *Service) Readyz(_ *http.Request) error {
	if !s.Ready() {
		return errors.New("policy and Identity store is not ready")
	}
	return nil
}

// WaitCurrent waits until every informer needed by watch RPCs has completed its initial snapshot.
// It is used by in-process test servers before exposing their client endpoint.
func (s *Service) WaitCurrent(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if s.Ready() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (*Service) NeedLeaderElection() bool { return false }

var (
	readerServiceMethods = []string{
		policypb.PolicyService_GetManagedServiceAccount_FullMethodName,
		policypb.PolicyService_GetServiceAccountGrant_FullMethodName,
		policypb.PolicyService_GetKubernetesRoleSet_FullMethodName,
		policypb.PolicyService_GetPolicySet_FullMethodName,
		policypb.PolicyService_GetPolicyBinding_FullMethodName,
		policypb.PolicyService_WatchPolicyBindings_FullMethodName,
		policypb.PolicyService_WatchPolicySets_FullMethodName,
		policypb.PolicyService_ListPolicySetNames_FullMethodName,
		policypb.PolicyService_WatchIdentities_FullMethodName,
		policypb.PolicyService_GetIdentity_FullMethodName,
	}
	writerServiceMethods = []string{
		policypb.PolicyService_GrantSandboxPolicyBinding_FullMethodName,
		policypb.PolicyService_RevokeSandboxPolicyBinding_FullMethodName,
		policypb.PolicyService_DeleteIdentity_FullMethodName,
		policypb.PolicyService_CreateIdentity_FullMethodName,
		policypb.PolicyService_GrantIdentityPolicyBinding_FullMethodName,
	}
	claimServiceMethods = []string{
		policypb.PolicyService_RegisterIdentityClaim_FullMethodName,
		policypb.PolicyService_ReleaseIdentityClaim_FullMethodName,
		policypb.PolicyService_SyncIdentityClaims_FullMethodName,
	}
)

var policyMutationMethods = []string{
	policypb.PolicyService_CreateEgressCredential_FullMethodName,
	policypb.PolicyService_UpdateEgressCredential_FullMethodName,
	policypb.PolicyService_DeleteEgressCredential_FullMethodName,
	policypb.PolicyService_CreateManagedServiceAccount_FullMethodName,
	policypb.PolicyService_UpdateManagedServiceAccount_FullMethodName,
	policypb.PolicyService_DeleteManagedServiceAccount_FullMethodName,
	policypb.PolicyService_CreateServiceAccountGrant_FullMethodName,
	policypb.PolicyService_UpdateServiceAccountGrant_FullMethodName,
	policypb.PolicyService_DeleteServiceAccountGrant_FullMethodName,
	policypb.PolicyService_CreateKubernetesRoleSet_FullMethodName,
	policypb.PolicyService_UpdateKubernetesRoleSet_FullMethodName,
	policypb.PolicyService_DeleteKubernetesRoleSet_FullMethodName,
	policypb.PolicyService_CreatePolicySet_FullMethodName,
	policypb.PolicyService_UpdatePolicySet_FullMethodName,
	policypb.PolicyService_DeletePolicySet_FullMethodName,
	policypb.PolicyService_CreatePolicyBinding_FullMethodName,
	policypb.PolicyService_UpdatePolicyBinding_FullMethodName,
	policypb.PolicyService_DeletePolicyBinding_FullMethodName,
}

// Reading the complete enforcement view does not confer permission to report a condition.
var allBindingReaders = sets.New(peertls.ActionsURI, peertls.EgressProxyURI, peertls.SandboxControllerURI, peertls.SessionsURI)

var conditionTypes = map[string][]string{
	peertls.SandboxControllerURI: {"EnvironmentReady"},
	peertls.SessionsURI:          {"EnvironmentReady", "SessionMailboxAccessReady"},
}

func (s *Service) Methods() (auth.Methods, error) {
	reader, err := auth.Services(s.readerServiceIDs)
	if err != nil {
		return nil, err
	}
	writer, err := auth.Services(s.writerServices)
	if err != nil {
		return nil, err
	}
	claimants, err := auth.Services(slices.Sorted(maps.Keys(s.claimOwners)))
	if err != nil {
		return nil, err
	}
	workloadReader, err := auth.Services(slices.Sorted(maps.Keys(s.workloadReaderNamespaces)))
	if err != nil {
		return nil, err
	}
	workloadWriter, err := s.workloadWriterRule()
	if err != nil {
		return nil, err
	}
	actionWorkloadWriter, err := s.actionWorkloadWriterRule()
	if err != nil {
		return nil, err
	}
	var standingWriterIDs []string
	if len(s.workloadWriters.Standing) != 0 {
		standingWriterIDs = []string{peertls.CrossplaneProviderAgentplaneURI}
	}
	standingWriter, err := auth.Services(standingWriterIDs)
	if err != nil {
		return nil, err
	}
	methods := auth.Methods{
		policypb.PolicyService_ResolveWorkloadCredential_FullMethodName:           workloadReader,
		policypb.PolicyService_GetStandingWorkloadRegistration_FullMethodName:     standingWriter,
		policypb.PolicyService_EnsureStandingWorkloadRegistration_FullMethodName:  standingWriter,
		policypb.PolicyService_RevokeStandingWorkloadRegistration_FullMethodName:  standingWriter,
		policypb.PolicyService_InspectWorkloadRegistration_FullMethodName:         workloadWriter,
		policypb.PolicyService_EnsureWorkloadRegistration_FullMethodName:          workloadWriter,
		policypb.PolicyService_RevokeWorkloadRegistration_FullMethodName:          workloadWriter,
		policypb.PolicyService_RevokeActionBoxWorkloadRegistration_FullMethodName: actionWorkloadWriter,
	}
	for _, method := range readerServiceMethods {
		methods[method] = reader
	}
	for _, method := range writerServiceMethods {
		methods[method] = writer
	}
	for _, method := range claimServiceMethods {
		methods[method] = claimants
	}
	var launchers, reporters []string
	if slices.Contains(s.writerServices, peertls.ActionsURI) {
		launchers = append(launchers, peertls.ActionsURI)
	}
	for _, id := range s.readerServiceIDs {
		if len(conditionTypes[id]) != 0 {
			reporters = append(reporters, id)
		}
	}
	manager, err := auth.Services(s.policyManagerServices)
	if err != nil {
		return nil, err
	}
	launcher, err := auth.Services(launchers)
	if err != nil {
		return nil, err
	}
	reporter, err := auth.Services(reporters)
	if err != nil {
		return nil, err
	}
	for _, method := range policyMutationMethods {
		methods[method] = manager
	}
	var credentialReaders []string
	if s.readerServices.Has(peertls.EgressProxyURI) {
		credentialReaders = append(credentialReaders, peertls.EgressProxyURI)
	}
	credentialReader, err := auth.Services(credentialReaders)
	if err != nil {
		return nil, err
	}
	methods[policypb.PolicyService_WatchEgressCredentials_FullMethodName] = credentialReader
	methods[policypb.PolicyService_GetEgressCredential_FullMethodName] = manager
	methods[policypb.PolicyService_PutSandboxLauncherGrant_FullMethodName] = launcher
	methods[policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName] = reporter
	return methods, nil
}

var errSandboxEvidenceUnavailable = status.Error(codes.Unavailable, "live Sandbox evidence is unavailable")

func (s *Service) requireReader(ctx context.Context) error {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	service, ok := admitted.(auth.ServiceAdmission)
	if !ok {
		return status.Error(codes.Unauthenticated, "service caller required")
	}
	if !s.readerServices.Has(service.Caller.SPIFFEID) {
		return status.Error(codes.PermissionDenied, "service cannot read policy resources")
	}
	return nil
}
