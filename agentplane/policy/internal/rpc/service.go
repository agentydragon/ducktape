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
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
)

const (
	recheckInterval = 5 * time.Second
	writeTimeout    = 5 * time.Second
)

type Service struct {
	WatchWriteTimeout time.Duration
	// DirectServiceMethods replaces only the reader, writer and policy-manager lists when configured.
	DirectServiceMethods DirectServiceMethods
	policypb.UnimplementedPolicyServiceServer
	namespace string
	// workloadNamespaces are where the workload-identity issuer serves registrations; none
	// when it is off, since no record is issued then.
	workloadNamespaces       []string
	workloadResolver         *resolver.Resolver
	workloadReaderNamespaces map[string][]string
	workloadWriters          WorkloadWriterNamespaces
	policies                 *identitystore.Store
	readerServiceIDs         []string
	readerServices           sets.Set[string]
	writerServices           []string
	policyManagerServices    []string
	// claimOwners are the owner services' SPIFFE IDs: only the claim methods. A claim's owner kind comes from
	// the caller's entry here, never from a request field.
	claimOwners map[string]ClaimOwnerKind
	// environments answers the Environment checks; nil when this Policy Controller reads no Environments.
	environments EnvironmentReader
}

// ClaimOwnerKind is the kind of object that claims an Identity; claims of different kinds never collide.
type ClaimOwnerKind string

const (
	// The store maps this kind to the existing claim key during rollout.
	ClaimOwnerEnvironment ClaimOwnerKind = "environment"
	ClaimOwnerSession     ClaimOwnerKind = "session"
	ClaimOwnerConnection  ClaimOwnerKind = "connection"
)

