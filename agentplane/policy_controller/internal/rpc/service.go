// Package rpc serves the PolicyService.
package rpc

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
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
	workloadNamespaces []string
	objects            client.WithWatch
	informers          informers
	// identities holds the Identity record: Kubernetes or the Policy Controller's database.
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

// New serves PolicyService for the policy namespace from the Policy Controller database.
// The test-only library uses policyStore to select its real PostgreSQL fixture.
func New(
	namespace string,
	workloadNamespaces []string,
	objects client.WithWatch,
	readerServices, writerServices, policyManagerServices []string,
	claimOwners map[string]ClaimOwnerKind,
	records *identitystore.Store,
	policyStore ...*identitystore.Store,
) (*Service, error) {
	if namespace == "" || objects == nil {
		return nil, errors.New("policy namespace and Kubernetes watch client are required")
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
	var identities identityBackend
	if records != nil {
		identities = &databaseIdentities{store: records, namespace: namespace}
	} else {
		kubernetes, err := newKubernetesIdentities(objects, namespace)
		if err != nil {
			return nil, err
		}
		identities = kubernetes
	}
	sandboxes, err := sandboxreader.New(namespace, objects, identities)
	if err != nil {
		return nil, err
	}
	var policies *identitystore.Store
	var shared informers
	if !kubePolicyFixtures {
		policies = records
	} else if len(policyStore) != 0 {
		policies = policyStore[0]
	}
	if !kubePolicyFixtures && (policies == nil || records != policies) {
		return nil, errors.New("database policy and Identity storage are required")
	}
	if kubePolicyFixtures && policies == nil {
		shared, err = newInformers(objects, namespace)
		if err != nil {
			return nil, err
		}
	} else if records != policies {
		return nil, errors.New("database policies require database Identities in the same store")
	}
	return &Service{
		namespace: namespace, workloadNamespaces: slices.Sorted(slices.Values(workloadNamespaces)), objects: objects,
		informers: shared, identities: identities, sandboxes: sandboxes, policies: policies,
		readerServiceIDs: slices.Clone(readerServices), readerServices: sets.New(readerServices...), writerServices: slices.Clone(writerServices),
		claimOwners: maps.Clone(claimOwners), policyManagerServices: slices.Clone(policyManagerServices),
	}, nil
}

// Start runs the informers the Watch streams serve from until ctx ends; a stream opened earlier waits for their first
// sync. Every replica serves watches, so it needs no leader election.
func (s *Service) Start(ctx context.Context) error {
	var running sync.WaitGroup
	if kubePolicyFixtures && s.policies == nil {
		running.Go(func() { s.informers.run(ctx) })
	}
	running.Go(func() { s.identities.run(ctx) })
	running.Wait()
	return nil
}

// Ready reports whether the initial snapshots for all watch-backed policy resources are current.
func (s *Service) Ready() bool {
	return s.identities.ready() && (!kubePolicyFixtures || s.policies != nil || (s.informers.bindings.HasSynced() && s.informers.sets.HasSynced()))
}

// Readyz is the controller-runtime health check for the policy watch snapshot.
func (s *Service) Readyz(_ *http.Request) error {
	if !s.Ready() {
		return errors.New("policy informers or the Identity store are not ready")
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

var conditionTypes = map[string][]string{
	peertls.ActionsURI:           {"ActionsReady"},
	peertls.EgressProxyURI:       {"EgressReady"},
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
	methods := auth.Methods{}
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
	methods[policypb.PolicyService_PutSandboxLauncherGrant_FullMethodName] = launcher
	methods[policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName] = reporter
	return methods, nil
}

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
