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
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/sandboxreader"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// cleanupTimeout bounds deleting a grant created for a request that then failed.
const cleanupTimeout = 5 * time.Second

type Service struct {
	policypb.UnimplementedPolicyServiceServer
	namespace string
	// workloadNamespaces are where the workload-identity issuer serves WorkloadCredentials; none
	// when it is off, since no record is issued then.
	workloadNamespaces []string
	objects            client.WithWatch
	informers          informers
	// identities holds the Identity record: Kubernetes or the Policy Controller's database.
	identities       identityBackend
	sandboxes        *sandboxreader.Reader
	readerServiceIDs []string
	readerServices   sets.Set[string]
	writerServices   []string
	// declarationServices are the Identity provider's service SPIFFE IDs: only the declared-record methods.
	declarationServices []string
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

// ValidateCallerRoles checks the service lists that select who may call the identity-record methods. The
// provider only declares: its ID may hold no other role.
func ValidateCallerRoles(readers, writers, declarers []string, claimOwners map[string]ClaimOwnerKind) error {
	owners := slices.Sorted(maps.Keys(claimOwners))
	if err := auth.ValidateServiceCallers(owners); err != nil {
		return errors.New("invalid PolicyService claim owner service")
	}
	if err := auth.ValidateServiceCallers(declarers); err != nil {
		return errors.New("invalid PolicyService declaration service allowlist")
	}
	for _, owner := range owners {
		if err := claimOwners[owner].Validate(); err != nil {
			return err
		}
	}
	for _, declarer := range declarers {
		for _, other := range [][]string{readers, writers, owners} {
			if slices.Contains(other, declarer) {
				return fmt.Errorf("declaration service %q holds no other PolicyService role", declarer)
			}
		}
	}
	return nil
}

// New serves PolicyService for the policy namespace. records is the Policy Controller's database when the Identity
// record lives there (`identity_store: database`); nil keeps it in Kubernetes (`identity_store: kubernetes`).
func New(
	namespace string,
	workloadNamespaces []string,
	objects client.WithWatch,
	readerServices, writerServices, declarationServices []string,
	claimOwners map[string]ClaimOwnerKind,
	records *identitystore.Store,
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
	if err := ValidateCallerRoles(readerServices, writerServices, declarationServices, claimOwners); err != nil {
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
	shared, err := newInformers(objects, namespace)
	if err != nil {
		return nil, err
	}
	return &Service{
		namespace: namespace, workloadNamespaces: slices.Sorted(slices.Values(workloadNamespaces)), objects: objects,
		informers: shared, identities: identities, sandboxes: sandboxes,
		readerServiceIDs: slices.Clone(readerServices), readerServices: sets.New(readerServices...), writerServices: slices.Clone(writerServices),
		declarationServices: slices.Clone(declarationServices), claimOwners: maps.Clone(claimOwners),
	}, nil
}

// Start runs the informers the Watch streams serve from until ctx ends; a stream opened earlier waits for their first
// sync. Every replica serves watches, so it needs no leader election.
func (s *Service) Start(ctx context.Context) error {
	var running sync.WaitGroup
	running.Go(func() { s.informers.run(ctx) })
	running.Go(func() { s.identities.run(ctx) })
	running.Wait()
	return nil
}

// Ready reports whether the initial snapshots for all watch-backed policy resources are current.
func (s *Service) Ready() bool {
	return s.identities.ready() && s.informers.bindings.HasSynced() && s.informers.sets.HasSynced()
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
	declarationServiceMethods = []string{
		policypb.PolicyService_DeclareIdentity_FullMethodName,
		policypb.PolicyService_WithdrawDeclaredIdentity_FullMethodName,
	}
)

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
	declarers, err := auth.Services(s.declarationServices)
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
	for _, method := range declarationServiceMethods {
		methods[method] = declarers
	}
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
