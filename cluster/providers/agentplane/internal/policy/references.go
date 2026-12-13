package policy

import (
	"context"
	"fmt"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const unresolvedUID = "00000000-0000-0000-0000-000000000000"

type getReferenceUID func(context.Context, string) (string, error)

func resolveNamedUIDs(
	ctx context.Context,
	names []string,
	previous map[string]string,
	explicit map[string]string,
	policies map[string]v1alpha1.ReferencePolicy,
	description string,
	get getReferenceUID,
) (map[string]string, error) {
	known := make(map[string]struct{}, len(names))
	for _, name := range names {
		known[name] = struct{}{}
	}
	for name := range explicit {
		if _, ok := known[name]; !ok {
			return nil, fmt.Errorf("forProvider %s UID map key %q does not name a referenced record", description, name)
		}
	}
	if err := validateReferencePolicies(policies, names, description); err != nil {
		return nil, err
	}
	resolved := make(map[string]string, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		explicitUID, explicitlyPinned := explicit[name]
		if explicitlyPinned && explicitUID != "" {
			always, err := resolvesAlways(policies[name])
			if err != nil {
				return nil, err
			}
			if always {
				return nil, fmt.Errorf("referencePolicies.%s[%q] cannot use Always with an explicit UID", description, name)
			}
			resolved[name] = explicitUID
			continue
		}
		uid, present := previous[name]
		if uid == "" {
			present = false
		}
		uid, err := resolveReferenceUID(ctx, name, uid, present, policies[name], get)
		if err != nil {
			return nil, fmt.Errorf("resolve %s %q: %w", description, name, err)
		}
		resolved[name] = uid
	}
	return resolved, nil
}

// resolveReferenceUID pins a new name on first use, reuses an existing pin for IfNotPresent, and looks up
// Always references each reconcile. A missing new target stays unresolved; a missing or temporarily
// unreadable target never erases a UID already pinned in the stored record.
func resolveReferenceUID(
	ctx context.Context,
	name string,
	previousUID string,
	previousPresent bool,
	policy v1alpha1.ReferencePolicy,
	get getReferenceUID,
) (string, error) {
	previousPresent = previousPresent && previousUID != ""
	always, err := resolvesAlways(policy)
	if err != nil {
		return "", err
	}
	if previousPresent && !always {
		return previousUID, nil
	}
	uid, err := get(ctx, name)
	if status.Code(err) == codes.NotFound {
		if previousPresent {
			return previousUID, nil
		}
		// Do not create a record with an unresolved name-only reference. Retrying the
		// reconcile lets the target appear before the service accepts the reference.
		return "", err
	}
	if err != nil {
		return "", err
	}
	if uid == "" || uid == unresolvedUID {
		return "", fmt.Errorf("reference lookup for %q returned an invalid UID", name)
	}
	return uid, nil
}

func resolvesAlways(policy v1alpha1.ReferencePolicy) (bool, error) {
	switch policy.Resolve {
	case "", v1alpha1.ReferenceResolveIfNotPresent:
		return false, nil
	case v1alpha1.ReferenceResolveAlways:
		return true, nil
	default:
		return false, fmt.Errorf("unsupported reference resolution policy %q", policy.Resolve)
	}
}

func validateReferencePolicies(configured map[string]v1alpha1.ReferencePolicy, names []string, description string) error {
	known := make(map[string]struct{}, len(names))
	for _, name := range names {
		known[name] = struct{}{}
	}
	for name, policy := range configured {
		if _, ok := known[name]; !ok {
			return fmt.Errorf("referencePolicies.%s[%q] does not name a referenced record", description, name)
		}
		if _, err := resolvesAlways(policy); err != nil {
			return fmt.Errorf("referencePolicies.%s[%q]: %w", description, name, err)
		}
	}
	return nil
}

// Preserve the exact observed references across reconciliation, including
// unresolved targets. Older PolicyService versions return only the map.
func previousPins(refs []*resourcepb.SetReference, legacy map[string]string) map[string]string {
	if len(refs) == 0 {
		return legacy
	}
	pins := make(map[string]string, len(refs))
	for _, ref := range refs {
		pins[ref.GetName()] = ref.GetUid()
	}
	return pins
}

func setReferences(names []string, pins map[string]string) []*resourcepb.SetReference {
	refs := make([]*resourcepb.SetReference, len(names))
	for i, name := range names {
		refs[i] = &resourcepb.SetReference{Name: name, Uid: pins[name]}
	}
	return refs
}
