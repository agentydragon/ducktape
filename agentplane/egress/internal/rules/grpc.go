package rules

import (
	"context"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	"k8s.io/apimachinery/pkg/types"
)

// Service projects the admitted caller's effective egress rules.
type Service struct {
	egressrulespb.UnimplementedEgressRulesServer
	index *policy.Index
}

func NewService(index *policy.Index) *Service { return &Service{index: index} }

// GetRules must be admitted by auth.AnySubject: an Identity caller is read from its admission.
func (s *Service) GetRules(ctx context.Context, _ *egressrulespb.GetRulesRequest) (*egressrulespb.GetRulesResponse, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	var subject reader.Subject
	response := &egressrulespb.GetRulesResponse{}
	if admitted, ok := admission.(auth.IdentityAdmission); ok {
		identity := admitted.Caller.Identity
		subject = reader.Identity{Name: identity.Name, UID: types.UID(identity.UID)}
		response.Caller = &egressrulespb.GetRulesResponse_Identity{Identity: &identitypb.Identity{Name: identity.Name, Uid: identity.UID}}
	} else {
		principal, err := auth.Caller(ctx)
		if err != nil {
			return nil, err
		}
		subject = reader.ServiceAccount{Namespace: principal.Account.Namespace, Name: principal.Account.Name}
		response.Caller = &egressrulespb.GetRulesResponse_Subject{
			Subject: &identitypb.ServiceAccount{Namespace: principal.Account.Namespace, Name: principal.Account.Name},
		}
	}
	response.Policies = policiesOf(s.index.ListEffectivePolicies(subject))
	return response, nil
}

// policiesOf is everything the caller may reach, as the proxy would decide it right now.
func policiesOf(policies []policy.EffectivePolicy) []*egressrulespb.Policy {
	out := make([]*egressrulespb.Policy, len(policies))
	for i, effective := range policies {
		granted := &egressrulespb.Policy{Name: effective.Name, Rules: make([]*egressrulespb.Rule, len(effective.Rules))}
		for j, rule := range effective.Rules {
			granted.Rules[j] = ruleOf(rule)
		}
		out[i] = granted
	}
	return out
}

func ruleOf(effective policy.EffectiveRule) *egressrulespb.Rule {
	rule := &egressrulespb.Rule{Hosts: effective.Rule.Hosts, Methods: stringListOf(effective.Rule.Methods)}
	if effective.Rule.Paths != nil {
		patterns := make([]string, len(effective.Rule.Paths))
		for i, glob := range effective.Rule.Paths {
			patterns[i] = glob.Pattern
		}
		rule.Paths = stringListOf(patterns)
	}
	if credential := effective.Credential; credential != nil {
		rule.Credential = CredentialOf(*credential)
	}
	return rule
}

// CredentialOf exposes credential configuration and presentation metadata, never a value.
func CredentialOf(credential resources.Credential) *egressrulespb.Credential {
	out := &egressrulespb.Credential{Uid: credential.UID, Name: credential.Name, Description: credential.Description, Placeholder: credential.Placeholder(), Targets: credential.Targets}
	out.Source = credential.Source
	if account := credential.Source.GetKubernetesServiceAccount(); account != nil {
		out.KubernetesServiceAccount = &identitypb.ServiceAccount{Namespace: account.Namespace, Name: account.Name}
	}
	return out
}

// stringListOf keeps a nil list absent, which the rules read as "any".
func stringListOf(values []string) *egressrulespb.StringList {
	if values == nil {
		return nil
	}
	return &egressrulespb.StringList{Values: values}
}