// Validate rejects a kind outside the closed set.
func (k ClaimOwnerKind) Validate() error {
	switch k {
	case ClaimOwnerEnvironment, ClaimOwnerSession, ClaimOwnerConnection:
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

// New serves PolicyService from the database. Nil environments disable the Environment checks.
func New(
	namespace string,
	workloadNamespaces []string,
	environments EnvironmentReader,
	readerServices, writerServices, policyManagerServices []string,
	claimOwners map[string]ClaimOwnerKind,
	records *identitystore.Store,
) (*Service, error) {
	if namespace == "" {
		return nil, errors.New("policy namespace is required")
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
	return &Service{
		namespace: namespace, workloadNamespaces: slices.Sorted(slices.Values(workloadNamespaces)),
		environments: environments, policies: records,
		readerServiceIDs: slices.Clone(readerServices), readerServices: sets.New(readerServices...), writerServices: slices.Clone(writerServices),
		claimOwners: maps.Clone(claimOwners), policyManagerServices: slices.Clone(policyManagerServices),
	}, nil
}

// Ready reports whether the policy store can serve initial snapshots.
func (s *Service) Ready() bool {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return s.policies.Ready(ctx) == nil
}

// Readyz is the controller-runtime health check for the policy watch snapshot.
func (s *Service) Readyz(_ *http.Request) error {
	if !s.Ready() {
		return errors.New("policy and Identity store is not ready")
	}
	return nil
}

// WaitCurrent waits until the database and its change listener are ready.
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
		policypb.PolicyService_WatchIdentities_FullMethodName,
	}
	// Reader services and Environment workloads, as their Identity, read these records.
	recordReadMethods = []string{
		policypb.PolicyService_GetPolicySet_FullMethodName,
		policypb.PolicyService_GetPolicyBinding_FullMethodName,
		policypb.PolicyService_ListPolicyBindings_FullMethodName,
		policypb.PolicyService_ListPolicySetNames_FullMethodName,
		policypb.PolicyService_ResolvePolicySetReferences_FullMethodName,
		policypb.PolicyService_GetIdentity_FullMethodName,
	}
	writerServiceMethods = []string{
		policypb.PolicyService_DeleteIdentity_FullMethodName,
		policypb.PolicyService_CreateIdentity_FullMethodName,
		policypb.PolicyService_GrantIdentityPolicyBinding_FullMethodName,
		policypb.PolicyService_RevokeIdentityPolicyBinding_FullMethodName,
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
	policypb.PolicyService_CreatePolicySet_FullMethodName,
	policypb.PolicyService_UpdatePolicySet_FullMethodName,
	policypb.PolicyService_DeletePolicySet_FullMethodName,
	policypb.PolicyService_CreatePolicyBinding_FullMethodName,
	policypb.PolicyService_UpdatePolicyBinding_FullMethodName,
	policypb.PolicyService_DeletePolicyBinding_FullMethodName,
}

// Reading the complete enforcement view does not confer permission to report a condition. LLM ingress
// reads it to check LLM route grants.
var allBindingReaders = sets.New(peertls.ActionsURI, peertls.EgressProxyURI, peertls.HistoryIngressURI, peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI, peertls.SessionsURI, peertls.LLMIngressURI)

var conditionTypes = map[string][]string{
	peertls.EnvironmentControllerURI: {"EnvironmentReady"},
	peertls.ControlPlaneObserverURI:  {"EnvironmentReady"},
	peertls.SessionsURI:              {"EnvironmentReady"},
}

// ServicesOrWorkloads admits callers and, once workload resolution is configured, Environment workloads as their
// Identity.
func (s *Service) ServicesOrWorkloads(callers []string) (auth.Rule, error) {
	if s.workloadResolver == nil {
		return auth.Services(callers)
	}
	svids, err := auth.NewSVIDResolverWithRecords(s.workloadResolver)
	if err != nil {
		return auth.Rule{}, err
	}
	return auth.AnySubject(svids).AllowServiceCallers(callers)
}

func (s *Service) Methods() (auth.Methods, error) {
	reader, err := auth.Services(s.readerServiceIDs)
	if err != nil {
		return nil, err
	}
	manager, err := auth.Services(s.policyManagerServices)
	if err != nil {
		return nil, err
	}
	// Actions follows the policy watches and reads through its Identity cache on a miss.
	// Other record reads from its reflected Actions must carry the effective Identity.
	recordReader, err := s.ServicesOrWorkloads(slices.DeleteFunc(slices.Clone(s.readerServiceIDs), func(id string) bool {
		return id == peertls.ActionsURI
	}))
	if err != nil {
		return nil, err
	}
	var identityReferenceReaders []string
	// This RPC narrows the existing Actions lookup; it does not grant lookup to a new caller.
	if s.allowsDirectReader(peertls.ActionsURI, policypb.PolicyService_GetIdentity_FullMethodName) {
		identityReferenceReaders = []string{peertls.ActionsURI}
	}
	identityReferenceReader, err := auth.Services(identityReferenceReaders)
	if err != nil {
		return nil, err
	}
	definitionReader, err := s.ServicesOrWorkloads(s.policyManagerServices)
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
	environmentWorkloadWriter, err := s.environmentWorkloadWriterRule()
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
		policypb.PolicyService_ResolveIdentityReference_FullMethodName:            identityReferenceReader,
		policypb.PolicyService_ResolveWorkloadCredential_FullMethodName:           workloadReader,
		policypb.PolicyService_GetStandingWorkloadRegistration_FullMethodName:     standingWriter,
		policypb.PolicyService_EnsureStandingWorkloadRegistration_FullMethodName:  standingWriter,
		policypb.PolicyService_RevokeStandingWorkloadRegistration_FullMethodName:  standingWriter,
		policypb.PolicyService_InspectWorkloadRegistration_FullMethodName:         workloadWriter,
		policypb.PolicyService_WatchEnvironmentWorkloadIdentity_FullMethodName:    environmentWorkloadWriter,
		policypb.PolicyService_EnsureWorkloadRegistration_FullMethodName:          workloadWriter,
		policypb.PolicyService_RevokeWorkloadRegistration_FullMethodName:          environmentWorkloadWriter,
		policypb.PolicyService_RevokeActionBoxWorkloadRegistration_FullMethodName: actionWorkloadWriter,
	}
	for _, method := range readerServiceMethods {
		methods[method] = reader
	}
	for _, method := range recordReadMethods {
		methods[method] = recordReader
	}
	methods[policypb.PolicyService_GetIdentity_FullMethodName], err = s.ServicesOrWorkloads(s.readerServiceIDs)
	if err != nil {
		return nil, err
	}
	for _, method := range writerServiceMethods {
		methods[method] = writer
	}
	for _, method := range claimServiceMethods {
		methods[method] = claimants
	}
	var reporters []string
	for _, id := range s.readerServiceIDs {
		if len(conditionTypes[id]) != 0 {
			reporters = append(reporters, id)
		}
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
	methods[policypb.PolicyService_GetEgressCredential_FullMethodName] = definitionReader
	methods[policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName] = reporter
	if s.DirectServiceMethods != nil {
		return s.DirectServiceMethods.apply(methods)
	}
	return methods, nil
}

// DirectServiceMethods grants each service only the named Policy and Identity record RPCs.
type DirectServiceMethods map[string][]string

func directRecordMethods() sets.Set[string] {
	methods := sets.New(
		policypb.PolicyService_GetEgressCredential_FullMethodName,
		policypb.PolicyService_WatchEgressCredentials_FullMethodName,
		policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName,
	)
	for _, group := range [][]string{readerServiceMethods, recordReadMethods, writerServiceMethods, policyMutationMethods} {
		methods.Insert(group...)
	}
	return methods
}

// Validate rejects unknown methods and leaves methods with scoped authority in their dedicated settings.
func (m DirectServiceMethods) Validate() error {
	known := directRecordMethods()
	if err := auth.ValidateServiceCallers(slices.Sorted(maps.Keys(m))); err != nil {
		return err
	}
	for _, caller := range slices.Sorted(maps.Keys(m)) {
		for _, method := range m[caller] {
			if !known.Has(method) {
				return fmt.Errorf("%q is not a configurable PolicyService record RPC", method)
			}
			switch method {
			case policypb.PolicyService_WatchEgressCredentials_FullMethodName:
				if caller != peertls.EgressProxyURI {
					return errors.New("only the egress proxy may watch credential definitions")
				}
			case policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName:
				if len(conditionTypes[caller]) == 0 {
					return fmt.Errorf("%q does not own a binding condition", caller)
				}
			}
		}
	}
	return nil
}

func (m DirectServiceMethods) apply(methods auth.Methods) (auth.Methods, error) {
	for _, method := range slices.Sorted(maps.Keys(directRecordMethods())) {
		var callers []string
		for caller, names := range m {
			if slices.Contains(names, method) {
				callers = append(callers, caller)
			}
		}
		var err error
		methods, err = methods.WithServiceCallers([]string{method}, callers)
		if err != nil {
			return nil, fmt.Errorf("service_caller_methods: %w", err)
		}
	}
	return methods, nil
}

func (s *Service) allowsDirectReader(caller, method string) bool {
	if s.DirectServiceMethods != nil {
		return slices.Contains(s.DirectServiceMethods[caller], method)
	}
	return s.readerServices.Has(caller)
}

var errEnvironmentEvidenceUnavailable = status.Error(codes.Unavailable, "live Environment evidence is unavailable")

// requireRecordReader admits a reader service or an Identity, delegated or calling from its workload, which may read
// every policy record: they hold no secret values.
func (s *Service) requireRecordReader(ctx context.Context, method string) error {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	switch admitted.(type) {
	case auth.DelegatedServiceIdentityAdmission, auth.IdentityAdmission:
		return nil
	}
	return s.requireReader(ctx, method)
}

func (s *Service) requireReader(ctx context.Context, method string) error {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	service, ok := admitted.(auth.ServiceAdmission)
	if !ok {
		return status.Error(codes.Unauthenticated, "service caller required")
	}
	if !s.allowsDirectReader(service.Caller.SPIFFEID, method) {
		return status.Error(codes.PermissionDenied, "service cannot read policy resources")
	}
	return nil
}
