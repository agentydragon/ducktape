package auth

import (
	"context"
	"crypto/x509"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// ServicePrincipal is a verified first-party peer. It proves neither an agent
// Identity nor a Kubernetes account, UID or Pod binding.
type ServicePrincipal struct{ SPIFFEID string }

// ServiceAdmission is a direct component call admitted by its method's exact service allowlist.
type ServiceAdmission struct{ Caller ServicePrincipal }

func (ServiceAdmission) isAdmission() {}

// DelegatedServiceIdentityAdmission keeps certificate actor proof separate from
// the live effective Identity and the typed provenance it acts for.
type DelegatedServiceIdentityAdmission struct {
	// DirectTool is set only for an admitted host and its corresponding provenance.
	DirectTool      bool
	Actor           ServicePrincipal
	EffectiveCaller Identity
	Provenance      *delegationpb.Delegation
}

func (DelegatedServiceIdentityAdmission) isAdmission() {}

// ServiceDelegator is a method-scoped grant to assert Identities. Direct component
// authority and Connection provenance require their own grants.
type ServiceDelegator struct {
	SPIFFEID             string
	ConnectionProvenance bool
	directTool           bool
}

// ServiceDelegationConfig scopes certificate actors to methods selected by the receiving service.
type ServiceDelegationConfig struct {
	Actors  []ServiceDelegator
	Methods []string
}

// ServiceDelegationFromConfig is the runtime form of a `service_delegation` settings block. Its actors may call the
// methods it lists and every Action method of services: an Action runs as its caller only through delegation, so a
// service that offers one need not list it, and its handler alone decides what the Identity may do.
func ServiceDelegationFromConfig(settings *delegationconfig.ServiceDelegation, services ...*grpc.ServiceDesc) ServiceDelegationConfig {
	actors := make([]ServiceDelegator, 0, len(settings.GetActors()))
	for _, actor := range settings.GetActors() {
		actors = append(actors, ServiceDelegator{SPIFFEID: actor.GetSpiffeId()})
	}
	methods := slices.Clone(settings.GetMethods())
	for _, service := range services {
		for _, method := range ActionMethods(service) {
			if !slices.Contains(methods, method) {
				methods = append(methods, method)
			}
		}
	}
	return ServiceDelegationConfig{Actors: actors, Methods: methods}
}

// ActionMethods are the full names of service's methods with the `(agentplane.proto.action)` option. Its descriptor
// is registered with the generated code that declares service.
func ActionMethods(service *grpc.ServiceDesc) []string {
	found, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service.ServiceName))
	if err != nil {
		panic(err)
	}
	descriptors := found.(protoreflect.ServiceDescriptor).Methods()
	var methods []string
	for i := range descriptors.Len() {
		method := descriptors.Get(i)
		if proto.HasExtension(method.Options(), actionpb.E_Action) {
			if method.IsStreamingClient() || method.IsStreamingServer() {
				continue
			}
			methods = append(methods, fmt.Sprintf("/%s/%s", service.ServiceName, method.Name()))
		}
	}
	return methods
}

// ReflectionCallers adds only discovery access. Tool calls still require
// a live delegated Identity on an enabled tool method.
func ReflectionCallers(settings *delegationconfig.ServiceDelegation, callers ...string) []string {
	if settings.GetToolHosts() {
		return append(callers, peertls.CentralSamplerURI, peertls.MCPEdgeURI)
	}
	return callers
}

// WithConfiguredDelegation extends existing Action delegation with distinct
// actor/provenance pairs on the annotated unary methods. The two hosts never gain service access.
func (m Methods) WithConfiguredDelegation(settings *delegationconfig.ServiceDelegation, identities IdentityUIDReader, services ...*grpc.ServiceDesc) (Methods, error) {
	config := ServiceDelegationFromConfig(settings, services...)
	hosts := []ServiceDelegator{
		{SPIFFEID: peertls.CentralSamplerURI, directTool: true},
		{SPIFFEID: peertls.MCPEdgeURI, directTool: true},
	}
	if settings.GetToolHosts() && len(config.Actors) == 0 {
		if len(settings.GetMethods()) != 0 || len(config.Methods) == 0 {
			return nil, fmt.Errorf("tool hosts alone require annotated methods and no named methods")
		}
		return m.WithServiceDelegation(config.Methods, hosts, identities)
	}
	methods, err := m.WithServiceDelegation(config.Methods, config.Actors, identities)
	if err != nil || !settings.GetToolHosts() {
		return methods, err
	}
	for _, svc := range services {
		for _, name := range ActionMethods(svc) {
			grants := methods[name].serviceDelegation.actors
			for _, host := range hosts {
				if _, exists := grants[host.SPIFFEID]; exists {
					return nil, fmt.Errorf("overlapping direct tool grant for %s on %s", host.SPIFFEID, name)
				}
				grants[host.SPIFFEID] = delegatorGrant{directTool: true}
			}
		}
	}
	return methods, nil
}

// Validate checks the actors. A settings block may list no methods when its service's Action methods are all its
// actors call.
func (c ServiceDelegationConfig) Validate() error {
	if len(c.Actors) == 0 {
		return fmt.Errorf("service delegation requires actors")
	}
	return validateDelegators(c.Actors)
}

type delegatorGrant struct {
	connectionProvenance bool
	directTool           bool
}

type serviceDelegationPolicy struct {
	actors     map[string]delegatorGrant
	identities IdentityUIDReader
}

// ValidateServiceCallers checks an explicit service allowlist at the settings boundary.
func ValidateServiceCallers(callers []string) error {
	seen := make(map[string]struct{}, len(callers))
	for _, caller := range callers {
		if !peertls.IsServiceURI(caller) {
			return fmt.Errorf("unsupported service SPIFFE ID %q", caller)
		}
		if _, duplicate := seen[caller]; duplicate {
			return fmt.Errorf("repeated service SPIFFE ID %q", caller)
		}
		seen[caller] = struct{}{}
	}
	return nil
}

