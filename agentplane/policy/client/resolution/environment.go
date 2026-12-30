package resolution

import (
	"errors"
	"fmt"
	"slices"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
)

// CheckEnvironment accepts names for bound identities only before the writer pins them.
func CheckEnvironment(rule *resourcepb.EnvironmentAccess, allowNames bool) error {
	if len(rule.GetOperations()) == 0 || len(rule.GetOperations()) > 5 {
		return errors.New("operations must contain read, resume, bind_session, suspend or configure")
	}
	for i, op := range rule.Operations {
		switch op {
		case resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_RESUME, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION,
			resourcepb.EnvironmentAccess_OPERATION_SUSPEND, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE:
		default:
			return fmt.Errorf("unsupported operation %v", op)
		}
		if slices.Contains(rule.Operations[:i], op) {
			return fmt.Errorf("duplicate operation %v", op)
		}
	}
	if len(rule.Environments) == 0 || len(rule.Environments) > 256 {
		return errors.New("environments must name 1 to 256 selectors")
	}
	for i, selector := range rule.Environments {
		if selector.Environment == nil && selector.BoundIdentity == nil {
			return fmt.Errorf("environments[%d] must name an Environment or a bound Identity", i)
		}
		if slices.Contains(rule.Operations, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION) && selector.Environment != nil && selector.BoundIdentity == nil {
			return fmt.Errorf("environments[%d].environment must also name boundIdentity for bind_session", i)
		}
		if selector.Environment != nil && !EnvironmentTargetPinned(selector.Environment) {
			return fmt.Errorf("environments[%d].environment requires a UID", i)
		}
		if selector.BoundIdentity != nil {
			identity := selector.BoundIdentity
			if (identity.Uid != "" || (allowNames && identity.Name != "")) == identity.Self {
				return fmt.Errorf("environments[%d].boundIdentity requires exactly one of UID or self", i)
			}
			if identity.Self && identity.Name != "" {
				return fmt.Errorf("environments[%d].boundIdentity cannot name an Identity with self", i)
			}
		}
	}
	return nil
}
