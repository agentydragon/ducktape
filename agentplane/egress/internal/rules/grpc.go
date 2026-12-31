package rules

import (
	"context"
	"fmt"
	"log/slog"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Service projects the admitted caller's effective egress rules.
type Service struct {
	egressrulespb.UnimplementedEgressRulesServiceServer
	index *policy.Index
}

func NewService(index *policy.Index) *Service { return &Service{index: index} }

// GetRules must be admitted by auth.AnySubject: the Identity caller, direct or delegated, is read from its admission.
// The Action Service's own principal has no Identity bindings and sees no rules.
func (s *Service) GetRules(ctx context.Context, _ *egressrulespb.GetRulesRequest) (*egressrulespb.GetRulesResponse, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	var identity auth.Identity
	switch admitted := admission.(type) {
	case auth.IdentityAdmission:
		identity = admitted.Caller.Identity
	case auth.DelegatedServiceIdentityAdmission:
		identity = admitted.EffectiveCaller
	case auth.ServiceAdmission:
		if admitted.Caller.SPIFFEID == peertls.ActionsURI {
			return &egressrulespb.GetRulesResponse{}, nil
		}
		return nil, status.Error(codes.PermissionDenied, "only an Identity caller has egress rules")
	default:
		return nil, status.Error(codes.PermissionDenied, "only an Identity caller has egress rules")
	}
	response := &egressrulespb.GetRulesResponse{Identity: &identitypb.Identity{Name: identity.Name, Uid: identity.UID}}
	if response.Policies, err = policiesOf(s.index.ListEffectivePolicies(reader.Identity{UID: identity.UID})); err != nil {
		slog.Error("egress rules not presentable", "error", err)
		return nil, status.Error(codes.Internal, "egress rules not presentable")
	}
	return response, nil
}

// policiesOf is everything the caller may reach, as the proxy would decide it right now. It is built
// field by field from policy.EffectivePolicy and never from a resource object, so a field added to an
// EgressCredential, a second source say, reaches an Environment only when someone writes it in here.
func policiesOf(policies []policy.EffectivePolicy) ([]*egressrulespb.Policy, error) {
	out := make([]*egressrulespb.Policy, len(policies))
	for i, effective := range policies {
		granted := &egressrulespb.Policy{Name: effective.Name, Rules: make([]*egressrulespb.Rule, len(effective.Rules))}
		for j, rule := range effective.Rules {
			var err error
			if granted.Rules[j], err = ruleOf(rule); err != nil {
				return nil, err
			}
		}
		out[i] = granted
	}
	return out, nil
}

func ruleOf(effective policy.EffectiveRule) (*egressrulespb.Rule, error) {
	rule := &egressrulespb.Rule{Hosts: effective.Rule.Hosts, Methods: stringListOf(effective.Rule.Methods)}
	if pg := effective.Rule.Postgres; pg != nil {
		rule.Postgres = &egressrulespb.PostgresRule{
			Host: pg.Host, Port: uint32(pg.Port), Databases: pg.Databases, Username: pg.Username,
			ClusterInternal: pg.ClusterInternal,
		}
	}
	if effective.Rule.Paths != nil {
		patterns := make([]string, len(effective.Rule.Paths))
		for i, glob := range effective.Rule.Paths {
			patterns[i] = glob.Pattern
		}
		rule.Paths = stringListOf(patterns)
	}
	if credential := effective.Credential; credential != nil {
		var err error
		rule.Credential, err = CredentialOf(*credential)
		if err != nil {
			return nil, err
		}
	}
	return rule, nil
}

// CredentialOf exposes only presentation metadata and the account an impersonation credential acts
// as, never a Secret reference or a value.
func CredentialOf(credential resources.Credential) (*egressrulespb.Credential, error) {
	if credential.UID == "" || credential.UID == resolution.UnresolvedCredentialUID {
		return nil, fmt.Errorf("EgressCredential %q has no resolved UID", credential.Name)
	}
	out := &egressrulespb.Credential{Uid: credential.UID, Name: credential.Name, Description: credential.Description, Placeholder: credential.Placeholder(), Targets: make([]*egressrulespb.Target, len(credential.Targets))}
	if account, ok := credential.Source.(resources.KubernetesServiceAccount); ok {
		out.KubernetesServiceAccount = &identitypb.ServiceAccount{Namespace: account.Namespace, Name: account.Name}
	}
	for i, target := range credential.Targets {
		var err error
		if out.Targets[i], err = targetOf(target.ToAPI()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// stringListOf keeps a nil list absent, which the rules read as "any".
func stringListOf(values []string) *egressrulespb.StringList {
	if values == nil {
		return nil
	}
	return &egressrulespb.StringList{Values: values}
}

// targetOf carries presentation syntax only: a declared target holds no value and no source.
func targetOf(target *policypb.EgressCredentialSpec_Target) (*egressrulespb.Target, error) {
	method, err := targetMethodOf(resources.TargetMethod(target.GetMethod()))
	if err != nil {
		return nil, err
	}
	presented := &egressrulespb.Target{Method: method}
	if target.Header != "" {
		presented.Header = proto.String(target.Header)
	}
	if target.Field != "" {
		presented.Field = proto.String(target.Field)
	}
	if target.Scheme != "" {
		presented.Scheme = proto.String(target.Scheme)
	}
	return presented, nil
}

func targetMethodOf(method resources.TargetMethod) (egressrulespb.Target_Method, error) {
	switch method {
	case resources.MethodWholeValue:
		return egressrulespb.Target_METHOD_WHOLE_VALUE, nil
	case resources.MethodSchemeToken:
		return egressrulespb.Target_METHOD_SCHEME_TOKEN, nil
	case resources.MethodBasicUsername:
		return egressrulespb.Target_METHOD_BASIC_USERNAME, nil
	case resources.MethodBasicPassword:
		return egressrulespb.Target_METHOD_BASIC_PASSWORD, nil
	case resources.MethodBasicWhole:
		return egressrulespb.Target_METHOD_BASIC_WHOLE, nil
	case resources.MethodJSONField:
		return egressrulespb.Target_METHOD_JSON_FIELD, nil
	case resources.MethodPostgresPassword:
		return egressrulespb.Target_METHOD_POSTGRES_PASSWORD, nil
	}
	return 0, fmt.Errorf("target method %q has no gRPC counterpart", method)
}