// Services admits only verified client SVIDs in the exact service allowlist.
// An empty list grants no direct access; service delegation requires its own grant.
// Bearer and workload credentials are refused.
func Services(callers []string) (Rule, error) {
	return (Rule{kind: ruleServices}).AllowServiceCallers(callers)
}

// AllowServiceCallers adds exact service identities without widening the Rule's
// existing workload or bearer path. A certificate never grants account/Pod proof.
func (r Rule) AllowServiceCallers(callers []string) (Rule, error) {
	if r.kind == ruleRefuse || r.kind == rulePublic {
		return Rule{}, fmt.Errorf("service callers require an authenticated rule")
	}
	if err := ValidateServiceCallers(callers); err != nil {
		return Rule{}, err
	}
	r.serviceCallers = make(map[string]struct{}, len(callers))
	for _, caller := range callers {
		r.serviceCallers[caller] = struct{}{}
	}
	return r, nil
}

func validateDelegators(actors []ServiceDelegator) error {
	callers := make([]string, 0, len(actors))
	for _, actor := range actors {
		callers = append(callers, actor.SPIFFEID)
	}
	return ValidateServiceCallers(callers)
}

// AllowServiceDelegationFrom grants only service actors, independently of direct
// callers. The effective caller always remains an Identity.
func (r Rule) AllowServiceDelegationFrom(actors []ServiceDelegator, identities IdentityUIDReader) (Rule, error) {
	if (!r.admitsIdentityCallers() && r.kind != ruleServices) || identities == nil || len(actors) == 0 {
		return Rule{}, fmt.Errorf("service delegation requires a service or Identity-admitting rule, Identity reader and actors")
	}
	if err := validateDelegators(actors); err != nil {
		return Rule{}, err
	}
	grants := make(map[string]delegatorGrant, len(actors))
	for _, actor := range actors {
		grants[actor.SPIFFEID] = delegatorGrant{connectionProvenance: actor.ConnectionProvenance, directTool: actor.directTool}
	}
	r.serviceDelegation = &serviceDelegationPolicy{actors: grants, identities: identities}
	return r, nil
}

// admitService recognizes only a verified service certificate. Any credential
// ambiguity or failure is terminal; it never tries the bearer/workload resolver.
func (r Rule) admitService(ctx, checkContext context.Context) (context.Context, bool, error) {
	remote, ok := peer.FromContext(checkContext)
	if !ok {
		return nil, false, nil
	}
	info, ok := remote.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.PeerCertificates) == 0 {
		return nil, false, nil
	}
	id, err := peertls.PeerIdentityFromTLSState(info.State, x509.ExtKeyUsageClientAuth)
	if err != nil {
		return nil, true, status.Error(codes.Unauthenticated, "invalid client certificate")
	}
	if !peertls.IsServiceURI(id) {
		return nil, false, nil
	}
	md, _ := metadata.FromIncomingContext(checkContext)
	if len(md.Get("authorization")) != 0 {
		return nil, true, status.Error(codes.Unauthenticated, "service certificate cannot be combined with authorization metadata")
	}
	actor := ServicePrincipal{SPIFFEID: id}
	envelopes := md.Get(DelegationMetadataKey)
	if len(envelopes) > 0 {
		admitted, err := r.admitServiceDelegation(ctx, checkContext, actor, envelopes)
		return admitted, true, err
	}
	if _, allowed := r.serviceCallers[id]; !allowed {
		return nil, true, status.Error(codes.PermissionDenied, "service is not admitted on this method")
	}
	return withAdmission(ctx, ServiceAdmission{Caller: actor}), true, nil
}

func (r Rule) admitServiceDelegation(ctx, checkContext context.Context, actor ServicePrincipal, envelopes []string) (context.Context, error) {
	p := r.serviceDelegation
	if p == nil {
		return nil, status.Error(codes.PermissionDenied, "service delegation is not admitted on this method")
	}
	if len(envelopes) != 1 || len(envelopes[0]) == 0 || len(envelopes[0]) > maxDelegationBytes {
		return nil, status.Error(codes.Unauthenticated, ErrInvalidDelegation.Error())
	}
	envelope := new(delegationpb.Delegation)
	if err := proto.Unmarshal([]byte(envelopes[0]), envelope); err != nil || !validDelegation(envelope) {
		return nil, status.Error(codes.Unauthenticated, ErrInvalidDelegation.Error())
	}
	grant, allowed := p.actors[actor.SPIFFEID]
	if !allowed {
		return nil, status.Error(codes.PermissionDenied, "service delegator is not trusted for this method")
	}
	if grant.directTool {
		if (actor.SPIFFEID == peertls.CentralSamplerURI && envelope.GetSession() == nil) ||
			(actor.SPIFFEID == peertls.MCPEdgeURI && envelope.GetConnection() == nil) {
			return nil, status.Error(codes.PermissionDenied, "direct tool requires matching provenance")
		}
	} else if _, connection := envelope.GetProvenance().(*delegationpb.Delegation_Connection); connection && !grant.connectionProvenance {
		return nil, status.Error(codes.PermissionDenied, "Connection provenance is not admitted on this method")
	}
	identity, err := resolveDelegatedIdentity(checkContext, p.identities, envelope.GetIdentity())
	if err != nil {
		return nil, err
	}
	return withAdmission(ctx, DelegatedServiceIdentityAdmission{Actor: actor, EffectiveCaller: identity, Provenance: envelope, DirectTool: grant.directTool}), nil
}
