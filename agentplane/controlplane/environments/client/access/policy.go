// Package access parses and evaluates environment lifecycle rules.
package access

import (
	"errors"
	"fmt"
	"slices"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"k8s.io/apimachinery/pkg/types"
)

const (
	read        = "read"
	resume      = "resume"
	bindSession = "bind_session"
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
	Operations      []string
	Environments    []*resourcepb.EnvironmentSelector
}

// NewIndex returns the shared Identity grant index for environment rules.
func NewIndex() *reader.Index[Rule] {
	return reader.NewIndex(func(g *resourcepb.Grant) bool {
		return g.GetEnvironment() != nil || g.GetReadStoragePoolInventory() != nil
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
	rule := g.GetEnvironment()
	if len(rule.GetOperations()) == 0 || len(rule.GetOperations()) > 3 {
		return Rule{}, errors.New("operations must contain read, resume, or bind_session")
	}
	var operations []string
	for _, op := range rule.Operations {
		var operation string
		switch op {
		case resourcepb.EnvironmentAccess_OPERATION_READ:
			operation = read
		case resourcepb.EnvironmentAccess_OPERATION_RESUME:
			operation = resume
		case resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION:
			operation = bindSession
		default:
			return Rule{}, fmt.Errorf("unsupported operation %v", op)
		}
		if slices.Contains(operations, operation) {
			return Rule{}, fmt.Errorf("duplicate operation %q", operation)
		}
		operations = append(operations, operation)
	}
	if len(rule.Environments) == 0 {
		return Rule{}, errors.New("environments must name at least one selector")
	}
	for i, selector := range rule.Environments {
		if selector.Sandbox == nil && selector.BoundIdentity == nil {
			return Rule{}, fmt.Errorf("environments[%d] must name a Sandbox or a bound Identity", i)
		}
		if slices.Contains(operations, bindSession) && selector.Sandbox != nil && selector.BoundIdentity == nil {
			return Rule{}, fmt.Errorf("environments[%d].sandbox must also name boundIdentity for bind_session", i)
		}
		if selector.Sandbox != nil && !resolution.EnvironmentTargetPinned(selector.Sandbox) {
			return Rule{}, fmt.Errorf("environments[%d].sandbox requires a UID", i)
		}
		if selector.BoundIdentity != nil {
			identity := selector.BoundIdentity
			if (identity.Uid != "") == identity.Self {
				return Rule{}, fmt.Errorf("environments[%d].boundIdentity requires exactly one of UID or self", i)
			}
			if identity.Self && identity.Name != "" {
				return Rule{}, fmt.Errorf("environments[%d].boundIdentity cannot name an Identity with self", i)
			}
		}
	}
	return Rule{Operations: operations, Environments: rule.Environments}, nil
}

// Grant is how a caller's Identity grants an operation on a Sandbox.
type Grant int

const (
	// Denied: no selector of a rule for the operation matches the Sandbox.
	Denied Grant = iota
	// GrantedViaBoundIdentity: only selectors that name the Sandbox's bound Identity match, so the grant holds only
	// while the Sandbox still acts as that Identity.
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
func Evaluate(index *reader.Index[Rule], caller reader.Identity, operation string, environment Environment) Grant {
	if index == nil || environment.Name == "" || environment.UID == "" || caller.Name == "" || caller.UID == "" || (operation != read && operation != resume && operation != bindSession) {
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
	if selector.Sandbox != nil {
		target := selector.Sandbox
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
