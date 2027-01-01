// Package access parses and evaluates Environment, Volume and storage pool rules.
package access

import (
	"errors"
	"slices"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess/adminrule"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"k8s.io/apimachinery/pkg/types"
)

// Ready is the condition kept on bindings whose environment rules this reader enforces.
var Ready = reader.Condition{
	Type: "EnvironmentReady", Rules: "environment rules",
	Reason: "Enforced",
}

// Rule is an environment rule this package can enforce. Its selectors are evaluated against the
// current Environment on every lookup, so boundIdentity:self follows the caller's Identity.
type Rule struct {
	StoragePoolRead bool
	Admin           bool
	Operations      []resourcepb.EnvironmentAccess_Operation
	Environments    []*resourcepb.EnvironmentSelector
	Volume          *resourcepb.VolumeAccess
}

// NewIndex returns the shared Identity grant index for environment rules.
func NewIndex() *reader.Index[Rule] {
	return reader.NewIndex(func(g *resourcepb.Grant) bool {
		return g.GetEnvironment() != nil || g.GetVolume() != nil || g.GetReadStoragePoolInventory() != nil || slices.Contains(g.GetAdmin().GetServices(), resourcepb.AdminAccess_SERVICE_ENVIRONMENTS)
	}, ParseRule)
}

// ParseRule reads one environment rule, refusing operations or fields this slice cannot enforce.
func ParseRule(g *resourcepb.Grant) (Rule, error) {
	if len(g.ProtoReflect().GetUnknown()) != 0 {
		return Rule{}, errors.New("unknown grant fields")
	}
	if pool := g.GetReadStoragePoolInventory(); pool != nil && len(pool.ProtoReflect().GetUnknown()) == 0 && len(g.ProtoReflect().GetUnknown()) == 0 {
		return Rule{StoragePoolRead: true}, nil
	}
	if g.GetAdmin() != nil {
		rule, err := adminrule.ParseRule(g)
		return Rule{Admin: rule.Services.Has(resourcepb.AdminAccess_SERVICE_ENVIRONMENTS)}, err
	}
	if rule := g.GetVolume(); rule != nil {
		if len(rule.ProtoReflect().GetUnknown()) != 0 {
			return Rule{}, errors.New("unknown Volume grant fields")
		}
		if err := resolution.CheckVolumePoolUIDs(rule.GetPoolUids()); err != nil {
			return Rule{}, err
		}
		return Rule{Volume: rule}, nil
	}
	rule := g.GetEnvironment()
	if err := resolution.CheckEnvironment(rule); err != nil {
		return Rule{}, err
	}
	return Rule{Operations: rule.Operations, Environments: rule.Environments}, nil
}

// IsAdmin checks a grant to the exact live Identity. It does not authorize an RPC
// on its own; the receiver must also check the method, actor and provenance.
func IsAdmin(index *reader.Index[Rule], caller reader.Identity) bool {
	if index == nil || caller.UID == "" {
		return false
	}
	for _, binding := range index.Bindings(caller) {
		if binding.Binding.GetSpec().GetSubject().GetIdentity() == nil {
			continue
		}
		for _, set := range binding.Sets {
			for _, rule := range set.Rules {
				if rule.Rule.Admin {
					return true
				}
			}
		}
	}
	return false
}

// Grant is how a caller's Identity grants an operation on an Environment.
type Grant int

const (
	// Denied: no selector of a rule for the operation matches the Environment.
	Denied Grant = iota
	// GrantedViaBoundIdentity: only selectors that name the Environment's bound Identity match, so the grant holds only
	// while the Environment still acts as that Identity.
	GrantedViaBoundIdentity
	// Granted: a matching selector does not name a bound Identity.
	Granted
)

// Environment is what a selector matches: the exact Environment and the Identity it is bound to.
type Environment struct {
	Name string
	UID  types.UID
	// Identity names the Identity the Environment is bound to; nil while it is bound to none.
	Identity *reader.Identity
}

// Evaluate reports how the caller's current Identity grants operation on this Environment as it is now.
// Callers check policy readiness and live target/Identity facts separately.
func Evaluate(index *reader.Index[Rule], caller reader.Identity, operation resourcepb.EnvironmentAccess_Operation, environment Environment) Grant {
	if environment.Name == "" || environment.UID == "" {
		return Denied
	}
	switch operation {
	case resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_RESUME,
		resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION, resourcepb.EnvironmentAccess_OPERATION_SUSPEND,
		resourcepb.EnvironmentAccess_OPERATION_CONFIGURE, resourcepb.EnvironmentAccess_OPERATION_DELETE:
		return evaluate(index, caller, operation, environment)
	default:
		return Denied
	}
}

// AllowsVolume checks the operation on a Volume owned by the caller in the exact pool.
func AllowsVolume(index *reader.Index[Rule], caller reader.Identity, operation resourcepb.VolumeAccess_Operation, ownerUID, poolUID string) bool {
	if index == nil || caller.UID == "" || caller.UID != ownerUID {
		return false
	}
	for _, grant := range index.Grants(caller) {
		for _, set := range grant.Sets {
			for _, numbered := range set.Rules {
				rule := numbered.Rule.Volume
				if slices.Contains(rule.GetOperations(), operation) && slices.Contains(rule.GetPoolUids(), poolUID) {
					return true
				}
			}
		}
	}
	return false
}

// CanCreate evaluates a self grant against the proposed binding, before an Environment UID exists.
func CanCreate(index *reader.Index[Rule], caller reader.Identity, boundUID string) bool {
	return caller.UID == boundUID &&
		evaluate(index, caller, resourcepb.EnvironmentAccess_OPERATION_CREATE, Environment{Identity: &caller}) != Denied
}

func evaluate(index *reader.Index[Rule], caller reader.Identity, operation resourcepb.EnvironmentAccess_Operation, environment Environment) Grant {
	if index == nil || caller.UID == "" {
		return Denied
	}
	grant := Denied
	for _, g := range index.Grants(caller) {
		for _, set := range g.Sets {
			for _, numbered := range set.Rules {
				if !slices.Contains(numbered.Rule.Operations, operation) {
					continue
				}
				for _, selector := range numbered.Rule.Environments {
					switch {
					case !matches(selector, caller, environment):
					case selector.BoundIdentity == nil:
						return Granted
					default:
						grant = GrantedViaBoundIdentity
					}
				}
			}
		}
	}
	return grant
}

func matches(selector *resourcepb.EnvironmentSelector, caller reader.Identity, environment Environment) bool {
	if selector.Environment != nil {
		target := selector.Environment
		if !resolution.EnvironmentTargetMatches(target, string(environment.UID)) {
			return false
		}
	}
	if selector.BoundIdentity != nil {
		if environment.Identity == nil {
			return false
		}
		identity := reader.Identity{UID: selector.BoundIdentity.Uid}
		if selector.BoundIdentity.Self {
			identity = caller
		}
		if identity.UID == "" || environment.Identity.UID != identity.UID {
			return false
		}
	}
	return true
}
